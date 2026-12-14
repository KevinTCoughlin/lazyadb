//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// mainArgsEnv, when set, makes the test binary run lazyadb's main with
// these arguments (separated by \x1f) instead of the tests, so a test can
// signal a real lazyadb process.
const mainArgsEnv = "LAZYADB_TEST_MAIN_ARGS"

func TestMain(m *testing.M) {
	if args, ok := os.LookupEnv(mainArgsEnv); ok {
		os.Args = append([]string{"lazyadb"}, strings.Split(args, "\x1f")...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A subcommand ended by SIGTERM or SIGHUP kills the adb it started rather
// than leaving it running, and with it the command on the device.
func TestStopSignalsKillAdbChildren(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "adb.pid")
			script := `#!/bin/sh
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\nR5CT30 device model:SM_S908B\n'; exit 0 ;;
esac
echo $$ > "` + pidFile + `.tmp" && mv "` + pidFile + `.tmp" "` + pidFile + `"
exec sleep 30
`
			adbPath := filepath.Join(dir, "adb")
			if err := os.WriteFile(adbPath, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), mainArgsEnv+"="+strings.Join([]string{
				"-adb", adbPath, "-groups-file", filepath.Join(dir, "groups.toml"), "shell", "-timeout", "0", "sleep 30",
			}, "\x1f"))
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()

			var adbPID int
			for deadline := time.Now().Add(10 * time.Second); adbPID == 0; {
				if data, err := os.ReadFile(pidFile); err == nil {
					adbPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
				}
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					t.Fatal("the fake adb never started")
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Cleanup(func() { _ = syscall.Kill(adbPID, syscall.SIGKILL) })

			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-exited:
				t.Logf("lazyadb exited: %v", err)
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("lazyadb did not exit on %v", sig)
			}
			// lazyadb reaps the adb it kills before exiting, so by now
			// it is gone; an orphan would still be sleeping.
			if err := syscall.Kill(adbPID, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("adb (pid %d) is still running after lazyadb got %v (kill 0: %v)", adbPID, sig, err)
			}
		})
	}
}
