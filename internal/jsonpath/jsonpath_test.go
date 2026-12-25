package jsonpath

import "testing"

const doc = `{"content":[{"text":"{\"items\":[{\"id\":1,\"at\":\"now\"},{\"id\":2,\"at\":\"later\"}]}"}],"a.b":true,"n":null}`

func TestGet(t *testing.T) {
	for path, want := range map[string]string{
		`$.n`:                           `null`,
		`["a.b"]`:                       `true`,
		`content[0].text.items[1].id`:   `2`,
		`$.content.0.text.items.0.at`:   `"now"`,
		`content[1]`:                    ``,
		`content[0].text.items[0].nope`: ``,
		`n.x`:                           ``,
	} {
		v, err := Decode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		p, err := Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := p.Get(v)
		if ok != (want != "") || (ok && Compact(got) != want) {
			t.Errorf("%s = %v, %v; want %q", path, got, ok, want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, s := range []string{"a..b", "a.", "a[", "a[x]", "a[-1]", `a["x]`, `a["x"`, "a[0]b"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) succeeded", s)
		}
	}
}

func TestReplaceReachesEmbeddedJSON(t *testing.T) {
	v, _ := Decode([]byte(doc))
	p, _ := Parse("content[*].text.items[*].at")
	v = p.Replace(v, "X")
	get, _ := Parse("content[0].text")
	got, _ := get.Get(v)
	if want := `{"items":[{"at":"X","id":1},{"at":"X","id":2}]}`; got != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestEqual(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{`{"a":[1,"x",null]}`, `{"a":[1.0,"x",null]}`, true},
		{`9007199254740993`, `9007199254740992`, false},
		{`{"a":null}`, `{"b":null}`, false},
		{`1`, `"1"`, false},
	} {
		a, _ := Decode([]byte(c.a))
		b, _ := Decode([]byte(c.b))
		if Equal(a, b) != c.want {
			t.Errorf("Equal(%s, %s) != %v", c.a, c.b, c.want)
		}
	}
}
