package check

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jdqniel/mcp-check/internal/config"
	"github.com/jdqniel/mcp-check/internal/jsonpath"
)

const (
	maxDifferences = 10
	maxQuoted      = 160
)

// evaluate returns the conditions of a that do not hold. Without a path it
// looks at the result's text.
func evaluate(a config.Assertion, doc any, text string) []string {
	var got any = text
	where, found := "text", true
	if a.Path != "" {
		where = a.Path
		got, found = a.At.Get(doc)
	}
	if a.Exists != nil && !*a.Exists {
		if found {
			return []string{fmt.Sprintf("%s: should not exist, got %s", where, quote(got))}
		}
		return nil
	}
	if !found {
		return []string{where + ": not found in the result"}
	}

	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, where+": "+fmt.Sprintf(format, args...))
	}
	if a.HasEquals() && !jsonpath.Equal(got, a.Want) {
		want, have := quotePair(a.Want, got)
		add("want %s, got %s", want, have)
	}
	if a.Contains != nil {
		switch v := got.(type) {
		case string:
			if !strings.Contains(v, *a.Contains) {
				add("%s does not contain %q", quote(v), *a.Contains)
			}
		case []any:
			if !slices.ContainsFunc(v, func(item any) bool { return scalar(item) == *a.Contains }) {
				add("no item of %s is %q", quote(v), *a.Contains)
			}
		default:
			add("contains needs a string or an array, got %s", quote(v))
		}
	}
	if a.Pattern != nil {
		switch got.(type) {
		case map[string]any, []any:
			add("regex needs a single value, got %s", quote(got))
		default:
			if s := scalar(got); !a.Pattern.MatchString(s) {
				add("%s does not match /%s/", quote(got), a.Pattern)
			}
		}
	}
	return problems
}

func scalar(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsonpath.Compact(v)
}

// difference lists where got departs from want, as paths into the document.
func difference(want, got any) []string {
	var out []string
	var walk func(path string, want, got any)
	walk = func(path string, want, got any) {
		switch w := want.(type) {
		case map[string]any:
			if g, ok := got.(map[string]any); ok {
				keys := map[string]bool{}
				for k := range w {
					keys[k] = true
				}
				for k := range g {
					keys[k] = true
				}
				names := make([]string, 0, len(keys))
				for k := range keys {
					names = append(names, k)
				}
				slices.Sort(names)
				for _, k := range names {
					child := field(path, k)
					before, had := w[k]
					after, has := g[k]
					switch {
					case !has:
						out = append(out, child+": missing, was "+quote(before))
					case !had:
						out = append(out, child+": new, "+quote(after))
					default:
						walk(child, before, after)
					}
				}
				return
			}
		case []any:
			if g, ok := got.([]any); ok {
				for i := range min(len(w), len(g)) {
					walk(fmt.Sprintf("%s[%d]", path, i), w[i], g[i])
				}
				if len(w) != len(g) {
					out = append(out, fmt.Sprintf("%s: want %s, got %d", path, plural(len(w), "item"), len(g)))
				}
				return
			}
		}
		if !jsonpath.Equal(want, got) {
			a, b := quotePair(want, got)
			out = append(out, fmt.Sprintf("%s: want %s, got %s", path, a, b))
		}
	}
	walk("$", want, got)
	if extra := len(out) - maxDifferences; extra > 0 {
		out = append(out[:maxDifferences], fmt.Sprintf("and %d more", extra))
	}
	return out
}

var plainKey = regexp.MustCompile(`^[\w$-]+$`)

func field(path, key string) string {
	if plainKey.MatchString(key) {
		return path + "." + key
	}
	return fmt.Sprintf("%s[%q]", path, key)
}

func quote(v any) string { return window(jsonpath.Compact(v), 0) }

// quotePair quotes two values, starting long ones near where they diverge.
func quotePair(a, b any) (string, string) {
	x, y := jsonpath.Compact(a), jsonpath.Compact(b)
	same := 0
	for same < len(x) && same < len(y) && x[same] == y[same] {
		same++
	}
	start := 0
	if len(x) > maxQuoted || len(y) > maxQuoted {
		start = max(0, same-30)
	}
	return window(x, start), window(y, start)
}

func window(s string, start int) string {
	end := min(len(s), start+maxQuoted)
	out := strings.ToValidUTF8(s[start:end], "")
	if start > 0 {
		out = "…" + out
	}
	if end < len(s) {
		out += "…"
	}
	return out
}
