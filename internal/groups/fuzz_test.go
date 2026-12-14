package groups

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
)

// Run one at a time, e.g.:
//
//	go test ./internal/groups -run '^$' -fuzz '^FuzzParseRule$' -fuzztime 60s

func FuzzParseRule(f *testing.F) {
	for _, seed := range []string{
		"manufacturer=samsung transport=usb",
		"model='Pixel 8*'",
		`model="it's"`,
		"ro.debuggable=* serialno=ABC",
		"transport=wifi",
		"ro.x=a=b",
		"model=''",
		"=x",
		"model='a'b",
		"\tmodel=a\t",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		rule, err := ParseRule(s)
		if err != nil {
			return
		}
		if len(rule.Terms) == 0 {
			t.Fatalf("%q: a rule with no terms", s)
		}
		// What String writes reads back as the same rule, and writing that
		// again changes nothing.
		text := rule.String()
		again, err := ParseRule(text)
		if err != nil {
			t.Fatalf("%q -> %q does not parse: %v", s, text, err)
		}
		if !reflect.DeepEqual(again, rule) {
			t.Fatalf("%q -> %q -> %+v, want %+v", s, text, again, rule)
		}
		if again.String() != text {
			t.Fatalf("%q -> %q -> %q", s, text, again.String())
		}
	})
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(sample))
	f.Add([]byte("[groups.a]\nserials = [\"x\"]\nmatch = [\"transport=usb\"]\n"))
	f.Add([]byte("groups.a.serials = [\"x\"]\n"))
	f.Add([]byte("[groups]\na = { match = [\"model=x\"] }\n"))
	f.Add([]byte("[groups.a\n"))
	f.Add([]byte("x = 1\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, err := Parse("g.toml", data)
		if err != nil {
			var ferr *Error
			if e, ok := err.(*Error); ok {
				ferr = e
			}
			if ferr == nil {
				t.Fatalf("%T is not an *Error: %v", err, err)
			}
			if lines := bytes.Count(data, []byte("\n")) + 1; ferr.Line < 0 || ferr.Line > lines {
				t.Fatalf("error on line %d of %d: %v", ferr.Line, lines, err)
			}
			return
		}
		names := cfg.Names()
		if !slices.IsSorted(names) || len(names) != len(cfg.Groups) {
			t.Fatalf("names %q", names)
		}
		for name, g := range cfg.Groups {
			if g.Name != name || name == "" {
				t.Fatalf("group %q named %q", name, g.Name)
			}
			for _, r := range g.Rules {
				if _, err := ParseRule(r.String()); err != nil {
					t.Fatalf("rule %q from the file does not reparse: %v", r, err)
				}
			}
		}
	})
}

// FuzzEdit checks the promise SaveGroup rests on: an edit either fails or
// changes exactly the one group, and a new group only ever adds text.
func FuzzEdit(f *testing.F) {
	f.Add([]byte(sample), "lab", "X1", true)
	f.Add([]byte(sample), "new", "X1", false)
	f.Add([]byte(sample), "wifi-ish", "X1", true)
	f.Add([]byte("[groups.a]\nserials = [\n \"x\", # c\n \"[y]\",\n]\n[groups.b]\n"), "a", "z", true)
	f.Add([]byte("# only a comment"), "a", "z", false)
	f.Add([]byte(""), "a", "z\"\\\x01", false)
	f.Fuzz(func(t *testing.T, data []byte, name, serial string, replace bool) {
		before, err := Parse("g.toml", data)
		if err != nil {
			return
		}
		out, err := Edit("g.toml", data, name, []string{serial}, []string{"note " + name}, replace)
		if err != nil {
			return
		}
		after, err := Parse("g.toml", out)
		if err != nil {
			t.Fatalf("the edit does not parse: %v\n%s", err, out)
		}
		if got := after.Groups[name].Serials; !slices.Equal(got, []string{serial}) {
			t.Fatalf("serials = %q, want [%q]\n%s", got, serial, out)
		}
		for other, g := range before.Groups {
			if other == name {
				continue
			}
			a := after.Groups[other]
			a.Line, g.Line = 0, 0
			if !reflect.DeepEqual(a, g) {
				t.Fatalf("group %q changed: %+v -> %+v\n%s", other, g, a, out)
			}
		}
		if len(after.Groups) != len(before.Groups)+boolInt(before.Groups[name].Name == "") {
			t.Fatalf("%d groups -> %d", len(before.Groups), len(after.Groups))
		}
		if _, existed := before.Groups[name]; !existed && !bytes.HasPrefix(out, bytes.TrimSuffix(data, []byte("\r"))) {
			t.Fatalf("appending rewrote the existing text:\n%q\n->\n%q", data, out)
		}
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
