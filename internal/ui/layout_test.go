package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// A Pixel on wireless debugging is listed under its mDNS name, which is far
// wider than the device panel.
const mdnsSerial = "adb-FAKE10SERIAL01-AbCdEf._adb-tls-connect._tcp"

func sized(m Model, width, height int) Model {
	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return next.(Model)
}

// assertFits fails unless view fills a width x height terminal exactly with
// both panels whole: no row wider than the terminal (the terminal would cut
// the log panel's right border off) and no row more (Bubble Tea would drop
// the top one, which holds the borders and titles).
func assertFits(t *testing.T, view string, width, height int, what string) []string {
	t.Helper()
	rows := strings.Split(ansi.Strip(view), "\n")
	if len(rows) != max(height, 6) {
		t.Errorf("%s at %dx%d: %d rows", what, width, height, len(rows))
	}
	for i, row := range rows {
		if w := ansi.StringWidth(row); w > width {
			t.Errorf("%s at %dx%d: row %d is %d cells: %q", what, width, height, i, w, row)
		}
	}
	if top := rows[0]; !strings.HasPrefix(top, "╭") || !strings.HasSuffix(top, "╮") || ansi.StringWidth(top) != width {
		t.Errorf("%s at %dx%d: top row %q is not the panels' whole top border", what, width, height, top)
	}
	return rows
}

func TestViewFitsNarrowTerminals(t *testing.T) {
	t.Parallel()
	for _, width := range []int{24, 30, 40, 50, 57, 58, 73, 74, 80, 120} {
		for _, height := range []int{6, 10, 24} {
			m := sized(modelWithLines(t, 40), width, height)
			m = update(m, devicesMsg{devices: []adb.Device{
				{Serial: "FAKE10SERIAL01", State: "device", Model: "Pixel_10"},
				{Serial: mdnsSerial, State: "device", Model: "Pixel_10"},
			}})
			rows := assertFits(t, m.View(), width, height, "device list")
			if width >= 30 && (!strings.Contains(rows[1], "DEVICES") || !strings.Contains(rows[1], "LOGCAT")) {
				t.Errorf("%dx%d: titles missing from %q", width, height, rows[1])
			}
			if width >= 30 && !strings.Contains(rows[2], "Pixel 10") {
				t.Errorf("%dx%d: the device panel has no room for its name: %q", width, height, rows[2])
			}

			// An adb error that spans lines and runs far past the edge.
			m.err = errors.New("exit status 1: * daemon not running; starting now at tcp:5037\n* daemon started successfully\nerror: protocol fault (couldn't read status): Connection reset by peer")
			rows = assertFits(t, m.View(), width, height, "error")
			if bar := rows[len(rows)-1]; width >= 40 && !strings.HasSuffix(strings.TrimSpace(bar), "Connection reset by peer") {
				t.Errorf("%dx%d: the reason at the end of the error is cut off: %q", width, height, bar)
			}
			m.err = nil

			m.pairPanel = true
			rows = assertFits(t, m.View(), width, height, "pairing panel")
			if !strings.Contains(rows[1], "WIRELESS PAIRING") {
				t.Errorf("%dx%d: pairing title missing from %q", width, height, rows[1])
			}
		}
	}
}

// The device panel gives up columns before the log does, and the wheel
// follows the border to wherever it is.
func TestNarrowTerminalWheelFollowsTheBorder(t *testing.T) {
	t.Parallel()
	m := sized(modelWithLines(t, 50), 50, 20)
	if top := strings.Split(ansi.Strip(m.View()), "\n")[0]; ansi.StringWidth(top) != 50 {
		t.Fatalf("panels are %d columns on a 50-column terminal", ansi.StringWidth(top))
	}
	// Column 30 is the log on a 50-column terminal, though it would be
	// the device panel on a wide one.
	m = wheel(m, tea.MouseButtonWheelUp, 30)
	if !m.logFocus {
		t.Error("the wheel over the log did not scroll it")
	}
}

// With the screenshot directory taking the whole bar, the selected device's
// file is left out rather than shown as an empty field.
func TestShotBarWithoutRoomForTheFile(t *testing.T) {
	t.Parallel()
	m := sized(modelWithLines(t, 0), 80, 24)
	m = update(m, devices("FAKE10SERIAL01"))
	m.shotAbs = "/home/someone/Pictures/a/rather/long/screenshot/directory"
	m.shots = map[string]shotStatus{"FAKE10SERIAL01": {
		started:  time.Now(),
		finished: time.Now(),
		shot:     fleet.Shot{Path: "/x/Pixel_10_FAKE10SERIAL01_20261216-031500.png", Width: 1080, Height: 2424, Bytes: 4 << 20},
	}}
	bar := ansi.Strip(m.shotBar())
	if strings.Contains(bar, "│    │") || strings.Count(bar, "│") != 1 {
		t.Errorf("bar has an empty field: %q", bar)
	}
	if !strings.HasSuffix(strings.TrimSpace(bar), "esc: dismiss") {
		t.Errorf("bar lost its hint: %q", bar)
	}

	m = sized(m, 160, 24)
	if bar := ansi.Strip(m.shotBar()); !strings.Contains(bar, "Pixel_10_FAKE10SERIAL01_20261216-031500.png  1080×2424") {
		t.Errorf("wide bar lost the file: %q", bar)
	}
}
