package ui

import (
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
