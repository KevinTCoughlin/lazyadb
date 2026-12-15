package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

// start builds the model as main does and runs Init's commands, as the
// program would on startup.
func start(t *testing.T, fake fakeADB, store *known.Store, interval time.Duration) Model {
	t.Helper()
	m := New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), interval, adb.InstallOptions{}, 0, store)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)
	return drain(t, m, m.Init())
}

// A known device that came back on a new port is found by its mDNS device
// ID, connected at the new port, and the new port is what gets saved.
func TestStartupReconnectsOnTheNewPort(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcConnect)
	seen := time.Now().Add(-48 * time.Hour)
	store := newStore(t, known.Device{DeviceID: "LIVE", Addr: "10.0.0.5:39999", Label: "Pixel 7", LastConnected: seen})

	m := start(t, fake, store, time.Second)

	if !fake.called("connect 10.0.0.5:42137") || fake.called("connect 10.0.0.5:39999") {
		t.Errorf("adb calls = %q", fake.calls())
	}
	if len(m.reconnected) != 1 || !m.reconnected[0].Connected || !m.reconnected[0].Rediscovered {
		t.Fatalf("reconnected = %+v", m.reconnected)
	}
	saved := store.List()
	if len(saved) != 1 || saved[0].Addr != "10.0.0.5:42137" || saved[0].Label != "Pixel 7" {
		t.Errorf("store = %+v, want the new port", saved)
	}
	if !saved[0].LastConnected.After(seen) {
		t.Errorf("last seen not refreshed: %v", saved[0].LastConnected)
	}
	m = key(t, m, "w")
	if view := ansi.Strip(m.View()); !strings.Contains(view, "reattached 1/1 known device(s), 1 on a new port") {
		t.Errorf("pairing panel:\n%s", view)
	}
}

// An absent device costs nothing but a line in the summary: its saved
// address and last-seen time stay as they were, for the next attempt.
func TestStartupKeepsAnUnreachableDevice(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("connect.out", "failed to connect to '10.0.0.9:5555': No route to host\n")
	fake.set("connect.exit", "1")
	seen := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	store := newStore(t, known.Device{DeviceID: "adb-GONE-z", Addr: "10.0.0.9:5555", Label: "Tablet", LastConnected: seen})

	m := start(t, fake, store, time.Second)

	if !fake.called("connect 10.0.0.9:5555") {
		t.Errorf("stored address not tried: %q", fake.calls())
	}
	if len(m.reconnected) != 1 || m.reconnected[0].Connected || m.reconnected[0].Err == nil {
		t.Fatalf("reconnected = %+v", m.reconnected)
	}
	saved := store.List()
	if len(saved) != 1 || saved[0].Addr != "10.0.0.9:5555" || !saved[0].LastConnected.Equal(seen) {
		t.Errorf("store = %+v, want it unchanged", saved)
	}
	m = key(t, m, "w")
	if view := ansi.Strip(m.View()); !strings.Contains(view, "reattached 0/1 known device(s), 1 unreachable") {
		t.Errorf("pairing panel:\n%s", view)
	}
}

// Nothing remembered, nothing to reattach: startup lists devices and does
// not sweep mDNS or connect to anything.
func TestStartupWithoutKnownDevices(t *testing.T) {
	t.Parallel()
	for name, store := range map[string]*known.Store{"no store": nil, "empty store": newStore(t)} {
		fake := newFakeADB(t)
		fake.set("devices", "R3CN\tdevice model:Galaxy_A16\n")
		m := start(t, fake, store, time.Second)
		if fake.called("mdns") || fake.called("connect") {
			t.Errorf("%s: adb calls = %q", name, fake.calls())
		}
		if len(m.devices) != 1 || m.reconnected != nil {
			t.Errorf("%s: devices=%+v reconnected=%+v", name, m.devices, m.reconnected)
		}
	}
}

// A poll interval of zero or less (-poll 0) made every tick schedule the
// next one immediately, so lazyadb ran `adb devices` back to back as fast
// as it could for as long as it was open.
func TestNonPositivePollIntervalDoesNotSpin(t *testing.T) {
	t.Parallel()
	for _, interval := range []time.Duration{0, -time.Second} {
		fake := newFakeADB(t)
		start(t, fake, nil, interval)
		if n := len(fake.calls()); n > 2 {
			t.Errorf("poll %v: %d adb calls at startup", interval, n)
		}
	}
}
