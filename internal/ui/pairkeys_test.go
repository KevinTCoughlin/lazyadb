package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

// fakeADB is a stand-in adb whose answers live in files the test can change
// between steps: `devices` and `services` are printed for `adb devices -l`
// and `adb mdns services`, and pair/connect/disconnect print <cmd>.out (or a
// success line), <cmd>.err on stderr, and exit with <cmd>.exit.
type fakeADB struct {
	t   *testing.T
	dir string
}

func newFakeADB(t *testing.T) fakeADB {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
d='` + dir + `'
printf '%s\n' "$*" >> "$d/args"
case "$1" in
devices) printf 'List of devices attached\n'; cat "$d/devices" 2>/dev/null; exit 0 ;;
mdns) printf 'List of discovered mdns services\n'; cat "$d/services" 2>/dev/null; exit 0 ;;
pair|connect|disconnect)
	if [ -f "$d/$1.out" ]; then cat "$d/$1.out"
	elif [ "$1" = pair ]; then echo "Successfully paired to $2 [guid=adb-NEW-x]"
	elif [ "$1" = connect ]; then echo "connected to $2"
	else echo "disconnected $2"; fi
	[ -f "$d/$1.err" ] && cat "$d/$1.err" >&2
	exit "$(cat "$d/$1.exit" 2>/dev/null || echo 0)" ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakeADB{t: t, dir: dir}
}

func (f fakeADB) set(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// calls is every adb invocation so far, one "arg arg …" string each.
func (f fakeADB) calls() []string {
	raw, err := os.ReadFile(filepath.Join(f.dir, "args"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func (f fakeADB) called(prefix string) bool {
	for _, c := range f.calls() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func newStore(t *testing.T, devices ...known.Device) *known.Store {
	t.Helper()
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if err := store.Remember(d); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// panelOver opens the pairing panel with w, as a user would, over a fleet
// backed by adb, and applies the first discovery.
func panelOver(t *testing.T, fake fakeADB, store *known.Store) Model {
	t.Helper()
	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, store)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return key(t, model.(Model), "w")
}

// key presses one key and runs whatever it started.
func key(t *testing.T, m Model, k string) Model {
	t.Helper()
	var msg tea.KeyMsg
	switch k {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "ctrl+c":
		msg = tea.KeyMsg{Type: tea.KeyCtrlC}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	next, cmd := m.Update(msg)
	return drain(t, next.(Model), cmd)
}

// drain runs cmd and feeds its messages back through Update until nothing is
// left. Commands that do not finish promptly are timers (the discovery and
// refresh ticks) or the log reader; those are dropped, so a test only sees
// the work a key press actually did.
func drain(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 100 {
			t.Fatal("commands never settled")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		msg, ok := runCmd(next)
		if !ok {
			continue
		}
		switch msg := msg.(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
		default:
			updated, follow := m.Update(msg)
			m = updated.(Model)
			queue = append(queue, follow)
		}
	}
	return m
}

func runCmd(cmd tea.Cmd) (tea.Msg, bool) {
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		return msg, true
	case <-time.After(500 * time.Millisecond):
		return nil, false
	}
}

const (
	svcPairing = "adb-NEW-x\t_adb-tls-pairing._tcp\t10.0.0.7:37000\n"
	svcConnect = "adb-LIVE-y\t_adb-tls-connect._tcp\t10.0.0.5:42137\n"
)

func TestPairPanelCursorStaysOnRows(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	m := panelOver(t, fake, nil)
	// Nothing listed: every key that acts on a row is a no-op.
	for _, k := range []string{"j", "k", "enter", "d"} {
		m = key(t, m, k)
		if m.pairSelected != 0 || m.mode != modeNormal || m.pairBusy {
			t.Fatalf("%s on an empty panel: selected=%d mode=%d busy=%v", k, m.pairSelected, m.mode, m.pairBusy)
		}
	}

	fake.set("services", svcPairing+svcConnect)
	m = key(t, m, "r")
	for range 5 {
		m = key(t, m, "j")
	}
	if m.pairSelected != 1 {
		t.Errorf("j past the end: selected = %d, want 1", m.pairSelected)
	}
	m = key(t, m, "up")
	m = key(t, m, "k")
	m = key(t, m, "k")
	if m.pairSelected != 0 {
		t.Errorf("k past the top: selected = %d, want 0", m.pairSelected)
	}
	// d on a device waiting to pair has nothing to disconnect.
	if m = key(t, m, "d"); fake.called("disconnect") {
		t.Error("d on a pairable row ran adb disconnect")
	}
}

func TestPairWithCodeEndToEnd(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcPairing+"adb-NEW-x\t_adb-tls-connect._tcp\t10.0.0.7:41000\n")
	fake.set("devices", "10.0.0.7:41000\tdevice product:p model:Pixel_9 device:d transport_id:7\n")
	store := newStore(t)
	m := panelOver(t, fake, store)

	m = key(t, m, "enter")
	if m.mode != modePairCode || m.pairAddr != "10.0.0.7:37000" {
		t.Fatalf("enter on a pairable row: mode=%d pairAddr=%q, want the code prompt for it", m.mode, m.pairAddr)
	}
	if bar := m.pairStatusBar(); !strings.Contains(bar, "pairing code for 10.0.0.7:37000") {
		t.Errorf("status bar = %q", bar)
	}

	m = key(t, m, "123456")
	m = key(t, m, "enter")
	if m.mode != modeNormal || m.pairBusy || m.pairErr != nil {
		t.Fatalf("after pairing: mode=%d busy=%v err=%v", m.mode, m.pairBusy, m.pairErr)
	}
	if !fake.called("pair 10.0.0.7:37000 123456") || !fake.called("connect 10.0.0.7:41000") {
		t.Errorf("adb calls = %q", fake.calls())
	}
	view := m.View()
	for _, want := range []string{"✓ connected 10.0.0.7:41000", "(paired on 10.0.0.7:37000)"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	got := store.List()
	if len(got) != 1 || got[0].DeviceID != "NEW" || got[0].Addr != "10.0.0.7:41000" {
		t.Errorf("store = %+v, want NEW at its connect address", got)
	}
}

func TestManualAddressFlow(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	m := panelOver(t, fake, nil)

	// An empty address goes nowhere, and leaves the panel usable.
	m = key(t, m, "m")
	if m.mode != modePairAddr {
		t.Fatalf("m: mode = %d, want the address prompt", m.mode)
	}
	if bar := m.pairStatusBar(); !strings.Contains(bar, "device address (host:port)") {
		t.Errorf("status bar = %q", bar)
	}
	m = key(t, m, "   ")
	m = key(t, m, "enter")
	if m.mode != modeNormal || !m.pairPanel {
		t.Fatalf("blank address: mode=%d panel=%v, want back on the panel", m.mode, m.pairPanel)
	}

	// Surrounding spaces are trimmed, then the code prompt follows. A blank
	// code does not run adb pair.
	m = key(t, m, "m")
	m = key(t, m, " 10.0.0.9:37001 ")
	m = key(t, m, "enter")
	if m.mode != modePairCode || m.pairAddr != "10.0.0.9:37001" {
		t.Fatalf("mode=%d pairAddr=%q, want the code prompt for the typed address", m.mode, m.pairAddr)
	}
	if m.input.Value() != "" {
		t.Errorf("code prompt starts with %q, want empty", m.input.Value())
	}
	m = key(t, m, "enter")
	if m.mode != modeNormal || m.pairBusy || fake.called("pair") {
		t.Errorf("blank code: mode=%d busy=%v calls=%q", m.mode, m.pairBusy, fake.calls())
	}
}

func TestEscapeMidFlowPairsNothing(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcPairing)
	m := panelOver(t, fake, nil)

	for _, flow := range [][]string{
		{"m", "10.0.0.9:3", "esc"},
		{"m", "10.0.0.9:3", "enter", "1234", "esc"},
		{"enter", "1234", "esc"},
	} {
		for _, k := range flow {
			m = key(t, m, k)
		}
		if m.mode != modeNormal || !m.pairPanel || m.pairBusy {
			t.Errorf("%q: mode=%d panel=%v busy=%v, want back on the open panel", flow, m.mode, m.pairPanel, m.pairBusy)
		}
		if m.input.Value() != "" || m.input.Focused() {
			t.Errorf("%q: prompt left holding %q (focused %v)", flow, m.input.Value(), m.input.Focused())
		}
	}
	if fake.called("pair") {
		t.Errorf("esc still paired: %q", fake.calls())
	}

	// A second esc closes the panel; a third key is back on the device list.
	m = key(t, m, "esc")
	if m.pairPanel {
		t.Error("esc on the panel did not close it")
	}
	if m = key(t, m, "w"); !m.pairPanel {
		t.Error("w did not reopen the panel")
	}
	if m = key(t, m, "w"); m.pairPanel {
		t.Error("w did not close the panel")
	}
}

func TestWrongCodeIsReportedAndClears(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcPairing)
	fake.set("pair.out", "Failed: Wrong password or connection was dropped.\n")
	m := panelOver(t, fake, nil)

	m = key(t, m, "enter")
	m = key(t, m, "000000")
	m = key(t, m, "enter")
	if m.pairErr == nil || !strings.Contains(m.pairErr.Error(), "Wrong password") {
		t.Fatalf("pairErr = %v, want adb's reason", m.pairErr)
	}
	// The discovery that follows a pair must not clear the failure.
	if bar := m.pairStatusBar(); !strings.Contains(bar, "Wrong password") {
		t.Errorf("status bar = %q", bar)
	}
	if m.pairResult != nil {
		t.Errorf("pairResult = %+v after a failed pair", m.pairResult)
	}
	if m = key(t, m, "r"); m.pairErr != nil {
		t.Errorf("r kept the old error: %v", m.pairErr)
	}
}

func TestConnectAndDisconnectLiveRow(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcConnect)
	store := newStore(t, {DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"})
	m := panelOver(t, fake, store)

	rows := m.pairRows()
	if len(rows) != 1 || rows[0].kind != rowConnectable {
		t.Fatalf("rows = %+v, want the live row only", rows)
	}
	m = key(t, m, "enter")
	if !fake.called("connect 10.0.0.5:42137") || m.pairResult == nil || !m.pairResult.Connected {
		t.Fatalf("enter on a connectable row: calls=%q result=%+v", fake.calls(), m.pairResult)
	}

	m = key(t, m, "d")
	if !fake.called("disconnect 10.0.0.5:42137") {
		t.Errorf("d did not disconnect: %q", fake.calls())
	}
	if got := store.List(); len(got) != 0 {
		t.Errorf("d kept %+v in the store", got)
	}
	if m.pairErr != nil {
		t.Errorf("pairErr = %v", m.pairErr)
	}

	// A failed disconnect keeps the device remembered.
	store = newStore(t, {DeviceID: "LIVE", Addr: "10.0.0.5:40000"})
	fake.set("disconnect.out", "error: no such device '10.0.0.5:42137'\n")
	fake.set("disconnect.exit", "1")
	m = key(t, panelOver(t, fake, store), "d")
	if m.pairErr == nil || len(store.List()) != 1 {
		t.Errorf("failed disconnect: pairErr=%v store=%+v", m.pairErr, store.List())
	}
}

func TestDisconnectLiveRowClearsUnreachable(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcConnect)

	store := newStore(t, {DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"})
	m := panelOver(t, fake, store)
	m.unreachable = []fleet.ReconnectResult{
		{
			Device: known.Device{DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"},
			Addr:   "10.0.0.5:40000",
			Err:    errors.New("failed to connect to '10.0.0.5:40000': Connection refused"),
		},
		{
			Device: known.Device{DeviceID: "OTHER", Addr: "10.0.0.5:42137", Label: "Tablet"},
			Addr:   "10.0.0.5:42137",
			Err:    errors.New("failed to connect to '10.0.0.5:42137': No route to host"),
		},
	}

	m = key(t, m, "d")
	if m.pairErr != nil {
		t.Fatalf("d failed: %v", m.pairErr)
	}
	if len(store.List()) != 0 {
		t.Fatalf("d kept %+v in the store", store.List())
	}
	if len(m.unreachable) != 1 || m.unreachable[0].Device.DeviceID != "OTHER" {
		t.Errorf("unreachable = %+v, want only OTHER kept after disconnecting/forgetting LIVE", m.unreachable)
	}

	// A failed disconnect keeps the device's startup failure visible.
	store = newStore(t, {DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"})
	fake.set("disconnect.out", "error: no such device '10.0.0.5:42137'\n")
	fake.set("disconnect.exit", "1")
	m = panelOver(t, fake, store)
	m.unreachable = []fleet.ReconnectResult{
		{
			Device: known.Device{DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"},
			Addr:   "10.0.0.5:40000",
			Err:    errors.New("failed to connect to '10.0.0.5:40000': Connection refused"),
		},
	}
	m = key(t, m, "d")
	if m.pairErr == nil || len(m.unreachable) != 1 {
		t.Errorf("failed disconnect: pairErr=%v unreachable=%+v, want error and unreachable kept", m.pairErr, m.unreachable)
	}
}

func TestConnectLiveRowRemembersDeviceAndClearsUnreachable(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcConnect)

	// A known device whose port rotated since startup: connecting via its live
	// mDNS row must persist the new address, refresh LastConnected while
	// keeping its label, and clear the stale startup-unreachable failure.
	old := time.Now().Add(-48 * time.Hour)
	store := newStore(t, {DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5", LastConnected: old})
	m := panelOver(t, fake, store)
	m.unreachable = []fleet.ReconnectResult{
		{
			Device: known.Device{DeviceID: "LIVE", Addr: "10.0.0.5:40000", Label: "Pixel 5"},
			Addr:   "10.0.0.5:40000",
			Err:    errors.New("failed to connect to '10.0.0.5:40000': Connection refused"),
		},
	}

	m = key(t, m, "enter")
	if m.pairErr != nil || m.pairResult == nil || !m.pairResult.Connected {
		t.Fatalf("enter on connectable row: err=%v result=%+v", m.pairErr, m.pairResult)
	}
	got := store.List()
	if len(got) != 1 || got[0].DeviceID != "LIVE" || got[0].Addr != "10.0.0.5:42137" || got[0].Label != "Pixel 5" || !got[0].LastConnected.After(old) {
		t.Errorf("store = %+v, want LIVE updated to 10.0.0.5:42137 with refreshed LastConnected and Pixel 5 label", got)
	}
	if len(m.unreachable) != 0 {
		t.Errorf("unreachable = %+v, want stale startup failure cleared after connecting via mDNS", m.unreachable)
	}

	// Connecting to a newly discovered mDNS device (e.g. paired outside
	// lazyadb) must also record it in the known-devices store.
	emptyStore := newStore(t)
	m2 := panelOver(t, fake, emptyStore)
	m2 = key(t, m2, "enter")
	if m2.pairErr != nil || m2.pairResult == nil || !m2.pairResult.Connected {
		t.Fatalf("enter on new connectable row: err=%v result=%+v", m2.pairErr, m2.pairResult)
	}
	if got := emptyStore.List(); len(got) != 1 || got[0].DeviceID != "LIVE" || got[0].Addr != "10.0.0.5:42137" {
		t.Errorf("emptyStore = %+v, want LIVE remembered at 10.0.0.5:42137", got)
	}
}

func TestConnectKnownRow(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	old := time.Now().Add(-48 * time.Hour)
	store := newStore(t, {DeviceID: "ASLEEP", Addr: "10.0.0.9:40000", Label: "Tablet", LastConnected: old})
	m := panelOver(t, fake, store)

	if view := m.View(); !strings.Contains(view, "last seen 2d ago") {
		t.Errorf("view does not say when the device was last seen:\n%s", view)
	}
	m = key(t, m, "enter")
	if !fake.called("connect 10.0.0.9:40000") || m.pairErr != nil {
		t.Fatalf("calls=%q pairErr=%v", fake.calls(), m.pairErr)
	}
	if got := store.List(); len(got) != 1 || !got[0].LastConnected.After(old) || got[0].Label != "Tablet" {
		t.Errorf("store = %+v, want LastConnected refreshed and the label kept", got)
	}

	fake.set("connect.out", "failed to connect to '10.0.0.9:40000': Connection refused\n")
	m = key(t, m, "enter")
	if m.pairErr == nil || !strings.Contains(m.pairErr.Error(), "connect 10.0.0.9:40000") {
		t.Errorf("pairErr = %v, want the address that failed", m.pairErr)
	}
	if m.pairBusy {
		t.Error("still busy after the connect finished")
	}

	// A device stored without an address cannot be connected to.
	store = newStore(t, {DeviceID: "NOADDR", Label: "Old"})
	m = panelOver(t, fake, store)
	if view := m.View(); !strings.Contains(view, "(no saved address)") {
		t.Errorf("view:\n%s", view)
	}
	if m = key(t, m, "enter"); m.pairErr == nil {
		t.Error("connecting a device with no address reported no error")
	}
}

// A device that stops advertising while the panel is open takes its row
// with it; the cursor must land on a row that still exists, and a prompt
// already open for it must still pair with the address it was opened for.
func TestDeviceLeavesWhilePanelIsOpen(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcPairing+svcConnect+"adb-OTHER-z\t_adb-tls-connect._tcp\t10.0.0.6:42000\n")
	fake.set("devices", "10.0.0.5:42137\tdevice product:p model:Pixel_5 device:d transport_id:1\n")
	store := newStore(t, {DeviceID: "GONE", Addr: "10.0.0.5:42137", Label: "Pixel 5"})
	m := panelOver(t, fake, store)
	m = drain(t, m, m.refresh())

	m = key(t, m, "j")
	m = key(t, m, "j")
	if m.pairSelected != 2 {
		t.Fatalf("selected = %d, want the last row", m.pairSelected)
	}

	// Both connect services disappear, and USB-less adb drops the device.
	fake.set("services", svcPairing)
	fake.set("devices", "")
	m = key(t, m, "r")
	m = drain(t, m, m.refresh())
	rows := m.pairRows()
	if m.pairSelected >= len(rows) {
		t.Fatalf("selected = %d with %d rows", m.pairSelected, len(rows))
	}
	if view := m.View(); strings.Contains(view, "attached") || !strings.Contains(view, "last seen") {
		t.Errorf("a dropped device still reads as attached:\n%s", view)
	}

	// The pairing service vanishes while its code prompt is open.
	m = key(t, m, "k")
	m = key(t, m, "k")
	m = key(t, m, "enter")
	fake.set("services", "")
	m = drain(t, m, m.discover())
	if m.mode != modePairCode {
		t.Fatalf("the code prompt closed under the user: mode = %d", m.mode)
	}
	m = key(t, m, "123456")
	m = key(t, m, "enter")
	if !fake.called("pair 10.0.0.7:37000 123456") {
		t.Errorf("pair went elsewhere: %q", fake.calls())
	}

	// Everything goes: nothing advertising, and nothing remembered.
	fake.set("pair.out", "Failed: Wrong password or connection was dropped.\n")
	m = drain(t, m, m.pair(m.pairAddr, "123456"))
	if err := store.Forget("GONE"); err != nil {
		t.Fatal(err)
	}
	m = key(t, m, "r")
	if m.pairSelected != 0 {
		t.Errorf("selected = %d on an empty list", m.pairSelected)
	}
	if m = key(t, m, "enter"); m.mode != modeNormal || m.pairBusy {
		t.Errorf("enter on an empty list: mode=%d busy=%v", m.mode, m.pairBusy)
	}
}

func TestAttachedKnownDeviceSaysSo(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("devices", "10.0.0.9:40000\tdevice product:p model:Tab device:d transport_id:1\n")
	store := newStore(t, {DeviceID: "TAB", Addr: "10.0.0.9:40000", Label: "Tab"})
	m := panelOver(t, fake, store)
	m = drain(t, m, m.refresh())
	if view := m.View(); !strings.Contains(view, "attached") {
		t.Errorf("a device reattached through its saved address should read as attached:\n%s", view)
	}
}

func TestQuitFromPairPanel(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"q", "ctrl+c"} {
		fake := newFakeADB(t)
		m := panelOver(t, fake, nil)
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		if k == "ctrl+c" {
			next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		}
		if !next.(Model).quitting || cmd == nil {
			t.Errorf("%s did not quit", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%s: cmd is not tea.Quit", k)
		}
	}

	// From the QR view too, cancelling the attempt on the way out.
	m := key(t, panelOver(t, newFakeADB(t), nil), "p")
	ctx := m.qr.cancel
	if ctx == nil {
		t.Fatal("QR attempt has no cancel")
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if got := next.(Model); !got.quitting || got.qr != nil {
		t.Errorf("q from the QR view: quitting=%v qr=%v", got.quitting, got.qr)
	}
}

func TestQRStatusBarAndRetry(t *testing.T) {
	t.Parallel()
	m := pairModel(t, nil)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)
	if bar := m.pairStatusBar(); !strings.Contains(bar, "scan with the phone") {
		t.Errorf("status bar = %q", bar)
	}
	first := m.qr.id
	next, _ = m.Update(qrDoneMsg{id: first, err: context.DeadlineExceeded})
	m = next.(Model)
	if bar := m.pairStatusBar(); !strings.Contains(bar, "p: new code") || strings.Contains(bar, "scan with the phone") {
		t.Errorf("status bar after a failure = %q", bar)
	}
	// Other keys do nothing on the QR view.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if cmd != nil || next.(Model).qr == nil {
		t.Error("j on the QR view did something")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)
	if m.qr == nil || m.qr.id == first || m.qr.err != nil {
		t.Errorf("p after a failure should start a fresh attempt: %+v", m.qr)
	}
	m.cancelQR()
}

func TestReconnectSummary(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	store := newStore(t)
	m := panelOver(t, fake, store)
	m = drain(t, m, func() tea.Msg {
		return reconnectMsg{results: []fleet.ReconnectResult{
			{Device: {DeviceID: "A", Label: "A"}, Addr: "10.0.0.1:1", Connected: true},
			{Device: {DeviceID: "B"}, Addr: "10.0.0.2:2", Connected: true, Rediscovered: true},
			{Device: {DeviceID: "C"}, Addr: "10.0.0.3:3"},
		}}
	})
	if view := m.View(); !strings.Contains(view, "reattached 2/3 known device(s), 1 on a new port, 1 unreachable") {
		t.Errorf("view:\n%s", view)
	}
	// Only the connected ones are written back.
	var ids []string
	for _, d := range store.List() {
		ids = append(ids, d.DeviceID)
	}
	if strings.Join(ids, ",") != "A,B" && strings.Join(ids, ",") != "B,A" {
		t.Errorf("store = %v, want A and B", ids)
	}
}

// Device names come from adb (models, mDNS instance names) and from
// known.json, which older builds wrote before any of it was cleaned. Long,
// wide, or hostile text must stay inside the panel and must never reach the
// terminal as a control sequence.
func TestPairPanelWithHostileDeviceText(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services",
		"adb-\x1b]52;c;cGF3bmVk\x07-x\t_adb-tls-connect._tcp\t10.0.0.5:42137\n"+
			"adb-📱测试设备一号很长很长很长很长很长很长很长很长很长很长很长很长-y\t_adb-tls-pairing._tcp\t10.0.0.6:37000\n")

	dir := t.TempDir()
	path := filepath.Join(dir, "known.json")
	// What a build before the sanitizer could have saved.
	raw := `[
	{"device_id":"OLD\u001b[2J","addr":"10.0.0.9:40000\u001b[H","label":"Evil\u001b]0;pwned\u0007 \u009b31m tablet","last_connected":"2026-01-01T00:00:00Z"},
	{"device_id":"LONG","addr":"10.0.0.8:40000","label":"` + strings.Repeat("ｗｉｄｅ📱", 30) + `","last_connected":"2026-01-02T00:00:00Z"}
]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := known.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m := panelOver(t, fake, store)

	for _, width := range []int{40, 80, 200} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m = next.(Model)
		view := m.View()
		assertDrawable(t, view)
		lines := strings.Split(view, "\n")
		// The status bar is the last row. Bubble Tea clips a row at the
		// terminal edge, but the trailing padding JoinVertical adds to the
		// rows above it would otherwise read as overflow.
		for i, line := range lines[:len(lines)-1] {
			if w := lipgloss.Width(strings.TrimRight(line, " ")); w > width {
				t.Errorf("width %d: line %d is %d cells: %q", width, i, w, line)
			}
		}
	}

	// Connecting to the hostile row reports its address in an error; that
	// must be clean too.
	fake.set("connect.out", "failed to connect\n")
	for range 3 {
		m = key(t, m, "j")
	}
	m = key(t, m, "enter")
	assertDrawable(t, m.View())
}

// assertDrawable fails on any C0 control other than a newline, DEL, or a C1
// control. Tests run without a color profile, so lipgloss itself emits none.
func assertDrawable(t *testing.T, s string) {
	t.Helper()
	for i, r := range s {
		if (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Fatalf("control character %U at byte %d reaches the terminal:\n%q", r, i, s)
		}
	}
}

// Errors from adb can span lines (stderr from a daemon that had to start, for
// one). The status bar is one row; a second row pushes the panel's top
// border off the screen.
func TestMultilineErrorKeepsTheLayout(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	fake.set("services", svcPairing)
	fake.set("pair.out", "")
	fake.set("pair.err", "* daemon not running; starting now at tcp:5037\n* daemon started successfully\nerror: protocol fault (couldn't read status): Connection reset by peer\n")
	fake.set("pair.exit", "1")
	m := panelOver(t, fake, nil)
	m = key(t, m, "enter")
	m = key(t, m, "123456")
	m = key(t, m, "enter")
	if m.pairErr == nil {
		t.Fatal("pair should have failed")
	}
	view := m.View()
	if got := strings.Count(view, "\n") + 1; got != m.height {
		t.Errorf("view is %d rows on a %d-row terminal:\n%s", got, m.height, view)
	}
	if !strings.Contains(view, "Connection reset by peer") {
		t.Errorf("the reason is gone:\n%s", view)
	}

	// The device list's status bar has the same shape.
	m = key(t, m, "esc")
	m.err = m.pairErr
	if got := strings.Count(m.View(), "\n") + 1; got != m.height {
		t.Errorf("device list is %d rows on a %d-row terminal", got, m.height)
	}
}

// Closing the panel and opening it again before the next sweep used to leave
// the first opening's timer running beside the new one, so every quick
// reopen added another `adb mdns services` every two seconds.
func TestReopeningThePanelKeepsOneDiscoveryTimer(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	var timers []tea.Cmd
	open := func() {
		var cmd tea.Cmd
		model, cmd = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
		batch, ok := cmd().(tea.BatchMsg)
		if !ok {
			t.Fatalf("w returned %T, want a batch", cmd())
		}
		timers = append(timers, batch...)
	}
	open()
	model, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	open()

	// Fire every timer the two openings started, then see how many keep
	// sweeping.
	ticks := make(chan tea.Msg, len(timers))
	for _, c := range timers {
		go func() { ticks <- c() }()
	}
	deadline := time.After(discoverInterval + 2*time.Second)
	running := 0
	for range timers {
		select {
		case msg := <-ticks:
			if _, ok := msg.(discoverTickMsg); !ok {
				continue
			}
			if _, cmd := model.Update(msg); cmd != nil {
				running++
			}
		case <-deadline:
			t.Fatal("timers never fired")
		}
	}
	if running != 1 {
		t.Errorf("%d discovery timers running after a reopen, want 1", running)
	}
}

// Every screen fills the terminal exactly: one row more and Bubble Tea drops
// the top one, which was the panels' top border on every frame.
func TestViewFillsTheTerminal(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{80, 24}, {120, 40}, {60, 12}} {
		m := modelWithLines(t, 50)
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(Model)
		m.devices = []adb.Device{{Serial: "a", State: "device"}}
		if got := strings.Count(m.View(), "\n") + 1; got != size[1] {
			t.Errorf("%dx%d device list: %d rows", size[0], size[1], got)
		}
		m.pairPanel = true
		if got := strings.Count(m.View(), "\n") + 1; got != size[1] {
			t.Errorf("%dx%d pairing panel: %d rows", size[0], size[1], got)
		}
	}
}

// FuzzPairPanel drives the pairing panel with arbitrary keys, typed text,
// discoveries, device lists and results, with device text from the fuzzer.
// Whatever happens, the cursor stays on a row, the screen keeps its size,
// and no control character reaches the terminal.
func FuzzPairPanel(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, "Pixel 5|adb-ID-x|10.0.0.5:5555")
	f.Add([]byte{12, 12, 1, 1, 6, 0, 3, 3, 7}, "测试设备📱|\x1b]52;c;eA==\x07|10.0.0.9:1\x1b[2J")
	f.Add([]byte{9, 4, 4, 13, 10, 2, 2, 11}, strings.Repeat("ｗｉｄｅ", 40)+"|a-b-c|::1:5")
	f.Add([]byte{6, 3, 8, 3, 7, 4}, "\t\r\n|\u009b31m|\x7f")
	f.Fuzz(func(t *testing.T, ops []byte, text string) {
		if len(ops) > 64 {
			ops = ops[:64]
		}
		// Device text reaches the panel cleaned, by the adb package or by
		// known.Load (both fuzzed on their own). Typed text is raw: the
		// prompt has to cope with whatever is pasted into it.
		typed := strings.Split(text, "|")
		words := strings.Split(adb.CleanLine(text), "|")
		word := func(i int) string { return words[i%len(words)] }

		store, _ := known.Load("")
		var model tea.Model = New(context.Background(), fleet.New(nil, 1), time.Second, adb.InstallOptions{}, 0, store)
		model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		m := model.(Model)
		m.pairPanel = true
		defer m.cancelQR()

		apply := func(msg tea.Msg) {
			next, _ := m.Update(msg)
			m = next.(Model)
		}
		for i, op := range ops {
			w := word(i)
			switch op % 16 {
			case 0:
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
			case 1:
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
			case 2:
				apply(tea.KeyMsg{Type: tea.KeyEnter})
			case 3:
				apply(tea.KeyMsg{Type: tea.KeyEsc})
			case 4:
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
			case 5:
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
			case 6:
				// Typed or pasted text, which may hold anything.
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(typed[i%len(typed)]), Paste: op&16 != 0})
			case 7:
				apply(discoverMsg{services: []adb.MDNSService{
					{Name: "adb-" + w + "-x", Type: adb.ServiceConnect, Addr: word(i+1) + ":1"},
					{Name: w, Type: adb.ServicePairing, Addr: "10.0.0.7:2"},
				}})
			case 8:
				apply(discoverMsg{})
			case 9:
				_ = store.Remember({DeviceID: w, Addr: word(i + 2), Label: word(i + 1)})
			case 10:
				apply(forgetMsg{err: store.Forget(w)})
			case 11:
				apply(devicesMsg{devices: []adb.Device{{Serial: word(i + 2), State: "device", Model: w}}})
			case 12:
				apply(pairDoneMsg{result: {PairAddr: w, ConnectAddr: word(i + 1), DeviceID: word(i + 2), Connected: true}})
			case 13:
				apply(pairDoneMsg{err: errors.New(w + "\n" + word(i+1))})
			case 14:
				apply(knownConnectMsg{result: {Device: {DeviceID: w}, Addr: word(i + 1), Err: errors.New(word(i + 2))}})
			case 15:
				apply(tea.WindowSizeMsg{Width: 20 + int(op), Height: 12 + int(op)%40})
			}

			if !m.pairPanel {
				apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
			}
			if n := len(m.pairRows()); m.pairSelected < 0 || m.pairSelected >= max(n, 1) {
				t.Fatalf("op %d: selected %d of %d rows", i, m.pairSelected, n)
			}
			view := m.View()
			assertDrawable(t, view)
			if rows := strings.Count(view, "\n") + 1; rows > m.height {
				t.Fatalf("op %d: %d rows on a %d-row terminal:\n%s", i, rows, m.height, view)
			}
			for _, row := range strings.Split(view, "\n") {
				if w := lipgloss.Width(row); w > m.width {
					t.Fatalf("op %d: a %d-cell row on a %d-column terminal:\n%s", i, w, m.width, view)
				}
			}
		}
	})
}
