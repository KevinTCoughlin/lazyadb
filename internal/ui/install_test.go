package ui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// slowADB stands in for an adb whose installs take a while, long enough for
// a second key press to arrive while the first install is still running.
func slowADB(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 5\necho Success\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A second install started over a running one used to replace it on screen.
// The first kept installing in the background where esc could no longer
// cancel it, racing the second on the same devices.
func TestInstallRefusedWhileOneIsRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var model tea.Model = New(ctx, fleet.New(adb.New(slowADB(t)), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := update(model.(Model), devices("a"))

	apk := filepath.Join(t.TempDir(), "app.apk")
	if err := os.WriteFile(apk, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ = m.startInstall(apk)
	first := m.install
	if first == nil {
		t.Fatalf("first install did not start: %v", m.installErr)
	}
	t.Cleanup(first.Cancel)

	m = press(m, "i")
	if m.mode == modeInstallPrompt {
		t.Error("i opened the install prompt while an install is running")
	}
	if m.installErr == nil {
		t.Error("no message explains why i did nothing")
	}
	if m.install != first {
		t.Error("the running install was replaced")
	}

	// Once it is done, i works again.
	first.Cancel()
	for range first.Updates() {
	}
	m = press(m, "i")
	if m.mode != modeInstallPrompt {
		t.Error("i did not open the prompt after the install finished")
	}
}
