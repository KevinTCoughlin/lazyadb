//go:build unix

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// runArgs runs lazyadb in process with args and no input, returning what
// it printed.
func runArgs(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = run(args, io.NopCloser(strings.NewReader("")), nopWriteCloser{&out}, &errOut)
	return out.String(), errOut.String(), err
}

// trapADB is an adb that records every call to the returned file and
// answers start-server and an empty device list, enough to open the TUI.
func trapADB(t *testing.T) (path, calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> '` + calls + `'
case "$1" in
  devices) printf 'List of devices attached\n' ;;
esac
exit 0
`
	path = filepath.Join(dir, "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, calls
}

func TestRunVersionAndHelp(t *testing.T) {
	out, _, err := runArgs(t, "-version")
	if err != nil || !strings.HasPrefix(out, "lazyadb ") {
		t.Errorf("-version: out=%q err=%v", out, err)
	}
	for _, help := range []string{"-h", "-help"} {
		out, errOut, err := runArgs(t, help)
		if err != nil || out != "" {
			t.Errorf("%s: err=%v stdout=%q", help, err, out)
		}
		for _, want := range []string{"usage: lazyadb [flags]", "-adb", "-poll", "-groups-file"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("%s: usage lacks %q:\n%s", help, want, errOut)
			}
		}
	}
}

// A bad flag or flag value is a usage error: the flag package explains it
// with the usage text, and run returns errUsage so main exits 2 without
// printing it a second time. Nothing runs adb.
func TestRunRejectsBadFlags(t *testing.T) {
	adbPath, calls := trapADB(t)
	for _, args := range [][]string{
		{"-poll", "soon"},
		{"-buffer", "lots"},
		{"-jobs", "-"},
		{"-reinstall=maybe"},
		{"-mouse=2"},
		{"-no-such-flag"},
		{"-adb"}, // missing its value
	} {
		_, errOut, err := runArgs(t, append([]string{"-adb", adbPath}, args...)...)
		if !errors.Is(err, errUsage) {
			t.Errorf("%q: err = %v, want errUsage", args, err)
		}
		if !strings.Contains(errOut, "usage: lazyadb") {
			t.Errorf("%q: no usage on stderr:\n%s", args, errOut)
		}
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("a usage error ran adb")
	}
}

func TestRunUnknownCommand(t *testing.T) {
	adbPath, calls := trapADB(t)
	_, errOut, err := runArgs(t, "-adb", adbPath, "-groups-file", filepath.Join(t.TempDir(), "g.toml"), "frobnicate")
	if err == nil || !strings.Contains(err.Error(), `unknown command "frobnicate"`) {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(errOut, "usage: lazyadb") {
		t.Errorf("no usage on stderr:\n%s", errOut)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("an unknown command ran adb")
	}
}

// Without adb the TUI does not start, and the error says what to do.
func TestRunWithoutADB(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-adb-here")
	_, _, err := runArgs(t, "-adb", missing)
	if err == nil || !strings.Contains(err.Error(), "adb not found") || !strings.Contains(err.Error(), "pass -adb") {
		t.Errorf("err = %v", err)
	}

	// An adb that is there but cannot start its server.
	broken := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\necho 'cannot bind to 5037' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err = runArgs(t, "-adb", broken)
	if err == nil || !strings.Contains(err.Error(), "start-server") || !strings.Contains(err.Error(), "cannot bind") {
		t.Errorf("err = %v", err)
	}
}

// Each subcommand is dispatched with the arguments after its name, and the
// groups file defaults to the user config dir.
func TestRunDispatchesSubcommands(t *testing.T) {
	adbPath, calls := trapADB(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	out, _, err := runArgs(t, "-adb", adbPath, "groups", "list")
	if err != nil || !strings.Contains(out, "no groups") {
		t.Errorf("groups list: out=%q err=%v", out, err)
	}
	_, _, err = runArgs(t, "-adb", adbPath, "props", "-no-such-flag")
	if err == nil {
		t.Error("props -no-such-flag succeeded")
	}
	_, _, err = runArgs(t, "-adb", adbPath, "shell")
	if err == nil {
		t.Error("shell without a command succeeded")
	}
	_, _, err = runArgs(t, "-adb", adbPath, "mcp", "-no-such-flag")
	if err == nil {
		t.Error("mcp -no-such-flag succeeded")
	}
	if raw, _ := os.ReadFile(calls); strings.Contains(string(raw), "shell") {
		t.Errorf("adb calls:\n%s", raw)
	}
}

// The TUI starts over a working adb, reports a broken known-devices file on
// stderr without refusing to start, and quits on q.
func TestRunOpensAndQuitsTheTUI(t *testing.T) {
	adbPath, calls := trapADB(t)
	knownPath := filepath.Join(t.TempDir(), "known.json")
	if err := os.WriteFile(knownPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	// The groups file is read off the UI goroutine; give it one of the
	// test's own rather than the user's.
	groupsPath := filepath.Join(t.TempDir(), "groups.toml")
	err := run([]string{"-adb", adbPath, "-known", knownPath, "-groups-file", groupsPath, "-mouse", "-poll", "1h"},
		io.NopCloser(strings.NewReader("")), nopWriteCloser{&out}, &errOut,
		tea.WithInput(strings.NewReader("q")), tea.WithOutput(io.Discard))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(errOut.String(), "parse "+knownPath) {
		t.Errorf("stderr = %q, want the broken known file reported", errOut.String())
	}
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), "start-server") {
		t.Errorf("adb calls:\n%s", raw)
	}
}

func TestLoadKnown(t *testing.T) {
	// An explicit path is used as given.
	path := filepath.Join(t.TempDir(), "k.json")
	if store, err := loadKnown(path); err != nil || store == nil {
		t.Fatalf("loadKnown(%q) = %v, %v", path, store, err)
	}

	// The default lives in the user config dir. Override HOME as well so
	// macOS (where os.UserConfigDir ignores XDG_CONFIG_HOME) stays inside
	// the test's temp directory instead of touching the real home directory.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	store, err := loadKnown("")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Forget("x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config, "lazyadb", "known.json")); err != nil {
		t.Errorf("default store not under user config dir %s: %v", config, err)
	}

	// With no config dir at all the store lives in memory.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	store, err = loadKnown("")
	if err != nil || store == nil {
		t.Fatalf("no config dir: %v, %v", store, err)
	}
	if err := store.Forget("x"); err != nil {
		t.Errorf("an in-memory store failed to save: %v", err)
	}
}

func TestBuildInfoFrom(t *testing.T) {
	v, c, d := buildInfoFrom(nil)
	if v != version || c != commit || d != date {
		t.Errorf("no build info: %q %q %q", v, c, d)
	}

	info := &debug.BuildInfo{
		Main: {Version: "v0.4.0"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abc123"},
			{Key: "vcs.time", Value: "2026-12-15T00:00:00Z"},
			{Key: "vcs.modified", Value: "false"},
		},
	}
	if v, c, d := buildInfoFrom(info); v != "v0.4.0" || c != "abc123" || d != "2026-12-15T00:00:00Z" {
		t.Errorf("go install build: %q %q %q", v, c, d)
	}

	// A local build has no module version, and the release ldflags win.
	info.Main.Version = "(devel)"
	if v, _, _ := buildInfoFrom(info); v != version {
		t.Errorf("devel build: version %q", v)
	}
	saved := [3]string{version, commit, date}
	t.Cleanup(func() { version, commit, date = saved[0], saved[1], saved[2] })
	version, commit, date = "1.2.3", "deadbeef", "yesterday"
	if v, c, d := buildInfoFrom(info); v != "1.2.3" || c != "deadbeef" || d != "yesterday" {
		t.Errorf("release build: %q %q %q", v, c, d)
	}
}

// main exits 2 on a usage error, without repeating it, and 1 on any other.
func TestMainExitCodes(t *testing.T) {
	adbPath, _ := trapADB(t)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"-poll", "soon"}, 2, "invalid value"},
		{[]string{"-adb", filepath.Join(t.TempDir(), "none")}, 1, "lazyadb: adb not found"},
		{[]string{"-adb", adbPath, "-groups-file", filepath.Join(t.TempDir(), "g.toml"), "frobnicate"}, 1, `lazyadb: unknown command "frobnicate"`},
	} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), mainArgsEnv+"="+strings.Join(tc.args, "\x1f"))
		var errOut bytes.Buffer
		cmd.Stderr = &errOut
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != tc.code {
			t.Errorf("%q: %v, want exit %d", tc.args, err, tc.code)
		}
		if !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("%q: stderr %q lacks %q", tc.args, errOut.String(), tc.want)
		}
		if tc.code == 2 && strings.Contains(errOut.String(), "lazyadb: usage") {
			t.Errorf("%q: usage error printed twice:\n%s", tc.args, errOut.String())
		}
	}
}
