package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// A tab in a log message must not push the row past the width it was given.
func TestRenderLineKeepsTabbedTextInsideTheWidth(t *testing.T) {
	m := modelWithLines(t, 0)
	const width = 40
	line := fleet.Line{Serial: "a", Level: 'I', Tag: "T", Text: "col1\tcol2\tcol3\t" + strings.Repeat("x", 60)}

	row := m.renderLine(line, width)
	if strings.Contains(row, "\t") {
		t.Errorf("row still holds a tab: %q", row)
	}
	if got := lipgloss.Width(row); got > width {
		t.Errorf("row is %d columns wide, want at most %d", got, width)
	}
}

func TestRenderLineExpandsTabsInTagAndDeviceLabel(t *testing.T) {
	m := modelWithLines(t, 0)
	m.devices = []adb.Device{{Serial: "a\tb", State: "device", Model: "a\tb\tc\td\te"}}
	const width = 40
	line := fleet.Line{Serial: "a\tb", Level: 'I', Tag: "t1\tt2\tt3\t" + strings.Repeat("x", 40), Text: "msg"}

	row := m.renderLine(line, width)
	if strings.Contains(row, "\t") {
		t.Errorf("row still holds a tab: %q", row)
	}
	if got := lipgloss.Width(row); got > width {
		t.Errorf("row is %d columns wide, want at most %d: %q", got, width, row)
	}
	plain := ansi.Strip(row)
	if !strings.HasPrefix(plain, "a b c d e  I ") {
		t.Errorf("device column misaligned after tab expansion: got %q, want prefix %q", plain, "a b c d e  I ")
	}
}

func TestDeviceAndLogPanelExpandTabs(t *testing.T) {
	m := modelWithLines(t, 0)
	m.width, m.height = 80, 20
	m.allDevices = false
	m.filter = "f1\tf2\tf3\t" + strings.Repeat("y", 40)
	m.devices = []adb.Device{
		{Serial: "a\tserial", State: "device", Model: "m1\tm2\tm3\t" + strings.Repeat("z", 30)},
		{Serial: "b\tc\td\te\tf\t" + strings.Repeat("w", 30), State: "offline\tstate"},
	}

	devPanel := m.devicePanel(10)
	maxDevWidth := m.deviceWidth() - 2
	for _, line := range strings.Split(devPanel, "\n") {
		if strings.Contains(line, "\t") {
			t.Errorf("devicePanel line still holds a tab: %q", line)
		}
		if got := lipgloss.Width(line); got > maxDevWidth {
			t.Errorf("devicePanel line is %d columns wide, want at most %d: %q", got, maxDevWidth, line)
		}
	}

	const logWidth = 80
	logPanel := m.logPanel(logWidth, 10)
	header := ansi.Strip(strings.Split(logPanel, "\n")[0])
	if strings.Contains(header, "\t") {
		t.Errorf("logPanel header still holds a tab: %q", header)
	}
	if !strings.Contains(header, "m1 m2 m3 ") || !strings.Contains(header, "/f1 f2 f3 ") {
		t.Errorf("logPanel header did not expand tabs to spaces: %q", header)
	}
	if got := lipgloss.Width(header); got > logWidth-2 {
		t.Errorf("logPanel header is %d columns wide, want at most %d: %q", got, logWidth-2, header)
	}
}
