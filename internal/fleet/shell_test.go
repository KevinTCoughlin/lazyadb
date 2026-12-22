package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// shellFleetADB writes a fake adb for `adb -s SERIAL shell CMD`. "a", "b"
// and "c" run CMD with the host's sh and DEV set to the serial; "drops"
// fails part-way, and "hangs" never answers.
func shellFleetADB(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
case "$2" in
  a|b|c) DEV=$2 exec sh -c "$4" ;;
  drops) printf 'part'; echo "error: closed" >&2; exit 1 ;;
  hangs) exec sleep 30 ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestShellReportsEveryDevice(t *testing.T) {
	f := New(adb.New(shellFleetADB(t)), 1)
	devices := []adb.Device{
		{Serial: "c", State: "device"},
		{Serial: "hangs", State: "device"},
		{Serial: "drops", State: "device"},
		{Serial: "z", State: "unauthorized"},
		{Serial: "a", State: "device"},
		{Serial: "gone", State: "device"},
	}
	start := time.Now()
	results := f.Shell(context.Background(), devices, `echo "$DEV"; [ "$DEV" != c ]`, adb.ShellOptions{}, 500*time.Millisecond, 0)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Shell took %v; a hung device must not hold up the rest past its timeout", elapsed)
	}

	var serials []string
	by := make(map[string]ShellResult)
	for _, r := range results {
		serials = append(serials, r.Device.Serial)
		by[r.Device.Serial] = r
	}
	if got, want := strings.Join(serials, " "), "a c drops gone hangs z"; got != want {
		t.Fatalf("results in order %q, want %q", got, want)
	}
	if r := by["a"]; r.Err != nil || r.Result.ExitCode != 0 || r.Result.Stdout.Text != "a\n" || !r.Ran || r.Duration <= 0 {
		t.Errorf("a = %+v", r)
	}
	if r := by["c"]; r.Err != nil || r.Result.ExitCode != 1 {
		t.Errorf("c should exit 1 without an error: %+v", r)
	}
	if r := by["z"]; r.Ran || r.Err == nil || r.Err.Error() != "unauthorized" {
		t.Errorf("unauthorized device = %+v, want its state as the error", r)
	}
	if r := by["drops"]; r.Err == nil || r.TimedOut || r.Result.Stdout.Text != "part" {
		t.Errorf("device that dropped = %+v, want an error and its partial output", r)
	}
	if r := by["hangs"]; !r.TimedOut || r.Err == nil || r.Err.Error() != "timed out after 500ms" {
		t.Errorf("hung device = %+v", r)
	}
	if r := by["gone"]; r.Err == nil || !strings.Contains(r.Err.Error(), "not found") {
		t.Errorf("vanished device = %+v", r)
	}
}

func TestShellCancel(t *testing.T) {
	f := New(adb.New(shellFleetADB(t)), 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, r := range f.Shell(ctx, []adb.Device{{Serial: "a", State: "device"}, {Serial: "b", State: "device"}}, "echo hi", adb.ShellOptions{}, 0, 1) {
		if r.Err == nil || r.TimedOut {
			t.Errorf("%s after cancel: %+v", r.Device.Serial, r)
		}
	}
}

func TestShellCancelBeforeStartDoesNotRun(t *testing.T) {
	f := New(adb.New(filepath.Join(t.TempDir(), "unused-adb")), 1)
	devices := make([]adb.Device, 16)
	for i := range devices {
		devices[i] = adb.Device{Serial: fmt.Sprintf("dev-%02d", i), State: "device"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, concurrency := range []int{0, 1} {
		for _, r := range f.Shell(ctx, devices, "echo hi", adb.ShellOptions{}, 0, concurrency) {
			if r.Ran {
				t.Errorf("concurrency=%d %s: Ran = true after cancel, want false", concurrency, r.Device.Serial)
			}
			if !errors.Is(r.Err, context.Canceled) {
				t.Errorf("concurrency=%d %s: Err = %v, want context.Canceled", concurrency, r.Device.Serial, r.Err)
			}
			if r.TimedOut {
				t.Errorf("concurrency=%d %s: TimedOut = true after cancel", concurrency, r.Device.Serial)
			}
		}
	}
}
