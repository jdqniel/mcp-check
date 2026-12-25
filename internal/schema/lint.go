// Package schema checks MCP tool definitions and compares them across versions.
package schema

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/jdqniel/mcp-check/internal/jsonpath"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

// Rules selects what Lint enforces.
type Rules struct {
	Name              *regexp.Regexp
	Descriptions      bool
	ParamDescriptions bool
}

// Lint returns one message per problem in the tool definitions.
func Lint(tools []tokens.Tool, rules Rules) []string {
	var problems []string
	seen := map[string]bool{}
	for i, t := range tools {
		label := t.Name
		if label == "" {
			label = fmt.Sprintf("tools[%d]", i)
		}
		add := func(format string, args ...any) {
			problems = append(problems, label+": "+fmt.Sprintf(format, args...))
		}
		switch {
		case t.Name == "":
			add("has no name")
		case seen[t.Name]:
			add("name is used by more than one tool")
		case rules.Name != nil && !rules.Name.MatchString(t.Name):
			add("name does not match %s", rules.Name)
		}
		seen[t.Name] = true
		if rules.Descriptions && strings.TrimSpace(t.Description) == "" {
			add("has no description")
		}
		root, err := validate(t.InputSchema)
		if err != nil {
			add("%v", err)
			continue
		}
		props, _ := root["properties"].(map[string]any)
		for _, name := range sortedKeys(stringSet(root["required"])) {
			if _, ok := props[name]; !ok {
				add("requires %q, which is not in properties", name)
			}
		}
		if rules.ParamDescriptions {
			for _, name := range sortedKeys(props) {
				p, _ := props[name].(map[string]any)
				if text, _ := p["description"].(string); strings.TrimSpace(text) == "" {
					add("parameter %q has no description", name)
				}
			}
		}
	}
	return problems
}

func validate(raw []byte) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("has no inputSchema")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("inputSchema is not JSON: %w", err)
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, errors.New("inputSchema is not an object")
	}
	if root["type"] != "object" {
		return nil, fmt.Errorf(`inputSchema type must be "object", got %s`, jsonpath.Compact(root["type"]))
	}
	const url = "mem:///inputSchema.json"
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.UseRegexpEngine(compilePattern)
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("inputSchema is invalid: %w", err)
	}
	if _, err := c.Compile(url); err != nil {
		return nil, fmt.Errorf("inputSchema is invalid: %s", describe(err))
	}
	return root, nil
}

// describe reduces a metaschema failure to its innermost causes.
func describe(err error) string {
	var schemaErr *jsonschema.SchemaValidationError
	var v *jsonschema.ValidationError
	if !errors.As(err, &schemaErr) || !errors.As(schemaErr.Err, &v) {
		return strings.ReplaceAll(err.Error(), "\n", " ")
	}
	found := map[string]any{}
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		for _, cause := range e.Causes {
			walk(cause)
		}
		if len(e.Causes) == 0 {
			text := e.Error()
			if _, detail, ok := strings.Cut(text, "\n- "); ok {
				text = detail
			}
			found[strings.ReplaceAll(text, "\n", " ")] = nil
		}
	}
	walk(v)
	return strings.Join(sortedKeys(found), "; ")
}

// noLoader keeps a server's schemas from reading local files or the network.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external reference %s is not supported", url)
}

type anyPattern string

func (p anyPattern) MatchString(string) bool { return true }
func (p anyPattern) String() string          { return string(p) }

// compilePattern rejects broken patterns but lets through ECMAScript features
// that Go lacks, such as lookahead.
func compilePattern(s string) (jsonschema.Regexp, error) {
	re, err := regexp.Compile(s)
	if err == nil {
		return re, nil
	}
	var syntaxErr *syntax.Error
	if errors.As(err, &syntaxErr) {
		switch syntaxErr.Code {
		case syntax.ErrInvalidPerlOp, syntax.ErrInvalidEscape, syntax.ErrInvalidRepeatSize:
			return anyPattern(s), nil
		}
	}
	return nil, err
}
