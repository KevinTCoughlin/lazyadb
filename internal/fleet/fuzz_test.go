package fleet

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every logcat line is device-controlled text: any app can log anything,
// including lines shaped to look like another tag or another process. These
// targets check that parsing never panics and never invents data.

func FuzzParseLine(f *testing.F) {
	for _, seed := range []string{
		"",
		"I",
		"I/",
		"I/ActivityManager( 1234): Start proc 30505:com.example/u0a1 for activity",
		"E/AndroidRuntime(30505): FATAL EXCEPTION: main",
		"W/Tag(with)(parens)(  99): msg",
		"D/NoPid: message",
		"X/Bad( 1): not a level",
		"I/Tag(-5): negative pid",
		"I/Tag(99999999999999999999): overflow",
		"--------- beginning of main",
		"\tat com.example.Foo.bar(Foo.java:42)",
		"I/pixelstats: MmMetrics( 5176): kernel: old PSI sysfs node.",
		"I/a: b: c(x): d( 7): e",
		"D/AOC     ( 1293): ",
		"I/Tag: (0): x(1): ",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		line := parseLine("serial", raw)
		if line.Serial != "serial" {
			t.Fatalf("serial %q", line.Serial)
		}
		if line.PID < 0 {
			t.Fatalf("pid %d", line.PID)
		}
		if line.Level == 0 {
			// Unparsed lines are kept verbatim, never truncated.
			if line.Text != raw || line.Tag != "" || line.PID != 0 {
				t.Fatalf("unparsed %q became %+v", raw, line)
			}
			return
		}
		if !strings.ContainsRune("VDIWEF", rune(line.Level)) {
			t.Fatalf("level %q", line.Level)
		}
		if !strings.HasSuffix(raw, line.Text) {
			t.Fatalf("text %q is not the tail of %q", line.Text, raw)
		}
		if line.Tag != strings.TrimSpace(line.Tag) {
			t.Fatalf("tag %q is not trimmed", line.Tag)
		}
		if line.Proc != "" {
			t.Fatalf("parseLine set Proc %q; only the proc table may", line.Proc)
		}
	})
}

func FuzzParseStartProc(f *testing.F) {
	for _, seed := range []string{
		"",
		"Start proc 30505:com.android.providers.calendar/u0a110 for content provider {x}",
		"Start proc 30954:com.example.app:remote/u0a211 for broadcast {y}",
		"Start proc com.example.app for activity com.example.app/.Main: pid=3121 uid=10057",
		"Start proc 0:com.example.app/u0a1 for activity",
		"Start proc 99999999999999999999:a/b",
		"Start proc x for y: pid=00000000000000000000001",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		pid, name, ok := parseStartProc(text)
		if !ok {
			return
		}
		if pid <= 0 {
			t.Fatalf("ok with pid %d", pid)
		}
		if name == "" || strings.ContainsAny(name, " \t\n") {
			t.Fatalf("ok with name %q", name)
		}
	})
}

func FuzzParseStampedLine(f *testing.F) {
	for _, seed := range []string{
		"",
		"12-14 10:00:00.123 E/Tag( 42): boom",
		"12-14 10:00:00 I/Tag: no millis",
		"12-14 10:00:00.123   W/Tag(1): extra spaces",
		"12-14 10:00:00.123",
		"12-14 10:00:00.123 ",
		"99-99 99:99:99.999999 X/odd",
		"I/Tag( 7): brief",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		line := parseStampedLine("serial", raw)
		if line.Stamp == "" {
			// Without a stamp it is exactly a brief line.
			want := parseLine("serial", raw)
			want.At = line.At
			if line != want {
				t.Fatalf("unstamped %q = %+v, want %+v", raw, line, want)
			}
			return
		}
		if !strings.HasPrefix(raw, line.Stamp) {
			t.Fatalf("stamp %q is not the head of %q", line.Stamp, raw)
		}
		if strings.ContainsAny(line.Stamp, "\n\t") || len(line.Stamp) < len("01-01 00:00:00") {
			t.Fatalf("stamp %q", line.Stamp)
		}
		if !strings.HasSuffix(raw, line.Text) {
			t.Fatalf("text %q is not the tail of %q", line.Text, raw)
		}
	})
}

// FuzzShotName checks the screenshot file name built from a device's model
// and serial, both of which the device (or whoever named its mDNS service)
// controls. Whatever they are, the name stays inside the directory it is
// saved in: one path element of safe characters, not hidden, not a flag,
// bounded, and ending in the time it was taken.
func FuzzShotName(f *testing.F) {
	for _, seed := range [][2]string{
		{"Pixel_10", "FAKE10SERIAL01"},
		{"", "192.168.1.40:37155"},
		{"../../../etc/passwd", "-rf"},
		{"con", "nul"},
		{"测试设备📱", "\x1b]52;c;eA==\x07"},
		{"...", "---"},
		{strings.Repeat("ab", 100), strings.Repeat(".", 100)},
	} {
		f.Add(seed[0], seed[1])
	}
	const stamp = "_20261216-031500"
	at := time.Date(2026, 12, 16, 3, 15, 0, 0, time.Local)
	f.Fuzz(func(t *testing.T, model, serial string) {
		name := ShotName(model, serial, at)
		if ShotName(model, serial, at) != name {
			t.Fatal("not deterministic")
		}
		prefix, ok := strings.CutSuffix(name, stamp)
		if !ok || prefix == "" {
			t.Fatalf("%q does not end in the time", name)
		}
		if len(name) > 2*maxNamePart+1+len(stamp) {
			t.Fatalf("%q is %d bytes", name, len(name))
		}
		if strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" {
			t.Fatalf("%q has an unsafe character", name)
		}
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "_") {
			t.Fatalf("%q starts badly", name)
		}
		if strings.Contains(name, "__") {
			t.Fatalf("%q has an empty part", name)
		}
		if filepath.Base(name+".png") != name+".png" {
			t.Fatalf("%q is not one path element", name)
		}
	})
}
