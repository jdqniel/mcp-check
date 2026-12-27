package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdqniel/mcp-check/internal/check"
	"github.com/jdqniel/mcp-check/internal/mock"
)

func TestMain(m *testing.M) {
	if os.Getenv("MCP_CHECK_MOCK") == "1" {
		mock.Serve(os.Stdin, os.Stdout, os.Getenv("MOCK_MODE"))
		return
	}
	os.Exit(m.Run())
}

func exec(args ...string) (code int, stdout, stderr string) {
	var out, err bytes.Buffer
	code = Main(args, strings.NewReader(""), &out, &err)
	return code, out.String(), err.String()
}

func TestInitThenRun(t *testing.T) {
	t.Setenv("MCP_CHECK_MOCK", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0") // the race detector delays exit by 1s
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "check.yaml")
	if code, _, stderr := exec("init", "-c", file, "--", exe); code != 0 {
		t.Fatalf("init: %d %s", code, stderr)
	}
	if code, _, stderr := exec("init", "-c", file); code != 1 || !strings.Contains(stderr, "--force") {
		t.Errorf("second init: %d %s", code, stderr)
	}
	if code, stdout, _ := exec("run", "-c", file, "--update-snapshots"); code != 0 || !strings.Contains(stdout, "snapshot recorded") {
		t.Errorf("update: %d\n%s", code, stdout)
	}
	if code, stdout, _ := exec("run", "-c", file); code != 0 || !strings.Contains(stdout, "0 warnings, 0 failed") {
		t.Errorf("run: %d\n%s", code, stdout)
	}

	t.Setenv("MOCK_MODE", mock.Breaking)
	code, stdout, _ := exec("run", "-c", file, "--json")
	var report check.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	if code != 1 || report.Passed || report.Count(check.Fail) != 1 {
		t.Errorf("breaking run: %d %+v", code, report)
	}
}

func TestInspect(t *testing.T) {
	t.Setenv("MCP_CHECK_MOCK", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0") // the race detector delays exit by 1s
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := exec("inspect", "--", exe)
	if code != 0 || !strings.Contains(stdout, "3 tools") || !strings.Contains(stdout, "search_docs") {
		t.Errorf("inspect: %d\n%s%s", code, stdout, stderr)
	}
	t.Setenv("MOCK_MODE", mock.Crash)
	if code, _, stderr = exec("inspect", "--", exe); code != 1 || !strings.Contains(stderr, "cannot find database") {
		t.Errorf("crash: %d %s", code, stderr)
	}
}

func TestUsageErrors(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("nope: 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"frob"}, {"run", "extra"}, {"run", "--nope"}, {"run", "-c", bad}, {"run", "-c", bad + ".missing"}, {"inspect"}} {
		if code, _, stderr := exec(args...); code != 2 || stderr == "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr)
		}
	}
	if code, stdout, _ := exec("run", "--help"); code != 0 || !strings.Contains(stdout, "Usage:") {
		t.Errorf("help: %d %s", code, stdout)
	}
}

func TestCleanStripsControlSequences(t *testing.T) {
	if got := clean("a\x1b[31m\nb\u202e"); got != "a[31m b" {
		t.Errorf("got %q", got)
	}
}
