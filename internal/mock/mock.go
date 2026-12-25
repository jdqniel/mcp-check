// Package mock is a scriptable stdio MCP server for tests and the example
// config. The MOCK_MODE environment variable, a comma-separated list, makes it
// misbehave.
package mock

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Modes understood by Serve.
const (
	Breaking  = "breaking"   // incompatible tool schemas
	Added     = "added"      // one more tool
	Changed   = "changed"    // different search results
	BadSchema = "bad-schema" // invalid tool definitions
	Noisy     = "noisy"      // log line on stdout
	Paged     = "paged"      // one tool per tools/list page
	Slow      = "slow"       // 60ms delay on every response
	Crash     = "crash"      // exit before answering initialize
	Hang      = "hang"       // never answer tools/call, ignore closed stdin
	NoTools   = "no-tools"   // tools capability not declared
	Ping      = "ping"       // tools/list waits for the client to answer a ping
)

type object = map[string]any

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Cursor          string         `json:"cursor"`
		Name            string         `json:"name"`
		Arguments       map[string]any `json:"arguments"`
	} `json:"params"`
}

// Serve answers requests until in ends.
func Serve(in io.Reader, out io.Writer, modes string) {
	on := func(mode string) bool {
		for _, m := range strings.Split(modes, ",") {
			if m == mode {
				return true
			}
		}
		return false
	}
	if on(Crash) {
		fmt.Fprintln(os.Stderr, "mock: cannot find database")
		os.Exit(3)
	}
	if on(Noisy) {
		_, _ = fmt.Fprintln(out, "server listening on stdio")
	}
	send := func(v object) {
		v["jsonrpc"] = "2.0"
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		_, _ = fmt.Fprintf(out, "%s\n", b)
	}

	initialized := false
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 16<<20)
	for lines.Scan() {
		var r request
		if json.Unmarshal(lines.Bytes(), &r) != nil {
			continue
		}
		if r.Method == "notifications/initialized" {
			initialized = true
		}
		if r.ID == nil || r.Method == "" {
			continue
		}
		if on(Slow) {
			time.Sleep(60 * time.Millisecond)
		}
		fail := func(code int, text string) {
			send(object{"id": r.ID, "error": object{"code": code, "message": text}})
		}
		switch {
		case r.Method == "initialize":
			capabilities := object{"tools": object{}}
			if on(NoTools) {
				capabilities = object{}
			}
			send(object{"id": r.ID, "result": object{
				"protocolVersion": r.Params.ProtocolVersion,
				"capabilities":    capabilities,
				"serverInfo":      object{"name": "mock-docs", "version": "1.0.0"},
			}})
		case !initialized:
			fail(-32002, "server not initialized")
		case r.Method == "tools/list":
			if on(Ping) {
				send(object{"id": "ping-1", "method": "ping"})
				if !lines.Scan() || !strings.Contains(lines.Text(), `"result":{}`) {
					fail(-32603, "client did not answer ping")
					continue
				}
			}
			all := tools(on)
			result := object{"tools": all}
			if on(Paged) {
				page := 0
				_, _ = fmt.Sscan(r.Params.Cursor, &page)
				result["tools"] = all[page : page+1]
				if page+1 < len(all) {
					result["nextCursor"] = fmt.Sprint(page + 1)
				}
			}
			send(object{"id": r.ID, "result": result})
		case r.Method == "tools/call":
			if on(Hang) {
				continue
			}
			switch r.Params.Name {
			case "echo":
				send(object{"id": r.ID, "result": text(fmt.Sprint(r.Params.Arguments["text"]), false)})
			case "search_docs":
				title := "Install"
				if on(Changed) {
					title = "Setup"
				}
				data := object{
					"total": 2,
					"at":    time.Now().UnixNano(),
					"items": []object{{"id": 1, "title": title}, {"id": 2, "title": "Usage"}},
				}
				b, _ := json.Marshal(data)
				result := text(string(b), false)
				result["structuredContent"] = data
				send(object{"id": r.ID, "result": result})
			case "delete_doc":
				send(object{"id": r.ID, "result": text("no such document", true)})
			default:
				fail(-32602, "Unknown tool: "+r.Params.Name)
			}
		default:
			fail(-32601, "Method not found: "+r.Method)
		}
	}
	if on(Hang) {
		time.Sleep(time.Minute)
	}
}

func text(s string, isError bool) object {
	return object{"content": []object{{"type": "text", "text": s}}, "isError": isError}
}

func tools(on func(string) bool) []object {
	str := func(description string) object { return object{"type": "string", "description": description} }
	echo := object{
		"name": "echo", "description": "Return the given text.",
		"inputSchema": object{"type": "object", "properties": object{"text": str("Text to return")}, "required": []string{"text"}},
	}
	search := object{
		"name": "search_docs", "description": "Search the documentation and return matching sections.",
		"inputSchema": object{"type": "object", "properties": object{
			"query": str("Search terms"),
			"limit": object{"type": "integer", "minimum": 1, "description": "Maximum number of results"},
		}, "required": []string{"query"}},
	}
	remove := object{
		"name": "delete_doc", "description": "Remove a document from the index.",
		"inputSchema": object{"type": "object", "properties": object{"path": str("Document path")}, "required": []string{"path"}},
	}
	list := []object{echo, search, remove}
	if on(Breaking) {
		search["inputSchema"] = object{"type": "object", "properties": object{
			"query": str("Search terms"),
			"limit": str("Maximum number of results"),
			"index": str("Index to search"),
		}, "required": []string{"query", "index"}}
		list = []object{echo, search}
	}
	if on(Added) {
		list = append(list, object{"name": "stats", "description": "Index statistics.", "inputSchema": object{"type": "object"}})
	}
	if on(BadSchema) {
		list = append(list, object{"name": "echo", "inputSchema": object{"type": "object", "properties": object{"x": object{"type": "strin"}}}})
	}
	return list
}
