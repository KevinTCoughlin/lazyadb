package ui

import (
	"errors"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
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
	if got := m.installTargets(); len(got) != 1 || got[0] != "c" {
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
