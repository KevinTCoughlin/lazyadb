package groups

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestEditAppendsAndKeepsEverything(t *testing.T) {
	out, err := Edit("g.toml", []byte(sample), "desk", []string{"A1", `we"ird`}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), sample) {
		t.Fatalf("the original text was not kept as is:\n%s", out)
	}
	if tail := strings.TrimPrefix(string(out), sample); tail != "\n[groups.desk]\nserials = [\"A1\", \"we\\\"ird\"]\n" {
		t.Errorf("appended %q", tail)
	}
	cfg, err := Parse("g.toml", out)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Groups["desk"].Serials; !slices.Equal(got, []string{"A1", `we"ird`}) {
		t.Errorf("desk = %q", got)
	}
}

func TestEditNewFileAndNoTrailingNewline(t *testing.T) {
	out, err := Edit("g.toml", nil, "lab", []string{"A1"}, []string{"note"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "# lazyadb device groups") || !strings.HasSuffix(string(out), "\n[groups.lab]\n# note\nserials = [\"A1\"]\n") {
		t.Errorf("new file:\n%s", out)
	}

	out, err = Edit("g.toml", []byte("# hi\r\n[groups.a]\r\nserials = [\"x\"] # end"), "b", []string{"y"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# hi\r\n[groups.a]\r\nserials = [\"x\"] # end\r\n\r\n[groups.b]\r\nserials = [\"y\"]\r\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestEditRefusesExistingWithoutReplace(t *testing.T) {
	_, err := Edit("g.toml", []byte(sample), "lab", []string{"x"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "-replace") {
		t.Errorf("err = %v", err)
	}
}

func TestEditReplace(t *testing.T) {
	out, err := Edit("g.toml", []byte(sample), "lab", []string{"NEW1", "NEW2"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(sample, "serials = [\n  \"R5CT30XXXXX\",  # the A16\n  \"ZY22XXXXXX\",\n]\n", "serials = [\"NEW1\", \"NEW2\"]\n", 1)
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	// A rules-only group gains a serials line under its header; the
	// quoted header form is found too.
	out, err = Edit("g.toml", []byte(sample), "wifi-ish", []string{"S"}, []string{"why"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "[groups.\"wifi-ish\"]\n# why\nserials = [\"S\"]\nmatch = [\"transport=wifi\"]\n") {
		t.Errorf("got:\n%s", out)
	}
	cfg, err := Parse("g.toml", out)
	if err != nil {
		t.Fatal(err)
	}
	if g := cfg.Groups["wifi-ish"]; len(g.Rules) != 1 || !slices.Equal(g.Serials, []string{"S"}) {
		t.Errorf("wifi-ish = %+v", g)
	}

	// A one-line array, followed by keys and a comment that stay.
	in := "[groups.a]\nserials = [\"x\", \"y\"]  # old\n# keep me\nmatch = [\"transport=usb\"]\n[groups.b]\nserials = [\"z\"]\n"
	out, err = Edit("g.toml", []byte(in), "a", []string{"q"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[groups.a]\nserials = [\"q\"]\n# keep me\nmatch = [\"transport=usb\"]\n[groups.b]\nserials = [\"z\"]\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

// A group defined some way other than its own [groups.NAME] header is not
// guessed at.
func TestEditReplaceRefusesWhatItCannotFind(t *testing.T) {
	for _, in := range []string{
		"groups.a.serials = [\"x\"]\n",
		"[groups]\na = { serials = [\"x\"] }\n",
	} {
		_, err := Edit("g.toml", []byte(in), "a", []string{"y"}, nil, true)
		if err == nil || !strings.Contains(err.Error(), "by hand") {
			t.Errorf("%q: err = %v", in, err)
		}
	}
	// TOML forbids adding to an inline table, even where a parser lets it.
	_, err := Edit("g.toml", []byte("groups = { a = { serials = [\"x\"] } }\n"), "b", []string{"y"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "add it by hand") {
		t.Errorf("inline groups: err = %v", err)
	}
	// Sub-tables of a table made with dotted keys are fine.
	out, err := Edit("g.toml", []byte("groups.a.serials = [\"x\"]\n"), "b", []string{"y"}, nil, false)
	if err != nil || !strings.HasSuffix(string(out), "\n[groups.b]\nserials = [\"y\"]\n") {
		t.Errorf("dotted groups: %q, %v", out, err)
	}
}

func TestEditRejects(t *testing.T) {
	for _, tc := range []struct {
		data       string
		name, want string
		serials    []string
	}{
		{"", "a b", "group name", []string{"x"}},
		{"", "a", "no serials", nil},
		{"", "a", "is not a serial", []string{" x"}},
		{"", "a", "is not a serial", []string{""}},
		{"[groups.a\n", "b", "g.toml:1: not valid TOML", []string{"x"}},
	} {
		_, err := Edit("g.toml", []byte(tc.data), tc.name, tc.serials, nil, false)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Edit(%q, %q, %q) = %v, want %q", tc.data, tc.name, tc.serials, err, tc.want)
		}
	}
}

func TestSaveGroup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lazyadb", "groups.toml")
	if err := SaveGroup(path, "lab", []string{"A1"}, nil, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("new file mode = %v, want 0600", info.Mode().Perm())
	}
	if err := SaveGroup(path, "desk", []string{"B2"}, nil, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || len(cfg.Groups) != 2 {
		t.Fatalf("after two saves: %+v, %v", cfg, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestSaveGroupKeepsModeAndFollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes and symlinks")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "groups.toml")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(sample), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o640); err != nil { // past any umask
		t.Fatal(err)
	}
	link := filepath.Join(dir, "groups.toml")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := SaveGroup(link, "desk", []string{"B2"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v, %v", fi, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", info.Mode().Perm())
	}
	data, _ := os.ReadFile(real)
	if !strings.HasPrefix(string(data), sample) || !strings.Contains(string(data), "[groups.desk]") {
		t.Errorf("target content:\n%s", data)
	}
}

// A file that does not parse is reported with its line and left alone.
func TestSaveGroupNeverWipesAMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups.toml")
	bad := "# mine\n[groups.a]\nserials = [\"x\",\n"
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SaveGroup(path, "b", []string{"y"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), path+":") {
		t.Fatalf("err = %v, want one with %s:LINE", err, path)
	}
	if data, _ := os.ReadFile(path); string(data) != bad {
		t.Errorf("file changed to %q", data)
	}
}

func TestSaveGroupReadOnlyDir(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced")
	}
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "groups.toml")
	if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := SaveGroup(path, "b", []string{"y"}, nil, false); err == nil {
		t.Fatal("saving into a read-only directory did not fail")
	}
	if data, _ := os.ReadFile(path); string(data) != sample {
		t.Errorf("file changed")
	}
}

// Saves made at the same moment, as from a script that saves several
// groups in parallel, each either land or fail: none reports success and
// is then overwritten by another.
func TestSaveGroupConcurrentSavesAllLand(t *testing.T) {
	for round := range 20 {
		path := filepath.Join(t.TempDir(), "groups.toml")
		if round%2 == 1 {
			if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		const savers = 8
		errs := make([]error, savers)
		var wg sync.WaitGroup
		for i := range savers {
			wg.Go(func() {
				errs[i] = SaveGroup(path, fmt.Sprintf("g%d", i), []string{"X"}, nil, false)
			})
		}
		wg.Wait()
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, err := range errs {
			name := fmt.Sprintf("g%d", i)
			if _, saved := cfg.Groups[name]; err == nil && !saved {
				t.Fatalf("round %d: saving %s reported success, but the file lacks it:\n%s", round, name, mustRead(t, path))
			}
		}
		entries, _ := os.ReadDir(filepath.Dir(path))
		if len(entries) != 1 {
			t.Fatalf("round %d: files left beside the groups file: %v", round, entries)
		}
	}
}

// A symlink to a groups file that does not exist yet, as a dotfiles
// manager may set up, is kept: the first save creates the file it points
// to.
func TestSaveGroupThroughDanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "groups.toml")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "groups.toml")
	if err := os.Symlink(filepath.Join("dotfiles", "groups.toml"), link); err != nil {
		t.Fatal(err)
	}
	if err := SaveGroup(link, "lab", []string{"A1"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v, %v", fi, err)
	}
	if data := mustRead(t, real); !strings.Contains(data, "[groups.lab]") {
		t.Errorf("the link's target was not written:\n%s", data)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A file that starts with a byte order mark can still have its first
// group's serials replaced.
func TestEditReplaceAfterByteOrderMark(t *testing.T) {
	data := "\ufeff[groups.lab]\nserials = [\"OLD\"]\n"
	out, err := Edit("g.toml", []byte(data), "lab", []string{"NEW"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "\ufeff[groups.lab]\nserials = [\"NEW\"]\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

// A header-only group at EOF with no trailing newline must still get its
// serials line on a new line rather than concatenated onto the header.
func TestEditReplaceHeaderOnlyWithoutTrailingNewline(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{
			name: "lf",
			in:   "[groups.lab]",
			want: "[groups.lab]\nserials = [\"A1\"]\n",
		},
		{
			name: "crlf",
			in:   "# header\r\n[groups.lab]",
			want: "# header\r\n[groups.lab]\r\nserials = [\"A1\"]\r\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Edit("g.toml", []byte(tc.in), "lab", []string{"A1"}, nil, true)
			if err != nil {
				t.Fatalf("Edit() error = %v", err)
			}
			if string(out) != tc.want {
				t.Errorf("got %q, want %q", out, tc.want)
			}
			cfg, err := Parse("g.toml", out)
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !slices.Equal(cfg.Groups["lab"].Serials, []string{"A1"}) {
				t.Errorf("lab serials = %q, want [A1]", cfg.Groups["lab"].Serials)
			}
		})
	}
}

func TestEditReplacePreservesNotesOrder(t *testing.T) {
	in := "[groups.lab]\nserials = [\"OLD\"]\n"
	notes := []string{
		Note("A1", "10.0.0.1:5555"),
		Note("B2", "10.0.0.2:5555"),
	}
	out, err := Edit("g.toml", []byte(in), "lab", []string{"A1", "B2"}, notes, true)
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	want := "[groups.lab]\n# A1 was attached as 10.0.0.1:5555\n# B2 was attached as 10.0.0.2:5555\nserials = [\"A1\", \"B2\"]\n"
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestEditReplaceIgnoresMultilineStrings(t *testing.T) {
	in := strings.Join([]string{
		"[groups.a]",
		`description = """`,
		"[groups.b]",
		`serials = ["FAKE"]`,
		`"""`,
		`serials = ["A1"]`,
		"",
		"[groups.b]",
		`description = '''`,
		"[not-a-header]",
		`serials = ["ALSO_FAKE"]`,
		`'''`,
		`serials = ["B1"]`,
		"",
	}, "\n")

	out, err := Edit("g.toml", []byte(in), "a", []string{"A2"}, nil, true)
	if err != nil {
		t.Fatalf("Edit(a) error = %v", err)
	}
	cfg, err := Parse("g.toml", out)
	if err != nil {
		t.Fatalf("Parse(a) error = %v", err)
	}
	if !slices.Equal(cfg.Groups["a"].Serials, []string{"A2"}) {
		t.Errorf("a serials = %q, want [A2]", cfg.Groups["a"].Serials)
	}
	if !strings.Contains(cfg.Groups["a"].Description, `serials = ["FAKE"]`) {
		t.Errorf("a description changed: %q", cfg.Groups["a"].Description)
	}

	out, err = Edit("g.toml", out, "b", []string{"B2"}, nil, true)
	if err != nil {
		t.Fatalf("Edit(b) error = %v", err)
	}
	cfg, err = Parse("g.toml", out)
	if err != nil {
		t.Fatalf("Parse(b) error = %v", err)
	}
	if !slices.Equal(cfg.Groups["b"].Serials, []string{"B2"}) {
		t.Errorf("b serials = %q, want [B2]", cfg.Groups["b"].Serials)
	}
	if !strings.Contains(cfg.Groups["b"].Description, "[not-a-header]") {
		t.Errorf("b description changed: %q", cfg.Groups["b"].Description)
	}
}

func TestEditAppendInlineGroupsDetection(t *testing.T) {
	// A multiline description containing a line starting with "groups =" must
	// not be mistaken for a top-level inline groups table.
	for _, tc := range []struct {
		name string
		in   string
	}{
		{
			name: "multiline basic string under table header",
			in: strings.Join([]string{
				"[groups.a]",
				`description = """`,
				`groups = desk phones`,
				`"""`,
				`serials = ["A1"]`,
				"",
			}, "\n"),
		},
		{
			name: "multiline literal string under dotted root key",
			in: strings.Join([]string{
				`groups.a.description = '''`,
				`groups = desk phones`,
				`'''`,
				`groups.a.serials = ["A1"]`,
				"",
			}, "\n"),
		},
		{
			name: "group named groups inside [groups] table",
			in:   "[groups]\ngroups = { serials = [\"A1\"] }\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Edit("g.toml", []byte(tc.in), "b", []string{"B1"}, nil, false)
			if err != nil {
				t.Fatalf("Edit() error = %v", err)
			}
			cfg, err := Parse("g.toml", out)
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !slices.Equal(cfg.Groups["b"].Serials, []string{"B1"}) {
				t.Errorf("b serials = %q, want [B1]", cfg.Groups["b"].Serials)
			}
		})
	}

	// A UTF-8 BOM before a top-level inline groups table must still be rejected.
	bomInline := "\ufeffgroups = { a = { serials = [\"A1\"] } }\n"
	_, err := Edit("g.toml", []byte(bomInline), "b", []string{"B1"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "inline table") {
		t.Errorf("BOM inline groups: err = %v, want inline table error", err)
	}
}

func TestEditReplaceQuotedKeysAndHeaders(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{
			name: "double-quoted serials key",
			in:   "[groups.lab]\n\"serials\" = [\"OLD\"]\n",
		},
		{
			name: "single-quoted serials key",
			in:   "[groups.lab]\n'serials' = [\"OLD\"]\n",
		},
		{
			name: "escaped basic-string serials key",
			in:   "[groups.lab]\n\"\\u0073erials\" = [\"OLD\"]\n",
		},
		{
			name: "double-quoted groups prefix in header",
			in:   "[\"groups\".lab]\nserials = [\"OLD\"]\n",
		},
		{
			name: "single-quoted groups prefix in header",
			in:   "['groups'.lab]\nserials = [\"OLD\"]\n",
		},
		{
			name: "quoted groups prefix and quoted serials key",
			in:   "[\"groups\".\"lab\"]\n\"serials\" = [\n  \"OLD1\",\n  \"OLD2\",\n]\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := Parse("g.toml", []byte(tc.in))
			if err != nil {
				t.Fatalf("Parse(before) error = %v", err)
			}
			if before.Groups["lab"].Line != 1 {
				t.Errorf("before lab.Line = %d, want 1", before.Groups["lab"].Line)
			}
			out, err := Edit("g.toml", []byte(tc.in), "lab", []string{"NEW1", "NEW2"}, nil, true)
			if err != nil {
				t.Fatalf("Edit() error = %v", err)
			}
			after, err := Parse("g.toml", out)
			if err != nil {
				t.Fatalf("Parse(after) error = %v\n%s", err, out)
			}
			if !slices.Equal(after.Groups["lab"].Serials, []string{"NEW1", "NEW2"}) {
				t.Errorf("lab serials = %q, want [NEW1 NEW2]\n%s", after.Groups["lab"].Serials, out)
			}
		})
	}

	// An escaped basic-string top-level inline groups table must still be rejected.
	escapedInline := "\"\\u0067roups\" = { a = { serials = [\"A1\"] } }\n"
	_, err := Edit("g.toml", []byte(escapedInline), "b", []string{"B1"}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "inline table") {
		t.Errorf("escaped inline groups: err = %v, want inline table error", err)
	}
}
