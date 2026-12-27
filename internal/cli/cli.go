// Package cli implements the mcp-check command line.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/jdqniel/mcp-check/internal/check"
	"github.com/jdqniel/mcp-check/internal/client"
	"github.com/jdqniel/mcp-check/internal/config"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

// Version is set at release time with -ldflags.
var Version = ""

const (
	exitFailure = 1
	exitUsage   = 2
)

const usage = `mcp-check runs contract tests against stdio MCP servers: tool schemas, token
and latency budgets, tool calls and breaking changes. No model or API key needed.

Usage:
  mcp-check init [-c file] [--force] [-- <command> [args...]]   write a starter config
  mcp-check run [-c file] [--json] [--update-snapshots]         run every check
  mcp-check inspect [--json] [--timeout 30s] -- <command> [args...]
                                                                show tools and their token cost
  mcp-check tap [flags] -- <command> [args...]                  watch live traffic, see "tap --help"
  mcp-check --version

Flags:
  -c <file>            config file (default mcp-check.yaml)
  --json               print the report as JSON
  --update-snapshots   record tool schemas and golden results
  --force              let init overwrite an existing file
  --timeout <d>        limit for each inspect request (default 30s)

Exit codes: 0 all checks passed, 1 a check failed, 2 bad usage or config.
`

// Main runs mcp-check and returns the process exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	if args[0] == "tap" {
		return runTap(args[1:], stdin, stdout, stderr)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "run":
		return runChecks(ctx, args[1:], stdout, stderr)
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "inspect":
		return runInspect(ctx, args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		_, _ = io.WriteString(stdout, usage)
		return 0
	case "version", "-version", "--version":
		_, _ = fmt.Fprintln(stdout, "mcp-check", version())
		return 0
	}
	logf(stderr, "unknown command %q", args[0])
	return usageHint(stderr)
}

func logf(stderr io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(stderr, "mcp-check: "+format+"\n", args...)
}

func usageHint(stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, `Run "mcp-check --help" for usage.`)
	return exitUsage
}

func newFlagSet(stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("mcp-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {} // parse errors are printed alone; --help prints usage
	return fs
}

func parseFailed(err error, stdout, stderr io.Writer) int {
	if errors.Is(err, flag.ErrHelp) {
		_, _ = io.WriteString(stdout, usage)
		return 0
	}
	return usageHint(stderr)
}

func runChecks(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet(stderr)
	path := fs.String("c", config.DefaultFile, "")
	asJSON := fs.Bool("json", false, "")
	update := fs.Bool("update-snapshots", false, "")
	if err := fs.Parse(args); err != nil {
		return parseFailed(err, stdout, stderr)
	}
	if fs.NArg() > 0 {
		logf(stderr, "unexpected argument %q", fs.Arg(0))
		return usageHint(stderr)
	}
	cfg, err := config.Load(*path)
	if err != nil {
		logf(stderr, "%v", err)
		if errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintln(stderr, `Run "mcp-check init" to create one.`)
		}
		return exitUsage
	}
	report := check.Run(ctx, cfg, check.Options{Update: *update, Version: version()})
	if *asJSON {
		err = writeJSON(stdout, report)
	} else {
		err = renderReport(stdout, report)
	}
	if err != nil {
		logf(stderr, "cannot write report: %v", err)
		return exitFailure
	}
	if !report.Passed {
		return exitFailure
	}
	return 0
}

func renderReport(w io.Writer, r *check.Report) error {
	var b strings.Builder
	if r.Server != "" {
		fmt.Fprintf(&b, "%s %s\n\n", clean(r.Server), clean(r.Version))
	}
	for _, c := range r.Checks {
		mark := map[check.Status]string{check.Pass: "✓", check.Warn: "!", check.Fail: "✗"}[c.Status]
		line := mark + " " + clean(c.Name)
		if c.Summary != "" {
			line += "  (" + clean(c.Summary) + ")"
		}
		fmt.Fprintln(&b, line)
		for _, d := range c.Details {
			// The dash also stops server text from being read as a "::" command
			// by GitHub Actions.
			fmt.Fprintln(&b, "    - "+clean(d))
		}
	}
	fmt.Fprintf(&b, "\n%d passed, %d warnings, %d failed\n", r.Count(check.Pass), r.Count(check.Warn), r.Count(check.Fail))
	_, err := io.WriteString(w, b.String())
	return err
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet(stderr)
	path := fs.String("c", config.DefaultFile, "")
	force := fs.Bool("force", false, "")
	if err := fs.Parse(args); err != nil {
		return parseFailed(err, stdout, stderr)
	}
	mode := os.O_CREATE | os.O_WRONLY | os.O_EXCL
	if *force {
		mode = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(*path, mode, 0o644)
	if errors.Is(err, os.ErrExist) {
		logf(stderr, "%s already exists; use --force to overwrite it", *path)
		return exitFailure
	}
	if err == nil {
		_, err = io.WriteString(f, config.Scaffold(fs.Args()))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		logf(stderr, "cannot write config: %v", err)
		return exitFailure
	}
	next := "mcp-check run --update-snapshots"
	if *path != config.DefaultFile {
		next = "mcp-check run -c " + *path + " --update-snapshots"
	}
	if fs.NArg() == 0 {
		next = "set server.command, then: " + next
	}
	_, _ = fmt.Fprintf(stdout, "Created %s\nNext: %s\n", *path, next)
	return 0
}

type inspection struct {
	Server      string            `json:"server"`
	Version     string            `json:"version"`
	Protocol    string            `json:"protocol"`
	InitMS      float64           `json:"init_ms"`
	ListMS      float64           `json:"list_ms"`
	TotalTokens int               `json:"total_tokens"`
	Tools       []tokens.ToolCost `json:"tools"`
}

func runInspect(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet(stderr)
	asJSON := fs.Bool("json", false, "")
	timeout := fs.Duration("timeout", 30*time.Second, "")
	if err := fs.Parse(args); err != nil {
		return parseFailed(err, stdout, stderr)
	}
	if fs.NArg() == 0 || *timeout <= 0 {
		logf(stderr, "usage: mcp-check inspect [--json] [--timeout 30s] -- <command> [args...]")
		return exitUsage
	}
	server, err := client.Start(client.Config{Command: fs.Args(), Timeout: *timeout, Version: version()})
	if err != nil {
		logf(stderr, "cannot start server: %v", err)
		return exitFailure
	}
	defer server.Close()
	fail := func(err error) int {
		logf(stderr, "%s", clean(err.Error()))
		if text := server.Stderr(); text != "" {
			for _, line := range strings.Split(text, "\n") {
				_, _ = fmt.Fprintln(stderr, "  stderr | "+clean(line))
			}
		}
		return exitFailure
	}
	info, initTime, err := server.Initialize(ctx)
	if err != nil {
		return fail(err)
	}
	tools, listTime, err := server.ListTools(ctx)
	if err != nil {
		return fail(err)
	}
	costs, total := check.Costs(tools)
	out := inspection{
		Server: info.Name, Version: info.Version, Protocol: info.ProtocolVersion,
		InitMS: millis(initTime), ListMS: millis(listTime), TotalTokens: total, Tools: costs,
	}
	if *asJSON {
		err = writeJSON(stdout, out)
	} else {
		err = renderInspection(stdout, out)
	}
	for _, issue := range server.Issues() {
		logf(stderr, "warning: %s", clean(issue))
	}
	if err != nil {
		logf(stderr, "cannot write report: %v", err)
		return exitFailure
	}
	return 0
}

func renderInspection(w io.Writer, i inspection) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "%s %s (MCP %s)\ninit %.1fms, tools/list %.1fms, %d tools ≈ %d tokens\n\n",
		clean(i.Server), clean(i.Version), clean(i.Protocol), i.InitMS, i.ListMS, len(i.Tools), i.TotalTokens)
	_, _ = fmt.Fprintln(tw, "TOKENS\tDESCRIPTION\tSCHEMA\t  TOOL")
	for _, t := range i.Tools {
		_, _ = fmt.Fprintf(tw, "%d\t%d\t%d\t  %s\n", t.Total, t.Description, t.Schema, clean(t.Name))
	}
	return tw.Flush()
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// clean makes server-controlled text safe to print on one terminal line.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
