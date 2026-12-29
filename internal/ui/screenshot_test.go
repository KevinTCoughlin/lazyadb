package ui

import (
	"bytes"
	"errors"
	"image"
	"image/png"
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

// shotADB is a fake adb for screenshots: `devices` lists the file of that
// name, and screencap sends a 6×4 PNG for ok-*, fails for bad-*, and hangs
// for slow-* until it is killed. Installs succeed after a moment.
func shotADB(t *testing.T) fakeADB {
	t.Helper()
	fake := newFakeADB(t)
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 6, 4))); err != nil {
		t.Fatal(err)
	}
	fake.set("screen.png", img.String())
	script := `#!/bin/sh
d='` + fake.dir + `'
printf '%s\n' "$*" >> "$d/args"
case "$1" in
devices) printf 'List of devices attached\n'; cat "$d/devices" 2>/dev/null; exit 0 ;;
-s) case "$3 $2" in
	"exec-out ok-"*) cat "$d/screen.png" ;;
	"exec-out bad-"*) echo "error: device '$2' not found" >&2; exit 1 ;;
	"exec-out slow-"*) exec sleep 30 ;;
	"install "*) sleep 0.3; echo Success ;;
	esac ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(fake.dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake
}

func shotModel(t *testing.T, fake fakeADB, devices string) Model {
	t.Helper()
	fake.set("devices", devices)
	var model tea.Model = New(t.Context(), fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 400, Height: 30})
	return key(t, model.(Model), "r")
}

func pngsIn(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// s asks for a directory and captures every device in scope into it at
// once, each on its own row; the next s starts from the same directory and
// never replaces the files already there.
func TestScreenshotKey(t *testing.T) {
	t.Parallel()
	fake := shotADB(t)
	m := shotModel(t, fake, "bad-1\tdevice\nok-1\tdevice model:Pixel_10\nOFF\toffline\n")
	dir := filepath.Join(t.TempDir(), "shots", "today")

	m = key(t, m, "s")
	if m.mode != modeShotPrompt || m.input.Value() != "" {
		t.Fatalf("s: mode=%d value=%q", m.mode, m.input.Value())
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "screenshot 2 device(s) → dir:") {
		t.Errorf("prompt bar = %q", bar)
	}
	m = key(t, m, dir)
	m = key(t, m, "enter")
	if m.mode != modeNormal {
		t.Fatalf("mode %d after enter", m.mode)
	}
	files := pngsIn(t, dir)
	if len(files) != 1 || !strings.HasPrefix(filepath.Base(files[0]), "Pixel_10_ok-1_") {
		t.Fatalf("files = %q", files)
	}
	if fake.called("-s OFF exec-out") {
		t.Error("captured an offline device")
	}

	panel := ansi.Strip(m.devicePanel(20))
	for _, want := range []string{"SCREENSHOT 2/2 (1 failed)", "✗ device 'bad-1' not found", "✓ saved "} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel lacks %q:\n%s", want, panel)
		}
	}
	// bad-1 is selected: the bar spells out the failure in full.
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "screenshot → "+tildeHome(dir)+"  2/2  1 failed") ||
		!strings.Contains(bar, "adb -s bad-1 exec-out screencap: exit status 1: error: device 'bad-1' not found") {
		t.Errorf("bar on the failed row = %q", bar)
	}
	// On ok-1 it names the file, with the image's size.
	m = press(m, "j")
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, filepath.Base(files[0])+"  6×4  ") || !strings.Contains(bar, "esc: dismiss") {
		t.Errorf("bar on the saved row = %q", bar)
	}
	first, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}

	// esc dismisses the results.
	m = key(t, m, "esc")
	if m.shots != nil || !strings.Contains(ansi.Strip(m.devicePanel(20)), "DEVICES") {
		t.Errorf("esc kept the results:\n%s", ansi.Strip(m.devicePanel(20)))
	}

	// The next s starts from the same directory; enter alone captures again.
	m = key(t, m, "s")
	if m.input.Value() != dir {
		t.Errorf("second prompt starts from %q, want %q", m.input.Value(), dir)
	}
	m = key(t, m, "enter")
	files = pngsIn(t, dir)
	if len(files) != 2 {
		t.Fatalf("after the second capture: %q", files)
	}
	if again, _ := os.ReadFile(filepath.Join(dir, filepath.Base(files[0]))); !bytes.Equal(again, first) {
		t.Error("the first file changed")
	}
}

func TestShotBarShowsSelectedScreenshotsDirectory(t *testing.T) {
	t.Parallel()
	m := sized(update(modelWithLines(t, 0), devices("a", "b")), 160, 20)
	first, second := filepath.Join("captures", "first"), filepath.Join("captures", "second")
	m.shotAbs = second
	m.shots = map[string]shotStatus{
		"a": {finished: time.Now(), shot: fleet.Shot{Path: filepath.Join(first, "a.png")}},
		"b": {finished: time.Now(), shot: fleet.Shot{Path: filepath.Join(second, "b.png")}},
	}

	for i, dir := range []string{first, second} {
		m.selected = i
		bar := ansi.Strip(m.shotBar())
		file := filepath.Base(m.shots[m.devices[i].Serial].shot.Path)
		if !strings.Contains(bar, "screenshot → "+dir+"  2/2") || !strings.Contains(bar, file) {
			t.Errorf("selected %s: expected its directory %q and filename in %q", file, dir, bar)
		}
	}
}

func TestShotBarShowsSelectedDirectoryForRunningAndFailedOverlaps(t *testing.T) {
	t.Parallel()
	m := sized(update(modelWithLines(t, 0), devices("a", "b")), 300, 20)
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")

	m.allDevices = false
	m.selected = 0
	m, _ = m.startShots(first)

	m.selected = 1
	m, _ = m.startShots(second)

	// While "a" is still capturing to first, selecting it must show first, not second.
	m.selected = 0
	if bar := ansi.Strip(m.shotBar()); !strings.Contains(bar, "screenshot → "+tildeHome(first)+"  0/2") {
		t.Errorf("running overlapping shot showed wrong directory: %q (want %q)", bar, tildeHome(first))
	}

	// If "a" fails, its shot.Path stays empty, so it must still show first.
	m = m.applyShot(shotMsg{seq: m.shots["a"].seq, serial: "a", err: errors.New("device offline")})
	if bar := ansi.Strip(m.shotBar()); !strings.Contains(bar, "screenshot → "+tildeHome(first)+"  1/2") {
		t.Errorf("failed overlapping shot showed wrong directory: %q (want %q)", bar, tildeHome(first))
	}

	// Selecting "b" still shows second.
	m.selected = 1
	if bar := ansi.Strip(m.shotBar()); !strings.Contains(bar, "screenshot → "+tildeHome(second)+"  1/2") {
		t.Errorf("second overlapping shot showed wrong directory: %q (want %q)", bar, tildeHome(second))
	}
}

func TestShotBarKeepsEscapeHintOnFailedRow(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	m.shotAbs = "/pictures/" + strings.Repeat("long-directory/", 8) + "shots"
	m.shots = map[string]shotStatus{
		"a": {finished: time.Now(), err: errors.New("capture failed")},
		"b": {},
	}

	for _, tc := range []struct {
		width int
		tally string
		hint  string
	}{
		{240, "1/2  1 failed", "esc: cancel"},
		{40, "1/2  1 failed", "esc: cancel"},
		{40, "2/2  1 failed", "esc: dismiss"},
	} {
		if tc.hint == "esc: dismiss" {
			m.shots["b"] = shotStatus{finished: time.Now()}
		}
		m = sized(m, tc.width, 20)
		bar := ansi.Strip(m.shotBar())
		if ansi.StringWidth(bar) > tc.width || !strings.Contains(bar, tc.tally) || !strings.HasSuffix(strings.TrimSpace(bar), tc.hint) {
			t.Errorf("width %d: want tally %q and %q, got %q", tc.width, tc.tally, tc.hint, bar)
		}
		if tc.width == 240 && !strings.Contains(bar, "capture failed") {
			t.Errorf("wide bar lost the error: %q", bar)
		}
	}
}

// The prompt remembers what was typed and run, even into a directory that
// turned out to be no good, but not what was typed and abandoned with esc.
// An empty directory does nothing.
func TestScreenshotPromptMemory(t *testing.T) {
	fake := shotADB(t)
	m := shotModel(t, fake, "ok-1\tdevice\n")

	m = key(t, m, "s")
	m = key(t, m, "enter")
	if m.mode != modeNormal || m.shots != nil || m.shotErr != nil || fake.called("-s ok-1 exec-out") {
		t.Fatalf("empty dir: mode=%d shots=%v err=%v", m.mode, m.shots, m.shotErr)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m = key(t, m, "s")
	m = key(t, m, file)
	m = key(t, m, "enter")
	if m.shotErr == nil || !strings.Contains(ansi.Strip(m.statusBar()), "is not a directory") {
		t.Errorf("file as dir: err=%v bar=%q", m.shotErr, ansi.Strip(m.statusBar()))
	}
	if fake.called("-s ok-1 exec-out") {
		t.Error("captured with no directory to save in")
	}

	// The next s starts from the bad path, to fix it; esc there keeps it.
	m = key(t, m, "s")
	if m.shotErr != nil || m.input.Value() != file {
		t.Fatalf("after a bad dir: err=%v value=%q", m.shotErr, m.input.Value())
	}
	m = key(t, m, "/elsewhere")
	m = key(t, m, "esc")
	if m.shotDir != file || m.mode != modeNormal {
		t.Errorf("esc: shotDir=%q mode=%d", m.shotDir, m.mode)
	}

	// ~/ is the home directory, as at the install prompt.
	home := t.TempDir()
	t.Setenv("HOME", home)
	m.shotDir = ""
	m = key(t, m, "s")
	m = key(t, m, "~/caps")
	m = key(t, m, "enter")
	if files := pngsIn(t, filepath.Join(home, "caps")); len(files) != 1 {
		t.Errorf("~/caps holds %q", files)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "screenshot → ~"+string(filepath.Separator)+"caps") {
		t.Errorf("bar = %q", bar)
	}
	if m.shotDir != "~/caps" {
		t.Errorf("shotDir = %q, want it as typed", m.shotDir)
	}

	// ~ alone is the home directory too, not a new directory named ~ in
	// the working directory.
	cwd := t.TempDir()
	t.Chdir(cwd)
	m = key(t, m, "esc")
	m.shotDir = ""
	m = key(t, m, "s")
	m = key(t, m, "~")
	m = key(t, m, "enter")
	if files := pngsIn(t, home); len(files) != 1 {
		t.Errorf("~ holds %q", files)
	}
	if _, err := os.Stat(filepath.Join(cwd, "~")); err == nil {
		t.Error("~ made a directory named ~ in the working directory")
	}
}

// runShots starts a capture into dir and returns the commands' results as
// they arrive, however long each takes.
func runShots(t *testing.T, m Model, dir string) (Model, <-chan tea.Msg, int) {
	t.Helper()
	m, cmd := m.startShots(dir)
	if m.shotErr != nil {
		t.Fatalf("startShots: %v", m.shotErr)
	}
	var cmds []tea.Cmd
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		cmds = msg
	default:
		// A single capture: tea.Batch hands back the command itself.
		out := make(chan tea.Msg, 1)
		out <- msg
		return m, out, 1
	}
	out := make(chan tea.Msg, len(cmds))
	for _, c := range cmds {
		go func() { out <- c() }()
	}
	return m, out, len(cmds)
}

func nextMsg(t *testing.T, ch <-chan tea.Msg) tea.Msg {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(10 * time.Second):
		t.Fatal("no capture result")
		return nil
	}
}

// A device still capturing is busy: the next s skips it and says so, and an
// s with nothing but busy devices in scope does nothing. esc cancels what
// is in flight, and the rows say so.
func TestScreenshotSkipsBusyDevices(t *testing.T) {
	t.Parallel()
	fake := shotADB(t)
	m := shotModel(t, fake, "ok-1\tdevice\nslow-1\tdevice\n")
	dir := t.TempDir()

	m, results, n := runShots(t, m, dir)
	if n != 2 {
		t.Fatalf("%d captures, want 2", n)
	}
	next, _ := m.Update(nextMsg(t, results)) // ok-1; slow-1 hangs
	m = next.(Model)
	if done, _, total := m.shotTally(); done != 1 || total != 2 {
		t.Fatalf("tally %d/%d", done, total)
	}
	panel := ansi.Strip(m.devicePanel(20))
	if !strings.Contains(panel, "» capturing ") || !strings.Contains(panel, "SCREENSHOT 1/2") {
		t.Errorf("panel:\n%s", panel)
	}
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "esc: cancel") {
		t.Errorf("bar while capturing = %q", bar)
	}
	// i waits for the captures.
	m = press(m, "i")
	if !errors.Is(m.installErr, errShotRunning) || m.mode != modeNormal {
		t.Errorf("i while capturing: err=%v mode=%d", m.installErr, m.mode)
	}
	m.installErr = nil

	m = press(m, "s")
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "screenshot 1 device(s), 1 busy → dir: "+dir) {
		t.Errorf("prompt with a busy device = %q", bar)
	}
	m = key(t, m, "esc")
	slowSeq := m.shots["slow-1"].seq
	m, again, n := runShots(t, m, dir)
	if n != 1 {
		t.Fatalf("second run captured %d devices, want only ok-1", n)
	}
	if st := m.shots["slow-1"]; st.seq != slowSeq || !st.running() {
		t.Errorf("the busy device's row was replaced: %+v", st)
	}
	next, _ = m.Update(nextMsg(t, again))
	m = next.(Model)

	// Scoped to slow-1 alone, everything in scope is busy.
	m = press(m, "a")
	m = press(m, "j")
	m = press(m, "s")
	if !errors.Is(m.shotErr, errShotsBusy) || m.mode != modeNormal {
		t.Errorf("all busy: err=%v mode=%d", m.shotErr, m.mode)
	}

	// esc cancels the capture in flight; its row says cancelled, and a
	// second esc dismisses the results.
	m = key(t, m, "esc")
	if m.shotErr != nil || m.shots == nil {
		t.Fatalf("first esc: err=%v shots=%v", m.shotErr, m.shots)
	}
	next, _ = m.Update(nextMsg(t, results))
	m = next.(Model)
	if panel := ansi.Strip(m.devicePanel(20)); !strings.Contains(panel, "- cancelled") {
		t.Errorf("cancelled row:\n%s", panel)
	}
	if m.shotsRunning() || m.shotCancel != nil {
		t.Error("still running after the cancel came back")
	}
	m = key(t, m, "esc")
	if m.shots != nil {
		t.Error("second esc kept the results")
	}
	if files := pngsIn(t, dir); len(files) != 2 {
		t.Errorf("files = %q, want ok-1's two", files)
	}
}

// A result for a row that is gone, or that a later run took over, is
// dropped.
func TestScreenshotStaleResults(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = update(m, devices("a"))
	next, _ := m.Update(shotMsg{seq: 1, serial: "a", err: errors.New("late")})
	m = next.(Model)
	if m.shots != nil {
		t.Errorf("a result with no run made a row: %v", m.shots)
	}
	m.shots = map[string]shotStatus{"a": {seq: 2, started: time.Now()}}
	next, _ = m.Update(shotMsg{seq: 1, serial: "a", err: errors.New("late")})
	m = next.(Model)
	if !m.shots["a"].running() {
		t.Error("an earlier run's result landed on a later run's row")
	}
}

// One fan-out is on the device panel at a time: s waits for an install,
// and a finished install, or finished screenshots, make way for the next.
func TestScreenshotAndInstallTakeTurns(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = press(m, "s")
	if !errors.Is(m.shotErr, errNoShotTargets) || !strings.Contains(ansi.Strip(m.statusBar()), errNoShotTargets.Error()) {
		t.Errorf("no devices: err=%v bar=%q", m.shotErr, ansi.Strip(m.statusBar()))
	}
	m = key(t, m, "esc")
	if m.shotErr != nil {
		t.Error("esc kept the message")
	}

	fake := shotADB(t)
	m = shotModel(t, fake, "ok-1\tdevice\n")
	m, _ = m.startInstall(writeAPK(t))
	if m.install == nil {
		t.Fatalf("install: %v", m.installErr)
	}
	m = press(m, "s")
	if !errors.Is(m.shotErr, errInstallRunning) || m.mode != modeNormal {
		t.Errorf("s during an install: err=%v mode=%d", m.shotErr, m.mode)
	}
	m = waitInstall(t, m, func(done, _, total int) bool { return done == total })
	m.shotErr = nil
	m = key(t, m, "s")
	m = key(t, m, t.TempDir())
	m = key(t, m, "enter")
	if m.install != nil || len(m.shots) != 1 || !strings.Contains(ansi.Strip(m.devicePanel(20)), "SCREENSHOT 1/1") {
		t.Errorf("after s: install=%v shots=%v", m.install, m.shots)
	}

	m, _ = m.startInstall(writeAPK(t))
	if m.install == nil || m.shots != nil {
		t.Errorf("install after screenshots: install=%v shots=%v", m.install, m.shots)
	}
	t.Cleanup(m.install.Cancel)
}

func TestFormatBytesAndTildeHome(t *testing.T) {
	for n, want := range map[int]string{0: "0 B", 1023: "1023 B", 1024: "1 KiB", 1536000: "1.5 MiB"} {
		if got := formatBytes(n); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	sep := string(filepath.Separator)
	for in, want := range map[string]string{
		home:                   "~",
		home + sep + "a":       "~" + sep + "a",
		home + "x" + sep + "a": home + "x" + sep + "a",
		sep + "tmp":            sep + "tmp",
	} {
		if got := tildeHome(in); got != want {
			t.Errorf("tildeHome(%q) = %q, want %q", in, got, want)
		}
	}
}

// Duplicate online rows for the same serial must only be targeted once by
// scopeTargets, prompts, and screenshots; otherwise startShots spawns two
// concurrent screencap calls for one device and inflates the prompt count.
func TestScopeTargetsAndScreenshotsDeduplicateSerials(t *testing.T) {
	t.Parallel()
	fake := shotADB(t)
	m := shotModel(t, fake, "ok-1\tdevice model:Pixel_10\nok-1\tdevice model:Pixel_10\n")
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "ok-1" {
		t.Fatalf("scopeTargets() = %q, want [ok-1]", got)
	}

	m = key(t, m, "i")
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "install apk → 1 device(s):") {
		t.Errorf("install prompt bar = %q, want 1 device(s)", bar)
	}
	m = key(t, m, "esc")

	m = key(t, m, "s")
	if bar := ansi.Strip(m.statusBar()); !strings.Contains(bar, "screenshot 1 device(s) → dir:") {
		t.Errorf("screenshot prompt bar = %q, want 1 device(s)", bar)
	}
	dir := t.TempDir()
	m = key(t, m, dir)
	m = key(t, m, "enter")
	if files := pngsIn(t, dir); len(files) != 1 {
		t.Errorf("got %d PNGs (%q), want 1", len(files), files)
	}
	var captures int
	for _, call := range fake.calls() {
		if call == "-s ok-1 exec-out screencap -p" {
			captures++
		}
	}
	if captures != 1 {
		t.Errorf("screencap ran %d times for ok-1, want 1: %q", captures, fake.calls())
	}

	// modelOf prefers the online row when an offline duplicate precedes it.
	m.devices = []adb.Device{
		{Serial: "ok-1", State: "offline", Model: ""},
		{Serial: "ok-1", State: "device", Model: "Pixel_10"},
	}
	if got := m.modelOf("ok-1"); got != "Pixel_10" {
		t.Errorf("modelOf(ok-1) = %q, want Pixel_10", got)
	}
}

// When adb lists an offline row ahead of an online row for the same serial and
// single-device scope is on the first row, scopeTargets must still resolve the
// online row for that serial so install and screenshot target it.
func TestScopeTargetsSingleDeviceDuplicateSerialPrefersOnline(t *testing.T) {
	t.Parallel()
	fake := shotADB(t)
	m := shotModel(t, fake, "dup-1\toffline\ndup-1\tdevice model:Pixel_10\n")
	m.allDevices = false
	m.selected = 0
	if got := m.scopeTargets(); len(got) != 1 || got[0] != "dup-1" {
		t.Fatalf("scopeTargets() = %q, want [dup-1]", got)
	}
}
