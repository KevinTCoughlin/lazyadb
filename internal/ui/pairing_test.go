package ui

import (
	"context"
	"os"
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

func TestPairRowsMergesKnownDevicesWithoutDuplicates(t *testing.T) {
	services := []adb.MDNSService{
		{Name: "adb-LIVE-aaa", Type: adb.ServiceConnect, Addr: "10.0.0.5:51999"},
		{Name: "adb-NEW-bbb", Type: adb.ServicePairing, Addr: "10.0.0.7:37000"},
	}
	devices := []known.Device{
		// Advertising on a new port: the live row must win, once.
		{DeviceID: "LIVE", Addr: "10.0.0.5:42137", Label: "Pixel 5"},
		// Not advertising at all.
		{DeviceID: "ASLEEP", Addr: "10.0.0.9:40000", Label: "Tablet"},
		// Advertising under a rotated instance name at the same address.
		{DeviceID: "ROTATED", Addr: "10.0.0.5:51999"},
	}

	rows := pairRows(services, devices)

	var kinds []pairRowKind
	for _, r := range rows {
		kinds = append(kinds, r.kind)
	}
	want := []pairRowKind{rowPairable, rowConnectable, rowKnown}
	if len(kinds) != len(want) {
		t.Fatalf("got %d rows (%v), want %d", len(rows), kinds, len(want))
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("row kinds = %v, want %v (pair, connect, known order)", kinds, want)
		}
	}
	if rows[1].service.Addr != "10.0.0.5:51999" {
		t.Errorf("advertising device listed at %q, want its live address", rows[1].service.Addr)
	}
	if rows[2].device.DeviceID != "ASLEEP" {
		t.Errorf("known row = %q, want only the device that is not advertising", rows[2].device.DeviceID)
	}
}

func TestPairRowsGroupsInterleavedServices(t *testing.T) {
	services := []adb.MDNSService{
		{Name: "adb-A-1", Type: adb.ServiceConnect, Addr: "10.0.0.1:1"},
		{Name: "adb-B-1", Type: adb.ServicePairing, Addr: "10.0.0.2:1"},
		{Name: "adb-C-1", Type: adb.ServiceConnect, Addr: "10.0.0.3:1"},
	}
	rows := pairRows(services, nil)
	if rows[0].kind != rowPairable || rows[1].kind != rowConnectable || rows[2].kind != rowConnectable {
		t.Errorf("rows not grouped: %+v", rows)
	}
}

func TestPairRowsKeepsKnownDeviceOnUnshownService(t *testing.T) {
	services := []adb.MDNSService{
		{Name: "adb-BYID-aaa", Type: "_other._tcp", Addr: "10.0.0.8:12345"},
		{Name: "adb-OTHER-bbb", Type: "_other._tcp", Addr: "10.0.0.9:5555"},
	}
	devices := []known.Device{
		{DeviceID: "BYID", Addr: "10.0.0.8:40000", Label: "Pixel 8"},
		{DeviceID: "BYADDR", Addr: "10.0.0.9:5555", Label: "Pixel 9"},
	}

	rows := pairRows(services, devices)
	if len(rows) != 2 {
		t.Fatalf("got %d rows (%+v), want both known devices kept", len(rows), rows)
	}
	for i, wantID := range []string{"BYID", "BYADDR"} {
		if rows[i].kind != rowKnown || rows[i].device.DeviceID != wantID {
			t.Errorf("rows[%d] = %+v, want rowKnown %q", i, rows[i], wantID)
		}
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		at   time.Time
		want string
	}{
		{time.Time{}, "never"},
		{now.Add(-20 * time.Second), "just now"},
		{now.Add(-5 * time.Minute), "5m ago"},
		{now.Add(-2*time.Hour - 10*time.Minute), "2h ago"},
		{now.Add(-3 * 24 * time.Hour), "3d ago"},
		{now.Add(-90 * 24 * time.Hour), "2025-12-10"},
		// Clock skew: a timestamp slightly in the future is still "just now".
		{now.Add(time.Minute), "just now"},
	}
	for _, tt := range tests {
		if got := relativeTime(now, tt.at); got != tt.want {
			t.Errorf("relativeTime(%v) = %q, want %q", tt.at, got, tt.want)
		}
	}
}

// pairModel returns a sized Model with the pairing panel open over store.
func pairModel(t *testing.T, store *known.Store) Model {
	t.Helper()
	var model tea.Model = New(context.Background(), fleet.New(nil, 1), time.Second, adb.InstallOptions{}, 0, store)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := model.(Model)
	m.pairPanel = true
	return m
}

func TestEmptyPairPanelDistinguishesNeverPairedFromUnreachable(t *testing.T) {
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}

	view := pairModel(t, store).pairPanelView(100, 28)
	if !strings.Contains(view, "nothing paired yet") {
		t.Errorf("empty store should read as never paired:\n%s", view)
	}

	if err := store.Remember({DeviceID: "DEV1", Addr: "10.0.0.5:1", Label: "Pixel 5"}); err != nil {
		t.Fatal(err)
	}
	view = pairModel(t, store).pairPanelView(100, 28)
	for _, want := range []string{"none of 1 known device(s) is advertising", "Known, not advertising", "10.0.0.5:1", "Pixel 5", "last seen just now"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "nothing paired yet") {
		t.Errorf("known devices should not read as never paired:\n%s", view)
	}
}

func TestForgetKnownRow(t *testing.T) {
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Remember({DeviceID: "DEV1", Addr: "10.0.0.5:1"}); err != nil {
		t.Fatal(err)
	}
	m := pairModel(t, store)

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if cmd == nil {
		t.Fatal("d on a known row should forget it")
	}
	next, _ = next.Update(cmd())
	if got := store.List(); len(got) != 0 {
		t.Errorf("store still holds %+v after d", got)
	}
	if rows := next.(Model).pairRows(); len(rows) != 0 {
		t.Errorf("panel still lists %+v", rows)
	}
}

// A forget that cannot be saved says why; the device is still listed in the
// file, so the next start shows it again.
func TestForgetThatCannotBeSavedIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := known.Load(filepath.Join(dir, "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Remember({DeviceID: "DEV1", Addr: "10.0.0.5:1", Label: "Tablet"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}

	m := pairModel(t, store)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	next, _ = next.Update(cmd())
	m = next.(Model)
	if m.pairErr == nil || !strings.Contains(ansi.Strip(m.pairStatusBar()), "permission denied") {
		t.Errorf("pairErr = %v, bar %q", m.pairErr, ansi.Strip(m.pairStatusBar()))
	}
	again, err := known.Load(filepath.Join(dir, "known.json"))
	if err != nil || len(again.List()) != 1 {
		t.Errorf("file after a failed forget: %+v, %v", again.List(), err)
	}
}

// Without a store there is nothing to forget, and nothing to report.
func TestForgetWithoutAStore(t *testing.T) {
	t.Parallel()
	m := pairModel(t, nil)
	msg := m.forget({DeviceID: "DEV1"})()
	if got, ok := msg.(forgetMsg); !ok || got.err != nil || got.deviceID != "DEV1" {
		t.Errorf("forget without a store = %#v", msg)
	}
}

// Navigating past the visible rows in the pairing panel must scroll the list
// to keep the selected row on screen, and a short terminal must still show at
// least the selected row rather than hiding every row behind "… N more".
func TestPairRowListKeepsSelectedRowVisible(t *testing.T) {
	t.Parallel()
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for i := range 8 {
		if err := store.Remember(known.Device{
			DeviceID:      "DEV" + string(rune('A'+i)),
			Addr:          "10.0.0." + string(rune('1'+i)) + ":5555",
			Label:         "Phone-" + string(rune('A'+i)),
			LastConnected: base.Add(time.Duration(8-i) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}

	m := pairModel(t, store)
	m.pairSelected = 7
	// In a 10-row panel (height-6 = 4 rows), row 7 must scroll into view.
	view := ansi.Strip(m.pairRowList(m.pairRows(), 100, 10))
	if !strings.Contains(view, "▸ ") || !strings.Contains(view, "Phone-H") {
		t.Errorf("selected row Phone-H hidden when scrolled down:\n%s", view)
	}

	// In a short terminal with no mDNS services (pairPanelView passes height-3),
	// height-6 <= 0 must still show at least the selected row.
	m.pairSelected = 0
	shortView := ansi.Strip(m.pairPanelView(100, 8))
	if !strings.Contains(shortView, "▸ ") || !strings.Contains(shortView, "Phone-A") {
		t.Errorf("short pairing panel hid the selected row:\n%s", shortView)
	}
}

// When the pairing panel renders multiple groups and a reconnect summary inside
// a terminal, the full View() clips lines past bodyHeight. The scroll window
// must budget for actual header, group heading, and blank separator lines so
// the selected row is never clipped off the bottom of the panel.
func TestPairPanelViewKeepsSelectedRowWithinPanelHeight(t *testing.T) {
	t.Parallel()
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for i := range 16 {
		if err := store.Remember(known.Device{
			DeviceID:      "DEV" + string(rune('A'+i)),
			Addr:          "10.0.0." + string(rune('1'+(i%9))) + ":5555",
			Label:         "Phone-" + string(rune('A'+i)),
			LastConnected: base.Add(time.Duration(16-i) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}

	m := pairModel(t, store)
	m = sized(m, 80, 24)
	m.pairPanel = true
	m.services = []adb.MDNSService{
		{Name: "adb-PAIR1-aaa", Type: adb.ServicePairing, Addr: "10.0.1.1:37000"},
		{Name: "adb-CONN1-bbb", Type: adb.ServiceConnect, Addr: "10.0.1.2:40000"},
	}
	m.reconnected = []fleet.ReconnectResult{
		{Device: known.Device{DeviceID: "DEVA"}, Addr: "10.0.0.1:5555", Connected: true},
	}

	// Row 14 is Phone-M (2 live mDNS rows + 12 known rows ahead of it).
	// On an 80x24 terminal (bodyHeight=21), showing all 3 groups without
	// budgeting their headings pushes row 14 past the bottom border clip.
	m.pairSelected = 14
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "▸ ") || !strings.Contains(view, "Phone-M") {
		t.Errorf("selected row Phone-M clipped off 80x24 pairing panel View():\n%s", view)
	}
}

// A known device that adb auto-attached by its mDNS name (rather than by its
// saved host:port) is still online in the fleet and must be labelled
// "attached" in the pairing panel's "Known, not advertising" section.
func TestPairPanelMarksMDNSAttachedKnownDevice(t *testing.T) {
	t.Parallel()
	for _, serial := range []string{
		"adb-DEV1-xyz._adb-tls-connect._tcp",
		"adb-DEV1-xyz (2)._adb-tls-connect._tcp",
	} {
		t.Run(serial, func(t *testing.T) {
			store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Remember(known.Device{
				DeviceID:      "DEV1",
				Addr:          "10.0.0.5:42137",
				Label:         "Pixel 10",
				LastConnected: time.Now().Add(-10 * time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
			m := pairModel(t, store)
			m.devices = []adb.Device{{Serial: serial, State: "device", Model: "Pixel_10"}}

			view := ansi.Strip(m.pairPanelView(100, 28))
			if !strings.Contains(view, "attached") {
				t.Errorf("known device attached as %q should show \"attached\":\n%s", serial, view)
			}
			if strings.Contains(view, "last seen") {
				t.Errorf("known device attached as %q should not show \"last seen\":\n%s", serial, view)
			}
		})
	}
}
