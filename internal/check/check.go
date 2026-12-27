// Package check runs a config against a live server and reports the outcome.
package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jdqniel/mcp-check/internal/client"
	"github.com/jdqniel/mcp-check/internal/config"
	"github.com/jdqniel/mcp-check/internal/jsonpath"
	"github.com/jdqniel/mcp-check/internal/jsonrpc"
	"github.com/jdqniel/mcp-check/internal/schema"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

// Status is the outcome of a check.
type Status string

// Possible outcomes. Only Fail affects the exit code.
const (
	Pass Status = "pass"
	Warn Status = "warn"
	Fail Status = "fail"
)

// Result is the outcome of one check.
type Result struct {
	Name    string   `json:"name"`
	Status  Status   `json:"status"`
	Summary string   `json:"summary,omitempty"`
	Details []string `json:"details,omitempty"`
}

func (r *Result) fail(format string, args ...any) {
	r.Status = Fail
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

func (r *Result) warn(format string, args ...any) {
	if r.Status == Pass {
		r.Status = Warn
	}
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

// Report is the outcome of a run.
type Report struct {
	Passed      bool              `json:"passed"`
	Server      string            `json:"server"`
	Version     string            `json:"version"`
	Protocol    string            `json:"protocol"`
	InitMS      float64           `json:"init_ms"`
	ListMS      float64           `json:"list_ms"`
	TotalTokens int               `json:"total_tokens"`
	Tools       []tokens.ToolCost `json:"tools"`
	Checks      []Result          `json:"checks"`
}

// Count returns the number of checks with the given status.
func (r *Report) Count(s Status) int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == s {
			n++
		}
	}
	return n
}

// Options adjusts a run.
type Options struct {
	Update  bool   // record snapshots instead of comparing
	Version string // reported to the server
}

var knownProtocols = []string{"2024-11-05", "2025-03-26", "2025-06-18", client.ProtocolVersion}

// Run executes every check in the config.
func Run(ctx context.Context, cfg *config.Config, opts Options) *Report {
	r := &runner{cfg: cfg, opts: opts, report: &Report{Tools: []tokens.ToolCost{}}}
	r.run(ctx)
	r.report.Passed = r.report.Count(Fail) == 0
	return r.report
}

type runner struct {
	cfg    *config.Config
	opts   Options
	report *Report
	server *client.Client
}

func (r *runner) add(res Result) { r.report.Checks = append(r.report.Checks, res) }

func (r *runner) run(ctx context.Context) {
	handshake := Result{Name: "handshake", Status: Pass}
	env := make([]string, 0, len(r.cfg.Server.Env))
	for k, v := range r.cfg.Server.Env {
		env = append(env, k+"="+v)
	}
	server, err := client.Start(client.Config{
		Command: r.cfg.Server.Command, Dir: r.cfg.Server.Cwd, Env: env,
		Timeout: r.cfg.Server.Timeout(), Version: r.opts.Version,
	})
	if err != nil {
		handshake.fail("cannot start server: %v", err)
		r.add(handshake)
		return
	}
	r.server = server
	defer server.Close()

	info, elapsed, err := server.Initialize(ctx)
	r.report.Server, r.report.Version, r.report.Protocol = info.Name, info.Version, info.ProtocolVersion
	r.report.InitMS = millis(elapsed)
	if err != nil {
		r.failWithStderr(&handshake, err)
		r.add(handshake)
		r.add(r.protocol())
		return
	}
	handshake.Summary = "MCP " + info.ProtocolVersion
	if !slices.Contains(knownProtocols, info.ProtocolVersion) {
		handshake.warn("server chose protocol version %q, which mcp-check does not know", info.ProtocolVersion)
	}
	if info.Name == "" || info.Version == "" {
		handshake.warn("serverInfo should have a name and a version")
	}
	if !info.HasTools {
		handshake.fail("server does not declare the tools capability, so clients will not list its tools")
	}
	r.add(handshake)

	tools, elapsed, err := server.ListTools(ctx)
	r.report.ListMS = millis(elapsed)
	if err != nil {
		list := Result{Name: "tools/list", Status: Pass}
		r.failWithStderr(&list, err)
		r.add(list)
		r.add(r.protocol())
		return
	}
	r.report.Tools, r.report.TotalTokens = Costs(tools)
	r.add(r.latency())
	definitions := r.definitions(tools)
	r.add(definitions)
	r.add(r.tokens())
	r.add(r.compatibility(tools, definitions.Status != Fail))
	for _, t := range r.cfg.Tests {
		if ctx.Err() != nil {
			r.add(Result{Name: "test: " + t.Name, Status: Fail, Details: []string{"interrupted"}})
			continue
		}
		r.add(r.test(ctx, t))
	}
	r.add(r.protocol())
}

// failWithStderr adds the server's last words, which usually explain a crash.
func (r *runner) failWithStderr(res *Result, err error) {
	res.fail("%v", err)
	if text := r.server.Stderr(); text != "" {
		lines := strings.Split(text, "\n")
		for _, line := range lines[max(0, len(lines)-10):] {
			res.Details = append(res.Details, "stderr | "+line)
		}
	}
}

func (r *runner) protocol() Result {
	res := Result{Name: "clean stdout", Status: Pass}
	for _, issue := range r.server.Issues() {
		res.fail("%s", issue)
	}
	return res
}

func (r *runner) latency() Result {
	res := Result{Name: "latency", Status: Pass,
		Summary: fmt.Sprintf("init %.0fms, tools/list %.0fms", r.report.InitMS, r.report.ListMS)}
	overBudget(&res, "init", r.report.InitMS, r.cfg.Budgets.MaxInitMS)
	overBudget(&res, "tools/list", r.report.ListMS, r.cfg.Budgets.MaxListMS)
	return res
}

func overBudget(res *Result, what string, ms float64, limit int) {
	if limit > 0 && ms > float64(limit) {
		res.fail("%s took %.1fms, budget is %dms", what, ms, limit)
	}
}

func (r *runner) definitions(tools []tokens.Tool) Result {
	res := Result{Name: "tool definitions", Status: Pass, Summary: plural(len(tools), "tool")}
	rules := schema.Rules{
		Name:              r.cfg.Schema.Name,
		Descriptions:      r.cfg.Schema.RequireDescriptions == nil || *r.cfg.Schema.RequireDescriptions,
		ParamDescriptions: r.cfg.Schema.RequireParamDescriptions,
	}
	for _, problem := range schema.Lint(tools, rules) {
		res.fail("%s", problem)
	}
	if len(tools) == 0 {
		res.warn("server exposes no tools")
	}
	return res
}

func (r *runner) tokens() Result {
	b := r.cfg.Budgets
	res := Result{Name: "token budget", Status: Pass, Summary: fmt.Sprintf("≈%d tokens", r.report.TotalTokens)}
	if b.MaxTotalTokens > 0 {
		res.Summary += fmt.Sprintf(" of %d", b.MaxTotalTokens)
		if over := r.report.TotalTokens - b.MaxTotalTokens; over > 0 {
			res.fail("tool definitions use ≈%d tokens, %d over the budget of %d", r.report.TotalTokens, over, b.MaxTotalTokens)
			for _, t := range r.report.Tools[:min(3, len(r.report.Tools))] {
				res.Details = append(res.Details, fmt.Sprintf("heaviest: %s ≈%d", t.Name, t.Total))
			}
		}
	}
	for _, t := range r.report.Tools {
		if b.MaxToolTokens > 0 && t.Total > b.MaxToolTokens {
			res.fail("%s uses ≈%d tokens (description %d, schema %d), budget per tool is %d",
				t.Name, t.Total, t.Description, t.Schema, b.MaxToolTokens)
		}
	}
	return res
}

func (r *runner) compatibility(tools []tokens.Tool, valid bool) Result {
	res := Result{Name: "breaking changes", Status: Pass}
	path := toolsFile(r.cfg.Snapshots)
	saved, err := readTools(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		// Refuse to overwrite: a corrupt baseline deserves a look.
		res.fail("cannot read schema snapshot: %v", err)
		return res
	}
	breaking, additions := schema.Diff(saved, tools)
	if r.opts.Update {
		if !valid {
			res.fail("snapshot not recorded: fix the tool definitions first")
			return res
		}
		if err := writeTools(path, tools); err != nil {
			res.fail("cannot record schema snapshot: %v", err)
			return res
		}
		res.Summary = "snapshot recorded"
		if !missing {
			for _, change := range breaking {
				res.Details = append(res.Details, "accepted: "+change)
			}
		}
		return res
	}
	if missing {
		res.warn("no schema snapshot to compare with; run with --update-snapshots and commit the result")
		return res
	}
	for _, change := range breaking {
		res.fail("%s", change)
	}
	if len(breaking) == 0 {
		for _, change := range additions {
			res.warn("%s (compatible; record it with --update-snapshots)", change)
		}
	}
	return res
}

func (r *runner) test(ctx context.Context, t config.Test) Result {
	res := Result{Name: "test: " + t.Name, Status: Pass}
	raw, elapsed, err := r.server.CallTool(ctx, t.Tool, t.ArgsJSON)
	res.Summary = fmt.Sprintf("%.0fms", millis(elapsed))

	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		// Give assertions and snapshots a document to look at.
		raw, err = json.Marshal(map[string]any{"error": rpcErr})
	}
	if err != nil {
		r.failWithStderr(&res, err)
		return res
	}
	doc, err := jsonpath.Decode(raw)
	if err != nil {
		res.fail("malformed result: %v", err)
		return res
	}
	result, _ := doc.(map[string]any)
	text := resultText(result)
	failed := rpcErr != nil || result["isError"] == true
	switch {
	case failed && !t.ExpectError:
		res.fail("call failed: %s", quote(text))
	case !failed && t.ExpectError:
		res.fail("expected an error, but the call succeeded: %s", quote(text))
	}
	if _, ok := result["content"].([]any); !ok && rpcErr == nil {
		res.fail("result has no content array")
	}
	overBudget(&res, "call", millis(elapsed), t.MaxMS)
	for _, a := range t.Assert {
		for _, problem := range evaluate(a, doc, text) {
			res.fail("%s", problem)
		}
	}
	if t.Snapshot {
		r.golden(&res, t, doc)
	}
	return res
}

func (r *runner) golden(res *Result, t config.Test, doc any) {
	for _, p := range t.IgnorePaths {
		doc = p.Replace(doc, "<ignored>")
	}
	path := testFile(r.cfg.Snapshots, t.Slug())
	if r.opts.Update {
		if res.Status == Fail {
			res.Details = append(res.Details, "snapshot not recorded because the test failed")
		} else if err := writeJSON(path, doc); err != nil {
			res.fail("cannot record snapshot: %v", err)
		} else {
			res.Summary += ", snapshot recorded"
		}
		return
	}
	want, err := readJSON(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		res.fail("no snapshot recorded; run with --update-snapshots and commit the result")
	case err != nil:
		res.fail("cannot read snapshot: %v", err)
	default:
		for _, d := range difference(want, doc) {
			res.fail("snapshot: %s", d)
		}
	}
}

// resultText joins the text blocks of a result, or returns its error message.
func resultText(result map[string]any) string {
	if e, ok := result["error"].(map[string]any); ok {
		message, _ := e["message"].(string)
		return message
	}
	var parts []string
	blocks, _ := result["content"].([]any)
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		if text, ok := block["text"].(string); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// Costs estimates every tool, heaviest first, and the total.
func Costs(tools []tokens.Tool) ([]tokens.ToolCost, int) {
	costs, total := make([]tokens.ToolCost, 0, len(tools)), 0
	for _, t := range tools {
		c := t.Cost()
		costs = append(costs, c)
		total += c.Total
	}
	slices.SortStableFunc(costs, func(a, b tokens.ToolCost) int { return b.Total - a.Total })
	return costs, total
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
