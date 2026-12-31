package schema

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/jdqniel/mcp-check/internal/tokens"
)

func tool(name, description, schema string) tokens.Tool {
	return tokens.Tool{Name: name, Description: description, InputSchema: json.RawMessage(schema)}
}

func TestLint(t *testing.T) {
	const ok = `{"type":"object"}`
	rules := Rules{Name: regexp.MustCompile(`^[a-z_]+$`), Descriptions: true, ParamDescriptions: true}
	for name, c := range map[string]struct {
		tools []tokens.Tool
		want  string // empty means clean
	}{
		"clean":           {[]tokens.Tool{tool("a", "d", `{"type":"object","properties":{"x":{"type":"string","description":"d"}},"required":["x"]}`)}, ""},
		"draft-07":        {[]tokens.Tool{tool("a", "d", `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`)}, ""},
		"lookahead":       {[]tokens.Tool{tool("a", "d", `{"type":"object","patternProperties":{"^(?!x)":{}}}`)}, ""},
		"no name":         {[]tokens.Tool{tool("", "d", ok)}, "tools[0]: has no name"},
		"duplicate":       {[]tokens.Tool{tool("a", "d", ok), tool("a", "d", ok)}, "a: name is used by more than one tool"},
		"bad name":        {[]tokens.Tool{tool("a b", "d", ok)}, "a b: name does not match"},
		"no description":  {[]tokens.Tool{tool("a", " ", ok)}, "a: has no description"},
		"no schema":       {[]tokens.Tool{tool("a", "d", ``)}, "a: has no inputSchema"},
		"not object type": {[]tokens.Tool{tool("a", "d", `{"type":"string"}`)}, `type must be "object"`},
		"bad type":        {[]tokens.Tool{tool("a", "d", `{"type":"object","properties":{"x":{"type":"strin"}}}`)}, "/properties/x/type"},
		"bad pattern":     {[]tokens.Tool{tool("a", "d", `{"type":"object","patternProperties":{"(":{}}}`)}, "invalid"},
		"file ref":        {[]tokens.Tool{tool("a", "d", `{"type":"object","properties":{"x":{"$ref":"file:///etc/passwd","description":"d"}}}`)}, "external reference"},
		"ghost required":  {[]tokens.Tool{tool("a", "d", `{"type":"object","required":["x"]}`)}, `requires "x"`},
		"bare param":      {[]tokens.Tool{tool("a", "d", `{"type":"object","properties":{"x":{}}}`)}, `parameter "x" has no description`},
	} {
		got := strings.Join(Lint(c.tools, rules), "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestDiff(t *testing.T) {
	props := func(p string) string { return `{"type":"object","properties":{` + p + `}}` }
	for name, c := range map[string]struct {
		before, after       string
		breaking, additions string
	}{
		"same":                     {props(`"x":{"type":"string"}`), props(`"x":{"type":"string"}`), "", ""},
		"type changed":             {props(`"x":{"type":"string"}`), props(`"x":{"type":"integer"}`), `parameter "x" changed type from string to integer`, ""},
		"widened":                  {props(`"x":{"type":"integer"}`), props(`"x":{"type":["number","null"]}`), "", ""},
		"narrowed":                 {props(`"x":{"type":"number"}`), props(`"x":{"type":"integer"}`), "from number to integer", ""},
		"typed":                    {props(`"x":{}`), props(`"x":{"type":"string"}`), "from any to string", ""},
		"param removed":            {props(`"x":{}`), props(``), `parameter "x" was removed`, ""},
		"optional added":           {props(``), props(`"x":{}`), "", `new optional parameter "x"`},
		"required added":           {props(``), `{"type":"object","properties":{"x":{}},"required":["x"]}`, `new required parameter "x"`, ""},
		"became required":          {props(`"x":{}`), `{"type":"object","properties":{"x":{}},"required":["x"]}`, `parameter "x" is now required`, ""},
		"became optional":          {`{"type":"object","properties":{"x":{}},"required":["x"]}`, props(`"x":{}`), "", ""},
		"enum shrunk":              {props(`"x":{"enum":["a","b"]}`), props(`"x":{"enum":["a","c"]}`), `no longer accepts "b"`, ""},
		"enum added":               {props(`"x":{"type":"string"}`), props(`"x":{"type":"string","enum":["a"]}`), `now only accepts ["a"]`, ""},
		"nested array":             {props(`"x":{"type":"array","items":{"type":"string"}}`), props(`"x":{"type":"array","items":{"type":"object"}}`), `parameter "x[]" changed type`, ""},
		"nested object":            {props(`"x":{"type":"object","properties":{"y":{"type":"string"}}}`), props(`"x":{"type":"object","properties":{"y":{"type":"boolean"}}}`), `parameter "x.y" changed type`, ""},
		"optional union":           {props(`"x":{"type":"string"}`), props(`"x":{"anyOf":[{"type":"string"},{"type":"null"}]}`), "", ""},
		"null dropped":             {props(`"x":{"anyOf":[{"type":"string"},{"type":"null"}]}`), props(`"x":{"type":"string"}`), "from null|string to string", ""},
		"nullable enum":            {props(`"x":{"enum":["a",null]}`), props(`"x":{"anyOf":[{"enum":["a"]},{"type":"null"}]}`), "", ""},
		"moved to $defs":           {props(`"x":{"type":"string"}`), `{"type":"object","properties":{"x":{"$ref":"#/$defs/X"}},"$defs":{"X":{"type":"string"}}}`, "", ""},
		"changed in $defs":         {props(`"x":{"type":"string"}`), `{"type":"object","properties":{"x":{"$ref":"#/$defs/X"}},"$defs":{"X":{"type":"number"}}}`, "from string to number", ""},
		"recursive reference":      {`{"type":"object","properties":{"x":{"$ref":"#"}}}`, `{"type":"object","properties":{"x":{"$ref":"#"}}}`, "", ""},
		"extras banned":            {props(`"x":{"type":"string"}`), `{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, `input no longer accepts extra fields`, ""},
		"extras banned was true":   {`{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":true}`, `{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, "no longer accepts extra fields", ""},
		"extras banned was schema": {`{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":{"type":"string"}}`, `{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, "no longer accepts extra fields", ""},
		"extras banned nested":     {props(`"x":{"type":"object","properties":{"y":{"type":"string"}}}`), props(`"x":{"type":"object","properties":{"y":{"type":"string"}},"additionalProperties":false}`), `parameter "x" no longer accepts extra fields`, ""},
		"extras already banned":    {`{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, `{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, "", ""},
		"extras allowed":           {`{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":false}`, `{"type":"object","properties":{"x":{"type":"string"}},"additionalProperties":true}`, "", ""},
		"extras on non-object":     {props(`"x":{"type":"string"}`), props(`"x":{"type":"string","additionalProperties":false}`), "", ""},
	} {
		breaking, additions := Diff([]tokens.Tool{tool("a", "", c.before)}, []tokens.Tool{tool("a", "", c.after)})
		check := func(kind string, got []string, want string) {
			if len(got) > 1 || (want == "") != (len(got) == 0) || !strings.Contains(strings.Join(got, ""), want) {
				t.Errorf("%s: %s = %q, want %q", name, kind, got, want)
			}
		}
		check("breaking", breaking, c.breaking)
		check("additions", additions, c.additions)
	}
}

func TestDiffTools(t *testing.T) {
	a, b := tool("a", "", `{"type":"object"}`), tool("b", "", `{"type":"object"}`)
	breaking, additions := Diff([]tokens.Tool{a}, []tokens.Tool{b})
	if strings.Join(breaking, "") != "a: tool was removed" || strings.Join(additions, "") != "b: new tool" {
		t.Errorf("breaking %q, additions %q", breaking, additions)
	}
}
