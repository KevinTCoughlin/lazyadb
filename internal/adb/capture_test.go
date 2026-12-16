package adb

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The testdata captures are real output from a Pixel 10 on Android 17,
// scrubbed: the serial is replaced by FAKE10SERIAL01 and the getprop listing
// is cut down to properties that identify nothing.

func readCapture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseDevicesPixel10(t *testing.T) {
	t.Parallel()
	got := parseDevices(readCapture(t, "devices-l-pixel10.txt"))
	want := Device{Serial: "FAKE10SERIAL01", State: "device", Model: "Pixel_10", Product: "frankel_beta", Device: "frankel", TransportID: "1"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("parseDevices = %+v, want [%+v]", got, want)
	}
	if !got[0].Online() || got[0].Label() != "Pixel 10" {
		t.Errorf("online %v, label %q", got[0].Online(), got[0].Label())
	}
}

func TestParseGetpropPixel10(t *testing.T) {
	t.Parallel()
	raw := readCapture(t, "getprop-pixel10.txt")
	props := parseGetprop(raw)
	if got, want := len(props), strings.Count(raw, "]: ["); got != want {
		t.Errorf("parsed %d properties, want %d", got, want)
	}
	for key, want := range map[string]string{
		"ro.product.model":                "Pixel 10",
		"ro.product.manufacturer":         "Google",
		"ro.serialno":                     "FAKE10SERIAL01",
		"ro.build.version.sdk":            "37",
		"ro.build.type":                   "user",
		"persist.sys.boot.reason":         "",
		"persist.sys.boot.reason.history": "reboot,ota,1796611259\nreboot,userrequested,ota_update,1796611243",
		"persist.device_config.memory_management_native_boot.MemoryGuardianKillSwitch__memory_guardian_kill_switch": "",
	} {
		if got, ok := props[key]; !ok || got != want {
			t.Errorf("%s = %q (present %v), want %q", key, got, ok, want)
		}
	}
}

// dumpsys output is indented, colon-separated, and goes through Shell
// whole, with or without a pty in between.
func TestShellDumpsysBatteryPixel10(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs(filepath.Join("testdata", "dumpsys-battery-pixel10.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := readCapture(t, "dumpsys-battery-pixel10.txt")
	c := shellADB(t)
	for _, serial := range []string{"v2", "pty"} {
		r, err := c.Shell(context.Background(), serial, "cat '"+path+"'", ShellOptions{})
		if err != nil || !r.Exited || r.ExitCode != 0 {
			t.Fatalf("%s: err %v, exited %v, code %d", serial, err, r.Exited, r.ExitCode)
		}
		if r.Stdout.Text != want {
			t.Errorf("%s: stdout differs from the capture:\n%q\nwant\n%q", serial, r.Stdout.Text, want)
		}
	}
}
