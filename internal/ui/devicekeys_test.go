package ui

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// logRows is the log panel's viewport as plain text, one string per row.
func logRows(m Model) []string {
	return strings.Split(ansi.Strip(m.vp.View()), "\n")
}

// logShows reports whether any row of the log viewport contains text.
func logShows(m Model, text string) bool {
	for _, row := range logRows(m) {
		if strings.Contains(row, text) {
			return true
		}
	}
	return false
}

// twoDeviceLog is a model at 120x30 with devices a and b, each of which has
// logged one line.
func twoDeviceLog(t *testing.T) Model {
	t.Helper()
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	m = send(m, "a", "from-a")
	m = send(m, "b", "from-b")
	return m
}

// With the log scoped to one device, moving the selection rescopes it. The
// panel title changed at once, but the rows under it stayed the previous
// device's until that device's next line happened to redraw them.
func TestScopedLogFollowsTheSelection(t *testing.T) {
	t.Parallel()
	m := twoDeviceLog(t)
	m = press(m, "a") // one device: a
	if !logShows(m, "from-a") || logShows(m, "from-b") {
		t.Fatalf("scoped to a, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}

	m = press(m, "j")
	if !logShows(m, "from-b") || logShows(m, "from-a") {
		t.Errorf("after j to b, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}
	m = press(m, "k")
	if !logShows(m, "from-a") || logShows(m, "from-b") {
		t.Errorf("after k back to a, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}

	// The wheel over the device panel moves the same selection.
	m = wheel(m, tea.MouseButtonWheelDown, 2)
	if !logShows(m, "from-b") || logShows(m, "from-a") {
		t.Errorf("after the wheel to b, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}
}

// The selected device leaving the list moves the selection, and with it the
// scoped log, onto the device that took its place.
func TestScopedLogFollowsTheSelectionWhenADeviceLeaves(t *testing.T) {
	t.Parallel()
	m := twoDeviceLog(t)
	m = press(m, "j")
	m = press(m, "a") // one device: b

	m = update(m, devices("a")) // b unplugged
	if !logShows(m, "from-a") {
		t.Errorf("b left, selection is on a, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}
}

// Lines that arrive before the first device listing are drawn with the
// serial; once the listing names the device, the column says so.
func TestDeviceListingRelabelsTheLog(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = send(m, "R3CN", "early")
	m = update(m, devicesMsg{devices: []adb.Device{{Serial: "R3CN", State: "device", Model: "Galaxy_A16"}}})
	if !logShows(m, "Galaxy A1") {
		t.Errorf("log still labelled by serial:\n%s", strings.Join(logRows(m), "\n"))
	}
}

func TestDeviceListCursorStopsAtBothEnds(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	for _, k := range []string{"j", "down", "k", "up"} {
		if m = key(t, m, k); m.selected != 0 {
			t.Fatalf("%s with no devices: selected = %d", k, m.selected)
		}
	}
	m = update(m, devices("a", "b", "c"))
	for range 5 {
		m = key(t, m, "down")
	}
	if m.selected != 2 {
		t.Errorf("down past the end: selected = %d, want 2", m.selected)
	}
	for range 5 {
		m = key(t, m, "k")
	}
	if m.selected != 0 {
		t.Errorf("k past the top: selected = %d, want 0", m.selected)
	}
	if panel := ansi.Strip(m.devicePanel(20)); !strings.Contains(panel, "▸ a") {
		t.Errorf("panel does not mark a as selected:\n%s", panel)
	}
}

// Scrolling keys belong to the log. In the device panel they move nothing,
// and the log keeps following its tail.
func TestLogKeysDoNothingInTheDevicePanel(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 40)
	m = update(m, devices("a"))
	for _, k := range []string{"pgup", "ctrl+u", "g", "pgdown", "ctrl+d", "G", "enter"} {
		next, _ := m.Update(keyMsg(k))
		m = next.(Model)
		if m.logSel != -1 || m.logFocus || m.selected != 0 {
			t.Fatalf("%s in the device panel: logSel=%d focus=%v selected=%d", k, m.logSel, m.logFocus, m.selected)
		}
	}
	if !logShows(m, "line 39") {
		t.Error("the log stopped following its tail")
	}
}

// keyMsg builds the message for a named key, including the ones key() does
// not know about.
func keyMsg(k string) tea.KeyMsg {
	switch k {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case "ctrl+d":
		return tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

func TestTabMovesFocusAndLeavingResumesTheTail(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 40)
	next, _ := m.Update(keyMsg("tab"))
	m = next.(Model)
	if !m.logFocus || !strings.Contains(m.statusBar(), "g/G: top/bottom") {
		t.Fatalf("tab: focus=%v bar=%q", m.logFocus, m.statusBar())
	}
	m = press(m, "g")
	if m.logSel != 0 || !logShows(m, "line 0") {
		t.Fatalf("g: logSel=%d", m.logSel)
	}
	next, _ = m.Update(keyMsg("tab"))
	m = next.(Model)
	if m.logFocus || m.logSel != -1 || !logShows(m, "line 39") {
		t.Errorf("tab back: focus=%v logSel=%d, tail shown=%v", m.logFocus, m.logSel, logShows(m, "line 39"))
	}
	if !strings.Contains(m.statusBar(), "j/k: device") {
		t.Errorf("device panel help missing: %q", m.statusBar())
	}
}

// e cycles all → warnings → errors → all, and the log header says which.
func TestLevelKeyCyclesAndFilters(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	for _, l := range []fleet.Line{
		{Serial: "a", Level: 'I', Tag: "T", Text: "info"},
		{Serial: "a", Level: 'W', Tag: "T", Text: "warn"},
		{Serial: "a", Level: 'E', Tag: "T", Text: "error"},
	} {
		next, _ := m.Update(linesMsg{l})
		m = next.(Model)
	}
	for _, step := range []struct {
		level  byte
		header string
		shown  []string
		hidden []string
	}{
		{'W', "≥W", []string{"warn", "error"}, []string{"info"}},
		{'E', "≥E", []string{"error"}, []string{"info", "warn"}},
		{0, "", []string{"info", "warn", "error"}, nil},
	} {
		m = press(m, "e")
		if m.minLevel != step.level {
			t.Fatalf("minLevel = %q, want %q", m.minLevel, step.level)
		}
		header := ansi.Strip(m.logPanel(80, 20))
		if step.header != "" && !strings.Contains(header, step.header) {
			t.Errorf("level %q: header %q", step.level, strings.SplitN(header, "\n", 2)[0])
		}
		if step.header == "" && strings.Contains(header, "≥") {
			t.Errorf("all levels: header %q still names one", strings.SplitN(header, "\n", 2)[0])
		}
		for _, s := range step.shown {
			if !logShows(m, s) {
				t.Errorf("level %q hides %q", step.level, s)
			}
		}
		for _, s := range step.hidden {
			if logShows(m, s) {
				t.Errorf("level %q shows %q", step.level, s)
			}
		}
	}
}

func TestScopeKeyNamesTheDeviceInTheHeader(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = update(m, devicesMsg{devices: []adb.Device{{Serial: "s1", State: "device", Model: "Pixel_10"}}})
	if h := ansi.Strip(m.logPanel(80, 20)); !strings.Contains(h, "fleet") {
		t.Fatalf("header %q", h)
	}
	m = press(m, "a")
	if h := ansi.Strip(m.logPanel(80, 20)); !strings.Contains(h, "Pixel 10") {
		t.Errorf("scoped header %q", h)
	}
	m = press(m, "a")
	if !m.allDevices {
		t.Error("a did not toggle back to the fleet")
	}
}

func TestClearEmptiesTheLogAndFollowsTheTail(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 20)
	m.logFocus = true
	m = press(m, "g")
	m = press(m, "c")
	if m.logs.Len() != 0 || m.logSel != -1 || logShows(m, "line") {
		t.Fatalf("c: len=%d logSel=%d", m.logs.Len(), m.logSel)
	}
	m = send(m, "a", "after")
	if !logShows(m, "after") {
		t.Error("a line after clearing is not shown")
	}
}

func TestQuitFromTheDeviceList(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"q", "ctrl+c"} {
		m := modelWithLines(t, 3)
		next, cmd := m.Update(keyMsg(k))
		if cmd == nil {
			t.Fatalf("%s returned no command", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%s did not quit", k)
		}
		if view := next.(Model).View(); view != "" {
			t.Errorf("%s left %q on screen", k, view)
		}
	}
}

// r rescans at once instead of waiting for the next poll.
func TestRescanKeyListsDevices(t *testing.T) {
	t.Parallel()
	fake := newFakeADB(t)
	m := panelOver(t, fake, nil)
	m = key(t, m, "esc") // close the pairing panel
	if m.pairPanel {
		t.Fatal("esc did not close the pairing panel")
	}
	fake.set("devices", "R3CN\tdevice model:Galaxy_A16\n")
	m = key(t, m, "r")
	if len(m.devices) != 1 || m.devices[0].Serial != "R3CN" {
		t.Fatalf("devices after r = %+v", m.devices)
	}
	if panel := ansi.Strip(m.devicePanel(20)); !strings.Contains(panel, "Galaxy A16") {
		t.Errorf("panel:\n%s", panel)
	}
}

// i with nothing to install to says so, rather than opening a prompt whose
// run would fail. Offline and unauthorized devices are never targets, and
// with the log scoped to one device only that one is.
func TestInstallKeyTargets(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = press(m, "i")
	if m.mode == modeInstallPrompt || !errors.Is(m.installErr, errNoTargets) {
		t.Fatalf("no devices: mode=%d err=%v", m.mode, m.installErr)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, errNoTargets.Error()) {
		t.Errorf("bar = %q", bar)
	}

	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "off", State: "offline"},
		{Serial: "on1", State: "device"},
		{Serial: "on2", State: "device"},
		{Serial: "unauth", State: "unauthorized"},
	}})
	m = press(m, "i")
	if m.mode != modeInstallPrompt || m.installErr != nil {
		t.Fatalf("online devices: mode=%d err=%v", m.mode, m.installErr)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "2 device(s)") {
		t.Errorf("prompt counts %q, want 2 device(s)", bar)
	}
	m = key(t, m, "esc")

	// Scoped to the offline device: nothing to install to.
	m = press(m, "a")
	m = press(m, "i")
	if !errors.Is(m.installErr, errNoTargets) {
		t.Errorf("scoped to an offline device: err=%v mode=%d", m.installErr, m.mode)
	}
	// esc clears the message.
	m = key(t, m, "esc")
	if m.installErr != nil {
		t.Errorf("esc kept %v", m.installErr)
	}
	m = press(m, "j")
	m = press(m, "i")
	if m.mode != modeInstallPrompt || !strings.Contains(ansi.Strip(m.statusBar()), "1 device(s)") {
		t.Errorf("scoped to on1: mode=%d bar=%q", m.mode, ansi.Strip(m.statusBar()))
	}
}

// The second line of a device row is its serial when it is online, and its
// state otherwise, since an offline serial is not something you can act on.
func TestDevicePanelRows(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	panel := ansi.Strip(m.devicePanel(20))
	if !strings.Contains(panel, "no devices attached") {
		t.Errorf("empty panel:\n%s", panel)
	}
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "R3CN", State: "device", Model: "Galaxy_A16"},
		{Serial: "10.0.0.5:5555", State: "unauthorized"},
	}})
	panel = ansi.Strip(m.devicePanel(20))
	for _, want := range []string{"▸ Galaxy A16", "  R3CN", "  10.0.0.5:5555", "  unauthorized"} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel lacks %q:\n%s", want, panel)
		}
	}

	// More devices than rows: the rest are counted, not drawn off the end.
	// Each device takes two rows, so ten rows hold the title, four devices
	// and the count. Counting devices as one row each drew seven of them,
	// fifteen rows in all, and pushed the top of the screen off.
	var serials []string
	for i := range 12 {
		serials = append(serials, string(rune('a'+i)))
	}
	m = update(m, devices(serials...))
	panel = ansi.Strip(m.devicePanel(10))
	if rows := strings.Count(panel, "\n") + 1; rows != 10 || !strings.Contains(panel, "… 8 more") {
		t.Errorf("overflow: %d rows\n%s", rows, panel)
	}

	// The selection stays on screen when it moves past the rows shown:
	// the list scrolls to it rather than selecting a device out of sight.
	for range 10 {
		m = press(m, "j")
	}
	panel = ansi.Strip(m.devicePanel(10))
	if rows := strings.Count(panel, "\n") + 1; rows != 10 || !strings.Contains(panel, "▸ k") || strings.Contains(panel, "  a\n") {
		t.Errorf("selection k off screen: %d rows\n%s", rows, panel)
	}
}

// fakeInstallADB is an adb whose install answers depend on the device:
// ok-* succeed, bad-* fail with a reason code, and slow-* hang until killed.
func fakeInstallADB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(newFakeADB(t).dir, "adb")
	script := `#!/bin/sh
[ "$1" = -s ] || exit 0
case "$2" in
ok-*) echo Success ;;
bad-*) echo 'adb: failed to install app.apk: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE: not enough space]'; exit 1 ;;
slow-*) exec sleep 30 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func installModel(t *testing.T, jobs int, serials ...string) Model {
	t.Helper()
	m := New(t.Context(), fleet.New(adb.New(fakeInstallADB(t)), 1), time.Second, adb.InstallOptions{}, jobs, nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return update(next.(Model), devices(serials...))
}

func writeAPK(t *testing.T) string {
	t.Helper()
	apk := filepath.Join(t.TempDir(), "app.apk")
	if err := os.WriteFile(apk, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	return apk
}

// waitInstall feeds install updates back through Update until want reports
// the state it is waiting for.
func waitInstall(t *testing.T, m Model, want func(done, failed, total int) bool) Model {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if want(m.install.Tally()) {
			return m
		}
		select {
		case status, ok := <-m.install.Updates():
			var msg tea.Msg = installMsg(status)
			if !ok {
				msg = installClosedMsg{}
			}
			next, _ := m.Update(msg)
			m = next.(Model)
			if !ok && !want(m.install.Tally()) {
				t.Fatal("install closed before reaching the wanted state")
			}
		case <-deadline:
			t.Fatal("install never reached the wanted state")
		}
	}
}

// During a fan-out each device row shows its own result: a reason code in
// the panel, the whole failure in the status bar for the selected row.
func TestInstallFanOutOnScreen(t *testing.T) {
	t.Parallel()
	m := installModel(t, 0, "bad-1", "ok-1", "slow-1")
	m, _ = m.startInstall(writeAPK(t))
	if m.install == nil {
		t.Fatalf("install did not start: %v", m.installErr)
	}
	t.Cleanup(m.install.Cancel)
	m = waitInstall(t, m, func(done, _, _ int) bool { return done == 2 })

	panel := ansi.Strip(m.devicePanel(20))
	for _, want := range []string{"INSTALL 2/3 (1 failed)", "✗ insufficient storage", "✓ ok ", "» installing "} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel lacks %q:\n%s", want, panel)
		}
	}
	// bad-1 is selected: the bar spells out the full failure alongside Escape.
	m = sized(m, 140, 30)
	bar := ansi.Strip(m.statusBar())
	if !strings.Contains(bar, "install app.apk  2/3  1 failed") || !strings.Contains(bar, "INSTALL_FAILED_INSUFFICIENT_STORAGE") || !strings.Contains(bar, "esc: cancel") {
		t.Errorf("bar on the failed row = %q", bar)
	}
	m = press(m, "j") // ok-1
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "esc: cancel") {
		t.Errorf("bar on a running install = %q", bar)
	}

	// esc cancels the device still installing; once that is in, the run
	// is complete and a second esc dismisses it.
	next, _ := m.Update(keyMsg("esc"))
	m = next.(Model)
	if m.install == nil {
		t.Fatal("the first esc dismissed a running install instead of cancelling it")
	}
	m = waitInstall(t, m, func(done, _, total int) bool { return done == total })
	if panel := ansi.Strip(m.devicePanel(20)); !strings.Contains(panel, "- cancelled") {
		t.Errorf("cancelled row:\n%s", panel)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "esc: dismiss") {
		t.Errorf("bar on a finished install = %q", bar)
	}
	next, _ = m.Update(keyMsg("esc"))
	m = next.(Model)
	if m.install != nil {
		t.Error("esc did not dismiss the finished install")
	}
	if panel := ansi.Strip(m.devicePanel(20)); !strings.Contains(panel, "DEVICES") || !strings.Contains(panel, "  ok-1") {
		t.Errorf("panel after dismissing:\n%s", panel)
	}
}

// With -jobs 1 the second device waits its turn and says so.
func TestInstallPendingRow(t *testing.T) {
	t.Parallel()
	m := installModel(t, 1, "slow-1", "slow-2")
	m, _ = m.startInstall(writeAPK(t))
	if m.install == nil {
		t.Fatalf("install did not start: %v", m.installErr)
	}
	t.Cleanup(m.install.Cancel)
	m = waitInstall(t, m, func(_, _, _ int) bool {
		for _, s := range m.install.Statuses() {
			if s.State == fleet.InstallRunning {
				return true
			}
		}
		return false
	})
	panel := ansi.Strip(m.devicePanel(20))
	if !strings.Contains(panel, "» installing") || !strings.Contains(panel, "· pending") {
		t.Errorf("panel:\n%s", panel)
	}
}

// A failure with no reason code still names itself in the status bar.
func TestSelectedFailureWithoutError(t *testing.T) {
	t.Parallel()
	if got := shortInstallError(nil); got != "failed" {
		t.Errorf("shortInstallError(nil) = %q", got)
	}
	m := modelWithLines(t, 0)
	if m.selectedFailure() != "" {
		t.Error("a failure with no install")
	}
}

// fuzzShot drives screenshots for FuzzDeviceList without taking any: s
// and enter, a run put straight onto the panel, and results for any device,
// which the model must take or drop. The fleet has no adb and the fuzzer
// drops commands, so no capture runs. The prompt starts in base, and the
// keys typed into it only add to the end, so enter only ever creates
// directories under base.
func fuzzShot(m Model, op byte, word, base string) Model {
	var msg tea.Msg
	switch op % 5 {
	case 0:
		next, _ := m.Update(keyMsg("s"))
		m = next.(Model)
		if m.mode == modeShotPrompt {
			m.input.SetValue(base + string(filepath.Separator))
			m.input.CursorEnd()
		}
		return m
	case 1:
		msg = keyMsg("enter")
	case 2:
		if m.shotRefused() == nil {
			m.shots = maps.Clone(m.shots)
			if m.shots == nil {
				m.shots = make(map[string]shotStatus)
			}
			m.shotSeq++
			free, _ := m.shotTargets()
			for _, serial := range free {
				m.shots[serial] = shotStatus{seq: m.shotSeq, started: time.Now()}
			}
			m.shotAbs = "/tmp/" + word
		}
		return m.refreshLogView()
	default:
		serial := word
		if len(m.devices) > 0 {
			serial = m.devices[int(op)%len(m.devices)].Serial
		}
		shot := shotMsg{seq: m.shotSeq, serial: serial}
		if op%5 == 3 {
			shot.shot = {Serial: serial, Path: "/tmp/" + word + ".png", Bytes: int(op) << 12, Width: 1080, Height: 2424}
		} else {
			shot.err = errors.New(word)
		}
		msg = shot
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

// Every frame of the device list is exactly the terminal's height, and the
// log never shows stale rows: what is on screen is what a fresh render of
// the current state would draw. Device text, log text and errors reach the
// UI cleaned by the adb package, which keeps tabs; everything else is from
// the fuzzer.
func FuzzDeviceList(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}, "Pixel_10|R3CN|hello\tworld")
	f.Add([]byte{6, 5, 0, 7, 1, 0, 18, 9, 9, 9}, "测试设备📱|\x1b]52;c;eA==\x07|\x1b[2Jboom")
	f.Add([]byte{19, 2, 2, 2, 12, 11, 3, 4, 13}, strings.Repeat("ｗｉｄｅ", 30)+"|a|b\n\nc")
	// Screenshots: two devices, s, a key typed into the prompt, enter, a
	// run put on the panel, results, and s again.
	f.Add([]byte{54, 200, 1, 201, 202, 203, 204, 208, 7, 210, 18, 213}, "Pixel_10|R3CN|x")
	shotBase := f.TempDir()
	f.Fuzz(func(t *testing.T, ops []byte, text string) {
		if len(ops) > 64 {
			ops = ops[:64]
		}
		words := strings.Split(adb.CleanLine(text), "|")
		word := func(i int) string { return words[i%len(words)] }

		var model tea.Model = New(t.Context(), fleet.New(nil, 1), time.Second, adb.InstallOptions{}, 0, nil)
		model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		// a cycles through these after the fleet and the selected device.
		model, _ = model.Update(fuzzGroups(word))
		m := model.(Model)
		width, height := 100, 30

		keys := []string{"j", "k", "tab", "g", "G", "pgup", "pgdown", "enter", "e", "a", "p", " ", "c", "esc"}
		for i, op := range ops {
			switch op % 20 {
			case 14:
				var ds []adb.Device
				for j := range int(op/20) % 5 {
					state := "device"
					if j%3 == 2 {
						state = "offline"
					}
					ds = append(ds, adb.Device{Serial: word(i + j), State: state, Model: word(i + j + 1)})
				}
				m = update(m, devicesMsg{devices: ds})
			case 15:
				serial := word(i)
				if len(m.devices) > 0 {
					serial = m.devices[int(op)%len(m.devices)].Serial
				}
				next, _ := m.Update(linesMsg{fleet.Line{Serial: serial, Level: "VDIWEF\x00"[int(op)%7], Tag: word(i + 1), PID: int(op), Text: word(i + 2)}})
				m = next.(Model)
			case 16:
				// A stack frame, which folds into the device's last entry.
				serial := word(i)
				if len(m.devices) > 0 {
					serial = m.devices[0].Serial
				}
				next, _ := m.Update(linesMsg{fleet.Line{Serial: serial, Level: 'E', Tag: "AndroidRuntime", Text: "\tat " + word(i)}})
				m = next.(Model)
			case 17:
				m = update(m, devicesMsg{err: errors.New(word(i) + "\n" + word(i+1))})
			case 18:
				width, height = 20+int(op)%180, 3+int(op)%60
				next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
				m = next.(Model)
			case 19:
				next, _ := m.Update(tea.MouseMsg{X: int(op) % width, Y: 3, Button: tea.MouseButtonWheelDown + tea.MouseButton(op%2), Action: tea.MouseActionPress})
				m = next.(Model)
			default:
				if op >= 200 {
					m = fuzzShot(m, op, word(i), shotBase)
					break
				}
				next, _ := m.Update(keyMsg(keys[op%20]))
				m = next.(Model)
			}

			if len(m.devices) > 0 && (m.selected < 0 || m.selected >= len(m.devices)) {
				t.Fatalf("op %d: selected %d of %d devices", i, m.selected, len(m.devices))
			}
			view := m.View()
			if rows := strings.Count(view, "\n") + 1; rows != max(height, 6) {
				t.Fatalf("op %d: %d rows on a %dx%d terminal", i, rows, width, height)
			}
			for _, r := range ansi.Strip(view) {
				if (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
					t.Fatalf("op %d: control character %U drawn", i, r)
				}
			}
			for _, row := range strings.Split(view, "\n") {
				if w := ansi.StringWidth(row); w > width {
					t.Fatalf("op %d: a %d-cell row on a %dx%d terminal", i, w, width, height)
				}
			}
			if !m.logFocus || m.logSel < 0 {
				if fresh := m.refreshLogView().View(); fresh != view {
					t.Fatalf("op %d: the log on screen is stale", i)
				}
			}
		}
	})
}
