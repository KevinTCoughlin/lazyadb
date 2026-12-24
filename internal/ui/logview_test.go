package ui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/logbuf"
)

// A redraw renders the rows on screen, not the whole buffer. Rendering
// every entry on each batch of lines held a busy fleet at a full core,
// froze the keyboard for seconds, and dropped most lines. The allocations
// of one refresh are a proxy for the work: with 50 times the entries they
// must stay about the same.
func TestLogRefreshRendersOnlyTheVisibleRows(t *testing.T) {
	small := modelWithLines(t, 100)
	large := modelWithLines(t, maxBufferedLines)
	allocs := func(m Model) float64 {
		return testing.AllocsPerRun(5, func() { m.refreshLogView() })
	}
	a, b := allocs(small), allocs(large)
	if b > 2*a+50 {
		t.Errorf("refresh allocations: %v for 100 entries, %v for %d: rendering scales with the buffer", a, b, maxBufferedLines)
	}
	rows := logRows(large)
	if len(rows) != large.vp.Height {
		t.Fatalf("viewport shows %d rows, want %d", len(rows), large.vp.Height)
	}
	last := fmt.Sprintf("line %d", maxBufferedLines-1)
	if !strings.Contains(rows[len(rows)-1], last) {
		t.Errorf("bottom row %q, want the newest line %q", rows[len(rows)-1], last)
	}
	for i, row := range rows {
		if strings.TrimSpace(row) == "" {
			t.Errorf("row %d is blank: a row on screen was left unrendered", i)
		}
	}
}

// Scrolled into the middle of the log, with an unfolded trace straddling
// the top of the window, every row on screen is drawn and in order.
func TestLogWindowAcrossAnUnfoldedTrace(t *testing.T) {
	var model tea.Model = modelWithLines(t, 0)
	feed := func(level byte, text string) {
		model, _ = model.Update(linesMsg{fleet.Line{Serial: "a", Level: level, Tag: "T", Text: text}})
	}
	for i := range 40 {
		feed('I', fmt.Sprintf("line %d", i))
	}
	feed('E', "boom")
	for i := range 30 {
		feed('E', fmt.Sprintf("\tat frame%02d", i))
	}
	for i := 40; i < 80; i++ {
		feed('I', fmt.Sprintf("line %d", i))
	}
	m := model.(Model)
	m.logFocus = true
	entries := m.visibleEntries()
	if len(entries) != 81 || !entries[40].IsTrace() {
		t.Fatalf("got %d entries, entry 40 = %+v", len(entries), entries[40].Line)
	}
	entries[40].Expanded = true
	// Rows: lines 0-39, boom at row 40, its frames at rows 41-70, line 40
	// at row 71. Selecting boom scrolls up to it; selecting the line after
	// the trace then scrolls down just far enough, leaving the window's top
	// in the middle of the frames.
	m.logSel = 40
	m = m.refreshLogView()
	m.logSel = 41
	m = m.refreshLogView()
	h := m.vp.Height
	rows := logRows(m)
	if len(rows) != h {
		t.Fatalf("viewport shows %d rows, want %d", len(rows), h)
	}
	first := 71 - h + 1 - 41 // the frame on the window's top row
	for i, row := range rows[:h-1] {
		if want := fmt.Sprintf("at frame%02d", first+i); !strings.Contains(row, want) {
			t.Errorf("row %d = %q, want %q", i, row, want)
		}
	}
	if !strings.Contains(rows[h-1], "line 40") {
		t.Errorf("bottom row = %q, want the selected line 40", rows[h-1])
	}
}

func TestStackFrameWithTabsFitsItsRow(t *testing.T) {
	m := modelWithLines(t, 0)
	entry := &logbuf.Entry{Frames: []string{"at app.Worker.run(Worker.java:42)\t\t[worker]"}, Expanded: true}
	for _, width := range []int{12, 53} {
		row := ansi.Strip(m.renderLogRow(entry, 1, width, false))
		if got := ansi.StringWidth(row); got > width {
			t.Errorf("frame at width %d renders %d cells: %q", width, got, row)
		}
		if !strings.HasPrefix(strings.TrimLeft(row, " "), "at app.") || !strings.HasSuffix(row, "…") {
			t.Errorf("frame at width %d is not shortened with an ellipsis: %q", width, row)
		}
	}
}

func TestStackFrameUsesAvailableColumns(t *testing.T) {
	m := modelWithLines(t, 0)
	const frame = "at Worker.x"
	entry := &logbuf.Entry{Frames: []string{frame}, Expanded: true}
	for _, width := range []int{14, 24} {
		row := ansi.Strip(m.renderLogRow(entry, 1, width, false))
		if got := ansi.StringWidth(row); got > width {
			t.Errorf("frame at width %d renders %d cells: %q", width, got, row)
		}
		if got := strings.TrimLeft(row, " "); got != frame {
			t.Errorf("frame at width %d renders %q, want %q", width, got, frame)
		}
	}
}

func TestJumpToTopOfEmptyLogKeepsFollowingTail(t *testing.T) {
	m := press(modelWithLines(t, 0), "tab")
	m = press(m, "g")
	m = send(m, "a", "first")
	m = send(m, "a", "newest")
	if got := selectedText(m); got != "newest" {
		t.Fatalf("selected %q, want newest", got)
	}
}

func TestFilteredSelectionSurvivesNewlyMatchingTrace(t *testing.T) {
	m := modelWithLines(t, 0)
	feed := func(pid int, level byte, tag, text string) {
		updated, _ := m.Update(linesMsg{fleet.Line{Serial: "a", PID: pid, Level: level, Tag: tag, Text: text}})
		m = updated.(Model)
	}
	feed(1, 'E', "Crash", "exception")
	feed(2, 'I', "App", "match one")
	feed(2, 'I', "App", "match two")
	m.filter = "match"
	m = press(press(m, "tab"), "k")
	if got := selectedText(m); got != "one" {
		t.Fatalf("initial selection = %q, want one", got)
	}

	// A frame from another source folds into the earlier error, making it
	// visible ahead of the selection without evicting anything.
	feed(1, 'E', "Crash", "\tat match.Frame()")
	if entries := m.visibleEntries(); len(entries) != 3 || entries[0].Line.Text != "exception" {
		t.Fatalf("expected the earlier trace to become the first of three matches; got %d matches", len(entries))
	}
	if got := selectedText(m); got != "one" {
		t.Fatalf("selected %q after trace became visible, want one", got)
	}
}

// A 64 KiB line is cut before it is styled, and still fills its row.
func TestLongLineFillsItsRow(t *testing.T) {
	m := modelWithLines(t, 0)
	line := fleet.Line{Serial: "a", Level: 'I', Tag: strings.Repeat("t", 70000), PID: 7, Text: strings.Repeat("x", 64*1024)}
	got := m.renderLine(line, 100)
	if w := lipgloss.Width(got); w != 100 {
		t.Errorf("row is %d cells wide, want 100", w)
	}
	if plain := ansi.Strip(got); !strings.HasPrefix(plain, "a ") || !strings.Contains(plain, "ttt") {
		t.Errorf("row = %q", plain)
	}
}

func TestClipText(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"short", "hello"},
		{"ascii", strings.Repeat("x", 100000)},
		{"wide", strings.Repeat("日本", 50000)},
		{"mixed", strings.Repeat("é日x", 40000)},
	} {
		got := clipText(tc.in, 80)
		if !utf8.ValidString(got) {
			t.Errorf("%s: clipped to invalid UTF-8", tc.name)
		}
		if !strings.HasPrefix(tc.in, got) {
			t.Errorf("%s: not a prefix", tc.name)
		}
		if len(got) > 80*clipBytesPerCell+utf8.UTFMax {
			t.Errorf("%s: kept %d bytes", tc.name, len(got))
		}
		if w := ansi.StringWidth(got); w < min(80, ansi.StringWidth(tc.in)) {
			t.Errorf("%s: clipped to %d cells, short of 80", tc.name, w)
		}
	}
}

// sgr matches the styling escapes the renderer itself writes.
var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Whatever a device logs, its row fits the panel, and the only escape
// sequences that reach the terminal are the renderer's own colours: a line
// must not be able to move the cursor, retitle the window or write the
// clipboard.
func FuzzRenderLine(f *testing.F) {
	for _, seed := range []string{
		"plain",
		"\x1b]52;c;SU5KRUNURUQ=\x07",
		"\x1b]0;title\x07\x1b[2J\x1b[H",
		"\xc2\x9b31m\x9b2J",
		"\x1bP+q544e\x1b\\",
		"\xff\xfe\xed\xa0\x80",
		strings.Repeat("日本", 3000),
		"\ttab\tseparated",
		"e\u0301\u200d\U0001F468\u200d\U0001F469",
	} {
		f.Add("Tag", seed, 80)
		f.Add(seed, "msg", 40)
	}
	f.Fuzz(func(t *testing.T, tag, text string, width int) {
		if width < 1 || width > 300 {
			t.Skip()
		}
		m := modelWithLines(t, 0)
		line := fleet.Line{Serial: "a", Level: 'I', Tag: adb.CleanLine(tag), PID: 1, Text: adb.CleanLine(text)}
		got := m.renderLine(line, width)
		if w := lipgloss.Width(got); w > width {
			t.Fatalf("row is %d cells wide, want at most %d", w, width)
		}
		if rest := sgr.ReplaceAllString(got, ""); strings.ContainsAny(rest, "\x1b\x07\r\n\u009b\u009d") {
			t.Fatalf("row carries a control sequence: %q", rest)
		}
	})
}

func TestScrollSurvivesLogEviction(t *testing.T) {
	m := press(press(modelWithLines(t, maxBufferedLines), "tab"), "k")
	want := selectedText(m)
	m = send(m, "a", "newest")
	if got := selectedText(m); got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}
}
