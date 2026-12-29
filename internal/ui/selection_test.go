package ui

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

func devices(serials ...string) devicesMsg {
	var ds []adb.Device
	for _, s := range serials {
		ds = append(ds, adb.Device{Serial: s, State: "device"})
	}
	return devicesMsg{devices: ds}
}

func update(m Model, msg devicesMsg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

// The selection is the device you scoped the log to, muted, or are about to
// install to. A device appearing or leaving above it in the list must not
// quietly move it onto a different phone.
func TestSelectionFollowsDeviceWhenListChanges(t *testing.T) {
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b", "c"))
	m = press(m, "j")
	m = press(m, "j") // select "c"
	m = press(m, "a") // scope to the selected device

	m = update(m, devices("b", "c")) // "a" unplugged
	if got := m.devices[m.selected].Serial; got != "c" {
		t.Fatalf("after a device above left, selected = %q, want c", got)
	}

	m = update(m, devices("0", "b", "c")) // a new device sorts first
	if got := m.devices[m.selected].Serial; got != "c" {
		t.Fatalf("after a device appeared above, selected = %q, want c", got)
	}
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "c" {
		t.Errorf("install targets = %v, want [c]", got)
	}
}

func TestSelectionClampsWhenSelectedDeviceLeaves(t *testing.T) {
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	m = press(m, "j")

	m = update(m, devices("a"))
	if m.selected != 0 {
		t.Errorf("selected = %d, want 0", m.selected)
	}
	m = update(m, devicesMsg{})
	if m.selected != 0 {
		t.Errorf("with no devices selected = %d, want 0", m.selected)
	}
}

// A failed `adb devices` (the server restarting, another adb killing it) says
// nothing about which devices are attached: the fleet keeps tailing them. The
// panel must keep them too, and the selection with them, or the next good
// refresh lands the scoped log and install on the first device instead.
func TestRefreshErrorKeepsDevicesAndSelection(t *testing.T) {
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b", "c"))
	m = press(m, "j")
	m = press(m, "j") // select "c"

	m = update(m, devicesMsg{err: errors.New("adb devices: exit status 1")})
	if m.err == nil {
		t.Error("the refresh error is not shown")
	}
	if len(m.devices) != 3 {
		t.Fatalf("after a failed refresh %d devices listed, want 3", len(m.devices))
	}

	m = update(m, devices("a", "b", "c"))
	if got := m.devices[m.selected].Serial; got != "c" {
		t.Errorf("after recovering, selected = %q, want c", got)
	}
	if m.err != nil {
		t.Errorf("a good refresh left the error on screen: %v", m.err)
	}
}

// When adb reports an offline duplicate row ahead of the online row for the
// same serial, selection tracking, log labelling/coloring, and rememberPaired
// must all resolve to the online row rather than the stale offline entry.
func TestDuplicateSerialLookupsPreferOnlineRow(t *testing.T) {
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := modelWithLines(t, 0)
	m.store = store
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "10.0.0.5:5555", State: "device", Model: "Pixel_10"},
	}})
	m = press(m, "a") // scope to the selected device

	// A refresh reports an offline duplicate before the live row.
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "10.0.0.5:5555", State: "offline", Model: ""},
		{Serial: "10.0.0.5:5555", State: "device", Model: "Pixel_10"},
	}})
	if m.selected != 1 {
		t.Errorf("selected = %d, want 1 (online row)", m.selected)
	}
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "10.0.0.5:5555" {
		t.Errorf("scopeTargets() = %v, want [10.0.0.5:5555]", got)
	}
	if got := m.labelFor("10.0.0.5:5555"); got != "Pixel 10" {
		t.Errorf("labelFor() = %q, want %q", got, "Pixel 10")
	}
	if got := m.indexOf("10.0.0.5:5555"); got != 1 {
		t.Errorf("indexOf() = %d, want 1", got)
	}

	m.rememberPaired(fleet.PairResult{
		DeviceID:    "DEVID1",
		ConnectAddr: "10.0.0.5:5555",
		Connected:   true,
	})
	knownList := store.List()
	if len(knownList) != 1 || knownList[0].Label != "Pixel 10" {
		t.Errorf("stored known device = %+v, want label %q", knownList, "Pixel 10")
	}

	// When no row is online, fall back to the first matching row.
	m.devices = []adb.Device{
		{Serial: "10.0.0.5:5555", State: "offline", Model: "Old_Model"},
		{Serial: "10.0.0.5:5555", State: "unauthorized", Model: "Other_Model"},
	}
	if got := m.labelFor("10.0.0.5:5555"); got != "Old Model" {
		t.Errorf("labelFor() with no online row = %q, want %q", got, "Old Model")
	}
	if got := m.indexOf("10.0.0.5:5555"); got != 0 {
		t.Errorf("indexOf() with no online row = %d, want 0", got)
	}
}

// When adb lists an offline duplicate row ahead of the online row for the same
// serial and the selection sits on that offline row, single-device install and
// screenshot targeting must still find the online row for that serial.
func TestScopeTargetsDuplicateSerialWhenOfflineRowSelected(t *testing.T) {
	m := modelWithLines(t, 0)
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "10.0.0.5:5555", State: "offline", Model: ""},
		{Serial: "10.0.0.5:5555", State: "device", Model: "Pixel_10"},
	}})
	m = press(m, "a") // scope to the selected device (row 0, offline duplicate)

	if m.selected != 0 {
		t.Fatalf("selected = %d, want 0 (offline duplicate row)", m.selected)
	}
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "10.0.0.5:5555" {
		t.Fatalf("scopeTargets() = %v, want [10.0.0.5:5555]", got)
	}
	if err := m.installRefused(); err != nil {
		t.Errorf("installRefused() = %v, want nil", err)
	}
	if err := m.shotRefused(); err != nil {
		t.Errorf("shotRefused() = %v, want nil", err)
	}
}
