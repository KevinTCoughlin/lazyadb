package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
)

// groupsModel is a 120x30 model whose groups file is content, read as
// lazyadb reads it at startup. Its fleet has no adb, so a test that would
// run one panics.
func groupsModel(t *testing.T, content string) Model {
	t.Helper()
	m := modelWithLines(t, 0)
	return loadGroupsFile(t, m, content)
}

// loadGroupsFile writes content as m's groups file and applies the read.
func loadGroupsFile(t *testing.T, m Model, content string) Model {
	t.Helper()
	path := filepath.Join(t.TempDir(), "groups.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m = m.WithGroups(path)
	next, _ := m.Update(m.loadGroups()())
	return next.(Model)
}

func header(m Model) string { return ansi.Strip(m.logPanel(200, 20)) }

const labGroups = `
[groups.lab]
serials = ["a", "c"]

[groups.emus]
match = ["transport=emulator"]
`

// a goes fleet, then the selected device, then each group in name order,
// then back to the fleet. Each group's log holds its members' lines only.
func TestScopeCyclesThroughGroups(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, labGroups)
	m = update(m, devices("a", "b", "c", "emulator-5554"))
	for _, s := range []string{"a", "b", "c", "emulator-5554"} {
		m = send(m, s, "from-"+s)
	}

	steps := []struct {
		header string
		shown  []string
		hidden []string
	}{
		{"LOGCAT  a", []string{"from-a"}, []string{"from-b", "from-c", "from-emulator"}},
		{"group emus · 1 device", []string{"from-emulator"}, []string{"from-a", "from-b", "from-c"}},
		{"group lab · 2 devices", []string{"from-a", "from-c"}, []string{"from-b", "from-emulator"}},
		{"LOGCAT  fleet", []string{"from-a", "from-b", "from-c", "from-emulator"}, nil},
	}
	for _, step := range steps {
		m = press(m, "a")
		if h := header(m); !strings.Contains(h, step.header) {
			t.Fatalf("header %q, want %q", h, step.header)
		}
		for _, s := range step.shown {
			if !logShows(m, s) {
				t.Errorf("%s: log lacks %q", step.header, s)
			}
		}
		for _, s := range step.hidden {
			if logShows(m, s) {
				t.Errorf("%s: log shows %q", step.header, s)
			}
		}
	}
	if !m.allDevices || m.group != "" {
		t.Errorf("after the last group: allDevices=%v group=%q", m.allDevices, m.group)
	}
}

// Without a groups file, or with one that defines no groups, a is the
// fleet/device toggle it always was.
func TestScopeWithoutGroupsToggles(t *testing.T) {
	t.Parallel()
	for name, m := range map[string]Model{
		"no file":   modelWithLines(t, 0),
		"no groups": groupsModel(t, "# nothing yet\n"),
	} {
		m = update(m, devices("a"))
		m = press(m, "a")
		if m.allDevices || m.group != "" {
			t.Errorf("%s: first a: allDevices=%v group=%q", name, m.allDevices, m.group)
		}
		m = press(m, "a")
		if !m.allDevices || m.group != "" {
			t.Errorf("%s: second a: allDevices=%v group=%q", name, m.allDevices, m.group)
		}
	}
}

// The device panel marks the scoped group's members.
func TestDevicePanelMarksGroupMembers(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, labGroups)
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "a", State: "device", Model: "Pixel_10"},
		{Serial: "b", State: "device", Model: "Galaxy_A16"},
	}})
	if panel := ansi.Strip(m.devicePanel(20)); strings.Contains(panel, groupMarker) {
		t.Errorf("marked outside a group scope:\n%s", panel)
	}
	m = press(m, "a")
	m = press(m, "a")
	m = press(m, "a") // lab
	panel := ansi.Strip(m.devicePanel(20))
	if !strings.Contains(panel, "▸ "+groupMarker+"Pixel 10") || !strings.Contains(panel, "    Galaxy A16") {
		t.Errorf("panel:\n%s", panel)
	}
	for _, row := range strings.Split(panel, "\n") {
		if w := ansi.StringWidth(row); w > devicePanelWidth {
			t.Errorf("row %q is %d cells, wider than the panel", row, w)
		}
	}
}

// Installing in a group scope targets its online members.
func TestInstallTargetsTheGroup(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, labGroups)
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "a", State: "device"},
		{Serial: "b", State: "device"},
		{Serial: "c", State: "unauthorized"},
	}})
	m = press(m, "a")
	m = press(m, "a") // emus: no members
	if got := m.scopeTargets(); len(got) != 0 {
		t.Errorf("emus targets %q", got)
	}
	m = press(m, "i")
	if !errors.Is(m.installErr, errNoTargets) {
		t.Errorf("empty group: err=%v", m.installErr)
	}
	m = press(m, "a") // lab
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "a" {
		t.Errorf("lab targets %q, want [a]", got)
	}
	m = press(m, "i")
	if m.mode != modeInstallPrompt || !strings.Contains(ansi.Strip(m.statusBar()), "1 device(s)") {
		t.Errorf("lab: mode=%d bar=%q", m.mode, ansi.Strip(m.statusBar()))
	}
}

// A member that drops off keeps its lines in the group's log: a phone that
// crashed and rebooted is the one whose lines you want to read.
func TestGroupKeepsTheLinesOfAMemberThatLeft(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, labGroups)
	m = update(m, devices("a", "b"))
	m = send(m, "a", "from-a")
	m = send(m, "b", "from-b")
	m = press(m, "a")
	m = press(m, "a")
	m = press(m, "a") // lab
	m = update(m, devices("b"))
	if !logShows(m, "from-a") || logShows(m, "from-b") {
		t.Errorf("after a left, log shows:\n%s", strings.Join(logRows(m), "\n"))
	}
	// Choosing the group again starts from its members now.
	m = press(m, "a")
	m = press(m, "a")
	m = press(m, "a")
	m = press(m, "a")
	if m.group != "lab" || logShows(m, "from-a") {
		t.Errorf("group=%q, rescoped log shows:\n%s", m.group, strings.Join(logRows(m), "\n"))
	}
}

// propsADB is a fake adb whose getprop answers come from props-SERIAL files;
// a serial without one fails. It records each call, as fakeADB does.
func propsADB(t *testing.T) fakeADB {
	t.Helper()
	fake := newFakeADB(t)
	script := `#!/bin/sh
d='` + fake.dir + `'
printf '%s\n' "$*" >> "$d/args"
case "$1" in
devices) printf 'List of devices attached\n'; cat "$d/devices" 2>/dev/null; exit 0 ;;
-s) if [ "$3 $4" = "shell getprop" ]; then
	[ -f "$d/props-$2" ] || { echo "error: device '$2' not found" >&2; exit 1; }
	cat "$d/props-$2"; exit 0
fi ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(fake.dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake
}

// getprops counts the getprop reads of serial, or of every device for "".
func (f fakeADB) getprops(serial string) int {
	n := 0
	for _, c := range f.calls() {
		if strings.HasPrefix(c, "-s "+serial) && strings.HasSuffix(c, " shell getprop") {
			n++
		}
	}
	return n
}

func TestGroupPropertyCountsUseDistinctOnlineSerials(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, "[groups.sam]\nmatch = [\"manufacturer=samsung\"]\n")
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "pending", State: "offline"},
		{Serial: "pending", State: "device"},
		{Serial: "pending", State: "device"},
		{Serial: "failed", State: "device"},
		{Serial: "failed", State: "device"},
		{Serial: "offline", State: "offline"},
	}})
	m.group, m.allDevices = "sam", false
	m.propsErr["failed"] = errors.New("getprop failed")

	scope, ok := m.groupScope()
	if !ok || scope.pending != 1 || scope.unread != 1 {
		t.Fatalf("group scope found=%v, pending=%d, unread=%d, want one pending and one unread", ok, scope.pending, scope.unread)
	}

	m.props["pending"] = map[string]string{"ro.product.manufacturer": "samsung"}
	if h := header(m); !strings.Contains(h, "group sam · 1 device · 1 not read") {
		t.Errorf("after reading: header %q", h)
	}
}

// A group with property rules reads each online device's properties once,
// says it is matching until they arrive, and holds off an install until
// then. A device whose read fails is counted and tried again on r.
func TestGroupRulesReadProperties(t *testing.T) {
	t.Parallel()
	fake := propsADB(t)
	fake.set("props-R3CN", "[ro.product.manufacturer]: [samsung]\n[ro.serialno]: [R3CN]\n")
	fake.set("props-P10", "[ro.product.manufacturer]: [Google]\n[ro.serialno]: [P10]\n")
	fake.set("devices", "R3CN\tdevice model:Galaxy_A16\nP10\tdevice model:Pixel_10\nBAD\tdevice\nOFF\toffline\n")

	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := loadGroupsFile(t, model.(Model), "[groups.sam]\nmatch = [\"manufacturer=samsung\"]\n")
	m = key(t, m, "r")
	if len(m.devices) != 4 || fake.getprops("") != 0 {
		t.Fatalf("devices=%v; read properties outside a group scope: %q", m.devices, fake.calls())
	}
	for _, s := range []string{"R3CN", "P10", "BAD"} {
		m = send(m, s, "from-"+s)
	}

	m = press(m, "a")
	next, cmd := m.Update(keyMsg("a"))
	m = next.(Model)
	if h := header(m); !strings.Contains(h, "group sam · 0 devices · matching…") {
		t.Errorf("while reading: header %q", h)
	}
	m = press(m, "i")
	if !errors.Is(m.installErr, errGroupPending) {
		t.Errorf("install while matching: err=%v mode=%d", m.installErr, m.mode)
	}
	m = press(m, "s")
	if !errors.Is(m.shotErr, errGroupPending) || m.mode != modeNormal {
		t.Errorf("screenshot while matching: err=%v mode=%d", m.shotErr, m.mode)
	}
	m = drain(t, m, cmd)

	if h := header(m); !strings.Contains(h, "group sam · 1 device · 1 not read") {
		t.Errorf("after reading: header %q", h)
	}
	if !logShows(m, "from-R3CN") || logShows(m, "from-P10") || logShows(m, "from-BAD") {
		t.Errorf("log:\n%s", strings.Join(logRows(m), "\n"))
	}
	if fake.getprops("OFF") != 0 {
		t.Error("read an offline device")
	}
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "R3CN" {
		t.Errorf("targets %q", got)
	}

	// Another listing reads nothing again; r retries the failed device.
	before := fake.getprops("")
	m = drain(t, m, m.refresh())
	if after := fake.getprops(""); after != before {
		t.Errorf("a listing re-read properties: %d calls, then %d", before, after)
	}
	fake.set("props-BAD", "[ro.product.manufacturer]: [SAMSUNG]\n")
	m = key(t, m, "r")
	if fake.getprops("BAD") != 2 || fake.getprops("R3CN") != 1 {
		t.Errorf("after r: %q", fake.calls())
	}
	if h := header(m); !strings.Contains(h, "group sam · 2 devices") || strings.Contains(h, "not read") {
		t.Errorf("after r: header %q", h)
	}

	// A device that leaves is read again when it returns.
	fake.set("devices", "P10\tdevice model:Pixel_10\nBAD\tdevice\n")
	m = drain(t, m, m.refresh())
	fake.set("devices", "R3CN\tdevice model:Galaxy_A16\nP10\tdevice model:Pixel_10\nBAD\tdevice\n")
	m = drain(t, m, m.refresh())
	if n := fake.getprops("R3CN"); n != 2 {
		t.Errorf("R3CN read %d times, want 2: %q", n, fake.calls())
	}
}

// If a device disconnects and reconnects while an earlier property read is
// still in flight, the reconnected device is read afresh and the stale read's
// error or pre-disconnect properties are ignored.
func TestGroupPropsReconnectDropsStaleRead(t *testing.T) {
	t.Parallel()
	fake := propsADB(t)
	fake.set("props-R3CN", "[ro.product.manufacturer]: [Google]\n")
	fake.set("devices", "R3CN\tdevice\n")

	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := loadGroupsFile(t, model.(Model), "[groups.sam]\nmatch = [\"manufacturer=samsung\"]\n")
	m = update(m, devices("R3CN"))

	// Enter group sam: starts read #1 for R3CN, kept in flight.
	m = press(m, "a")
	next, staleCmd := m.Update(keyMsg("a"))
	m = next.(Model)
	if staleCmd == nil {
		t.Fatal("expected initial property read command")
	}
	// Run staleCmd now while props-R3CN still reports Google (before the swap),
	// but deliver its message only after R3CN has disconnected and returned.
	staleMsg := staleCmd()

	// R3CN drops and reconnects (now a Samsung at the same wifi/serial slot).
	m = update(m, devices())
	fake.set("props-R3CN", "[ro.product.manufacturer]: [samsung]\n")
	next, freshCmd := m.Update(devices("R3CN"))
	m = next.(Model)
	if freshCmd == nil {
		t.Fatal("reconnecting while an old read is in flight did not start a fresh property read")
	}

	// Deliver the stale read (Google) and also a stale failed read from the
	// old generation: neither may overwrite the in-flight read or mark R3CN unread.
	next, _ = m.Update(staleMsg)
	m = next.(Model)
	staleErr := staleMsg.(groupPropsMsg)
	staleErr.results = []fleet.PropsResult{{
		Device: adb.Device{Serial: "R3CN", State: "device"},
		Err:    errors.New("error: device offline"),
	}}
	next, _ = m.Update(staleErr)
	m = next.(Model)
	if h := header(m); !strings.Contains(h, "matching…") || strings.Contains(h, "not read") {
		t.Errorf("stale read polluted reconnected device state: header %q", h)
	}

	// Now deliver the fresh read: R3CN is matched into group sam.
	m = drain(t, m, freshCmd)
	if h := header(m); !strings.Contains(h, "group sam · 1 device") || strings.Contains(h, "matching…") || strings.Contains(h, "not read") {
		t.Errorf("after fresh read: header %q", h)
	}
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "R3CN" {
		t.Errorf("targets %q, want [R3CN]", got)
	}
}

// If adb lists a serial both online and offline, applyGroupProps must agree
// with forgetProps that the serial is online instead of dropping the result
// and re-reading properties forever.
func TestApplyGroupPropsKeepsOnlineDuplicateSerial(t *testing.T) {
	t.Parallel()
	fake := propsADB(t)
	fake.set("props-R3CN", "[ro.product.manufacturer]: [samsung]\n")

	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := loadGroupsFile(t, model.(Model), "[groups.sam]\nmatch = [\"manufacturer=samsung\"]\n")
	m = update(m, devicesMsg{devices: []adb.Device{
		{Serial: "R3CN", State: "device"},
		{Serial: "R3CN", State: "offline"},
	}})

	m = press(m, "a")
	next, cmd := m.Update(keyMsg("a"))
	m = next.(Model)
	if cmd == nil {
		t.Fatal("expected property read command for online duplicate serial")
	}
	next, retry := m.Update(cmd())
	m = next.(Model)
	if retry != nil {
		t.Fatalf("applyGroupProps dropped result for online duplicate serial and re-queued read")
	}
	if got := m.props["R3CN"]["ro.product.manufacturer"]; got != "samsung" {
		t.Fatalf("stored manufacturer = %q, want samsung", got)
	}
	if h := header(m); !strings.Contains(h, "group sam · 1 device") || strings.Contains(h, "matching…") {
		t.Fatalf("after read: header %q", h)
	}
}

// A wifi device saved by its ro.serialno is found at whatever address it
// has now.
func TestGroupFindsAWifiDeviceBySerialNo(t *testing.T) {
	t.Parallel()
	fake := propsADB(t)
	fake.set("props-10.0.0.5:41234", "[ro.serialno]: [3A2B1C]\n")
	fake.set("props-R3CN", "[ro.serialno]: [R3CN]\n")
	fake.set("devices", "10.0.0.5:41234\tdevice model:Pixel_8\nR3CN\tdevice\n")
	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := loadGroupsFile(t, model.(Model), "[groups.desk]\nserials = [\"3A2B1C\", \"OLD9\"]\n")
	m = key(t, m, "r")
	m = send(m, "10.0.0.5:41234", "from-wifi")
	m = key(t, m, "a")
	m = key(t, m, "a")
	m = send(m, "R3CN", "from-usb")
	if h := header(m); !strings.Contains(h, "group desk · 1 of 2 attached") || !logShows(m, "from-wifi") || logShows(m, "from-usb") {
		t.Errorf("header %q, log:\n%s", h, strings.Join(logRows(m), "\n"))
	}
}

// A groups file that does not parse is reported, with its line, until esc.
// Read again on r, a broken file keeps the groups that last parsed, and a
// scoped group that is gone from the file gives way to the fleet.
func TestGroupsFileErrorsAndReload(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, "[groups.lab]\nserials = [\"a\"\n")
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "! groups.toml:2:") || !strings.Contains(bar, "esc: dismiss") {
		t.Errorf("bar = %q", bar)
	}
	m = update(m, devices("a"))
	m = press(m, "a")
	m = press(m, "a")
	if !m.allDevices {
		t.Errorf("a broken file has groups: group=%q", m.group)
	}
	m = key(t, m, "esc")
	if m.groupsErr != nil {
		t.Errorf("esc kept %v", m.groupsErr)
	}

	path := m.groupsPath
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(labGroups)
	m = drain(t, m, m.loadGroups())
	m = press(m, "a")
	m = press(m, "a")
	m = press(m, "a")
	if m.group != "lab" {
		t.Fatalf("group = %q, want lab", m.group)
	}

	m = send(m, "a", "from-a")
	m = update(m, devices("b"))
	if !logShows(m, "from-a") {
		t.Fatal("group log lost a's line before the reload")
	}
	write("[groups.lab]\nbogus = 1\n")
	m = drain(t, m, m.loadGroups())
	if m.group != "lab" || m.groupsErr == nil {
		t.Errorf("broken reload: group=%q err=%v", m.group, m.groupsErr)
	}
	if !logShows(m, "from-a") {
		t.Error("broken reload hid the disconnected group member's line")
	}

	write("[groups.other]\nserials = [\"a\"]\n")
	m = drain(t, m, m.loadGroups())
	if m.group != "" || !m.allDevices || m.groupsErr != nil {
		t.Errorf("lab removed: group=%q allDevices=%v err=%v", m.group, m.allDevices, m.groupsErr)
	}
}

// The cursor stays on its line when the scope moves into a group that
// still shows it, as it does for every other filter.
func TestGroupScopeKeepsTheSelectedLine(t *testing.T) {
	t.Parallel()
	m := groupsModel(t, "[groups.ab]\nserials = [\"a\", \"b\"]\n[groups.b]\nserials = [\"b\"]\n")
	m = update(m, devices("a", "b", "c"))
	m = press(m, "tab")
	for i := range 30 {
		for _, s := range []string{"a", "b", "c"} {
			m = send(m, s, s+"-"+string(rune('A'+i)))
		}
	}
	m = selectEntry(t, m, "a-C")
	m = press(m, "a")
	m = press(m, "a") // ab
	if got := selectedText(m); got != "a-C" {
		t.Errorf("ab: selected %q, want a-C", got)
	}
	// b hides a-C: the cursor moves to the nearest line before it.
	m = press(m, "a")
	if got := selectedText(m); got != "b-B" {
		t.Errorf("b: selected %q, want b-B", got)
	}
}

// Quoted group names in groups.toml may hold escape sequences, newlines,
// carriage returns, or tabs. The log panel header must sanitize them so a
// group name cannot inject terminal controls or push the screen off the top.
func TestGroupHeaderSanitizesControlCharsAndNewlines(t *testing.T) {
	t.Parallel()
	const file = "[groups.\"lab\\u001b]52;c;YQ==\\u0007\\u009b2J\\nline2\\nline3\\r\\t\\t\\tend\"]\nserials = [\"a\"]\n"
	m := sized(groupsModel(t, file), 80, 20)
	m = update(m, devices("a"))
	m = press(m, "a")
	m = press(m, "a") // enter the quoted group

	panel := m.logPanel(46, 17)
	headerRow, _, _ := strings.Cut(panel, "\n")
	if strings.Contains(headerRow, "\x1b]52;") {
		t.Errorf("log header emitted raw OSC 52 escape sequence: %q", headerRow)
	}
	stripped := ansi.Strip(headerRow)
	for _, r := range stripped {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Errorf("log header kept raw control rune %U: %q", r, stripped)
		}
	}
	if strings.Contains(panel, "\nline2") {
		t.Errorf("group name newline split the log header across rows:\n%q", panel)
	}
	if w := ansi.StringWidth(stripped); w > 44 {
		t.Errorf("log header width = %d, want <= 44: %q", w, stripped)
	}

	view := m.View()
	if rows := strings.Count(view, "\n") + 1; rows > m.height {
		t.Errorf("View height = %d rows, exceeds terminal height %d", rows, m.height)
	}
	if strings.Contains(view, "\x1b]52;") {
		t.Errorf("View emitted raw OSC 52 escape sequence")
	}
}

// fuzzGroups is the groups the fuzzer cycles through: serials it also uses
// for devices, a transport rule, and a property rule, which stays matching
// because the fuzz fleet has no adb to read properties from.
func fuzzGroups(word func(int) string) groupsMsg {
	rule := func(s string) groups.Rule {
		r, err := groups.ParseRule(s)
		if err != nil {
			panic(err)
		}
		return r
	}
	return groupsMsg{cfg: &groups.Config{Exists: true, Groups: map[string]groups.Group{
		"lab":  {Name: "lab", Serials: []string{word(0), word(2), "gone"}},
		"usb":  {Name: "usb", Rules: []groups.Rule{rule("transport=usb")}},
		"sams": {Name: "sams", Rules: []groups.Rule{rule("manufacturer=samsung")}},
	}}}
}
