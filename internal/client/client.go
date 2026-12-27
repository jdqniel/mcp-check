// Package client is a minimal MCP client that speaks newline-delimited
// JSON-RPC 2.0 to a server over stdio.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jdqniel/mcp-check/internal/jsonrpc"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

// ProtocolVersion is the MCP revision offered during the handshake.
const ProtocolVersion = "2025-11-25"

const (
	maxMessage = 64 << 20
	stderrTail = 4 << 10
	stopGrace  = 2 * time.Second
	maxIssues  = 20
)

// Config describes how to start and talk to a server.
type Config struct {
	Command []string
	Dir     string
	Env     []string // added to the current environment
	Timeout time.Duration
	Version string // reported in clientInfo
}

// message adds the version member, which only the client checks: the tap reports
// on servers that leave it out.
type message struct {
	JSONRPC string `json:"jsonrpc"`
	jsonrpc.Message
}

// Client is a running server and the connection to it.
type Client struct {
	cfg     Config
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *tail
	started time.Time
	out     chan []byte
	done    chan struct{} // closed once the server is gone and exitErr is set
	exitErr error

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan message
	issues  []string
}

// Start launches the server. Call Close when finished with it.
func Start(cfg Config) (*Client, error) {
	if len(cfg.Command) == 0 {
		return nil, errors.New("no server command")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	cmd.Dir = cfg.Dir
	cmd.Env = append(os.Environ(), cfg.Env...)
	cmd.WaitDelay = stopGrace
	isolate(cmd)
	c := &Client{
		cfg: cfg, cmd: cmd, stderr: &tail{},
		out:     make(chan []byte, 64),
		done:    make(chan struct{}),
		pending: map[int64]chan message{},
	}
	cmd.Stderr = c.stderr
	var err error
	if c.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if c.stdout, err = cmd.StdoutPipe(); err != nil {
		return nil, err
	}
	c.started = time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go c.writeLoop()
	go c.readLoop()
	return c, nil
}

// Close stops the server: it closes stdin as the MCP spec asks, then escalates
// to signals if the server lingers.
func (c *Client) Close() {
	_ = c.stdin.Close()
	for _, escalate := range []func(){
		func() { terminate(c.cmd) },
		func() { kill(c.cmd) },
		func() { _ = c.stdout.Close() }, // an escaped grandchild may hold the pipe
	} {
		select {
		case <-c.done:
			kill(c.cmd) // sweep up children left in the group
			return
		case <-time.After(stopGrace):
			escalate()
		}
	}
	<-c.done
}

// Stderr returns the end of what the server wrote to stderr.
func (c *Client) Stderr() string { return c.stderr.String() }

// Issues lists protocol violations seen on stdout so far.
func (c *Client) Issues() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.issues...)
}

func (c *Client) issue(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.issues) < maxIssues {
		c.issues = append(c.issues, fmt.Sprintf(format, args...))
	}
}

// writeLoop owns stdin so that a server that stops reading cannot block callers.
func (c *Client) writeLoop() {
	for {
		select {
		case line := <-c.out:
			if _, err := c.stdin.Write(line); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *Client) readLoop() {
	in := bufio.NewScanner(c.stdout)
	in.Buffer(nil, maxMessage)
	for in.Scan() {
		if line := bytes.TrimSpace(in.Bytes()); len(line) > 0 {
			c.receive(line)
		}
	}
	readErr := in.Err()
	if readErr != nil {
		kill(c.cmd)
	}
	err := c.cmd.Wait()
	switch {
	case errors.Is(readErr, bufio.ErrTooLong):
		c.exitErr = fmt.Errorf("server sent a message over %d MB", maxMessage>>20)
	case err != nil:
		c.exitErr = fmt.Errorf("server exited: %w", err)
	default:
		c.exitErr = errors.New("server closed the connection")
	}
	close(c.done)
}

func (c *Client) receive(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
		c.issue("stdout carried something other than a JSON-RPC 2.0 message: %s", clip(line))
		return
	}
	if m.Method != "" {
		if m.ID != nil {
			c.answer(m)
		}
		return
	}
	id, err := strconv.ParseInt(string(m.ID), 10, 64)
	c.mu.Lock()
	reply, sent := c.pending[id], id >= 1 && id <= c.nextID
	delete(c.pending, id)
	c.mu.Unlock()
	switch {
	case err != nil || !sent:
		c.issue("response with an id that was never sent: %s", clip(line))
	case reply != nil:
		reply <- m
	}
}

// answer replies to server-initiated requests. No client capabilities are
// declared, so only ping is supported.
func (c *Client) answer(req message) {
	reply := jsonrpc.Message{ID: req.ID}
	if req.Method == "ping" {
		reply.Result = json.RawMessage(`{}`)
	} else {
		reply.Error = &jsonrpc.Error{Code: -32601, Message: "Method not found: " + req.Method}
	}
	go func() { _ = c.send(context.Background(), reply) }()
}

func (c *Client) send(ctx context.Context, m jsonrpc.Message) error {
	b, err := json.Marshal(message{JSONRPC: "2.0", Message: m})
	if err != nil {
		return err
	}
	select {
	case c.out <- append(b, '\n'):
		return nil
	case <-c.done:
		return c.exitErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	raw, err := encodeParams(params)
	if err != nil {
		return err
	}
	return c.send(ctx, jsonrpc.Message{Method: method, Params: raw})
}

// encodeParams leaves nil params out of the message instead of sending null.
func encodeParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	return json.Marshal(params)
}

// call sends a request and waits for its response, up to the timeout.
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	rawParams, err := encodeParams(params)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	reply := make(chan message, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = reply
	c.mu.Unlock()

	err = c.send(ctx, jsonrpc.Message{
		ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: rawParams,
	})
	if err == nil {
		select {
		case m := <-reply:
			return unwrap(method, m)
		case <-c.done:
			select { // the answer may have arrived just before the exit
			case m := <-reply:
				return unwrap(method, m)
			default:
				err = c.exitErr
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("no response within %s", c.cfg.Timeout)
		if method != "initialize" { // the spec forbids cancelling initialize
			_ = c.notify(ctx, "notifications/cancelled", map[string]any{"requestId": id, "reason": "timeout"})
		}
	}
	return nil, fmt.Errorf("%s: %w", method, err)
}

func unwrap(method string, m message) (json.RawMessage, error) {
	if m.Error != nil {
		return nil, fmt.Errorf("%s: %w", method, m.Error)
	}
	if m.Result == nil {
		return nil, fmt.Errorf("%s: response has neither result nor error", method)
	}
	return m.Result, nil
}

// ServerInfo is what the server says about itself.
type ServerInfo struct {
	Name            string
	Version         string
	ProtocolVersion string
	HasTools        bool
}

// Initialize performs the handshake. The duration runs from process start, as
// that is the wait a user sees.
func (c *Client) Initialize(ctx context.Context) (ServerInfo, time.Duration, error) {
	raw, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcp-check", "version": c.cfg.Version},
	})
	elapsed := time.Since(c.started)
	if err != nil {
		return ServerInfo{}, elapsed, err
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *struct{} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return ServerInfo{}, elapsed, fmt.Errorf("initialize: malformed result: %w", err)
	}
	info := ServerInfo{
		Name: r.ServerInfo.Name, Version: r.ServerInfo.Version,
		ProtocolVersion: r.ProtocolVersion, HasTools: r.Capabilities.Tools != nil,
	}
	return info, elapsed, c.notify(ctx, "notifications/initialized", nil)
}

// ListTools fetches every page of tools/list and returns the total time.
func (c *Client) ListTools(ctx context.Context) ([]tokens.Tool, time.Duration, error) {
	start := time.Now()
	var all []tokens.Tool
	seen := map[string]bool{}
	params := map[string]any{}
	for {
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, time.Since(start), err
		}
		var page struct {
			Tools      *[]tokens.Tool `json:"tools"`
			NextCursor string         `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, time.Since(start), fmt.Errorf("tools/list: malformed result: %w", err)
		}
		if page.Tools == nil {
			return nil, time.Since(start), errors.New("tools/list: result has no tools array")
		}
		all = append(all, *page.Tools...)
		if page.NextCursor == "" {
			return all, time.Since(start), nil
		}
		if seen[page.NextCursor] {
			return nil, time.Since(start), fmt.Errorf("tools/list: cursor %q repeats", page.NextCursor)
		}
		seen[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
}

// CallTool runs tools/call and returns the raw result.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, time.Duration, error) {
	start := time.Now()
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	return raw, time.Since(start), err
}

func clip(b []byte) string {
	const limit = 120
	if len(b) <= limit {
		return string(b)
	}
	return strings.ToValidUTF8(string(b[:limit]), "") + "…"
}

// tail keeps the last bytes written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - stderrTail; extra > 0 {
		t.buf = append([]byte(nil), t.buf[extra:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
