package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jdqniel/mcp-check/internal/config"
	"github.com/jdqniel/mcp-check/internal/mock"
)

// The test binary doubles as the server under test.
func TestMain(m *testing.M) {
	if os.Getenv("MCP_CHECK_MOCK") == "1" {
		mock.Serve(os.Stdin, os.Stdout, os.Getenv("MOCK_MODE"))
		return
	}
	os.Exit(m.Run())
}

// run checks the mock server in the given mode. dir holds config and snapshots.
func run(t *testing.T, dir, mode, yaml string, update bool) *Report {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(yaml, "timeout_ms") {
		yaml = "  timeout_ms: 20000\n" + yaml
	}
	yaml = "server:\n  command: ['" + exe + "']\n  env: {MCP_CHECK_MOCK: '1', GORACE: atexit_sleep_ms=0, MOCK_MODE: '" + mode + "'}\n" + yaml
	file := filepath.Join(dir, config.DefaultFile)
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	return Run(context.Background(), cfg, Options{Update: update})
}

// expect asserts the status of a check and that its details mention each text.
func expect(t *testing.T, r *Report, name string, status Status, mentions ...string) {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name != name {
			continue
		}
		details := strings.Join(c.Details, "\n")
		if c.Status != status {
			t.Errorf("%s: %s, want %s\n%s", name, c.Status, status, details)
		}
		for _, m := range mentions {
			if !strings.Contains(details, m) {
				t.Errorf("%s: details do not mention %q:\n%s", name, m, details)
			}
		}
		return
	}
	t.Errorf("no check named %q in %+v", name, r.Checks)
}

func TestHealthyServer(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"", mock.Paged, mock.Ping} {
		r := run(t, t.TempDir(), mode, "", false)
		if !r.Passed || r.Server != "mock-docs" || len(r.Tools) != 3 || r.TotalTokens == 0 || r.InitMS <= 0 {
			t.Errorf("mode %q: unexpected report: %+v", mode, r)
		}
		expect(t, r, "handshake", Pass)
		expect(t, r, "tool definitions", Pass)
		expect(t, r, "clean stdout", Pass)
		expect(t, r, "breaking changes", Warn, "no schema snapshot")
	}
}

func TestHandshakeFailures(t *testing.T) {
	t.Parallel()
	r := run(t, t.TempDir(), mock.Crash, "", false)
	expect(t, r, "handshake", Fail, "exit status 3", "cannot find database")
	if r.Passed {
		t.Error("a crashed server passed")
	}
	expect(t, run(t, t.TempDir(), mock.NoTools, "", false), "handshake", Fail, "tools capability")
	expect(t, run(t, t.TempDir(), mock.Noisy, "", false), "clean stdout", Fail, "server listening")

	cfg := &config.Config{Server: config.Server{Command: []string{"mcp-check-no-such-binary"}}}
	expect(t, Run(context.Background(), cfg, Options{}), "handshake", Fail, "cannot start server")
}

func TestToolDefinitions(t *testing.T) {
	t.Parallel()
	r := run(t, t.TempDir(), mock.BadSchema, "", true)
	expect(t, r, "tool definitions", Fail, "more than one tool", "no description", "/properties/x/type")
	expect(t, r, "breaking changes", Fail, "not recorded")
}

func TestTokenBudget(t *testing.T) {
	t.Parallel()
	r := run(t, t.TempDir(), "", "budgets: {max_total_tokens: 10000, max_tool_tokens: 5000}", false)
	expect(t, r, "token budget", Pass)
	r = run(t, t.TempDir(), "", "budgets: {max_total_tokens: 50, max_tool_tokens: 60}", false)
	expect(t, r, "token budget", Fail, "over the budget of 50", "heaviest: search_docs", "budget per tool is 60")
	if r.Passed {
		t.Error("run passed over budget")
	}
}

func TestLatencyBudget(t *testing.T) {
	t.Parallel()
	const tests = "\ntests: [{name: e, tool: echo, args: {text: hi}, max_ms: "
	r := run(t, t.TempDir(), mock.Slow, "budgets: {max_init_ms: 20000, max_list_ms: 20000}"+tests+"20000}]", false)
	expect(t, r, "latency", Pass)
	expect(t, r, "test: e", Pass)
	r = run(t, t.TempDir(), mock.Slow, "budgets: {max_init_ms: 20, max_list_ms: 20}"+tests+"20}]", false)
	expect(t, r, "latency", Fail, "init took", "tools/list took")
	expect(t, r, "test: e", Fail, "budget is 20ms")
}

func TestCalls(t *testing.T) {
	t.Parallel()
	r := run(t, t.TempDir(), "", `
tests:
  - name: good
    tool: search_docs
    args: {query: x}
    assert:
      - {contains: Install}
      - {path: structuredContent.total, equals: 2}
      - {path: 'content[0].text.items[1].title', equals: Usage, regex: '^U'}
      - {path: structuredContent.nope, exists: false}
  - name: bad
    tool: search_docs
    args: {query: x}
    assert:
      - {contains: absent}
      - {path: structuredContent.total, equals: 3}
      - {path: structuredContent.items, contains: x}
      - {path: structuredContent.nope, equals: null}
      - {path: 'structuredContent.items[0].title', regex: '^\d+$'}
  - {name: tool error, tool: delete_doc, expect_error: true, assert: [{equals: no such document}]}
  - {name: rpc error, tool: missing, expect_error: true, assert: [{path: error.code, equals: -32602}, {contains: Unknown tool}]}
  - {name: surprise error, tool: delete_doc}
  - {name: surprise success, tool: echo, args: {text: hi}, expect_error: true}
`, false)
	expect(t, r, "test: good", Pass)
	expect(t, r, "test: bad", Fail, `does not contain "absent"`, "want 3, got 2", "no item of",
		"structuredContent.nope: not found", `"Install" does not match`)
	expect(t, r, "test: tool error", Pass)
	expect(t, r, "test: rpc error", Pass)
	expect(t, r, "test: surprise error", Fail, "call failed", "no such document")
	expect(t, r, "test: surprise success", Fail, "expected an error")
}

func TestHungServerTimesOutAndIsStopped(t *testing.T) {
	t.Parallel()
	start := time.Now()
	r := run(t, t.TempDir(), mock.Hang, "  timeout_ms: 3000\ntests: [{tool: echo}]", false)
	expect(t, r, "test: echo", Fail, "no response within 3s")
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("run took %s", took)
	}
}

func TestGoldenSnapshots(t *testing.T) {
	t.Parallel()
	const yaml = `
tests:
  - name: Search, basic
    tool: search_docs
    args: {query: x}
    snapshot: true
    ignore: [structuredContent.at, 'content[*].text.at']
`
	dir := t.TempDir()
	expect(t, run(t, dir, "", yaml, false), "test: Search, basic", Fail, "no snapshot recorded")
	expect(t, run(t, dir, "", yaml, true), "test: Search, basic", Pass)
	if _, err := os.Stat(filepath.Join(dir, ".mcp-check", "tests", "search-basic.json")); err != nil {
		t.Error(err)
	}
	if r := run(t, dir, "", yaml, false); !r.Passed || r.Count(Warn) != 0 {
		t.Errorf("unchanged server did not match its snapshots: %+v", r.Checks)
	}
	expect(t, run(t, dir, mock.Changed, yaml, false), "test: Search, basic", Fail,
		`$.structuredContent.items[0].title: want "Install", got "Setup"`)

	// A failing test must not become the new golden result.
	expect(t, run(t, dir, mock.Changed, yaml+"    expect_error: true\n", true), "test: Search, basic", Fail, "not recorded")
	expect(t, run(t, dir, "", yaml, false), "test: Search, basic", Pass)
	expect(t, run(t, dir, mock.Changed, yaml, true), "test: Search, basic", Pass)
	expect(t, run(t, dir, mock.Changed, yaml, false), "test: Search, basic", Pass)
}

func TestBreakingChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	expect(t, run(t, dir, "", "", true), "breaking changes", Pass)
	expect(t, run(t, dir, "", "", false), "breaking changes", Pass)
	expect(t, run(t, dir, mock.Added, "", false), "breaking changes", Warn, "stats: new tool")
	r := run(t, dir, mock.Breaking, "", false)
	expect(t, r, "breaking changes", Fail, "delete_doc: tool was removed",
		`search_docs: parameter "limit" changed type from integer to string`,
		`search_docs: new required parameter "index"`)
	if r.Passed {
		t.Error("breaking change passed")
	}
	expect(t, run(t, dir, mock.Breaking, "", true), "breaking changes", Pass, "accepted: delete_doc")
	expect(t, run(t, dir, mock.Breaking, "", false), "breaking changes", Pass)

	if err := os.WriteFile(filepath.Join(dir, ".mcp-check", "tools.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	expect(t, run(t, dir, "", "", true), "breaking changes", Fail, "cannot read schema snapshot")
}
