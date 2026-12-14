package groups

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sample = `# my fleet
[groups.lab]
description = "the USB hub"
serials = [
  "R5CT30XXXXX",  # the A16
  "ZY22XXXXXX",
]

[groups."wifi-ish"]
match = ["transport=wifi"]

[groups.samsungs]
match = ["manufacturer=samsung transport=usb", "model='SM-A1*'"]

[groups.empty]
`

func TestParse(t *testing.T) {
	cfg, err := Parse("g.toml", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Names(); !slices.Equal(got, []string{"empty", "lab", "samsungs", "wifi-ish"}) {
		t.Fatalf("names = %v", got)
	}
	lab := cfg.Groups["lab"]
	if lab.Description != "the USB hub" || !slices.Equal(lab.Serials, []string{"R5CT30XXXXX", "ZY22XXXXXX"}) || lab.Line != 2 {
		t.Errorf("lab = %+v", lab)
	}
	if g := cfg.Groups["wifi-ish"]; g.Line != 9 || len(g.Rules) != 1 {
		t.Errorf("wifi-ish = %+v", g)
	}
	if g := cfg.Groups["samsungs"]; len(g.Rules) != 2 || g.Rules[1].String() != "model=SM-A1*" {
		t.Errorf("samsungs = %+v", g)
	}
	if !cfg.Groups["empty"].Empty() {
		t.Errorf("empty is not Empty")
	}
}

func TestParseErrorsHaveLines(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"bad toml", "[groups.a]\nserials = [\"x\"\n", "g.toml:2: not valid TOML"},
		{"unclosed header", "# ok\n[groups.a\n", "g.toml:2: not valid TOML"},
		{"bad rule", "[groups.a]\nserials = [\"x\"]\n\n[groups.b]\nmatch = [\n  \"transport=usb\",\n  \"modle=x\",\n]\n", `g.toml:7: groups.b.match: rule "modle=x": unknown key "modle"`},
		{"typo key", "[groups.a]\nserial = [\"x\"]\n", `g.toml:2: groups.a: unknown key "serial" (want serials, match, or description)`},
		{"string not list", "[groups.a]\nserials = \"x\"\n", `g.toml:2: groups.a.serials must be a list: write ["x"]`},
		{"numbers", "[groups.a]\nmatch = [1]\n", "g.toml:2: groups.a.match must be a list of strings"},
		{"top level", "[group.a]\nserials = [\"x\"]\n", `g.toml:1: unknown key "group"`},
		{"group not table", "[groups]\na = 1\n", `g.toml:2: group "a" must be a table`},
		{"blank serial", "[groups.a]\nserials = [\" x\"]\n", `g.toml:2: groups.a.serials: " x" is not a serial`},
		{"description", "[groups.a]\ndescription = 3\n", "g.toml:2: groups.a.description must be a string"},
		{"empty name", "[groups.\"\"]\nserials = [\"x\"]\n", "g.toml:1: a group needs a name"},
	} {
		_, err := Parse("g.toml", []byte(tc.in))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		var ferr *Error
		if err != nil && !errors.As(err, &ferr) {
			t.Errorf("%s: %T is not an *Error", tc.name, err)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	missing, err := Load(filepath.Join(dir, "nope.toml"))
	if err != nil || missing.Exists || len(missing.Groups) != 0 {
		t.Fatalf("missing file: %+v, %v", missing, err)
	}
	path := filepath.Join(dir, "groups.toml")
	if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || !cfg.Exists || len(cfg.Groups) != 4 {
		t.Fatalf("Load: %+v, %v", cfg, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(dir, "dir.toml")); err == nil {
		t.Errorf("loading a directory did not fail")
	}
}

func TestLookup(t *testing.T) {
	cfg, err := Parse("g.toml", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	gs, err := cfg.Lookup([]string{"samsungs", "lab"})
	if err != nil || len(gs) != 2 || gs[0].Name != "samsungs" {
		t.Fatalf("Lookup = %v, %v", gs, err)
	}
	_, err = cfg.Lookup([]string{"lab", "nope"})
	if err == nil || err.Error() != `unknown group "nope" (groups in g.toml: empty, lab, samsungs, wifi-ish)` {
		t.Errorf("unknown group: %v", err)
	}

	none := &Config{Path: "g.toml", Exists: true, Groups: map[string]Group{}}
	if _, err := none.Lookup([]string{"x"}); err == nil || !strings.Contains(err.Error(), "g.toml defines no groups") {
		t.Errorf("no groups: %v", err)
	}
	none.Exists = false
	if _, err := none.Lookup([]string{"x"}); err == nil || !strings.Contains(err.Error(), "no groups file at g.toml") {
		t.Errorf("no file: %v", err)
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"lab": true, "my-lab_2": true, "": false, "a b": false, "a.b": false,
		`a"b`: false, strings.Repeat("x", 64): true, strings.Repeat("x", 65): false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v", name, got)
		}
	}
}
