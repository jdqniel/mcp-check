// Package jsonpath reads and edits decoded JSON with small dot paths such as
// content[0].text, $.items.0.id or meta["a.b"]. A path that continues into a
// string reads that string as JSON, because MCP tools often return JSON as text.
package jsonpath

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type step struct {
	key  string
	wild bool
}

// Path is a parsed path. The zero value addresses the whole document.
type Path []step

// Parse parses a path.
func Parse(s string) (Path, error) {
	rest := s
	if rest == "$" || strings.HasPrefix(rest, "$.") || strings.HasPrefix(rest, "$[") {
		rest = rest[1:]
	} else if rest != "" && rest[0] != '[' {
		rest = "." + rest
	}
	var p Path
	for rest != "" {
		if rest[0] == '.' {
			end := strings.IndexAny(rest[1:], ".[") + 1
			if end == 0 {
				end = len(rest)
			}
			key := rest[1:end]
			if key == "" {
				return nil, fmt.Errorf("path %q has an empty segment", s)
			}
			p, rest = append(p, step{key: key, wild: key == "*"}), rest[end:]
			continue
		}
		if rest[0] != '[' {
			return nil, fmt.Errorf("path %q: expected . or [ before %q", s, rest)
		}
		rest = rest[1:]
		if strings.HasPrefix(rest, `"`) {
			quoted, err := strconv.QuotedPrefix(rest)
			if err != nil {
				return nil, fmt.Errorf("path %q has an unterminated string", s)
			}
			key, err := strconv.Unquote(quoted)
			if err != nil || !strings.HasPrefix(rest[len(quoted):], "]") {
				return nil, fmt.Errorf("path %q has a malformed [\"key\"]", s)
			}
			p, rest = append(p, step{key: key}), rest[len(quoted)+1:]
			continue
		}
		index, after, ok := strings.Cut(rest, "]")
		if _, err := strconv.ParseUint(index, 10, 31); !ok || (err != nil && index != "*") {
			return nil, fmt.Errorf("path %q: want [index], [\"key\"] or [*]", s)
		}
		p, rest = append(p, step{key: index, wild: index == "*"}), after
	}
	return p, nil
}

// HasWildcard reports whether the path can match several values.
func (p Path) HasWildcard() bool {
	for _, s := range p {
		if s.wild {
			return true
		}
	}
	return false
}

// Get returns the value at p. Wildcards never match.
func (p Path) Get(doc any) (any, bool) {
	for _, s := range p {
		if text, ok := doc.(string); ok {
			doc, _ = embedded(text)
		}
		switch v := doc.(type) {
		case map[string]any:
			child, ok := v[s.key]
			if !ok || s.wild {
				return nil, false
			}
			doc = child
		case []any:
			i, ok := index(s.key, len(v))
			if !ok {
				return nil, false
			}
			doc = v[i]
		default:
			return nil, false
		}
	}
	return doc, true
}

// Replace sets every existing value matched by p and returns the document.
// Objects and arrays are edited in place.
func (p Path) Replace(doc, value any) any {
	if len(p) == 0 {
		return value
	}
	s, rest := p[0], p[1:]
	switch v := doc.(type) {
	case string:
		inner, ok := embedded(v)
		if !ok {
			return doc
		}
		return Compact(p.Replace(inner, value))
	case map[string]any:
		for k, child := range v {
			if s.wild || k == s.key {
				v[k] = rest.Replace(child, value)
			}
		}
	case []any:
		only, ok := index(s.key, len(v))
		for i, child := range v {
			if s.wild || (ok && i == only) {
				v[i] = rest.Replace(child, value)
			}
		}
	}
	return doc
}

func index(key string, length int) (int, bool) {
	i, err := strconv.Atoi(key)
	return i, err == nil && i >= 0 && i < length
}

func embedded(s string) (any, bool) {
	v, err := Decode([]byte(s))
	if err != nil {
		return nil, false
	}
	switch v.(type) {
	case map[string]any, []any:
		return v, true
	}
	return nil, false
}

// Decode parses exactly one JSON value, keeping numbers as json.Number so that
// large integers survive.
func Decode(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after JSON value")
	}
	return v, nil
}

// Compact renders a decoded value as one line of JSON.
func Compact(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// Equal compares decoded values. Numbers compare by value, so 1 equals 1.0.
func Equal(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			w, ok := b[k]
			if !ok || !Equal(v, w) {
				return false
			}
		}
		return true
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !Equal(a[i], b[i]) {
				return false
			}
		}
		return true
	case json.Number:
		b, ok := b.(json.Number)
		return ok && numbersEqual(a, b)
	}
	return a == b
}

func numbersEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	_, errA := a.Int64()
	_, errB := b.Int64()
	if errA == nil && errB == nil {
		return false // distinct integers may collide as floats
	}
	x, errA := a.Float64()
	y, errB := b.Float64()
	return errA == nil && errB == nil && x == y
}
