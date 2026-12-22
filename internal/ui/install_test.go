package ui

import (
	"context"
	"errors"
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
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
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

// Guards checked when opening the install prompt must still hold when the
// prompt is submitted: a newly attached device whose group properties are
// still being read, all targets going offline, or another fan-out running
// must refuse the install rather than skipping devices or clobbering state.
func TestStartInstallRechecksGuardsOnSubmit(t *testing.T) {
	t.Parallel()

	apk := filepath.Join(t.TempDir(), "app.apk")
	if err := os.WriteFile(apk, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("pending group properties after prompt opens", func(t *testing.T) {
		t.Parallel()
		fake := propsADB(t)
		fake.set("props-R3CN", "[ro.product.manufacturer]: [samsung]\n")
		fake.set("devices", "R3CN\tdevice model:Galaxy_A16\n")

		var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
		model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m := loadGroupsFile(t, model.(Model), "[groups.sam]\nmatch = [\"manufacturer=samsung\"]\n")
		m = key(t, m, "r")
		m = key(t, m, "a")
		m = key(t, m, "a") // group sam, R3CN matched

		m = press(m, "i")
		if m.mode != modeInstallPrompt {
			t.Fatalf("i did not open install prompt: mode=%d err=%v", m.mode, m.installErr)
		}

		// While the user is typing the APK path, a new online device appears
		// whose properties have not been read yet.
		next, _ := m.Update(devices("R3CN", "NEW1"))
		m = next.(Model)
		m.input.SetValue(apk)
		next, _ = m.Update(keyMsg("enter"))
		m = next.(Model)

		if !errors.Is(m.installErr, errGroupPending) {
			t.Fatalf("submit with pending group props: err = %v, want %v", m.installErr, errGroupPending)
		}
		if m.install != nil {
			m.install.Cancel()
			t.Fatal("install started while a group member was still pending")
		}
		if fake.called("install") {
			t.Errorf("adb install ran while group properties were pending: %q", fake.calls())
		}
	})

	t.Run("all targets leave while prompt is open", func(t *testing.T) {
		t.Parallel()
		m := modelWithLines(t, 0)
		m = update(m, devices("a"))
		m = press(m, "i")
		if m.mode != modeInstallPrompt {
			t.Fatalf("mode = %d, want modeInstallPrompt", m.mode)
		}
		m = update(m, devices())
		m.input.SetValue(apk)
		next, _ := m.Update(keyMsg("enter"))
		m = next.(Model)
		if !errors.Is(m.installErr, errNoTargets) {
			t.Fatalf("submit with no targets: err = %v, want %v", m.installErr, errNoTargets)
		}
		if m.install != nil {
			t.Fatal("install started with no targets")
		}
	})

	t.Run("running install or screenshot is not clobbered", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		var model tea.Model = New(ctx, fleet.New(adb.New(slowADB(t)), 1), time.Second, adb.InstallOptions{}, 0, nil)
		model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m := update(model.(Model), devices("a"))

		m, _ = m.startInstall(apk)
		first := m.install
		if first == nil {
			t.Fatalf("first install did not start: %v", m.installErr)
		}
		t.Cleanup(first.Cancel)

		m, _ = m.startInstall(apk)
		if !errors.Is(m.installErr, errInstallRunning) || m.install != first {
			t.Fatalf("second startInstall: err=%v same=%v", m.installErr, m.install == first)
		}

		first.Cancel()
		for range first.Updates() {
		}
		m.install = nil
		m.shots = map[string]shotStatus{"a": {seq: 1, started: time.Now()}}
		m, _ = m.startInstall(apk)
		if !errors.Is(m.installErr, errShotRunning) || m.install != nil || len(m.shots) != 1 {
			t.Fatalf("startInstall during running shot: err=%v install=%v shots=%v", m.installErr, m.install, m.shots)
		}
	})
}
