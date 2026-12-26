package ui

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

// truncateCases are labels and log text that come from devices: model names,
// user-chosen labels, logcat frames. Wide characters take two cells.
var truncateCases = []struct {
	s     string
	width int
}{
	{"Pixel 8 Pro", 6},
	{"📱 Kid's tablet", 8},
	{"测试设备一号", 8},
	{"测试设备一号", 5},
	{"at com.example.应用.MainActivity.onCreate(MainActivity.kt:42)", 20},
	{"ｆｕｌｌｗｉｄｔｈ", 7},
	{"éééé", 3},
}

func TestTruncateFitsWidth(t *testing.T) {
	for _, tc := range truncateCases {
		got := truncate(tc.s, tc.width)
		if w := lipgloss.Width(got); w > tc.width {
			t.Errorf("truncate(%q, %d) = %q, %d cells wide", tc.s, tc.width, got, w)
		}
	}
}

func FuzzTruncate(f *testing.F) {
	for _, tc := range truncateCases {
		f.Add(tc.s, tc.width)
	}
	f.Fuzz(func(t *testing.T, s string, width int) {
		if !utf8.ValidString(s) || strings.ContainsAny(s, "\x1b\n\r\t") || width > 200 {
			t.Skip() // device text reaches the UI cleaned of control characters
		}
		if width > 0 {
			if styled := truncateStyled(dimStyle.Render(s), width); lipgloss.Width(styled) > width {
				t.Fatalf("truncateStyled(%q, %d) is %d cells wide", s, width, lipgloss.Width(styled))
			}
		}
		got := truncate(s, width)
		switch {
		case width <= 0:
			if got != "" {
				t.Fatalf("truncate(%q, %d) = %q, want empty", s, width, got)
			}
		case lipgloss.Width(s) <= width:
			if got != s {
				t.Fatalf("truncate(%q, %d) = %q, want it unchanged", s, width, got)
			}
		default:
			if w := lipgloss.Width(got); w > width {
				t.Fatalf("truncate(%q, %d) = %q, %d cells wide", s, width, got, w)
			}
			if !strings.HasPrefix(s, strings.TrimSuffix(got, "…")) || !strings.HasSuffix(got, "…") {
				t.Fatalf("truncate(%q, %d) = %q, want a prefix and an ellipsis", s, width, got)
			}
		}
	})
}

// A frame with wide characters (an app's own package names, a localized
// message) that is too long for the log panel must end in "…", so you can see
// it was cut. Counting runes instead of cells made it overflow, and the panel
// border then clipped it with no marker.
func TestExpandedTraceWithWideTextFitsTerminal(t *testing.T) {
	m := modelWithLines(t, 0)
	wide := strings.Repeat("应用", 40)
	for _, text := range []string{
		"java.lang.IllegalStateException: " + wide,
		"\tat com.example." + wide + ".onCreate(MainActivity.kt:42)",
		"\tat android.app.Activity.performCreate(Activity.java:8000)",
	} {
		next, _ := m.Update(linesMsg{fleet.Line{Serial: "a", Level: 'E', Tag: "AndroidRuntime", Text: text}})
		m = next.(Model)
	}
	m = press(m, "tab")
	m = press(m, "enter")

	view := m.View()
	if !strings.Contains(view, "Activity.performCreate") {
		t.Fatalf("trace did not expand:\n%s", view)
	}
	for i, row := range strings.Split(view, "\n") {
		if w := lipgloss.Width(row); w > 120 {
			t.Errorf("row %d is %d cells wide, terminal is 120: %q", i, w, row)
		}
		if strings.Contains(row, "at com.example.") && !strings.Contains(row, "…") {
			t.Errorf("row %d cuts the frame without an ellipsis: %q", i, row)
		}
	}
}

func TestRenderEntryFitsViewportWidth(t *testing.T) {
	t.Parallel()

	m := sized(modelWithLines(t, 0), 80, 24)
	m = update(m, devices("FAKE10SERIAL01"))
	next, _ := m.Update(linesMsg{
		{Serial: "FAKE10SERIAL01", Level: 'I', Tag: "ActivityManager", PID: 1234, Text: strings.Repeat("abcdefghij", 12)},
		{Serial: "FAKE10SERIAL01", Level: 'E', Tag: "AndroidRuntime", PID: 1234, Text: "java.lang.IllegalStateException: " + strings.Repeat("x", 80)},
		{Serial: "FAKE10SERIAL01", Level: 'E', Tag: "AndroidRuntime", PID: 1234, Text: "\tat com.example.MainActivity.onCreate(MainActivity.kt:42)"},
		{Serial: "FAKE10SERIAL01", Level: 'E', Tag: "AndroidRuntime", PID: 1234, Text: "\tat android.app.Activity.performCreate(Activity.java:8000)"},
	})
	m = next.(Model)
	entries := m.visibleEntries()
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}

	// Focused log lines prepend a 1-cell cursor/gutter ("▸" or " "); the
	// rendered row must still fit within width instead of overflowing by 1 cell.
	m.logFocus = true
	for _, width := range []int{44, 24, 16, 12, 6} {
		for _, selected := range []bool{false, true} {
			for i, entry := range entries {
				got := m.renderEntry(entry, width, selected)
				if w := lipgloss.Width(got); w > width {
					t.Errorf("entry %d (width=%d, selected=%v): rendered %d cells > %d: %q", i, width, selected, w, width, got)
				}
			}
		}
	}

	// On a narrow terminal (vp.Width <= 16), a folded trace must still show its
	// frame count instead of failing to truncate and clipping the badge off.
	narrow := sized(m, 34, 12)
	if !strings.Contains(narrow.View(), "▸ 2 frames") {
		t.Errorf("narrow terminal clipped folded trace badge:\n%s", narrow.View())
	}

	// Expanded trace frames must also stay within narrow viewport widths.
	entries[1].Expanded = true
	for _, width := range []int{44, 16, 13, 8} {
		got := m.renderLogRow(entries[1], 1, width, false)
		if w := lipgloss.Width(got); w > width {
			t.Errorf("expanded frame (width=%d): rendered %d cells > %d: %q", width, w, width, got)
		}
	}

	// truncateStyled with non-positive width must return empty, matching truncate.
	if got := truncateStyled(dimStyle.Render("hello"), 0); got != "" {
		t.Errorf("truncateStyled(..., 0) = %q, want empty", got)
	}
	if got := truncateStyled(dimStyle.Render("hello"), -4); got != "" {
		t.Errorf("truncateStyled(..., -4) = %q, want empty", got)
	}
}

func TestDeviceColumnAlignmentWithWideLabels(t *testing.T) {
	t.Parallel()

	m := modelWithLines(t, 0)
	m.devices = []adb.Device{
		{Serial: "s1", State: "device", Model: "Pixel 8"},
		{Serial: "s2", State: "device", Model: "测试设备一号"},
		{Serial: "s3", State: "device", Model: "📱 Phone"},
	}

	// In the merged log, the device column must always take 10 terminal cells
	// so the level column ("I") starts at cell 11 regardless of wide runes.
	for _, d := range m.devices {
		got := ansi.Strip(m.renderLine(fleet.Line{Serial: d.Serial, Level: 'I', Text: "ready"}, 80))
		before, _, ok := strings.Cut(got, "I ready")
		if !ok {
			t.Fatalf("%s: rendered line %q missing level and text", d.Serial, got)
		}
		if w := ansi.StringWidth(before); w != 11 {
			t.Errorf("%s (%q): prefix before level is %d cells wide (%q), want 11", d.Serial, d.Model, w, before)
		}
	}

	// In the pairing panel's known-devices section, the 16-cell label column
	// must align the status column across ASCII and wide labels.
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	m.devices = []adb.Device{{Serial: "10.0.0.1:5555", State: "device"}}
	for _, label := range []string{"Pixel 8", "测试设备", "📱 Tablet"} {
		row := pairRow{
			kind: rowKnown,
			device: known.Device{
				DeviceID: "id-1",
				Addr:     "10.0.0.1:5555",
				Label:    label,
			},
		}
		got := m.pairRowText(row, now)
		before, _, ok := strings.Cut(got, "attached")
		if !ok {
			t.Fatalf("label %q: pairRowText = %q missing status", label, got)
		}
		// 22 (addr) + 1 (space) + 16 (label) + 1 (space) = 40 cells.
		if w := ansi.StringWidth(before); w != 40 {
			t.Errorf("label %q: prefix before status is %d cells wide (%q), want 40", label, w, before)
		}
	}
}

// known.Load cleans fields via adb.CleanLine, which preserves tabs.
// pairRowText must expand tabs before padRight and truncate run, or lipgloss
// expands them afterward, misaligning the status column and overflowing the
// pairing panel row width.
func TestPairRowWithTabsFitsWidthAndAligns(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	m := sized(modelWithLines(t, 0), 60, 20)
	m.devices = []adb.Device{{Serial: "10.0.0.1:5555", State: "device"}}

	row := pairRow{
		kind: rowKnown,
		device: known.Device{
			DeviceID: "id\t1",
			Addr:     "10.0.0.1:5555",
			Label:    "Pixel\t\t\t\t\t8",
		},
	}

	got := m.pairRowText(row, now)
	if strings.Contains(got, "\t") {
		t.Errorf("pairRowText kept raw tab: %q", got)
	}
	before, _, ok := strings.Cut(got, "attached")
	if !ok {
		t.Fatalf("pairRowText = %q missing status", got)
	}
	if w := ansi.StringWidth(before); w != 40 {
		t.Errorf("prefix before status is %d cells wide (%q), want 40", w, before)
	}

	// Rendering through pairRowList must stay within the panel width (56 cells
	// for a 60-cell terminal) so wrapLines does not split one entry into two.
	const panelWidth = 56
	rendered := strings.TrimSuffix(m.pairRowList([]pairRow{row}, panelWidth, 10), "\n")
	for _, line := range strings.Split(rendered, "\n") {
		if w := lipgloss.Width(line); w > panelWidth {
			t.Errorf("pairRowList row overflowed width %d (%d cells): %q", panelWidth, w, ansi.Strip(line))
		}
	}
}
