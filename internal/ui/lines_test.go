package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// One wait takes every line already queued, in order, so a burst is drawn
// once instead of once per line. Drawing per line held the log to about 25
// lines a second once its buffer was full, and the fleet dropped the rest.
func TestWaitForLineTakesTheQueuedBurst(t *testing.T) {
	t.Parallel()
	ch := make(chan fleet.Line, 2*maxLineBatch)
	for i := range maxLineBatch + 3 {
		ch <- fleet.Line{Serial: "a", Text: fmt.Sprint(i)}
	}

	first, ok := waitForLine(ch)().(linesMsg)
	if !ok || len(first) != maxLineBatch {
		t.Fatalf("first wait took %d lines, want %d", len(first), maxLineBatch)
	}
	second := waitForLine(ch)().(linesMsg)
	if len(second) != 3 {
		t.Fatalf("second wait took %d lines, want 3", len(second))
	}
	for i, line := range append(first, second...) {
		if line.Text != fmt.Sprint(i) {
			t.Fatalf("line %d is %q: out of order", i, line.Text)
		}
	}

	// A channel closed part-way through a burst still hands over what was
	// queued; the wait after that ends the stream.
	ch <- fleet.Line{Serial: "a", Text: "last"}
	close(ch)
	if got := waitForLine(ch)().(linesMsg); len(got) != 1 || got[0].Text != "last" {
		t.Fatalf("before close: %v", got)
	}
	if msg := waitForLine(ch)(); msg != nil {
		t.Fatalf("after close: %v", msg)
	}
}

// Every line of a batch reaches the log, from every device, and the screen
// shows the newest of them.
func TestLinesMsgAppendsTheWholeBatch(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m = update(m, devices("a", "b"))
	var batch linesMsg
	for i := range 200 {
		batch = append(batch, fleet.Line{Serial: []string{"a", "b"}[i%2], Level: 'I', Tag: "T", Text: fmt.Sprintf("burst %d", i)})
	}
	next, _ := m.Update(batch)
	m = next.(Model)
	if m.logs.Len() != 200 {
		t.Fatalf("log holds %d entries, want 200", m.logs.Len())
	}
	if !logShows(m, "burst 199") {
		t.Errorf("log does not show the newest line:\n%s", strings.Join(logRows(m), "\n"))
	}

	// Paused, a batch is dropped whole, as single lines were.
	m = press(m, " ")
	next, _ = m.Update(linesMsg{{Serial: "a", Text: "while paused"}})
	if m = next.(Model); m.logs.Len() != 200 {
		t.Errorf("paused log took a batch: %d entries", m.logs.Len())
	}
}
