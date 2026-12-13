package adb

import (
	"errors"
	"strings"
	"testing"
	"unicode"
)

// The parsers in this package read text an attached device or the adb
// server produced. A device controls its model name, its mDNS instance name
// and its process names, so none of that input is trusted. These fuzz
// targets check that each parser never panics and that what it returns
// keeps the shape its callers rely on.

func FuzzParseDevices(f *testing.F) {
	for _, seed := range []string{
		"",
		"List of devices attached\n",
		"* daemon not running; starting now at tcp:5037\n* daemon started successfully\nList of devices attached\n",
		"List of devices attached\nemulator-5554          device product:sdk_gphone64_arm64 model:sdk_gphone64_arm64 device:emu64a transport_id:1\n",
		"List of devices attached\n192.168.1.20:37155 device product:husky model:Pixel_8_Pro device:husky transport_id:4\n",
		"List of devices attached\nR58M123ABC no permissions (user in plugdev group; are your udev rules wrong?); see [http://developer.android.com/tools/device.html]\n",
		"List of devices attached\nabc unauthorized usb:1-1 transport_id:2\nxyz offline\n",
		"serial device model: model::x transport_id:\r\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		devices := parseDevices(out)
		if len(devices) > strings.Count(out, "\n")+1 {
			t.Fatalf("%d devices from %d lines", len(devices), strings.Count(out, "\n")+1)
		}
		for _, d := range devices {
			// The serial is passed back to adb as `-s <serial>`: an empty one
			// or one with whitespace would address the wrong device.
			if d.Serial == "" || strings.ContainsFunc(d.Serial, unicode.IsSpace) {
				t.Fatalf("serial %q", d.Serial)
			}
			if d.State == "" {
				t.Fatalf("empty state for %q", d.Serial)
			}
			if d.Online() != (d.State == "device") {
				t.Fatalf("Online()=%v for state %q", d.Online(), d.State)
			}
			for _, v := range []string{d.Model, d.Product, d.Device, d.TransportID} {
				if strings.ContainsFunc(v, unicode.IsSpace) {
					t.Fatalf("field value %q contains whitespace", v)
				}
			}
		}
	})
}

func FuzzParseMDNSServices(f *testing.F) {
	for _, seed := range []string{
		"",
		"List of discovered mdns services\n",
		"List of discovered mdns services\nadb-39121FDJG004TC-vWgJpq\t_adb-tls-connect._tcp\t192.168.1.20:37155\n",
		"adb-X-y _adb-tls-pairing._tcp 10.0.0.2:41234\nbroken line\nname type noport\n",
		"a b [fe80::1]:5555\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		for _, s := range parseMDNSServices(out) {
			// Addr goes to `adb pair` / `adb connect` as host:port.
			if !strings.Contains(s.Addr, ":") {
				t.Fatalf("address %q has no port", s.Addr)
			}
			for _, v := range []string{s.Name, s.Type, s.Addr} {
				if v == "" || strings.ContainsFunc(v, unicode.IsSpace) {
					t.Fatalf("field %q", v)
				}
			}
			if s.Pairable() && s.Connectable() {
				t.Fatalf("%+v is both pairable and connectable", s)
			}
			_ = s.DeviceID()
		}
	})
}

func FuzzParseMDNSCheck(f *testing.F) {
	for _, seed := range []string{
		"",
		"mdns daemon version [Openscreen discovery 0.0.0]\n",
		"ERROR: mdns discovery disabled\n",
		"mdns daemon unavailable",
		"\n\n  \n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		version, err := parseMDNSCheck(out)
		if err != nil {
			if version != "" {
				t.Fatalf("version %q returned with error %v", version, err)
			}
			return
		}
		if version == "" {
			t.Fatalf("empty version without an error for %q", out)
		}
	})
}

func FuzzParseProcesses(f *testing.F) {
	for _, seed := range []string{
		"",
		"PID NAME\n1 init\n2 [kthreadd]\n1234 com.example.app:remote\n",
		"USER           PID  PPID     VSZ    RSS WCHAN            ADDR S NAME\nroot             1     0 10913212  9800 0                   0 S init\n",
		"WARNING: linker: unused DT entry\nPID NAME\n77 [kworker/u16:2-events unbound]\n",
		"PID NAME\n0 swapper\n-5 neg\nabc def\n",
		"NAME PID\nfoo 12\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		for pid, name := range parseProcesses(out) {
			if pid <= 0 {
				t.Fatalf("pid %d", pid)
			}
			if strings.TrimSpace(name) == "" {
				t.Fatalf("pid %d has an empty name", pid)
			}
		}
	})
}

// Older adb reports an install failure on stdout with exit status 0, so the
// output alone has to decide success. A false success here is a fleet
// install that claims every device got the build.
func FuzzInstallError(f *testing.F) {
	for _, seed := range []string{
		"",
		"Performing Streamed Install\nSuccess\n",
		"Performing Streamed Install\nFailure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]\n",
		"adb: failed to install app.apk: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]\n",
		"Error: unable to open file\n",
		"\n\n",
	} {
		f.Add(seed)
	}
	exitErr := errors.New("exit status 1")
	f.Fuzz(func(t *testing.T, output string) {
		reason := failureReason(output)
		err := installError(output, nil)
		if (err != nil) != (reason != "") {
			t.Fatalf("installError=%v but failureReason=%q", err, reason)
		}
		if err := installError(output, exitErr); err == nil {
			t.Fatal("a non-zero exit was reported as success")
		}
		_ = lastLine(output)
	})
}
