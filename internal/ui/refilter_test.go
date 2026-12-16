package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// refilterLog is a model at 120x30 with devices a and b (a selected) and the
// log focused, holding, oldest first:
//
//	a I a-info-1
//	b W b-warn-1
//	a E a-err-1
//	b I b-info-2
//	a W a-warn-2
func refilterLog(t *testing.T) Model {
	t.Helper()
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	for _, l := range []fleet.Line{
		{Serial: "a", Level: 'I', Tag: "T", Text: "a-info-1"},
		{Serial: "b", Level: 'W', Tag: "T", Text: "b-warn-1"},
		{Serial: "a", Level: 'E', Tag: "T", Text: "a-err-1"},
		{Serial: "b", Level: 'I', Tag: "T", Text: "b-info-2"},
		{Serial: "a", Level: 'W', Tag: "T", Text: "a-warn-2"},
	} {
		next, _ := m.Update(linesMsg{l})
		m = next.(Model)
	}
	next, _ := m.Update(keyMsg("tab"))
	return next.(Model)
}

// selectEntry moves the log cursor onto the entry whose text is text, from
// the top, with j.
func selectEntry(t *testing.T, m Model, text string) Model {
	t.Helper()
	m = press(m, "g")
	for range len(m.visibleEntries()) {
		if selectedText(m) == text {
			return m
		}
		m = press(m, "j")
	}
	t.Fatalf("no entry %q in the log", text)
	return m
}

// selectedText is the text of the entry under the log cursor, as drawn: the
// row marked with ▸.
func selectedText(m Model) string {
	for _, row := range strings.Split(ansi.Strip(m.vp.View()), "\n") {
		if row = strings.TrimRight(row, " "); strings.HasPrefix(row, "▸") {
			return row[strings.LastIndex(row, " ")+1:]
		}
	}
	return ""
}

// The cursor is an index into the filtered log, so a filter that hid lines
// above the selected one left the cursor on whatever line now had that
// index: a different line, often from a different device. Each filter now
// keeps the selected line under the cursor while it is still shown.
func TestFiltersKeepTheSelectedLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		apply func(*testing.T, Model) Model
	}{
		{"e (level)", func(_ *testing.T, m Model) Model { return press(m, "e") }},
		{"a (one device)", func(_ *testing.T, m Model) Model { return press(m, "a") }},
		{"/ (text)", func(t *testing.T, m Model) Model {
			m = key(t, m, "/")
			m = key(t, m, "a-")
			return key(t, m, "enter")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := selectEntry(t, refilterLog(t), "a-err-1")
			m = tc.apply(t, m)
			if got := selectedText(m); got != "a-err-1" {
				t.Errorf("cursor on %q, want a-err-1", got)
			}
		})
	}
}

// Undoing a filter keeps the line too: the cursor stays where it was when
// more lines come back into view above it.
func TestClearingAFilterKeepsTheSelectedLine(t *testing.T) {
	t.Parallel()
	m := refilterLog(t)
	m = press(m, "e")
	m = press(m, "e") // ≥E: only a-err-1
	m = selectEntry(t, m, "a-err-1")
	m = press(m, "e") // all again
	if got := selectedText(m); got != "a-err-1" {
		t.Errorf("after e back to all: cursor on %q, want a-err-1", got)
	}

	m = key(t, m, "/")
	m = key(t, m, "err")
	m = key(t, m, "enter")
	m = key(t, m, "/")
	m = key(t, m, "esc") // esc clears the filter
	if got := selectedText(m); got != "a-err-1" {
		t.Errorf("after esc cleared the filter: cursor on %q, want a-err-1", got)
	}

	m = press(m, "a")
	m = press(m, "a") // one device and back to the fleet
	if got := selectedText(m); got != "a-err-1" {
		t.Errorf("after a twice: cursor on %q, want a-err-1", got)
	}
}

// A filter that hides the selected line moves the cursor to the nearest line
// still shown, the one logged just before it, or else just after it.
func TestFilteringOutTheSelectedLineMovesToTheNearest(t *testing.T) {
	t.Parallel()
	m := selectEntry(t, refilterLog(t), "b-info-2")
	m = press(m, "e") // ≥W hides b-info-2
	if got := selectedText(m); got != "a-err-1" {
		t.Errorf("≥W: cursor on %q, want a-err-1 (the line before b-info-2)", got)
	}

	m = selectEntry(t, refilterLog(t), "a-info-1")
	m = press(m, "e") // nothing before a-info-1 survives
	if got := selectedText(m); got != "b-warn-1" {
		t.Errorf("≥W: cursor on %q, want b-warn-1 (the line after a-info-1)", got)
	}

	// Scoped to b, the selected line of a's is hidden; the nearest of b's is
	// the line before it.
	m = selectEntry(t, refilterLog(t), "a-err-1")
	next, _ := m.Update(tea.MouseMsg{X: 2, Y: 5, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	m = next.(Model)
	m = press(m, "a")
	if got := selectedText(m); got != "b-warn-1" {
		t.Errorf("scoped to b: cursor on %q, want b-warn-1", got)
	}

	// Nothing left to show: the log follows its tail again.
	m = selectEntry(t, refilterLog(t), "a-err-1")
	m = key(t, m, "/")
	m = key(t, m, "no such line")
	m = key(t, m, "enter")
	if m.logSel != -1 || selectedText(m) != "" {
		t.Errorf("empty view: logSel=%d cursor on %q", m.logSel, selectedText(m))
	}
}

// Following the tail is not a selection: a filter leaves it following.
func TestFiltersLeaveTheTailFollowed(t *testing.T) {
	t.Parallel()
	m := refilterLog(t) // focused, following the tail
	for _, k := range []string{"e", "a"} {
		if m = press(m, k); m.logSel != -1 || selectedText(m) != "a-warn-2" {
			t.Errorf("%s: logSel=%d cursor on %q", k, m.logSel, selectedText(m))
		}
	}
}

// The log header names the scoped device and the filter. Either one long
// enough wrapped the header onto a second row, so the screen was a row
// taller than the terminal and lost its top border. Found by FuzzDeviceList.
func TestLongHeaderKeepsTheLayout(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("0", 40)
	m := modelWithLines(t, 3)
	m = update(m, devicesMsg{devices: []adb.Device{{Serial: "s1", State: "device", Model: long}}})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 58, Height: 20})
	m = next.(Model)
	for _, step := range []func(Model) Model{
		func(m Model) Model { return press(m, "a") }, // scoped: the header names the device
		func(m Model) Model { m.filter = long; return m.refreshLogView() },
		func(m Model) Model { m.minLevel = 'W'; m.logFocus = true; return m.refreshLogView() },
	} {
		m = step(m)
		view := m.View()
		if rows := strings.Count(view, "\n") + 1; rows != 20 {
			t.Fatalf("%d rows on a 58x20 terminal:\n%s", rows, view)
		}
		if !strings.HasPrefix(ansi.Strip(view), "╭") {
			t.Errorf("the top border is gone:\n%s", view)
		}
	}
}
