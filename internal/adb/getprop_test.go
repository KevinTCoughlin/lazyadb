package adb

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseGetprop(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want map[string]string
	}{
		{
			name: "plain",
			out:  "[ro.build.version.sdk]: [36]\n[ro.product.cpu.abi]: [arm64-v8a]\n",
			want: map[string]string{"ro.build.version.sdk": "36", "ro.product.cpu.abi": "arm64-v8a"},
		},
		{
			name: "empty value",
			out:  "[nfc.fw.dfl]: []\n[ro.debuggable]: [0]\n",
			want: map[string]string{"nfc.fw.dfl": "", "ro.debuggable": "0"},
		},
		{
			name: "brackets inside a value",
			out:  "[vendor.gnss.psds]: [[42F3,Mon Dec 14 13:30:17 2026]]\n[x.y]: [a]: [b]\n",
			want: map[string]string{"vendor.gnss.psds": "[42F3,Mon Dec 14 13:30:17 2026]", "x.y": "a]: [b"},
		},
		{
			name: "multi-line value",
			out: "[persist.sys.boot.reason.history]: [reboot,device_locked_3days,1796922313\n" +
				"reboot,device_locked_3days,1796574980]\n" +
				"[ro.build.version.sdk]: [36]\n",
			want: map[string]string{
				"persist.sys.boot.reason.history": "reboot,device_locked_3days,1796922313\nreboot,device_locked_3days,1796574980",
				"ro.build.version.sdk":            "36",
			},
		},
		{
			name: "value that is only line breaks",
			out:  "[a.b]: [\n\n]\n",
			want: map[string]string{"a.b": "\n\n"},
		},
		{
			name: "CRLF and CRCRLF from a pty",
			out:  "[ro.build.version.sdk]: [19]\r\n[ro.product.model]: [Nexus 5]\r\r\n[multi.line]: [one\r\ntwo]\r\n",
			want: map[string]string{"ro.build.version.sdk": "19", "ro.product.model": "Nexus 5", "multi.line": "one\ntwo"},
		},
		{
			name: "noise and malformed lines are skipped",
			out: "WARNING: linker: unused DT entry\n" +
				"[bad name]: [x]\n" +
				"[]: [x]\n" +
				"[no.separator] [x]\n" +
				"[ok]: [yes]\n",
			want: map[string]string{"ok": "yes"},
		},
		{
			name: "a value interrupted by a new property is dropped",
			out:  "[cut.short]: [half\n[ro.build.version.sdk]: [36]\n",
			want: map[string]string{"ro.build.version.sdk": "36"},
		},
		{
			name: "output that ends inside a value drops that value",
			out:  "[ro.build.version.sdk]: [36]\n[ro.build.fingerprint]: [google/husky/hu",
			want: map[string]string{"ro.build.version.sdk": "36"},
		},
		{
			name: "last value wins",
			out:  "[a]: [1]\n[a]: [2]\n",
			want: map[string]string{"a": "2"},
		},
		{name: "empty", out: "", want: map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseGetprop(tt.out); !maps.Equal(got, tt.want) {
				t.Errorf("parseGetprop() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The testdata dump is a slice of a real device's getprop, including its
// multi-line, bracketed, and empty values.
func TestParseGetpropRealDump(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "getprop-sm-a166u1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	props := parseGetprop(string(raw))
	if got, want := len(props), strings.Count(string(raw), "]: ["); got != want {
		t.Errorf("parsed %d properties, want %d", got, want)
	}
	for key, want := range map[string]string{
		"ro.build.version.sdk":            "36",
		"ro.product.cpu.abilist":          "arm64-v8a,armeabi-v7a,armeabi",
		"ro.build.fingerprint":            "samsung/a16xue/a16x:16/BP4A.251205.006/A166U1UESADZI2:user/release-keys",
		"vendor.gnss.psds":                "[42F3,Mon Dec 14 13:30:17 2026]",
		"persist.sys.boot.reason.history": "reboot,device_locked_3days,1796922313\nreboot,device_locked_3days,1796574980",
		"nfc.fw.dfl":                      "",
	} {
		if got, ok := props[key]; !ok || got != want {
			t.Errorf("%s = %q (present %v), want %q", key, got, ok, want)
		}
	}
}

// getpropADB writes a fake adb whose `shell getprop` runs body.
func getpropADB(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	bin := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestGetprop(t *testing.T) {
	bin := getpropADB(t, `printf '[ro.product.model]: [\033]52;c;evil\007Pixel]\r\n[ro.build.version.sdk]: [35]\r\n'`)
	got, err := New(bin).Getprop(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	// The escape sequence in the value must not reach the terminal.
	want := map[string]string{"ro.product.model": "␛]52;c;evil␇Pixel", "ro.build.version.sdk": "35"}
	if !maps.Equal(got, want) {
		t.Errorf("Getprop() = %q, want %q", got, want)
	}
}

func TestGetpropFailures(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"adb exits non-zero", `echo "error: device offline" >&2; exit 1`, "device offline"},
		{"old adb exits 0 after an error", `echo "error: device unauthorized."`, "device unauthorized"},
		{"nothing at all", `exit 0`, "no properties listed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := New(getpropADB(t, tt.body)).Getprop(context.Background(), "a")
			if err == nil {
				t.Fatalf("Getprop() = %v, nil; want an error", got)
			}
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "adb -s a") {
				t.Errorf("error %q does not name the device and mention %q", err, tt.want)
			}
		})
	}
}
