package main

// `bothouse proactive level [关|少|正常|多]` (#2313): the role sets how often it reaches out in this
// chat when the user says so in one sentence. CC_PROJECT and CC_SESSION_KEY come from the session.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func runProactive(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" || args[0] != "level" {
		fmt.Println(`Usage: bothouse proactive level [关|少|正常|多]

Shows or sets how often scheduled watching reaches out in this chat.
  关    scheduled watching stops messaging this chat (daily reports still go out)
  少    only when the user must decide, or something broke
  正常  default
  多    whenever a watched thing changes
English forms: off / low / normal / more. CC_PROJECT and CC_SESSION_KEY are set inside agent sessions.`)
		return
	}
	fs := flag.NewFlagSet("proactive level", flag.ExitOnError)
	project := fs.String("project", os.Getenv("CC_PROJECT"), "project (default: $CC_PROJECT)")
	session := fs.String("session-key", envSessionKey(), "session (default: $CC_SESSION_KEY)")
	dataDir := fs.String("data-dir", "", "data directory (default: $CC_DATA_DIR or ~/.bothouse)")
	jsonOut := fs.Bool("json", false, "print raw JSON")
	rest := args[1:]
	var pos []string
	for len(rest) > 0 {
		_ = fs.Parse(rest)
		rest = fs.Args()
		if len(rest) > 0 {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
	}
	if *session == "" {
		fail(fmt.Errorf("no session: run this from inside a bothouse agent session (CC_SESSION_KEY unset)"))
	}
	sock := resolveSocketPath(*dataDir)
	var res core.ProactiveLevelResult
	if len(pos) == 0 {
		q := url.Values{"project": {*project}, "session_key": {*session}}
		if err := modelAPIGet(sock, "/proactive/level?"+q.Encode(), &res); err != nil {
			fail(err)
		}
	} else {
		body, _ := json.Marshal(map[string]string{"project": *project, "session_key": *session, "level": strings.Join(pos, " ")})
		resp, err := apiPost(sock, "/proactive/level", body)
		if err != nil {
			fail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			fail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		_ = json.Unmarshal(data, &res)
	}
	if *jsonOut {
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		return
	}
	if res.Before != "" && res.Before != res.Level {
		fmt.Printf("档位：%s → %s\n", res.Before, res.Level)
	} else {
		fmt.Printf("档位：%s\n", res.Level)
	}
	fmt.Printf("意思：%s\n", res.Means)
	if res.Note != "" {
		fmt.Printf("注意：%s\n", res.Note)
	}
}
