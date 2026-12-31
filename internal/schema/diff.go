package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jdqniel/mcp-check/internal/jsonpath"
	"github.com/jdqniel/mcp-check/internal/tokens"
)

const maxDepth = 16 // recursive schemas are compared down to here

// Diff compares two versions of a server's tools. Breaking changes can make a
// call that used to be valid fail; additions cannot.
func Diff(before, after []tokens.Tool) (breaking, additions []string) {
	current := map[string]tokens.Tool{}
	for _, t := range after {
		current[t.Name] = t
	}
	known := map[string]bool{}
	for _, old := range before {
		known[old.Name] = true
		t, ok := current[old.Name]
		if !ok {
			breaking = append(breaking, old.Name+": tool was removed")
			continue
		}
		d := differ{tool: old.Name}
		d.oldRoot, _ = jsonpath.Decode(old.InputSchema)
		d.newRoot, _ = jsonpath.Decode(t.InputSchema)
		d.compare("", d.oldRoot, d.newRoot, 0)
		breaking = append(breaking, d.breaking...)
		additions = append(additions, d.additions...)
	}
	for _, t := range after {
		if !known[t.Name] {
			additions = append(additions, t.Name+": new tool")
			known[t.Name] = true
		}
	}
	return breaking, additions
}

type differ struct {
	tool                string
	oldRoot, newRoot    any
	breaking, additions []string
}

func (d *differ) breaks(format string, args ...any) {
	d.breaking = append(d.breaking, d.tool+": "+fmt.Sprintf(format, args...))
}

func (d *differ) compare(path string, before, after any, depth int) {
	if depth > maxDepth {
		return
	}
	o, n := simplify(d.oldRoot, before), simplify(d.newRoot, after)
	what := "input"
	if path != "" {
		what = fmt.Sprintf("parameter %q", path)
	}

	oldTypes, newTypes := types(d.oldRoot, o, 0), types(d.newRoot, n, 0)
	if !covers(newTypes, oldTypes) {
		d.breaks("%s changed type from %s to %s", what, typeNames(oldTypes), typeNames(newTypes))
		return
	}
	if values, limited := enum(n); limited {
		was, wasLimited := enum(o)
		if !wasLimited {
			d.breaks("%s now only accepts %s", what, jsonpath.Compact(values))
		}
		for _, v := range was {
			if !containsValue(values, v) {
				d.breaks("%s no longer accepts %s", what, jsonpath.Compact(v))
			}
		}
	}

	if n["additionalProperties"] == false && o["additionalProperties"] != false && acceptsObjects(oldTypes) {
		d.breaks("%s no longer accepts extra fields", what)
	}

	oldProps, _ := o["properties"].(map[string]any)
	newProps, _ := n["properties"].(map[string]any)
	oldRequired, newRequired := stringSet(o["required"]), stringSet(n["required"])
	for _, name := range sortedKeys(oldProps) {
		child := join(path, name)
		if _, ok := newProps[name]; !ok {
			d.breaks("parameter %q was removed", child)
			continue
		}
		d.compare(child, oldProps[name], newProps[name], depth+1)
	}
	for _, name := range sortedKeys(newRequired) {
		if _, was := oldRequired[name]; was {
			continue
		}
		if _, existed := oldProps[name]; existed {
			d.breaks("parameter %q is now required", join(path, name))
		} else {
			d.breaks("new required parameter %q", join(path, name))
		}
	}
	for _, name := range sortedKeys(newProps) {
		_, existed := oldProps[name]
		if _, required := newRequired[name]; !existed && !required {
			d.additions = append(d.additions, fmt.Sprintf("%s: new optional parameter %q", d.tool, join(path, name)))
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		oldChild, wasSchema := o[key].(map[string]any)
		newChild, isSchema := n[key].(map[string]any)
		if wasSchema && isSchema {
			d.compare(path+"[]", oldChild, newChild, depth+1)
		}
	}
}

// simplify follows local references and unwraps the "T or null" unions that
// generators emit for optional parameters, keeping null in the type.
func simplify(root, schema any) map[string]any {
	s := deref(root, schema)
	for _, key := range []string{"anyOf", "oneOf"} {
		branches, _ := s[key].([]any)
		var main map[string]any
		nullable, count := false, 0
		for _, b := range branches {
			branch := deref(root, b)
			if branch["type"] == "null" {
				nullable = true
				continue
			}
			main = branch
			count++
		}
		if count != 1 {
			continue
		}
		merged := map[string]any{}
		for k, v := range s {
			if k != key {
				merged[k] = v
			}
		}
		for k, v := range main {
			merged[k] = v
		}
		if t := types(root, main, 0); nullable && t != nil {
			t["null"] = nil
			list := []any{}
			for _, name := range sortedKeys(t) {
				list = append(list, name)
			}
			merged["type"] = list
			if values, ok := enum(main); ok {
				delete(merged, "const")
				merged["enum"] = append(append([]any{}, values...), nil)
			}
		}
		return merged
	}
	return s
}

func deref(root, schema any) map[string]any {
	s, _ := schema.(map[string]any)
	for range maxDepth {
		ref, ok := s["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#") {
			break
		}
		target := root
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#"), "/")[1:] {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			m, _ := target.(map[string]any)
			target = m[part]
		}
		next, ok := target.(map[string]any)
		if !ok {
			break
		}
		s = next
	}
	return s
}

// types returns the set of accepted JSON types, or nil when any is accepted.
func types(root any, s map[string]any, depth int) map[string]any {
	switch t := s["type"].(type) {
	case string:
		return map[string]any{t: nil}
	case []any:
		return stringSet(t)
	}
	if values, ok := enum(s); ok {
		set := map[string]any{}
		for _, v := range values {
			set[typeOf(v)] = nil
		}
		return set
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		branches, ok := s[key].([]any)
		if !ok || depth > maxDepth {
			continue
		}
		union := map[string]any{}
		for _, b := range branches {
			branch := types(root, deref(root, b), depth+1)
			if branch == nil {
				return nil
			}
			for t := range branch {
				union[t] = nil
			}
		}
		return union
	}
	return nil
}

func typeOf(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		if strings.ContainsAny(fmt.Sprint(v), ".eE") {
			return "number"
		}
		return "integer"
	}
}

// acceptsObjects reports whether a type set allows objects; nil means any type.
// additionalProperties has no effect on schemas that accept no objects.
func acceptsObjects(set map[string]any) bool {
	_, ok := set["object"]
	return set == nil || ok
}

func covers(wide, narrow map[string]any) bool {
	if wide == nil {
		return true
	}
	if narrow == nil {
		return false
	}
	for t := range narrow {
		_, ok := wide[t]
		if _, number := wide["number"]; !ok && (t != "integer" || !number) {
			return false
		}
	}
	return true
}

func typeNames(set map[string]any) string {
	if set == nil {
		return "any"
	}
	return strings.Join(sortedKeys(set), "|")
}

func enum(s map[string]any) ([]any, bool) {
	if v, ok := s["const"]; ok {
		return []any{v}, true
	}
	values, ok := s["enum"].([]any)
	return values, ok
}

func containsValue(list []any, v any) bool {
	for _, item := range list {
		if jsonpath.Equal(item, v) {
			return true
		}
	}
	return false
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func stringSet(v any) map[string]any {
	set := map[string]any{}
	list, _ := v.([]any)
	for _, item := range list {
		if s, ok := item.(string); ok {
			set[s] = nil
		}
	}
	return set
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
