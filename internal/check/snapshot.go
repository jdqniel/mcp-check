package check

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jdqniel/mcp-check/internal/jsonpath"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

func toolsFile(dir string) string      { return filepath.Join(dir, "tools.json") }
func testFile(dir, slug string) string { return filepath.Join(dir, "tests", slug+".json") }

// savedTool leaves out the description: it may change freely.
type savedTool struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

func readTools(path string) ([]tokens.Tool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved struct {
		Tools *[]savedTool `json:"tools"`
	}
	if err := json.Unmarshal(b, &saved); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if saved.Tools == nil {
		return nil, fmt.Errorf("%s: no tools list", path)
	}
	tools := make([]tokens.Tool, 0, len(*saved.Tools))
	for _, t := range *saved.Tools {
		tools = append(tools, tokens.Tool{Name: t.Name, InputSchema: t.InputSchema})
	}
	return tools, nil
}

func writeTools(path string, tools []tokens.Tool) error {
	list := make([]any, 0, len(tools))
	sorted := slices.Clone(tools)
	slices.SortFunc(sorted, func(a, b tokens.Tool) int { return strings.Compare(a.Name, b.Name) })
	for _, t := range sorted {
		s, err := jsonpath.Decode(t.InputSchema) // decoding sorts the keys on output
		if err != nil {
			return err
		}
		list = append(list, map[string]any{"name": t.Name, "inputSchema": s})
	}
	return writeJSON(path, map[string]any{"tools": list})
}

func readJSON(path string) (any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := jsonpath.Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

func writeJSON(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
