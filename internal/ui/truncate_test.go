package ui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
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
