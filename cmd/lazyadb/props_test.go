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

// fleetADB writes a fake adb with two readable devices and one unauthorized.
func fleetADB(t *testing.T) *adb.Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\nR5CT30 device model:SM_S908B transport_id:3\nZY22 unauthorized transport_id:4\nemulator-5554 device model:sdk_gphone64 transport_id:5\n' ;;
  "-s R5CT30 shell getprop") printf '[ro.build.version.sdk]: [34]\n[ro.product.cpu.abi]: [arm64-v8a]\n[ro.debuggable]: [0]\n' ;;
  "-s emulator-5554 shell getprop") printf '[ro.build.version.sdk]: [35]\n[ro.product.cpu.abi]: [arm64-v8a]\n[ro.debuggable]: [1]\n' ;;
  *) echo "error: device not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return adb.New(path)
}

func TestRunPropsText(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runProps(context.Background(), fleetADB(t), "", nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"2 of 3 devices read",
		"ZY22           not read: unauthorized",
		"* ro.build.version.sdk\n    R5CT30         34\n    emulator-5554  35\n",
		"  ro.product.cpu.abi  arm64-v8a  (all)",
		"* ro.debuggable",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
}

// Serials select devices, flags may follow them, and a serial adb does not
// list is reported rather than dropped.
func TestRunPropsSerialsAndJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	args := []string{"emulator-5554", "missing", "-json", "-prefix", "ro.build.,ro.debug", "-all"}
	if err := runProps(context.Background(), fleetADB(t), "", args, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	var report struct {
		Devices []struct {
			Serial, State, Error string
		}
		Properties []struct {
			Name   string
			Values map[string]string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(report.Devices) != 2 || report.Devices[0].Serial != "emulator-5554" || report.Devices[1].State != "not attached" {
		t.Errorf("devices = %+v", report.Devices)
	}
	var props []string
	for _, p := range report.Properties {
		props = append(props, p.Name+"="+p.Values["emulator-5554"])
	}
	if got, want := strings.Join(props, " "), "ro.build.version.sdk=35 ro.debuggable=1"; got != want {
		t.Errorf("properties = %q, want %q", got, want)
	}
}

func TestRunPropsFailsWhenNothingIsRead(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runProps(context.Background(), fleetADB(t), "", []string{"ZY22"}, &out, &errOut)
	if err == nil {
		t.Fatal("runProps succeeded with no device read")
	}
	if !strings.Contains(out.String(), "not read: unauthorized") {
		t.Errorf("the report should still say why:\n%s", out.String())
	}
}

func TestRunPropsBadFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runProps(context.Background(), fleetADB(t), "", []string{"-nope"}, &out, &errOut); err != errUsage {
		t.Errorf("err = %v, want errUsage", err)
	}
	if !strings.Contains(errOut.String(), "usage: lazyadb") {
		t.Errorf("no usage printed:\n%s", errOut.String())
	}
}

// Arguments after "--" are positional serials, even when they look like flags,
// while "--" passed as a flag's value does not end flag parsing.
func TestRunPropsDoubleDashTerminator(t *testing.T) {
	var out, errOut bytes.Buffer
	args := []string{"-json", "--", "emulator-5554", "-nope"}
	if err := runProps(context.Background(), fleetADB(t), "", args, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	var report struct {
		Devices []struct {
			Serial, State string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(report.Devices) != 2 || report.Devices[0].Serial != "-nope" || report.Devices[0].State != "not attached" || report.Devices[1].Serial != "emulator-5554" {
		t.Errorf("devices = %+v", report.Devices)
	}

	// "--" as the value of -s must not stop later flags from being parsed.
	out.Reset()
	errOut.Reset()
	if err := runProps(context.Background(), fleetADB(t), "", []string{"-s", "--", "emulator-5554", "-json"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	report.Devices = nil
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("expected JSON output when -json follows -s --: %v\n%s", err, out.String())
	}
	if len(report.Devices) != 2 || report.Devices[0].Serial != "--" || report.Devices[1].Serial != "emulator-5554" {
		t.Errorf("devices = %+v", report.Devices)
	}
}

func TestRunPropsRejectsEmptyPrefix(t *testing.T) {
	for _, value := range []string{"", "   ", ",", " , "} {
		var out, errOut bytes.Buffer
		err := runProps(context.Background(), fleetADB(t), "", []string{"-prefix", value}, &out, &errOut)
		if err != errUsage {
			t.Errorf("-prefix %q: err = %v, want errUsage", value, err)
		}
		if !strings.Contains(errOut.String(), "expected at least one prefix") {
			t.Errorf("-prefix %q: stderr = %q, want mention of empty prefix", value, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("-prefix %q: unexpected stdout:\n%s", value, out.String())
		}
	}
}
