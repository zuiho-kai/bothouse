package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The capability ledger (bridge/capability/README.md): behaviour asked for by name is pinned to
// the tests that prove it, and a retired command needs a record of where each of its checks went.

type capabilityPin struct {
	ID     string `json:"id"`
	What   string `json:"what"`
	Source string `json:"source"`
	Tests  []struct {
		File string `json:"file"` // relative to bridge/
		Func string `json:"func"`
		SHA  string `json:"sha"`
	} `json:"tests"`
}

// pinnedSource returns the source of one test function: from its `func Name(` or `def name(` line
// to the line before the next top-level (Go) or same-level (Python) declaration.
func pinnedSource(src, name string) (string, bool) {
	lines := strings.Split(src, "\n")
	goStart := regexp.MustCompile(`^func (\([^)]*\) )?` + regexp.QuoteMeta(name) + `\(`)
	pyStart := regexp.MustCompile(`^(\s*)def ` + regexp.QuoteMeta(name) + `\(`)
	for i, line := range lines {
		if goStart.MatchString(line) {
			for j := i + 1; j < len(lines); j++ {
				if lines[j] == "}" {
					return strings.Join(lines[i:j+1], "\n"), true
				}
			}
			return "", false
		}
		if m := pyStart.FindStringSubmatch(line); m != nil {
			indent, j := len(m[1]), i+1
			for ; j < len(lines); j++ {
				if t := strings.TrimSpace(lines[j]); t != "" && len(lines[j])-len(strings.TrimLeft(lines[j], " \t")) <= indent {
					break
				}
			}
			return strings.TrimRight(strings.Join(lines[i:j], "\n"), "\n \t"), true
		}
	}
	return "", false
}

func pinSHA(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:6])
}

func TestCapabilityPins(t *testing.T) {
	path := filepath.Join("..", "capability", "pins.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var pins []capabilityPin
	if err := json.Unmarshal(raw, &pins); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	update := os.Getenv("CAPABILITY_PINS_UPDATE") == "1"
	seen := map[string]bool{}
	for i := range pins {
		p := &pins[i]
		if p.ID == "" || p.What == "" || p.Source == "" || len(p.Tests) == 0 {
			t.Errorf("pin %q: id, what, source and at least one test are required", p.ID)
		}
		if seen[p.ID] {
			t.Errorf("pin %q is listed twice", p.ID)
		}
		seen[p.ID] = true
		for k := range p.Tests {
			pt := &p.Tests[k]
			src, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(pt.File)))
			body, ok := "", false
			if err == nil {
				body, ok = pinnedSource(string(src), pt.Func)
			}
			if !ok {
				t.Errorf("pin %q (%s; asked for in %s): its test %s in %s is gone. Deleting it drops behaviour that was asked for by name: see bridge/capability/README.md",
					p.ID, p.What, p.Source, pt.Func, pt.File)
				continue
			}
			got := pinSHA(body)
			if update {
				pt.SHA = got
			} else if got != pt.SHA {
				t.Errorf("pin %q (%s; asked for in %s): its test %s in %s changed (%s, pinned %s). Check the behaviour is still kept, then update the fingerprint: see bridge/capability/README.md",
					p.ID, p.What, p.Source, pt.Func, pt.File, got, pt.SHA)
			}
		}
	}
	if update {
		out, _ := json.MarshalIndent(pins, "", "  ")
		if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type retiredCommand struct {
	LastVersion string `json:"last_version"`
	ReplacedBy  string `json:"replaced_by"`
	Checks      []struct {
		Old  string `json:"old"`
		Does string `json:"does"`
		Now  string `json:"now"`
		Card string `json:"card,omitempty"`
		Note string `json:"note,omitempty"`
	} `json:"checks"`
}

func TestRetiredCommandsHaveCheckRecords(t *testing.T) {
	path := filepath.Join("..", "capability", "retired_checks.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ledger struct {
		Commands map[string]retiredCommand `json:"commands"`
		Exempt   map[string]string         `json:"exempt"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	for _, name := range leadRuntimeRemoved {
		_, recorded := ledger.Commands[name]
		if why := ledger.Exempt[name]; !recorded && strings.TrimSpace(why) == "" {
			t.Errorf("%s was retired (leadRuntimeRemoved) with no record of where its checks went: add it to bridge/capability/retired_checks.json (README.md there)", name)
		}
	}
	for name, cmd := range ledger.Commands {
		if cmd.LastVersion == "" || cmd.ReplacedBy == "" {
			t.Errorf("%s: last_version and replaced_by are required", name)
		}
		for _, c := range cmd.Checks {
			switch {
			case c.Old == "" || c.Does == "":
				t.Errorf("%s: a check needs old and does: %+v", name, c)
			case strings.HasPrefix(c.Now, "kept: "), strings.HasPrefix(c.Now, "dropped: "):
			case c.Now == "missing" && strings.TrimSpace(c.Card) != "":
			default:
				t.Errorf("%s %s (%s): now=%q; want \"kept: <where>\", \"dropped: <reason>\", or \"missing\" with a card", name, c.Old, c.Does, c.Now)
			}
		}
	}
}
