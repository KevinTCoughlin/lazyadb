package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// shellFleet writes a fake adb with three online devices that run commands
// with the host's sh (DEV set to the serial), one unauthorized device, and
// one wireless device whose connection drops.
func shellFleet(t *testing.T) *adb.Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\nR5CT30 device model:SM_S908B\nZY22 unauthorized\nemulator-5554 device model:sdk_gphone64\nemulator-5556 device model:sdk_gphone64\n10.0.0.9:5555 device model:Pixel_8\n'; exit 0 ;;
esac
case "$2" in
  R5CT30|emulator-*) DEV=$2 exec sh -c "$4" ;;
  10.0.0.9:5555) echo "error: closed" >&2; exit 1 ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return adb.New(path)
}

func TestRunShellText(t *testing.T) {
	var out, errOut bytes.Buffer
	// Flags stop at the command, so -c here is sh's, not ours. Use printf
	// rather than echo -n so macOS /bin/sh also omits the trailing newline.
	err := runShell(context.Background(), shellFleet(t), "", []string{"-timeout", "5s", "sh", "-c", `'printf "%s" "sdk $((34 + 1))"'`}, &out, &errOut)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	for _, want := range []string{
		"  10.0.0.9:5555  unreachable",
		"error: closed",
		"  ZY22           unreachable          unauthorized\n",
		"==> R5CT30, emulator-5554, emulator-5556 (exit 0) <==\n",
		"sdk 35\n[no newline at end of output]\n",
		"3 ok, 0 failed, 2 unreachable (5 devices, ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
	// The dropped device printed nothing but adb's error, which its table
	// line already carries.
	if strings.Contains(out.String(), "==> 10.0.0.9") {
		t.Errorf("a block for adb's own error:\n%s", out.String())
	}
}

// A device where the command fails makes the run fail; the report still
// says which device and why.
func TestRunShellFailsWhenTheCommandFails(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), shellFleet(t), "", []string{`echo "$DEV" | grep -q 5556 && { echo no such file >&2; exit 2; }; echo fine`}, &out, &errOut)
	if err == nil || err.Error() != "the command did not succeed on 1 of 5 devices" {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"==> R5CT30, emulator-5554 (exit 0) <==\nfine\n",
		"==> emulator-5556 (exit 2) <==\n[stderr]\nno such file\n",
		"2 ok, 1 failed, 2 unreachable",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
}

func TestRunShellSerialsAndJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	args := []string{"-json", "-s", "emulator-5556,missing", "-s", "R5CT30", "-max-output", "4", "echo", "'quoted words'"}
	if err := runShell(context.Background(), shellFleet(t), "", args, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	var report struct {
		Command string
		Summary struct{ OK, Unreachable int }
		Devices []struct {
			Serial, State, Outcome string
			Stdout                 *struct {
				Text      string
				Bytes     int
				Truncated bool
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if report.Command != "echo 'quoted words'" || report.Summary.OK != 2 || report.Summary.Unreachable != 1 {
		t.Errorf("report = %+v", report)
	}
	var got []string
	for _, d := range report.Devices {
		got = append(got, d.Serial+"="+d.Outcome)
	}
	if strings.Join(got, " ") != "R5CT30=ok emulator-5556=ok missing=unreachable" {
		t.Errorf("devices = %v", got)
	}
	if s := report.Devices[0].Stdout; s == nil || s.Text != "quot" || s.Bytes != len("quoted words\n") || !s.Truncated {
		t.Errorf("truncated stdout = %+v", s)
	}
}

func TestRunShellFailsWhenNothingIsReached(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runShell(context.Background(), shellFleet(t), "", []string{"-s", "ZY22", "echo hi"}, &out, &errOut)
	if err == nil || err.Error() != "no device could be reached" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out.String(), "ZY22  unreachable") {
		t.Errorf("the report should still say why:\n%s", out.String())
	}
}

func TestRunShellUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"-nope", "x"}, {"-max-output", "0", "x"}, {"-json"}} {
		var out, errOut bytes.Buffer
		if err := runShell(context.Background(), shellFleet(t), "", args, &out, &errOut); err != errUsage {
			t.Errorf("runShell(%q) = %v, want errUsage", args, err)
		}
		if errOut.Len() == 0 {
			t.Errorf("runShell(%q) explained nothing", args)
		}
	}
}
