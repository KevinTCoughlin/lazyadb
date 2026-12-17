package adb

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Settle returns once every cancelled adb process has been killed and
// reaped, a listing and a logcat stream alike, so exiting right after it
// leaves nothing running. Before, a listing that never answered outlived
// lazyadb.
func TestSettleWaitsForCancelledProcesses(t *testing.T) {
	dir := t.TempDir()
	// exec keeps the PID, so each recorded one is the process that hangs.
	bin, _ := scriptADB(t, "echo $$ >> '"+filepath.Join(dir, "pids")+"'\nexec sleep 60")
	c := New(bin)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _, _ = c.Devices(ctx) }()
	stream, err := c.Logcat(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = stream.Scan(func(string) {}) }()

	var pids []int
	deadline := time.Now().Add(5 * time.Second)
	for len(pids) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("adb started %d of 2 processes", len(pids))
		}
		time.Sleep(10 * time.Millisecond)
		raw, _ := os.ReadFile(filepath.Join(dir, "pids"))
		pids = pids[:0]
		for _, field := range strings.Fields(string(raw)) {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
			}
		}
	}
	if c.Settle(50 * time.Millisecond) {
		t.Fatal("Settle reported nothing running while two adb processes were")
	}

	cancel()
	if !c.Settle(5 * time.Second) {
		t.Fatal("cancelled adb processes were not reaped")
	}
	for _, pid := range pids {
		if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
			t.Errorf("adb (pid %d) still running after Settle", pid)
			_ = p.Kill()
		}
	}
}
