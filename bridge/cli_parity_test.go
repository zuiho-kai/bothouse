package ccconnect

import (
	"bufio"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// CLI capability parity (#2838), the agent-side twin of platform_parity_test.go. The bridge
// lets each CLI adapter implement as many optional interfaces as it can; what an adapter
// lacked was written nowhere, so a new CLI or a new capability met the gap in use. This test
// makes every CLI take a stand on every optional capability, in agent/CAPABILITIES.md:
//
//   - a CLI is a directory under agent/ that calls core.RegisterAgent;
//   - a capability is a core interface that core checks with a type assertion `.(X)` (or a
//     type switch case; an inline `.(interface{ Foo() })` is named "anon:Foo") and that at
//     least one CLI implements. An inline one whose methods are part of a named capability
//     with the same CLIs is that capability and has no section of its own;
//   - a CLI implements it when some method in its package has each method name (names only:
//     not signatures, not the receiver type — a known limit), or when it embeds the agent
//     type of another CLI's package that does (dsh and devin embed *acp.Agent);
//   - the three traits of core's cliTraitTable (core/cli_traits.go) are capabilities too.
//     Their sections also state every extra row of that table ("grok", an acp agent's hook
//     flavour);
//   - every section states every CLI once: "- <cli>[, <cli>…]: 有" or
//     "- <cli>[, <cli>…]: 没有：<原因>". A section with a 没有 line has a "退路：<what the
//     bridge does instead>" line. There is no baseline: a gap without a reason fails;
//   - a line must agree with the code.
//
// Run: go test -tags no_web -run TestCLICapabilityParity . (in bridge/).

const cliMatrixPath = "agent/CAPABILITIES.md"

const (
	cliHas     = "有"
	cliLacks   = "没有："
	cliFallbak = "退路："
)

// cliTraitSections maps a field of core's cliTraits to its section in the matrix.
var cliTraitSections = map[string]string{
	"ResumesSession": "重启后接着原会话",
	"OrphanMarkers":  "认遗留进程",
	"CodeMaps":       "代码地图 hook",
}

// cliBaseInterfaces are what every adapter must implement; they are not optional capabilities.
var cliBaseInterfaces = map[string]bool{"Agent": true, "AgentSession": true}

type cliCode struct {
	name    string
	methods map[string]bool
	embeds  []string // other CLI directories whose agent type it embeds
}

// scanCLIs returns every CLI under root/agent with its method names (embedded CLIs' included).
func scanCLIs(root string) ([]cliCode, error) {
	dirs, err := os.ReadDir(filepath.Join(root, "agent"))
	if err != nil {
		return nil, err
	}
	byName := map[string]*cliCode{}
	registered := map[string]bool{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, err := parseGoFiles(filepath.Join(root, "agent", d.Name()))
		if err != nil {
			return nil, err
		}
		c := &cliCode{name: d.Name(), methods: map[string]bool{}}
		for _, f := range files {
			imports := map[string]string{} // local name -> sibling agent directory
			for _, im := range f.Imports {
				path, _ := strconv.Unquote(im.Path.Value)
				i := strings.Index(path, "/agent/")
				if i < 0 {
					continue
				}
				dir := path[i+len("/agent/"):]
				name := filepath.Base(dir)
				if im.Name != nil {
					name = im.Name.Name
				}
				imports[name] = dir
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.FuncDecl:
					if x.Recv != nil {
						c.methods[x.Name.Name] = true
					}
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterAgent" {
						registered[c.name] = true
					}
				case *ast.StructType:
					for _, field := range x.Fields.List {
						if len(field.Names) != 0 {
							continue
						}
						t := field.Type
						if star, ok := t.(*ast.StarExpr); ok {
							t = star.X
						}
						if sel, ok := t.(*ast.SelectorExpr); ok {
							if id, ok := sel.X.(*ast.Ident); ok && imports[id.Name] != "" {
								c.embeds = append(c.embeds, imports[id.Name])
							}
						}
					}
				}
				return true
			})
		}
		byName[c.name] = c
	}
	var out []cliCode
	for name, c := range byName {
		if !registered[name] {
			continue
		}
		for _, e := range c.embeds {
			if base := byName[e]; base != nil {
				for m := range base.methods {
					c.methods[m] = true
				}
			}
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func (c cliCode) implements(methods []string) bool {
	for _, m := range methods {
		if !c.methods[m] {
			return false
		}
	}
	return true
}

// scanCLICapabilities returns the optional capabilities (name → method names) at least one of
// clis implements.
func scanCLICapabilities(root string, clis []cliCode) (map[string][]string, error) {
	coreFiles, err := parseGoFiles(filepath.Join(root, "core"))
	if err != nil {
		return nil, err
	}
	ifaces := map[string]*coreInterface{}
	asserted := map[string]bool{}
	assert := func(e ast.Expr) {
		switch t := e.(type) {
		case *ast.Ident:
			asserted[t.Name] = true
		case *ast.InterfaceType:
			ci := interfaceOf(t)
			parts := append(append([]string(nil), ci.methods...), ci.embedded...)
			sort.Strings(parts)
			ci.name = "anon:" + strings.Join(parts, "+")
			ifaces[ci.name] = ci
			asserted[ci.name] = true
		}
	}
	for _, f := range coreFiles {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.TypeSpec:
				if it, ok := x.Type.(*ast.InterfaceType); ok {
					ci := interfaceOf(it)
					ci.name = x.Name.Name
					ifaces[ci.name] = ci
				}
			case *ast.TypeAssertExpr:
				assert(x.Type)
			case *ast.TypeSwitchStmt:
				for _, stmt := range x.Body.List {
					for _, e := range stmt.(*ast.CaseClause).List {
						assert(e)
					}
				}
			}
			return true
		})
	}
	var methodsOf func(name string, seen map[string]bool) []string
	methodsOf = func(name string, seen map[string]bool) []string {
		ci := ifaces[name]
		if ci == nil || seen[name] {
			return nil
		}
		seen[name] = true
		out := append([]string(nil), ci.methods...)
		for _, e := range ci.embedded {
			out = append(out, methodsOf(e, seen)...)
		}
		return out
	}
	who := func(methods []string) string {
		var names []string
		for _, c := range clis {
			if c.implements(methods) {
				names = append(names, c.name)
			}
		}
		return strings.Join(names, ",")
	}
	caps := map[string][]string{}
	for name := range asserted {
		if ifaces[name] == nil || cliBaseInterfaces[name] {
			continue
		}
		methods := methodsOf(name, map[string]bool{})
		if len(methods) == 0 || who(methods) == "" {
			continue
		}
		caps[name] = methods
	}
	// An inline assertion on part of a named capability, implemented by the same CLIs, is that capability.
	for name, methods := range caps {
		if !strings.HasPrefix(name, "anon:") {
			continue
		}
		for other, om := range caps {
			if strings.HasPrefix(other, "anon:") || who(om) != who(methods) {
				continue
			}
			part := true
			for _, m := range methods {
				found := false
				for _, o := range om {
					found = found || o == m
				}
				part = part && found
			}
			if part {
				delete(caps, name)
				break
			}
		}
	}
	return caps, nil
}

// readCLITraitTable reads core's cliTraitTable literal: row name → the fields it sets.
func readCLITraitTable(root string) (map[string]map[string]bool, error) {
	files, err := parseGoFiles(filepath.Join(root, "core"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "cliTraitTable" || len(vs.Values) != 1 {
					continue
				}
				lit, ok := vs.Values[0].(*ast.CompositeLit)
				if !ok {
					return nil, fmt.Errorf("cliTraitTable 不是字面量")
				}
				out := map[string]map[string]bool{}
				for _, el := range lit.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if !ok {
						return nil, fmt.Errorf("cliTraitTable 有一行不是「\"名字\": {…}」")
					}
					key, ok := kv.Key.(*ast.BasicLit)
					row, ok2 := kv.Value.(*ast.CompositeLit)
					if !ok || !ok2 {
						return nil, fmt.Errorf("cliTraitTable 有一行不是「\"名字\": {…}」")
					}
					name, _ := strconv.Unquote(key.Value)
					out[name] = map[string]bool{}
					for _, fe := range row.Elts {
						fkv, ok := fe.(*ast.KeyValueExpr)
						if !ok {
							return nil, fmt.Errorf("cliTraitTable 的 %s 行要写字段名", name)
						}
						field := fkv.Key.(*ast.Ident).Name
						if id, ok := fkv.Value.(*ast.Ident); ok && (id.Name == "false" || id.Name == "nil") {
							continue
						}
						out[name][field] = true
					}
				}
				return out, nil
			}
		}
	}
	return nil, fmt.Errorf("core 里找不到 cliTraitTable")
}

type cliSection struct {
	states   map[string]string // cli → "有" or "没有：<原因>"
	fallback string
}

// readCLIMatrix parses "## <capability>" sections of "- <cli>[, <cli>…]: 有" or
// "- <cli>[, <cli>…]: 没有：<原因>" lines and a "退路：<…>" line.
func readCLIMatrix(path string) (map[string]*cliSection, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	matrix := map[string]*cliSection{}
	var problems []string
	var cur *cliSection
	section := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(text, "## "):
			section = strings.TrimSpace(strings.TrimPrefix(text, "## "))
			if matrix[section] != nil {
				problems = append(problems, fmt.Sprintf("%s:%d 能力 %s 写了两次", path, line, section))
			}
			cur = &cliSection{states: map[string]string{}}
			matrix[section] = cur
		case strings.HasPrefix(text, cliFallbak) && cur != nil:
			cur.fallback = strings.TrimSpace(strings.TrimPrefix(text, cliFallbak))
		case strings.HasPrefix(text, "- ") && cur != nil:
			names, state, ok := strings.Cut(strings.TrimPrefix(text, "- "), ": ")
			state = strings.TrimSpace(state)
			if !ok || strings.TrimSpace(names) == "" {
				problems = append(problems, fmt.Sprintf("%s:%d 看不懂这一行，格式是「- <CLI>[, <CLI>…]: 有」或「- <CLI>[, <CLI>…]: 没有：<原因>」", path, line))
				continue
			}
			for _, name := range strings.Split(names, ",") {
				name = strings.TrimSpace(name)
				if _, dup := cur.states[name]; dup {
					problems = append(problems, fmt.Sprintf("%s:%d %s 的 %s 写了两次", path, line, section, name))
				}
				cur.states[name] = state
			}
		}
	}
	return matrix, problems, sc.Err()
}

// cliParityProblems checks the matrix against the code: every problem is one line a person can act on.
func cliParityProblems(root string) ([]string, error) {
	clis, err := scanCLIs(root)
	if err != nil {
		return nil, err
	}
	caps, err := scanCLICapabilities(root, clis)
	if err != nil {
		return nil, err
	}
	traits, err := readCLITraitTable(root)
	if err != nil {
		return nil, err
	}
	matrix, problems, err := readCLIMatrix(filepath.Join(root, cliMatrixPath))
	if err != nil {
		return nil, fmt.Errorf("读不了 CLI 能力表 %s：%v", cliMatrixPath, err)
	}

	// has[capability][cli]; the columns of a trait section are the trait table's rows.
	has := map[string]map[string]bool{}
	hint := map[string]string{}
	for name, methods := range caps {
		has[name] = map[string]bool{}
		for _, c := range clis {
			has[name][c.name] = c.implements(methods)
		}
		hint[name] = "要实现的方法：" + strings.Join(methods, "、")
	}
	for _, c := range clis {
		if traits[c.name] == nil {
			problems = append(problems, fmt.Sprintf("CLI %s 在 core/cli_traits.go 的 cliTraitTable 里没有行：加一行（三项都没有就写 {}），再到 %s 的三节里表态", c.name, cliMatrixPath))
		}
	}
	for field, section := range cliTraitSections {
		has[section] = map[string]bool{}
		for row, fields := range traits {
			has[section][row] = fields[field]
		}
		for _, c := range clis {
			if _, ok := has[section][c.name]; !ok {
				has[section][c.name] = false
			}
		}
		hint[section] = "core/cli_traits.go 的 cliTraitTable 里这个 CLI 那一行的 " + field
	}
	for row, fields := range traits {
		for field := range fields {
			if cliTraitSections[field] == "" {
				problems = append(problems, fmt.Sprintf("cliTraitTable 的 %s 行有新字段 %s：在 cli_parity_test.go 的 cliTraitSections 给它一节，再到 %s 让每个 CLI 表态", row, field, cliMatrixPath))
			}
		}
	}

	for name, col := range has {
		sec := matrix[name]
		if sec == nil {
			problems = append(problems, fmt.Sprintf("能力 %s 在 %s 里没有一节：加「## %s」，每个 CLI 写「有」或「没有：<原因>」，有缺的再写一行「退路：…」（%s）", name, cliMatrixPath, name, hint[name]))
			continue
		}
		var missing []string
		lacks := false
		for cli, implemented := range col {
			state, ok := sec.states[cli]
			switch {
			case !ok:
				missing = append(missing, cli)
			case state == cliHas && !implemented:
				problems = append(problems, fmt.Sprintf("能力 %s：%s 写 %s 有，代码里没有（%s）。请接上，或改成「没有：<原因>」", name, cliMatrixPath, cli, hint[name]))
			case strings.HasPrefix(state, cliLacks) && implemented:
				problems = append(problems, fmt.Sprintf("能力 %s：%s 已经有了，%s 却写「%s」。请改成「有」", name, cli, cliMatrixPath, state))
			case strings.HasPrefix(state, cliLacks) && strings.TrimSpace(strings.TrimPrefix(state, cliLacks)) == "":
				problems = append(problems, fmt.Sprintf("能力 %s：%s 写了没有但没写原因", name, cli))
			case state != cliHas && !strings.HasPrefix(state, cliLacks):
				problems = append(problems, fmt.Sprintf("能力 %s：%s 的状态「%s」只能是「有」或「没有：<原因>」", name, cli, state))
			}
			lacks = lacks || (ok && strings.HasPrefix(state, cliLacks))
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			problems = append(problems, fmt.Sprintf("能力 %s：%s 没表态。请在 %s「## %s」一节写「- <CLI>: 有」或「- <CLI>: 没有：<原因>」（%s）", name, strings.Join(missing, "、"), cliMatrixPath, name, hint[name]))
		}
		if lacks && sec.fallback == "" {
			problems = append(problems, fmt.Sprintf("能力 %s 有 CLI 写了没有，但这一节没有「退路：…」一行（没有这项时桥改走哪条路）", name))
		}
		for cli := range sec.states {
			if _, known := col[cli]; !known {
				problems = append(problems, fmt.Sprintf("能力 %s：%s 里的 %s 不是已注册的 CLI（agent/ 下调用 core.RegisterAgent 的目录）", name, cliMatrixPath, cli))
			}
		}
	}
	for name := range matrix {
		if has[name] == nil {
			problems = append(problems, fmt.Sprintf("%s 里的能力 %s 在 core 里已经没有类型断言或没有 CLI 实现，请删掉这一节", cliMatrixPath, name))
		}
	}
	sort.Strings(problems)
	return problems, nil
}

func TestCLICapabilityParity(t *testing.T) {
	problems, err := cliParityProblems(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}
