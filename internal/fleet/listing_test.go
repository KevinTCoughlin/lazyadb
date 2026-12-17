package fleet

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// A device listing or mDNS sweep that never answers, as from a wedged adb
// server, is given up on and its adb process killed. Both run on a timer,
// so before, every poll left one more adb waiting for the rest of the
// session.
func TestHungListingsAreKilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	old := listTimeout
	listTimeout = 200 * time.Millisecond
	t.Cleanup(func() { listTimeout = old })

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	bin := filepath.Join(dir, "adb")
	// exec keeps the PID, so the one recorded is the process that hangs.
	writeFile(t, bin, "#!/bin/sh\necho $$ > '"+pidFile+"'\nexec sleep 60\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	f := New(adb.New(bin), 1)
	defer f.Close()

	for name, list := range map[string]func() error{
		"adb devices":       func() error { _, err := f.Refresh(context.Background()); return err },
		"adb mdns services": func() error { _, err := f.Discover(context.Background()); return err },
	} {
		_ = os.Remove(pidFile)
		start := time.Now()
		err := list()
		if err == nil || !strings.Contains(err.Error(), name+": no answer in") {
			t.Errorf("%s: err = %v, want a timeout naming it", name, err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: returned after %v", name, took)
		}
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
			t.Errorf("%s: adb (pid %d) still running after the timeout", name, pid)
			_ = p.Kill()
		}
	}
}
