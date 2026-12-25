// Package config loads and validates mcp-check.yaml.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/jdqniel/mcp-check/internal/jsonpath"
)

// DefaultFile is the config file name used when none is given.
const DefaultFile = "mcp-check.yaml"

// DefaultNamePattern is the common denominator of what model APIs accept.
const DefaultNamePattern = `^[a-zA-Z0-9_-]{1,64}$`

// Config is a parsed mcp-check.yaml.
type Config struct {
	Server    Server  `yaml:"server"`
	Budgets   Budgets `yaml:"budgets"`
	Schema    Schema  `yaml:"schema"`
	Snapshots string  `yaml:"snapshots"`
	Tests     []Test  `yaml:"tests"`
}

// Server says how to start the server under test.
type Server struct {
	Command   []string          `yaml:"command"`
	Cwd       string            `yaml:"cwd"`
	Env       map[string]string `yaml:"env"`
	TimeoutMS int               `yaml:"timeout_ms"`
}

// Timeout is the limit for each request.
func (s Server) Timeout() time.Duration { return time.Duration(s.TimeoutMS) * time.Millisecond }

// Budgets are upper limits. Zero means no limit.
type Budgets struct {
	MaxTotalTokens int `yaml:"max_total_tokens"`
	MaxToolTokens  int `yaml:"max_tool_tokens"`
	MaxInitMS      int `yaml:"max_init_ms"`
	MaxListMS      int `yaml:"max_list_ms"`
}

// Schema configures the tools/list checks.
type Schema struct {
	RequireDescriptions      *bool  `yaml:"require_descriptions"` // default true
	RequireParamDescriptions bool   `yaml:"require_param_descriptions"`
	NamePattern              string `yaml:"name_pattern"`

	Name *regexp.Regexp `yaml:"-"`
}

// Test is one tools/call case.
type Test struct {
	Name        string         `yaml:"name"`
	Tool        string         `yaml:"tool"`
	Args        map[string]any `yaml:"args"`
	ExpectError bool           `yaml:"expect_error"`
	MaxMS       int            `yaml:"max_ms"`
	Assert      []Assertion    `yaml:"assert"`
	Snapshot    bool           `yaml:"snapshot"`
	Ignore      []string       `yaml:"ignore"`

	ArgsJSON    json.RawMessage `yaml:"-"`
	IgnorePaths []jsonpath.Path `yaml:"-"`
}

// Slug is the test's snapshot file name without extension.
func (t Test) Slug() string {
	words := strings.FieldsFunc(strings.ToLower(t.Name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	return strings.Join(words, "-")
}

// Assertion checks one value of a result. All conditions set must hold.
type Assertion struct {
	Path     string    `yaml:"path"`
	Exists   *bool     `yaml:"exists"`
	Contains *string   `yaml:"contains"`
	Regex    *string   `yaml:"regex"`
	Equals   yaml.Node `yaml:"equals"` // a node, to tell null from absent

	At      jsonpath.Path  `yaml:"-"`
	Pattern *regexp.Regexp `yaml:"-"`
	Want    any            `yaml:"-"`
}

// HasEquals reports whether equals is set, possibly to null.
func (a Assertion) HasEquals() bool { return !a.Equals.IsZero() }

// Load reads a config file. Relative paths in it resolve against its directory.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	c.Server.Cwd = resolve(dir, c.Server.Cwd)
	c.Snapshots = resolve(dir, c.Snapshots)
	return c, nil
}

func resolve(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func parse(b []byte) (*Config, error) {
	// The strict pass rejects unknown keys. The second pass builds the config
	// from a tree in which dates are plain strings, as they are in JSON.
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&Config{}); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("file is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected a single YAML document")
	}
	var root yaml.Node
	if err := yaml.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	datesToStrings(&root)
	c := &Config{}
	if err := root.Decode(c); err != nil {
		return nil, err
	}
	return c, c.finish()
}

func datesToStrings(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, child := range n.Content {
		datesToStrings(child)
	}
}

func (c *Config) finish() error {
	if len(c.Server.Command) == 0 || c.Server.Command[0] == "" {
		return errors.New("server.command is required, e.g. [node, dist/server.js]")
	}
	if c.Server.TimeoutMS == 0 {
		c.Server.TimeoutMS = 30_000
	}
	if c.Snapshots == "" {
		c.Snapshots = ".mcp-check"
	}
	for _, limit := range []struct {
		name  string
		value int
	}{
		{"server.timeout_ms", c.Server.TimeoutMS},
		{"budgets.max_total_tokens", c.Budgets.MaxTotalTokens},
		{"budgets.max_tool_tokens", c.Budgets.MaxToolTokens},
		{"budgets.max_init_ms", c.Budgets.MaxInitMS},
		{"budgets.max_list_ms", c.Budgets.MaxListMS},
	} {
		if limit.value < 0 {
			return fmt.Errorf("%s must not be negative", limit.name)
		}
	}
	if c.Schema.NamePattern == "" {
		c.Schema.NamePattern = DefaultNamePattern
	}
	var err error
	if c.Schema.Name, err = regexp.Compile(c.Schema.NamePattern); err != nil {
		return fmt.Errorf("schema.name_pattern: %w", err)
	}
	slugs := map[string]string{}
	for i := range c.Tests {
		t := &c.Tests[i]
		if t.Name == "" {
			t.Name = t.Tool
		}
		if err := t.finish(); err != nil {
			return fmt.Errorf("tests[%d] %q: %w", i, t.Name, err)
		}
		slug := t.Slug()
		if slug == "" {
			return fmt.Errorf("tests[%d] %q: name needs a letter or digit", i, t.Name)
		}
		if other, taken := slugs[slug]; taken {
			return fmt.Errorf("tests[%d] %q: name clashes with test %q; give each test its own name", i, t.Name, other)
		}
		slugs[slug] = t.Name
	}
	return nil
}

func (t *Test) finish() error {
	if t.Tool == "" {
		return errors.New("tool is required")
	}
	if t.MaxMS < 0 {
		return errors.New("max_ms must not be negative")
	}
	if len(t.Ignore) > 0 && !t.Snapshot {
		return errors.New("ignore only applies with snapshot: true")
	}
	if t.Args == nil {
		t.Args = map[string]any{}
	}
	var err error
	if t.ArgsJSON, err = json.Marshal(t.Args); err != nil {
		return fmt.Errorf("args cannot be expressed as JSON: %w", err)
	}
	for _, s := range t.Ignore {
		p, err := jsonpath.Parse(s)
		if err != nil {
			return fmt.Errorf("ignore: %w", err)
		}
		t.IgnorePaths = append(t.IgnorePaths, p)
	}
	for i := range t.Assert {
		if err := t.Assert[i].finish(); err != nil {
			return fmt.Errorf("assert[%d]: %w", i, err)
		}
	}
	return nil
}

func (a *Assertion) finish() error {
	if a.Exists == nil && a.Contains == nil && a.Regex == nil && !a.HasEquals() {
		return errors.New("needs one of equals, contains, regex or exists")
	}
	if a.Exists != nil {
		if a.Path == "" {
			return errors.New("exists needs a path")
		}
		if !*a.Exists && (a.Contains != nil || a.Regex != nil || a.HasEquals()) {
			return errors.New("exists: false cannot be combined with other conditions")
		}
	}
	if a.Contains != nil && *a.Contains == "" {
		return errors.New("contains must not be empty")
	}
	var err error
	if a.At, err = jsonpath.Parse(a.Path); err != nil {
		return err
	}
	if a.At.HasWildcard() {
		return errors.New("wildcards are only supported in ignore")
	}
	if a.Regex != nil {
		if a.Pattern, err = regexp.Compile(*a.Regex); err != nil {
			return err
		}
	}
	if a.HasEquals() {
		var v any
		if err := a.Equals.Decode(&v); err != nil {
			return err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("equals cannot be expressed as JSON: %w", err)
		}
		if a.Want, err = jsonpath.Decode(b); err != nil {
			return err
		}
	}
	return nil
}

const template = `# mcp-check: contract tests for an MCP server.
# Docs: https://github.com/jdqniel/mcp-check
server:
  command: %s
  # cwd: .                # relative to this file
  # env: { LOG_LEVEL: error }
  # timeout_ms: 30000     # per request

budgets:                  # remove a line to lift the limit
  max_total_tokens: 8000  # all tool definitions together
  max_tool_tokens: 1500   # any single tool
  max_init_ms: 10000      # process start to initialize response
  max_list_ms: 2000

schema:
  require_descriptions: true
  require_param_descriptions: false

tests: []
# tests:
#   - name: search finds docs
#     tool: search_docs
#     args: { query: install }
#     max_ms: 2000
#     assert:
#       - contains: install             # no path: the result's text
#       - path: structuredContent.total
#         equals: 3
#     snapshot: true                    # record with --update-snapshots
#     ignore: [structuredContent.took_ms]
`

// Scaffold returns a starter config for the given server command.
func Scaffold(command []string) string {
	if len(command) == 0 {
		command = []string{"node", "dist/server.js"}
	}
	quoted := make([]string, len(command))
	for i, arg := range command {
		quoted[i] = jsonpath.Compact(arg) // JSON strings are valid YAML
	}
	return fmt.Sprintf(template, "["+strings.Join(quoted, ", ")+"]")
}
