package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
)

func TestSelectionFlagsRejectEmptyLists(t *testing.T) {
	for _, tc := range []struct{ option, value string }{
		{"-s", ""},
		{"-g", ",,"},
		{"-group", " , "},
	} {
		t.Run(tc.option, func(t *testing.T) {
			fs := flag.NewFlagSet("selection", flag.ContinueOnError)
			var diagnostics bytes.Buffer
			fs.SetOutput(&diagnostics)
			var sel selectFlags
			sel.addFlags(fs, "select")
			if err := fs.Parse([]string{tc.option, tc.value}); err == nil {
				t.Fatalf("%s %q was accepted and would select the whole fleet", tc.option, tc.value)
			}
		})
	}
}

// groupsFleet writes a fake adb: a Samsung on USB, an unauthorized device,
// an emulator, and a Pixel on wifi whose ro.serialno is 3A2B1C. getprop
// answers per device; any other shell command runs on the host's sh with
// DEV set to the serial. Every call is logged to the returned file.
func groupsFleet(t *testing.T) (*adb.Client, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> '` + log + `'
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\nR5CT30 device model:SM_A166U1\nZY22 unauthorized\nemulator-5554 device model:sdk_gphone64\n10.0.0.9:41234 device model:Pixel_8\n'; exit 0 ;;
  "-s R5CT30 shell getprop") printf '[ro.product.manufacturer]: [samsung]\n[ro.product.model]: [SM-A166U1]\n[ro.serialno]: [R5CT30]\n' ; exit 0 ;;
  "-s emulator-5554 shell getprop") printf '[ro.product.manufacturer]: [Google]\n[ro.product.model]: [sdk_gphone64]\n[ro.serialno]: [EMULATOR35X1]\n' ; exit 0 ;;
  "-s 10.0.0.9:41234 shell getprop") printf '[ro.product.manufacturer]: [Google]\n[ro.product.model]: [Pixel 8]\n[ro.serialno]: [3A2B1C]\n' ; exit 0 ;;
esac
case "$2" in
  R5CT30|emulator-*|10.0.0.9:41234) DEV=$2 exec sh -c "$4" ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(dir, "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return adb.New(path), log
}

const groupsFile = `# test fleet
[groups.lab]
description = "the hub"
serials = ["R5CT30", "3A2B1C", "GONE1"]

[groups.emus]
match = ["transport=emulator"]

[groups.samsungs]
match = ["manufacturer=samsung"]

[groups.empty]
`

func writeGroupsFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lazyadb", "groups.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunGroupsList(t *testing.T) {
	client, _ := groupsFleet(t)
	path := writeGroupsFile(t, groupsFile)
	var out, errOut bytes.Buffer
	if err := runGroups(context.Background(), client, path, nil, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	want := "groups in " + path + `

empty  empty: no serials and no match rules

emus  1 device
  match transport=emulator
  emulator-5554   device        sdk_gphone64          by transport=emulator

lab  2 of 3 attached  (the hub)
  R5CT30          device        SM_A166U1
  10.0.0.9:41234  device        Pixel_8               via ro.serialno 3A2B1C
  GONE1           not attached

samsungs  1 device
  match manufacturer=samsung
  R5CT30          device        SM_A166U1             by manufacturer=samsung
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr: %s", errOut.String())
	}
}

func TestRunGroupsListWithoutAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups.toml")
	var out, errOut bytes.Buffer
	// No adb is needed to say there is nothing to list.
	if err := runGroups(context.Background(), adb.New("/nonexistent/adb"), path, []string{"list"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no groups yet: create "+path+" with lazyadb groups save") {
		t.Errorf("out = %q", out.String())
	}
}

func TestShellOnGroups(t *testing.T) {
	client, _ := groupsFleet(t)
	path := writeGroupsFile(t, groupsFile)
	var out, errOut bytes.Buffer
	// lab and samsungs share R5CT30, which still runs once; -s adds one.
	err := runShell(context.Background(), client, path, []string{"-g", "lab", "--group", "samsungs", "-s", "emulator-5554", "echo $DEV"}, &out, &errOut)
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), errOut.String())
	}
	for _, want := range []string{
		"  10.0.0.9:41234  exit 0",
		"  GONE1           unreachable          not attached\n",
		"==> R5CT30 (exit 0) <==\nR5CT30\n",
		"==> emulator-5554 (exit 0) <==\nemulator-5554\n",
		"3 ok, 0 failed, 1 unreachable (4 devices, ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "ZY22") {
		t.Errorf("a device outside the groups ran:\n%s", out.String())
	}
}

func TestPropsOnGroup(t *testing.T) {
	client, _ := groupsFleet(t)
	path := writeGroupsFile(t, groupsFile)
	var out, errOut bytes.Buffer
	if err := runProps(context.Background(), client, path, []string{"-g", "emus,samsungs"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "2 of 2 devices read\n  R5CT30         SM_A166U1\n  emulator-5554  sdk_gphone64\n") {
		t.Errorf("got:\n%s", out.String())
	}
}

// A transport rule and attached serials need no getprop at all.
func TestGroupsReadPropsOnlyWhenNeeded(t *testing.T) {
	client, log := groupsFleet(t)
	path := writeGroupsFile(t, "[groups.a]\nserials = [\"R5CT30\"]\nmatch = [\"transport=emulator\"]\n")
	var out, errOut bytes.Buffer
	if err := runShell(context.Background(), client, path, []string{"-g", "a", "true"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "getprop") {
		t.Errorf("getprop was read:\n%s", calls)
	}
	if !strings.Contains(out.String(), "2 ok, 0 failed, 0 unreachable") {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestGroupSelectionErrors(t *testing.T) {
	client, log := groupsFleet(t)
	good := writeGroupsFile(t, groupsFile)
	bad := writeGroupsFile(t, "[groups.a]\nserials = [\"x\"]\n\n[groups.b]\nmatch = [\"modle=x\"]\n")
	missing := filepath.Join(t.TempDir(), "groups.toml")
	for _, tc := range []struct {
		path string
		args []string
		want string
	}{
		{good, []string{"-g", "nope", "true"}, `unknown group "nope" (groups in ` + good + `: empty, emus, lab, samsungs)`},
		{bad, []string{"-g", "a", "true"}, bad + `:5: groups.b.match: rule "modle=x": unknown key "modle"`},
		{missing, []string{"-g", "a", "true"}, "no groups file at " + missing + " yet (create one with: lazyadb groups save NAME SERIAL...)"},
		{good, []string{"-g", "empty", "true"}, "the groups selected no devices"},
		{"", []string{"-g", "a", "true"}, "pass -groups-file"},
	} {
		var out, errOut bytes.Buffer
		err := runShell(context.Background(), client, tc.path, tc.args, &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want %q", tc.args, err, tc.want)
		}
	}
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "shell true") {
		t.Errorf("a command ran despite a bad selection:\n%s", calls)
	}
	if data, _ := os.ReadFile(bad); !strings.Contains(string(data), "modle=x") {
		t.Errorf("the malformed file was changed")
	}

	var out, errOut bytes.Buffer
	_ = runShell(context.Background(), client, good, []string{"-g", "empty", "true"}, &out, &errOut)
	if !strings.Contains(errOut.String(), `group "empty" is empty`) {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestRunGroupsSave(t *testing.T) {
	client, _ := groupsFleet(t)
	path := filepath.Join(t.TempDir(), "cfg", "lazyadb", "groups.toml")
	var out, errOut bytes.Buffer
	// The wifi device is saved by its ro.serialno; flags may follow names.
	err := runGroups(context.Background(), client, path, []string{"save", "desk", "R5CT30,10.0.0.9:41234", "OFFLINE9"}, &out, &errOut)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if out.String() != "saved group desk (3 serials) to "+path+"\n" {
		t.Errorf("out = %q", out.String())
	}
	if !strings.Contains(errOut.String(), "saving 10.0.0.9:41234 as its ro.serialno 3A2B1C") {
		t.Errorf("stderr = %q", errOut.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(data), "\n[groups.desk]\n# 3A2B1C was attached as 10.0.0.9:41234\nserials = [\"R5CT30\", \"3A2B1C\", \"OFFLINE9\"]\n") {
		t.Errorf("file:\n%s", data)
	}

	// Saving over it needs -replace, which keeps the rest of the file.
	errOut.Reset()
	if err := runGroups(context.Background(), client, path, []string{"save", "desk", "R5CT30"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "-replace") {
		t.Errorf("save over an existing group: %v", err)
	}
	if err := runGroups(context.Background(), client, path, []string{"save", "desk", "emulator-5554", "-replace"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), "# lazyadb device groups") || !strings.HasSuffix(string(after), "[groups.desk]\nserials = [\"emulator-5554\"]\n") {
		t.Errorf("after -replace:\n%s", after)
	}

	// The group resolves the wifi device by ro.serialno.
	out.Reset()
	if err := runGroups(context.Background(), client, path, nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "desk  1 device") {
		t.Errorf("list:\n%s", out.String())
	}
}

// A wifi address that is not attached cannot be swapped for its
// ro.serialno; it is saved as given, with a warning.
func TestRunGroupsSaveDetachedWifi(t *testing.T) {
	client, _ := groupsFleet(t)
	path := filepath.Join(t.TempDir(), "groups.toml")
	var out, errOut bytes.Buffer
	if err := runGroups(context.Background(), client, path, []string{"save", "w", "10.0.0.7:5555"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "10.0.0.7:5555 is a wifi address") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `serials = ["10.0.0.7:5555"]`) {
		t.Errorf("file:\n%s", data)
	}
}

func TestRunGroupsUsageErrors(t *testing.T) {
	client, _ := groupsFleet(t)
	path := filepath.Join(t.TempDir(), "groups.toml")
	for _, args := range [][]string{
		{"save"},
		{"save", "only-a-name"},
		{"frobnicate"},
		{"save", "-nope", "a", "b"},
	} {
		var out, errOut bytes.Buffer
		if err := runGroups(context.Background(), client, path, args, &out, &errOut); err != errUsage {
			t.Errorf("%q: err = %v, want errUsage", args, err)
		}
	}
	var out, errOut bytes.Buffer
	if err := runGroups(context.Background(), client, path, []string{"save", "a b", "x"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "group name") {
		t.Errorf("bad name: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a failed save created the file")
	}
}

// "--" stops flag parsing for the remaining words in `groups save`, so a
// group name or serial starting with "-" is not parsed as a flag.
func TestRunGroupsSaveDoubleDashTerminator(t *testing.T) {
	client, _ := groupsFleet(t)
	path := filepath.Join(t.TempDir(), "groups.toml")
	var out, errOut bytes.Buffer

	if err := runGroups(context.Background(), client, path, []string{"save", "--", "-dashgroup", "-ser1"}, &out, &errOut); err != nil {
		t.Fatalf("save -- -dashgroup -ser1: %v\n%s", err, errOut.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[groups.-dashgroup]\nserials = [\"-ser1\"]\n") {
		t.Errorf("file:\n%s", data)
	}

	// "-replace" after "--" is a serial, not the -replace flag.
	out.Reset()
	errOut.Reset()
	if err := runGroups(context.Background(), client, path, []string{"save", "--", "lab", "-replace"}, &out, &errOut); err != nil {
		t.Fatalf("save -- lab -replace: %v\n%s", err, errOut.String())
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[groups.lab]\nserials = [\"-replace\"]\n") {
		t.Errorf("file:\n%s", data)
	}
}

func TestRunGroupsSaveDuplicateWifiPreservesOnlineEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\n10.0.0.9:41234 device model:Pixel_8\n10.0.0.9:41234 offline\n'; exit 0 ;;
  "-s 10.0.0.9:41234 shell getprop") printf '[ro.serialno]: [3A2B1C]\n'; exit 0 ;;
esac
exit 1
`
	bin := filepath.Join(dir, "adb")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "groups.toml")
	var out, errOut bytes.Buffer
	if err := runGroups(context.Background(), adb.New(bin), path, []string{"save", "wifi", "10.0.0.9:41234"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `serials = ["3A2B1C"]`) {
		t.Fatalf("expected ro.serialno 3A2B1C for online duplicate wifi serial, got:\n%s", data)
	}
}

func TestWriteGroupsSanitizesMemberReason(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	resolved := []groups.Resolution{{
		Group: groups.Group{
			Name:  "lab",
			Rules: []groups.Rule{{Terms: []groups.Term{{Key: "ro.product.model", Value: "Pixel\u009b2J"}}}},
		},
		Members: []groups.Member{{
			Device: adb.Device{Serial: "10.0.0.9:41234", State: "device", Model: "Pixel_8"},
			Why:    groups.SerialNoProp + " \x1b]52;c;YQ==\x07",
		}},
	}}
	if err := writeGroups(&out, "/tmp/groups.toml", resolved); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, r := range got {
		if r != '\n' && unicode.IsControl(r) {
			t.Fatalf("writeGroups emitted raw control rune %U in output:\n%q", r, got)
		}
	}
}
