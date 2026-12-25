package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdqniel/mcp-check/internal/jsonpath"
)

func TestScaffoldParses(t *testing.T) {
	c, err := parse([]byte(Scaffold([]string{"npx", "-y", `odd "arg": #1`})))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Server.Command[2]; got != `odd "arg": #1` {
		t.Errorf("command argument became %q", got)
	}
	// The commented example must stay valid too.
	head, example, _ := strings.Cut(Scaffold(nil), "tests: []\n")
	uncommented := head + strings.ReplaceAll(strings.ReplaceAll("\n"+example, "\n# ", "\n"), "\n#", "\n")
	if c, err = parse([]byte(uncommented)); err != nil {
		t.Fatalf("%v\n%s", err, uncommented)
	}
	if len(c.Tests) != 1 || len(c.Tests[0].Assert) != 2 {
		t.Errorf("unexpected tests: %+v", c.Tests)
	}
}

func TestValuesMatchJSON(t *testing.T) {
	c, err := parse([]byte(`
server: {command: [x]}
tests:
  - tool: a
    args: {day: 2025-01-02, big: 9007199254740993}
    assert:
      - {path: day, equals: 2025-01-02}
      - {path: gone, equals: null}
`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(c.Tests[0].ArgsJSON), `{"big":9007199254740993,"day":"2025-01-02"}`; got != want {
		t.Errorf("args = %s, want %s", got, want)
	}
	if got := jsonpath.Compact(c.Tests[0].Assert[0].Want); got != `"2025-01-02"` {
		t.Errorf("equals = %s", got)
	}
	if a := c.Tests[0].Assert[1]; !a.HasEquals() || a.Want != nil {
		t.Errorf("equals: null was lost: %+v", a)
	}
}

func TestRejects(t *testing.T) {
	const head = "server: {command: [x]}\n"
	for name, c := range map[string]struct{ yaml, want string }{
		"empty":        {"", "empty"},
		"no command":   {"tests: []", "server.command"},
		"unknown key":  {head + "budget: {}", "budget"},
		"negative":     {head + "budgets: {max_tool_tokens: -1}", "negative"},
		"no tool":      {head + "tests: [{name: a}]", "tool is required"},
		"same name":    {head + "tests: [{tool: a}, {tool: a}]", "clashes"},
		"no condition": {head + "tests: [{tool: a, assert: [{path: x}]}]", "needs one of"},
		"bad regex":    {head + "tests: [{tool: a, assert: [{regex: '('}]}]", "missing closing"},
		"bad path":     {head + "tests: [{tool: a, assert: [{path: 'a..b', equals: 1}]}]", "empty segment"},
		"stray ignore": {head + "tests: [{tool: a, ignore: [x]}]", "snapshot: true"},
	} {
		if _, err := parse([]byte(c.yaml)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", name, err, c.want)
		}
	}
}

func TestLoadResolvesPaths(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, DefaultFile)
	if err := os.WriteFile(file, []byte("server: {command: [x], cwd: sub}"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Cwd != filepath.Join(dir, "sub") || c.Snapshots != filepath.Join(dir, ".mcp-check") {
		t.Errorf("cwd %q, snapshots %q", c.Server.Cwd, c.Snapshots)
	}
}
