package fleet

import (
	"strings"
	"testing"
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
