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

// logcatADB writes a fake adb whose device list is read from devicesFile and
// whose logcat records its arguments in callsFile, prints one line, and then
// either exits (when exitFile exists, standing in for a dropped device) or
// keeps streaming until killed. Its `shell ps` lists one process, the one the
// logcat line comes from.
func logcatADB(t *testing.T) (bin, devicesFile, callsFile, exitFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	devicesFile = filepath.Join(dir, "devices")
	callsFile = filepath.Join(dir, "calls")
	exitFile = filepath.Join(dir, "exit")
	script := `#!/bin/sh
if [ "$1" = "devices" ]; then
  echo "List of devices attached"
  cat "` + devicesFile + `"
  exit 0
fi
shift 2
if [ "$1" = "shell" ]; then
  echo "PID NAME"
  echo "1 com.example.fake"
  exit 0
fi
echo "$*" >> "` + callsFile + `"
echo "I/Fake( 1): hello"
[ -e "` + exitFile + `" ] && exit 0
exec sleep 60
`
	bin = filepath.Join(dir, "adb")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, devicesFile, callsFile, exitFile
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitForCalls polls callsFile until it holds n logcat invocations.
func waitForCalls(t *testing.T, callsFile string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, _ := os.ReadFile(callsFile)
		calls := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(data) > 0 && len(calls) >= n {
			return calls
		}
		if time.Now().After(deadline) {
			t.Fatalf("saw %d logcat call(s), want %d: %q", len(calls), n, data)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitUntilNotTailing polls until serial's tail has removed itself.
func waitUntilNotTailing(t *testing.T, f *Fleet, serial string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		_, tailing := f.tails[serial]
		f.mu.Unlock()
		if !tailing {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tail for %s never ended", serial)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReattachStartsAtNewestLine(t *testing.T) {
	bin, devices, calls, _ := logcatADB(t)
	f := New(adb.New(bin), 64)
	defer f.Close()
	ctx := context.Background()

	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	waitForCalls(t, calls, 1)

	// The device goes away and comes back across two refreshes.
	writeFile(t, devices, "")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	got := waitForCalls(t, calls, 2)
	if want := "logcat -v brief -T 200"; got[0] != want {
		t.Errorf("first attach = %q, want %q", got[0], want)
	}
	if want := "logcat -v brief -T 1"; got[1] != want {
		t.Errorf("reattach = %q, want %q", got[1], want)
	}
}

func TestTailThatEndsIsRestartedOnNextRefresh(t *testing.T) {
	bin, devices, calls, exit := logcatADB(t)
	f := New(adb.New(bin), 64)
	defer f.Close()
	ctx := context.Background()

	// logcat exits by itself, as it does when a device drops, and the device
	// is already back by the next refresh.
	writeFile(t, exit, "")
	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	waitForCalls(t, calls, 1)
	waitUntilNotTailing(t, f, "a")

	if err := os.Remove(exit); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	got := waitForCalls(t, calls, 2)
	if want := "logcat -v brief -T 1"; got[1] != want {
		t.Errorf("restarted tail = %q, want %q", got[1], want)
	}
}

func TestTailStampsLinesWithTheirProcessName(t *testing.T) {
	bin, devices, _, _ := logcatADB(t)
	f := New(adb.New(bin), 64)
	defer f.Close()

	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-f.Lines():
		if line.PID != 1 || line.Proc != "com.example.fake" {
			t.Errorf("line = pid %d proc %q, want pid 1 proc %q", line.PID, line.Proc, "com.example.fake")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no line arrived")
	}
}

// replayADB is a fake adb whose logcat prints the lines in logFile and then
// streams nothing until killed, as a quiet device does.
func replayADB(t *testing.T) (bin, devicesFile, logFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	devicesFile = filepath.Join(dir, "devices")
	logFile = filepath.Join(dir, "log")
	script := `#!/bin/sh
if [ "$1" = "devices" ]; then
  echo "List of devices attached"
  cat "` + devicesFile + `"
  exit 0
fi
shift 2
if [ "$1" = "shell" ]; then
  exit 1
fi
cat "` + logFile + `"
exec sleep 60
`
	bin = filepath.Join(dir, "adb")
	writeFile(t, bin, script)
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, devicesFile, logFile
}

// nextTexts reads n lines from the fleet, failing if they do not arrive.
func nextTexts(t *testing.T, f *Fleet, n int) []string {
	t.Helper()
	var got []string
	for len(got) < n {
		select {
		case line := <-f.Lines():
			got = append(got, line.Text)
		case <-time.After(5 * time.Second):
			t.Fatalf("got %q, want %d lines", got, n)
		}
	}
	return got
}

// noMoreLines fails if the fleet delivers another line soon.
func noMoreLines(t *testing.T, f *Fleet) {
	t.Helper()
	select {
	case line := <-f.Lines():
		t.Errorf("unexpected line %q", line.Text)
	case <-time.After(300 * time.Millisecond):
	}
}

// waitForLastSeen polls until serial's ended tail has recorded its last line.
func waitForLastSeen(t *testing.T, f *Fleet, serial, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		got := f.lastSeen[serial]
		f.mu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("last seen line for %s = %q, want %q", serial, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A device that logged nothing while it was away replays, through -T 1, the
// line its last tail ended on. That line was shown once already, and is not
// shown again; a line logged in the gap is.
func TestReattachDropsTheReplayedLine(t *testing.T) {
	bin, devices, log := replayADB(t)
	f := New(adb.New(bin), 64)
	defer f.Close()
	ctx := context.Background()

	writeFile(t, log, "E/App( 1): crash\n")
	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := nextTexts(t, f, 1); got[0] != "crash" {
		t.Fatalf("first attach read %q", got)
	}

	// The device drops, its tail ends on the last line it read, and the
	// device comes back holding logged.
	cycle := func(last, logged string) {
		t.Helper()
		writeFile(t, devices, "")
		if _, err := f.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		waitForLastSeen(t, f, "a", last)
		writeFile(t, log, logged)
		writeFile(t, devices, "a\tdevice\n")
		if _, err := f.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Quiet while away: logcat -T 1 replays the crash line.
	cycle("E/App( 1): crash", "E/App( 1): crash\nI/App( 1): restarted\n")
	if got := nextTexts(t, f, 1); got[0] != "restarted" {
		t.Errorf("after a quiet reattach read %q, want only the new line", got)
	}
	noMoreLines(t, f)

	// Logged while away: the replayed line is new, and kept.
	cycle("I/App( 1): restarted", "W/App( 1): while away\n")
	if got := nextTexts(t, f, 1); got[0] != "while away" {
		t.Errorf("after a reattach with news read %q", got)
	}
}

// A real logcat prints "--------- beginning of main" ahead of the first line
// from each buffer, so on a reattach the replayed line is the second line
// read, not the first. It is still recognised and dropped, the divider with
// it, and a divider between buffers is never taken for where a tail ended.
func TestReattachDropsTheReplayedLineBehindLogcatsDivider(t *testing.T) {
	bin, devices, log := replayADB(t)
	f := New(adb.New(bin), 64)
	defer f.Close()
	ctx := context.Background()

	writeFile(t, log, "--------- beginning of main\nE/App( 1): crash\n")
	writeFile(t, devices, "a\tdevice\n")
	if _, err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := nextTexts(t, f, 2); got[0] != "--------- beginning of main" || got[1] != "crash" {
		t.Fatalf("first attach read %q", got)
	}

	cycle := func(last, logged string) {
		t.Helper()
		writeFile(t, devices, "")
		if _, err := f.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		waitForLastSeen(t, f, "a", last)
		writeFile(t, log, logged)
		writeFile(t, devices, "a\tdevice\n")
		if _, err := f.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Quiet while away: logcat -T 1 prints its divider, then the crash
	// line again. Neither is shown.
	cycle("E/App( 1): crash", "--------- beginning of main\nE/App( 1): crash\n")
	noMoreLines(t, f)

	// The same, and then the device logs to another buffer: the tail ends
	// on that line, not on the divider ahead of it.
	cycle("E/App( 1): crash", "--------- beginning of main\nE/App( 1): crash\n--------- beginning of system\nI/Sys( 2): up\n--------- switch to main\n")
	if got := nextTexts(t, f, 3); got[0] != "--------- beginning of system" || got[1] != "up" || got[2] != "--------- switch to main" {
		t.Errorf("after a reattach read %q", got)
	}
	noMoreLines(t, f)

	// Logged while away: the line behind the divider is new, and kept.
	cycle("I/Sys( 2): up", "--------- beginning of crash\nE/App( 1): crashed again\n")
	if got := nextTexts(t, f, 1); got[0] != "crashed again" {
		t.Errorf("after a reattach with news read %q", got)
	}
}
