package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func TestCtrlCQuitsFromPrompts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mode mode
	}{
		{"filter", modeFilter},
		{"install", modeInstallPrompt},
		{"screenshot", modeShotPrompt},
		{"pair address", modePairAddr},
		{"pair code", modePairCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := modelWithLines(t, 0).openPrompt(tc.mode)
			next, _ := m.Update(keyMsg("q"))
			m = next.(Model)
			if m.quitting || m.mode != tc.mode || m.input.Value() != "q" {
				t.Fatal("typing q should edit the prompt, not quit")
			}
			next, cmd := m.Update(keyMsg("ctrl+c"))
			if !next.(Model).quitting || cmd == nil {
				t.Fatal("Ctrl+C did not quit from the prompt")
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatal("Ctrl+C did not emit tea.QuitMsg")
			}
		})
	}
}

func TestFilterPromptEmptyAndEscape(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 3)

	m = key(t, m, "/")
	if m.mode != modeFilter || !strings.Contains(m.statusBar(), "pkg:NAME") {
		t.Fatalf("mode=%d bar=%q", m.mode, m.statusBar())
	}
	m = key(t, m, "line 1")
	m = key(t, m, "enter")
	if m.filter != "line 1" || len(m.visibleEntries()) != 1 {
		t.Fatalf("filter=%q visible=%d", m.filter, len(m.visibleEntries()))
	}

	// Reopening starts from the current filter, so it can be edited.
	m = key(t, m, "/")
	if m.input.Value() != "line 1" {
		t.Errorf("reopened filter prompt holds %q", m.input.Value())
	}
	// esc clears the filter rather than keeping a half-edited one.
	m = key(t, m, "esc")
	if m.mode != modeNormal || m.filter != "" || len(m.visibleEntries()) != 3 {
		t.Errorf("esc: mode=%d filter=%q visible=%d", m.mode, m.filter, len(m.visibleEntries()))
	}

	// A blank filter is no filter.
	m = key(t, m, "/")
	m = key(t, m, "   ")
	m = key(t, m, "enter")
	if m.filter != "" || len(m.visibleEntries()) != 3 {
		t.Errorf("blank filter: filter=%q visible=%d", m.filter, len(m.visibleEntries()))
	}
}

func TestFilterPromptKeepsLongQueryCursorVisible(t *testing.T) {
	t.Parallel()
	m := key(t, modelWithLines(t, 0), "/")
	query := "start-" + strings.Repeat("x", 160) + "-end"
	m = key(t, m, query)
	status := func(m Model) string {
		view := m.View()
		return view[strings.LastIndexByte(view, '\n')+1:]
	}
	if bar := status(m); !strings.Contains(bar, "-end") {
		t.Errorf("end of query hidden: %q", bar)
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m = next.(Model)
	if bar := status(m); !strings.Contains(bar, "-end") {
		t.Errorf("end of query hidden after resize: %q", bar)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m = next.(Model)
	if bar := status(m); !strings.Contains(bar, "start-") {
		t.Errorf("start of query hidden after Home: %q", bar)
	}
	m = key(t, m, "enter")
	if m.filter != query {
		t.Errorf("applied filter = %q, want full query %q", m.filter, query)
	}
}

func TestPromptsKeepLongInputCursorVisible(t *testing.T) {
	t.Parallel()
	status := func(m Model) string {
		view := m.View()
		return view[strings.LastIndexByte(view, '\n')+1:]
	}
	longVal := "start-" + strings.Repeat("x", 160) + "-end"
	for _, tc := range []struct {
		name      string
		mode      mode
		pairPanel bool
		pairAddr  string
	}{
		{name: "install", mode: modeInstallPrompt},
		{name: "screenshot", mode: modeShotPrompt},
		{name: "pair address", mode: modePairAddr, pairPanel: true},
		{name: "pair code", mode: modePairCode, pairPanel: true, pairAddr: "192.168.1.42:37215"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := modelWithLines(t, 0)
			m.pairPanel = tc.pairPanel
			m.pairAddr = tc.pairAddr
			m = m.openPrompt(tc.mode)
			m = key(t, m, longVal)
			if bar := status(m); !strings.Contains(bar, "-end") {
				t.Errorf("end of input hidden at 120 cols: %q", bar)
			}
			next, _ := m.Update(tea.WindowSizeMsg{Width: 48, Height: 12})
			m = next.(Model)
			if bar := status(m); !strings.Contains(bar, "-end") {
				t.Errorf("end of input hidden after resize to 48 cols: %q", bar)
			}
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
			m = next.(Model)
			if bar := status(m); !strings.Contains(bar, "start-") {
				t.Errorf("start of input hidden after Home: %q", bar)
			}
			if got := m.input.Value(); got != longVal {
				t.Errorf("input value = %q, want full %q", got, longVal)
			}
		})
	}
}

func TestInstallPromptKeepsPathVisibleInNarrowTerminal(t *testing.T) {
	t.Parallel()
	m := update(modelWithLines(t, 0), devices("a", "b"))
	m = sized(m, 24, 12)
	m = key(t, m, "i")
	path := "/start/" + strings.Repeat("x", 48) + "/app.apk"
	m = key(t, m, path)
	status := func(m Model) string {
		view := m.View()
		return view[strings.LastIndexByte(view, '\n')+1:]
	}
	if bar := status(m); !strings.Contains(bar, "install (2): ") || !strings.Contains(bar, "/app.apk") {
		t.Errorf("narrow prompt hid the target count or path at the cursor: %q", bar)
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m = next.(Model)
	if bar := status(m); !strings.Contains(bar, "/start/") {
		t.Errorf("narrow prompt hid the start of the path after Home: %q", bar)
	}
	m = sized(m, 60, 12)
	if bar := status(m); !strings.Contains(bar, "install apk → 2 device(s): /start/") {
		t.Errorf("wide prompt did not restore the full label and path: %q", bar)
	}
	if m.input.Value() != path {
		t.Errorf("input value = %q, want %q", m.input.Value(), path)
	}
}

func TestScreenshotPromptKeepsDirVisibleInNarrowTerminal(t *testing.T) {
	t.Parallel()
	m := update(modelWithLines(t, 0), devices("a", "b"))
	m = sized(m, 24, 12)
	m = key(t, m, "s")
	dir := "/start/" + strings.Repeat("x", 48) + "/shots"
	m = key(t, m, dir)
	status := func(m Model) string {
		view := m.View()
		return view[strings.LastIndexByte(view, '\n')+1:]
	}
	if bar := status(m); !strings.Contains(bar, "shot (2): ") || !strings.Contains(bar, "/shots") {
		t.Errorf("narrow prompt hid the target count or dir at the cursor: %q", bar)
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m = next.(Model)
	if bar := status(m); !strings.Contains(bar, "/start/") {
		t.Errorf("narrow prompt hid the start of the dir after Home: %q", bar)
	}
	m = sized(m, 60, 12)
	if bar := status(m); !strings.Contains(bar, "screenshot 2 device(s) → dir: /start/") {
		t.Errorf("wide prompt did not restore the full label and dir: %q", bar)
	}
	if m.input.Value() != dir {
		t.Errorf("input value = %q, want %q", m.input.Value(), dir)
	}
}

func TestInstallPromptEmptyEscapeAndHome(t *testing.T) {
	fake := newFakeADB(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "app.apk"), []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var model tea.Model = New(ctx, fleet.New(adb.New(filepath.Join(fake.dir, "adb")), 1), time.Second, adb.InstallOptions{}, 0, nil)
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m := model.(Model)

	// Nothing online: i explains instead of opening a prompt.
	m = update(m, devicesMsg{devices: []adb.Device{{Serial: "off", State: "offline"}}})
	m = key(t, m, "i")
	if m.mode != modeNormal || m.installErr != errNoTargets || !strings.Contains(m.statusBar(), errNoTargets.Error()) {
		t.Fatalf("i with nothing online: mode=%d err=%v", m.mode, m.installErr)
	}

	m = update(m, devices("a", "b"))
	m = key(t, m, "i")
	if m.mode != modeInstallPrompt || m.installErr != nil {
		t.Fatalf("i: mode=%d err=%v", m.mode, m.installErr)
	}
	if bar := m.statusBar(); !strings.Contains(bar, "install apk → 2 device(s)") {
		t.Errorf("status bar = %q", bar)
	}
	m = key(t, m, "enter")
	if m.mode != modeNormal || m.install != nil || fake.called("-s") {
		t.Fatalf("blank path: mode=%d install=%v calls=%q", m.mode, m.install, fake.calls())
	}
	m = key(t, m, "i")
	m = key(t, m, "~/app.apk")
	m = key(t, m, "esc")
	if m.mode != modeNormal || m.install != nil {
		t.Fatalf("esc: mode=%d install=%v", m.mode, m.install)
	}

	// A missing file is reported, and a path under ~ is expanded.
	m = key(t, m, "i")
	m = key(t, m, "~/missing.apk")
	m = key(t, m, "enter")
	if m.installErr == nil || !strings.Contains(m.statusBar(), "missing.apk") {
		t.Errorf("missing apk: err=%v bar=%q", m.installErr, m.statusBar())
	}
	m = key(t, m, "i")
	m = key(t, m, "~/app.apk")
	m = key(t, m, "enter")
	if m.install == nil || m.install.APK != filepath.Join(home, "app.apk") {
		t.Fatalf("install = %+v, want %s", m.install, filepath.Join(home, "app.apk"))
	}
	for deadline := time.Now().Add(5 * time.Second); !m.installComplete(); {
		if time.Now().After(deadline) {
			t.Fatal("install never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if bar := m.statusBar(); !strings.Contains(bar, "install app.apk  2/2") || !strings.Contains(bar, "esc: dismiss") {
		t.Errorf("status bar = %q", bar)
	}
	if m = key(t, m, "esc"); m.install != nil {
		t.Error("esc did not dismiss a finished install")
	}
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for in, want := range map[string]string{
		"~/a.apk":  filepath.Join(home, "a.apk"),
		"~":        home,
		"~/":       home,
		"~a.apk":   "~a.apk",
		"/x/a.apk": "/x/a.apk",
		"a.apk":    "a.apk",
	} {
		if got := expandHome(in); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShortInstallError(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"adb: failed to install a.apk: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]", "insufficient storage"},
		{"Failure [INSTALL_PARSE_FAILED_NO_CERTIFICATES: no certs]", "no certificates: no certs"},
		{"Failure []", "Failure []"},
		{"exit status 1: device offline", "device offline"},
		{"exit status 1: ", "exit status 1: "},
		{"plain", "plain"},
	} {
		if got := shortInstallError(errString(tc.in)); got != tc.want {
			t.Errorf("shortInstallError(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := shortInstallError(nil); got != "failed" {
		t.Errorf("nil error = %q", got)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
