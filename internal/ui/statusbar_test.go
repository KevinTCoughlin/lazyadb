package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func TestStatusBarStates(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	bar := func() string { return ansi.Strip(m.statusBar()) }

	if got := bar(); !strings.HasPrefix(strings.TrimSpace(got), "2 device(s)  │  tab: scroll log") || strings.Contains(got, "PAUSED") {
		t.Errorf("idle bar = %q", got)
	}
	m = press(m, " ")
	if got := bar(); !strings.Contains(got, "2 device(s)  PAUSED") {
		t.Errorf("paused bar = %q", got)
	}
	m = press(m, " ")

	// A failed listing is shown in place of the help, and the next good
	// listing clears it.
	m = update(m, devicesMsg{err: errors.New("adb devices: exit status 1: daemon not running")})
	if got := bar(); !strings.Contains(got, "! adb devices: exit status 1: daemon not running") {
		t.Errorf("error bar = %q", got)
	}
	// An install refusal is what you just did, so it wins over the
	// background error.
	m.installErr = errInstallRunning
	if got := bar(); !strings.Contains(got, errInstallRunning.Error()) {
		t.Errorf("install error bar = %q", got)
	}
	m.installErr = nil
	m = update(m, devices("a", "b"))
	if got := bar(); strings.Contains(got, "!") {
		t.Errorf("error outlived a good listing: %q", got)
	}
}

// When the UI falls behind the fleet, the lines it lost are counted where
// you can see them.
func TestStatusBarCountsDroppedLines(t *testing.T) {
	t.Parallel()
	dir := newFakeADB(t).dir
	script := `#!/bin/sh
case "$*" in
devices*) printf 'List of devices attached\nR3CN\tdevice\n' ;;
*logcat*) i=0; while [ $i -lt 50 ]; do echo "I/Tag( 12): line $i"; i=$((i+1)); done ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := fleet.New(adb.New(filepath.Join(dir, "adb")), 1)
	t.Cleanup(f.Close)
	m := New(t.Context(), f, time.Second, adb.InstallOptions{}, 0, nil)
	m = drain(t, m, m.refresh())

	deadline := time.Now().Add(10 * time.Second)
	for f.Dropped() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "1 device(s)") || !strings.Contains(bar, " dropped") {
		t.Errorf("bar = %q", bar)
	}
}

// The level column is one cell whatever the line carried. A line that was
// not in logcat's brief format has no level, and must not put a NUL on the
// screen in its place.
func TestLevelColumn(t *testing.T) {
	t.Parallel()
	if levelRune(0) != ' ' || levelRune('W') != 'W' {
		t.Errorf("levelRune: %q %q", levelRune(0), levelRune('W'))
	}
	m := modelWithLines(t, 0)
	row := m.renderLine(fleet.Line{Serial: "a", Text: "--------- beginning of main"}, 80)
	if strings.ContainsRune(row, 0) {
		t.Errorf("unparsed line drew a NUL: %q", row)
	}
	if got := ansi.Strip(row); !strings.HasPrefix(got, "a            --------- beginning") {
		t.Errorf("row = %q", got)
	}
}

// Severity is what you scan a merged log for. Each level has its own color,
// errors and fatals stand apart from the rest, and a level logcat might add
// later reads as verbose rather than as something urgent.
func TestLevelColors(t *testing.T) {
	t.Parallel()
	seen := map[string]byte{}
	for _, level := range []byte("VDIWEF") {
		key := fmtColor(levelStyle(level).GetForeground())
		if other, dup := seen[key]; dup {
			t.Errorf("%c and %c share a color", level, other)
		}
		seen[key] = level
		if !levelStyle(level).GetBold() {
			t.Errorf("%c is not bold", level)
		}
	}
	if fmtColor(levelStyle('X').GetForeground()) != fmtColor(levelStyle('V').GetForeground()) {
		t.Error("an unknown level is not drawn as verbose")
	}
}

// Devices get distinct colors in the merged log until the palette runs out,
// then reuse them in order rather than failing.
func TestDeviceColorsCycle(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := range len(deviceColors) {
		c := fmtColor(deviceStyle(i).GetForeground())
		if seen[c] {
			t.Errorf("device %d reuses %s", i, c)
		}
		seen[c] = true
	}
	if fmtColor(deviceStyle(len(deviceColors)).GetForeground()) != fmtColor(deviceStyle(0).GetForeground()) {
		t.Error("the palette does not wrap")
	}
}

// Every install state has its own marker, so the panel is readable without
// color (NO_COLOR, a dumb terminal, a screenshot in a bug report).
func TestInstallGlyphsAreDistinct(t *testing.T) {
	t.Parallel()
	seen := map[string]fleet.InstallState{}
	for _, state := range []fleet.InstallState{fleet.InstallPending, fleet.InstallRunning, fleet.InstallSucceeded, fleet.InstallFailed, fleet.InstallCancelled} {
		glyph, _ := installGlyph(state)
		if other, dup := seen[glyph]; dup {
			t.Errorf("%v and %v both draw %q", state, other, glyph)
		}
		seen[glyph] = state
		if ansi.StringWidth(glyph) != 1 {
			t.Errorf("%v glyph %q is %d cells", state, glyph, ansi.StringWidth(glyph))
		}
	}
}

func fmtColor(c any) string { return fmt.Sprint(c) }

func TestInstallBarKeepsEscapeHintOnFailedRow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	apk := filepath.Join(dir, strings.Repeat("long-app-name-", 4)+"app.apk")
	if err := os.WriteFile(apk, []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$*" in
*"-s a install"*) echo "Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]"; exit 1 ;;
*"-s b install"*) exec sleep 5 ;;
esac
`
	bin := filepath.Join(dir, "adb")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := fleet.New(adb.New(bin), 1)
	t.Cleanup(f.Close)
	m := New(t.Context(), f, time.Second, adb.InstallOptions{}, 2, nil)
	m = update(m, devices("a", "b"))
	m, cmd := m.startInstall(apk)
	t.Cleanup(m.install.Cancel)
	if cmd == nil {
		t.Fatal("startInstall returned nil cmd")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		done, _, _ := m.install.Tally()
		if done >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done, failed, _ := m.install.Tally(); done < 1 || failed < 1 {
		t.Fatalf("expected device a to fail while b runs, got done=%d failed=%d", done, failed)
	}

	for _, tc := range []struct {
		width int
		tally string
		hint  string
	}{
		{240, "1/2  1 failed", "esc: cancel"},
		{40, "1/2  1 failed", "esc: cancel"},
	} {
		m = sized(m, tc.width, 20)
		bar := ansi.Strip(m.statusBar())
		if ansi.StringWidth(bar) > tc.width || !strings.Contains(bar, tc.tally) || !strings.HasSuffix(strings.TrimSpace(bar), tc.hint) {
			t.Errorf("width %d: want tally %q and %q, got %q", tc.width, tc.tally, tc.hint, bar)
		}
		if tc.width == 240 && !strings.Contains(bar, "INSTALL_FAILED_INSUFFICIENT_STORAGE") {
			t.Errorf("wide bar lost the error: %q", bar)
		}
	}

	m.install.Cancel()
	deadline = time.Now().Add(5 * time.Second)
	for !m.installComplete() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	m = sized(m, 40, 20)
	bar := ansi.Strip(m.statusBar())
	if ansi.StringWidth(bar) > 40 || !strings.Contains(bar, "2/2  2 failed") || !strings.HasSuffix(strings.TrimSpace(bar), "esc: dismiss") {
		t.Errorf("completed width 40: want tally %q and %q, got %q", "2/2  2 failed", "esc: dismiss", bar)
	}
}

func TestStatusBarWithTabsFitsWidth(t *testing.T) {
	t.Parallel()
	const width = 60

	// errorBar: tabs in an adb error must not expand after truncation and clip the reason.
	m := sized(modelWithLines(t, 0), width, 20)
	m.err = errors.New("adb devices: exit status 1:\t\t\t\t\t\t\t\tdaemon not running")
	if bar := ansi.Strip(m.statusBar()); ansi.StringWidth(bar) > width || !strings.HasSuffix(strings.TrimSpace(bar), "daemon not running") {
		t.Errorf("errorBar overflowed width %d (got %d cells): %q", width, ansi.StringWidth(bar), bar)
	}

	// groupsErr: tabs in a groups file error must not push esc: dismiss past width.
	m = sized(modelWithLines(t, 0), width, 20)
	m.groupsErr = errors.New("groups.toml:2:\t\t\t\t\t\tbad value")
	if bar := ansi.Strip(m.statusBar()); ansi.StringWidth(bar) > width || !strings.HasSuffix(strings.TrimSpace(bar), "esc: dismiss") {
		t.Errorf("groupsErr bar overflowed width %d (got %d cells): %q", width, ansi.StringWidth(bar), bar)
	}

	// shotBar: tabs in a screenshot error must not push esc: dismiss past width.
	m = sized(modelWithLines(t, 0), 80, 20)
	m = update(m, devices("a"))
	m.shotAbs = "/tmp/shots"
	m.shots = map[string]shotStatus{
		"a": {finished: time.Now(), err: errors.New("screencap:\t\t\t\t\t\tpermission denied")},
	}
	if bar := ansi.Strip(m.shotBar()); ansi.StringWidth(bar) > 80 || !strings.Contains(bar, "screencap:") || !strings.HasSuffix(strings.TrimSpace(bar), "esc: dismiss") {
		t.Errorf("shotBar overflowed width %d (got %d cells): %q", 80, ansi.StringWidth(bar), bar)
	}

	// unreachableNote: tabs in a reconnect failure must not push the hint past width.
	m = sized(modelWithLines(t, 0), width, 20)
	m.unreachable = []fleet.ReconnectResult{{
		Addr: "10.0.0.1:5555",
		Err:  errors.New("failed to connect: \t\t\t\t\tno route"),
	}}
	if bar := ansi.Strip(m.statusBar()); ansi.StringWidth(bar) > width || !strings.HasSuffix(strings.TrimSpace(bar), "esc: dismiss") {
		t.Errorf("unreachableNote overflowed width %d (got %d cells): %q", width, ansi.StringWidth(bar), bar)
	}

	// renderInstallStatus: tabs or newlines in an install failure must stay single-line and fit.
	m = sized(modelWithLines(t, 0), 80, 20)
	row := ansi.Strip(m.renderInstallStatus(fleet.InstallStatus{
		Serial: "a",
		State:  fleet.InstallFailed,
		Err:    errors.New("adb: \t\t\t\tfailed\nsecond line"),
	}))
	if strings.Contains(row, "\n") || ansi.StringWidth(row) > m.deviceWidth()-4 {
		t.Errorf("install row overflowed or broke lines (%d cells, max %d): %q", ansi.StringWidth(row), m.deviceWidth()-4, row)
	}
}

func TestStatusBarSanitizesInstallAPKAndShotDir(t *testing.T) {
	t.Parallel()
	const width = 80

	// shotBar: controls, tabs, and newlines in the save directory must not
	// inject escapes, wrap onto extra rows, or push esc: dismiss past width.
	m := sized(modelWithLines(t, 0), width, 20)
	m = update(m, devices("a"))
	m.shotAbs = "/tmp/shots\t\t\x1b]52;c;YQ==\x07\nline2"
	m.shots = map[string]shotStatus{
		"a": {finished: time.Now(), err: errors.New("failed")},
	}
	bar := m.shotBar()
	if strings.Contains(bar, "\x1b]52;") {
		t.Errorf("shotBar emitted raw OSC 52 from dir: %q", bar)
	}
	stripped := ansi.Strip(bar)
	if strings.ContainsAny(stripped, "\n\t") || ansi.StringWidth(stripped) > width || !strings.HasSuffix(strings.TrimSpace(stripped), "esc: dismiss") {
		t.Errorf("shotBar dir broke layout (width %d, max %d): %q", ansi.StringWidth(stripped), width, stripped)
	}

	// statusBar (install): controls, tabs, and newlines in the APK basename
	// must be sanitized so they cannot inject escapes or break the bar.
	m = sized(modelWithLines(t, 0), width, 20)
	m = update(m, devices("a"))
	m.install = &fleet.InstallRun{APK: "/tmp/app\t\t\x1b]52;c;YQ==\x07\nline2.apk"}
	bar = m.statusBar()
	if strings.Contains(bar, "\x1b]52;") {
		t.Errorf("install statusBar emitted raw OSC 52 from APK name: %q", bar)
	}
	stripped = ansi.Strip(bar)
	if strings.ContainsAny(stripped, "\n\t") || ansi.StringWidth(stripped) > width || !strings.HasSuffix(strings.TrimSpace(stripped), "esc: dismiss") {
		t.Errorf("install statusBar APK name broke layout (width %d, max %d): %q", ansi.StringWidth(stripped), width, stripped)
	}
}

func TestOneLineAndUIPathsSanitizeControls(t *testing.T) {
	t.Parallel()
	const width = 80
	const osc = "\x1b]52;c;YQ==\x07"
	const c1 = "\x9b31m"
	payload := "bad" + osc + "\t" + c1 + "\rnext\x7f"

	checkSafe := func(t *testing.T, name, got string) {
		t.Helper()
		if strings.Contains(got, "\x1b]52;") || strings.ContainsRune(got, 0x07) || strings.ContainsRune(got, 0x9b) || strings.ContainsRune(got, '\r') || strings.ContainsRune(got, 0x7f) {
			t.Errorf("%s leaked raw control characters: %q", name, got)
		}
		if strings.ContainsAny(ansi.Strip(got), "\n\t") {
			t.Errorf("%s leaked newline or tab: %q", name, got)
		}
	}

	// oneLine itself must neutralize OSC 52, C1 CSI, DEL, tabs, and turn CR
	// (including CRLF) into the single-line separator without dropping text.
	got := oneLine("a\r\nb\rc\t" + osc + c1 + "\x7f")
	checkSafe(t, "oneLine", got)
	if !strings.Contains(got, "a · b · c") {
		t.Errorf("oneLine did not split CR/CRLF cleanly: %q", got)
	}

	// errorBar (e.g., ScreenshotDir or os.Stat error echoing an unsanitized path).
	m := sized(modelWithLines(t, 0), width, 20)
	checkSafe(t, "errorBar", m.errorBar(errors.New("/tmp/"+payload+" is not a directory")))

	// shotBar error detail.
	m = sized(modelWithLines(t, 0), width, 20)
	m = update(m, devices("a"))
	m.shotAbs = "/tmp/shots"
	m.shots = map[string]shotStatus{
		"a": {finished: time.Now(), err: errors.New("mkdir /tmp/" + payload + ": permission denied")},
	}
	checkSafe(t, "shotBar error detail", m.shotBar())

	// groupsErr status bar.
	m = sized(modelWithLines(t, 0), width, 20)
	m.groupsErr = errors.New("groups-" + payload + ".toml:1: bad TOML")
	checkSafe(t, "groupsErr statusBar", m.statusBar())

	// logPanel filter header.
	m = sized(modelWithLines(t, 0), width, 20)
	m.filter = payload
	header := strings.Split(m.logPanel(width, 10), "\n")[0]
	checkSafe(t, "logPanel filter header", header)

	// pairStatusBar (modePairCode) and pairResultView.
	m = sized(modelWithLines(t, 0), width, 20)
	m.pairPanel = true
	m.mode = modePairCode
	m.pairAddr = payload
	checkSafe(t, "pairStatusBar pairAddr", m.pairStatusBar())

	m.mode = modeNormal
	m.pairResult = &fleet.PairResult{Connected: true, ConnectAddr: payload, PairAddr: payload + ":2"}
	checkSafe(t, "pairResultView", m.pairResultView())
}
