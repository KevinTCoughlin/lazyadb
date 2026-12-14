package fleet

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// dumpADB writes a fake adb whose "a" holds a short log and lists its
// processes, "drops" fails, and "hangs" never answers. Every call is logged
// to the returned file.
func dumpADB(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> '` + log + `'
case "$*" in
  "-s a logcat -d -t "*" -v time") printf '%s\n' \
    '--------- beginning of main' \
    '12-14 10:00:00.100 I/ActivityManager(  500): Start proc 3121:com.example.app/u0a57 for activity' \
    '12-14 10:00:01.000 D/Example( 3121): hello' \
    '12-14 10:00:02.000 W/Daemon(  777): from a process ps names' \
    'no stamp here' ; exit 0 ;;
  "-s a shell ps -A -o PID,NAME") printf 'PID NAME\n500 system_server\n777 thermald\n' ; exit 0 ;;
esac
case "$2" in
  drops) echo "error: closed" >&2; exit 1 ;;
  hangs) exec sleep 30 ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(dir, "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

func TestDump(t *testing.T) {
	path, log := dumpADB(t)
	f := New(adb.New(path), 1)
	devices := []adb.Device{
		{Serial: "hangs", State: "device"},
		{Serial: "drops", State: "device"},
		{Serial: "a", State: "device"},
		{Serial: "z", State: "unauthorized"},
	}
	start := time.Now()
	results := f.Dump(context.Background(), devices, 50, 500*time.Millisecond, 0)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("a hung device held the dump for %s", elapsed)
	}
	var order []string
	for _, r := range results {
		order = append(order, r.Device.Serial)
	}
	if got := strings.Join(order, " "); got != "a drops hangs z" {
		t.Fatalf("order = %q", got)
	}

	a := results[0]
	if a.Err != nil {
		t.Fatalf("a: %v", a.Err)
	}
	if len(a.Lines) != 4 {
		t.Fatalf("a read %d lines, want 4 (the beginning-of marker dropped): %+v", len(a.Lines), a.Lines)
	}
	hello := a.Lines[1]
	if hello.Stamp != "12-14 10:00:01.000" || hello.Level != 'D' || hello.Tag != "Example" || hello.PID != 3121 ||
		hello.Proc != "com.example.app" || hello.Text != "hello" {
		t.Errorf("hello = %+v", hello)
	}
	if d := a.Lines[2]; d.Proc != "thermald" {
		t.Errorf("a PID only ps knows was not named: %+v", d)
	}
	if last := a.Lines[3]; last.Stamp != "" || last.Text != "no stamp here" || last.Level != 0 {
		t.Errorf("unstamped line = %+v", last)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "-s a logcat -d -t 50 -v time\n") {
		t.Errorf("calls:\n%s", calls)
	}

	if e := results[1].Err; e == nil || !strings.Contains(e.Error(), "error: closed") {
		t.Errorf("drops: %v", e)
	}
	if e := results[2].Err; e == nil || !strings.Contains(e.Error(), "deadline exceeded") {
		t.Errorf("hangs: %v", e)
	}
	if e := results[3].Err; e == nil || e.Error() != "unauthorized" {
		t.Errorf("unauthorized: %v", e)
	}
}

func TestParseStampedLine(t *testing.T) {
	for raw, want := range map[string]Line{
		"12-14 10:00:00.123 E/Tag( 42): boom": {Stamp: "12-14 10:00:00.123", Level: 'E', Tag: "Tag", PID: 42, Text: "boom"},
		"12-14 10:00:00 I/Tag: no millis":     {Stamp: "12-14 10:00:00", Level: 'I', Tag: "Tag", Text: "no millis"},
		"I/Tag( 7): brief":                    {Level: 'I', Tag: "Tag", PID: 7, Text: "brief"},
		"12-14 garbage":                       {Text: "12-14 garbage"},
	} {
		got := parseStampedLine("s", raw)
		got.At = time.Time{}
		want.Serial = "s"
		if got != want {
			t.Errorf("parseStampedLine(%q) = %+v, want %+v", raw, got, want)
		}
	}
}
