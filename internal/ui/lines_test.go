package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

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

func TestPausedLinesBreakTraceOnlyForAffectedProcess(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	next, _ := m.Update(linesMsg{
		{Serial: "a", PID: 1, Level: 'E', Tag: "App", Text: "first exception"},
		{Serial: "a", PID: 2, Level: 'E', Tag: "App", Text: "uninterrupted exception"},
	})
	m = press(next.(Model), " ")
	next, _ = m.Update(linesMsg{{Serial: "a", PID: 1, Level: 'E', Tag: "App", Text: "second exception"}})
	m = press(next.(Model), " ")
	next, _ = m.Update(linesMsg{
		{Serial: "a", PID: 1, Level: 'E', Tag: "App", Text: "\tat Second.run()"},
		{Serial: "a", PID: 2, Level: 'E', Tag: "App", Text: "\tat Uninterrupted.run()"},
	})
	m = next.(Model)

	entries := m.visibleEntries()
	if len(entries) < 2 {
		t.Fatalf("got %d entries; pause should keep the original entries", len(entries))
	}
	if frames := entries[0].Frames; len(frames) != 0 {
		t.Errorf("pre-pause exception gained frames from a different exception: %q", frames)
	}
	if frames := entries[1].Frames; len(frames) != 1 || frames[0] != "at Uninterrupted.run()" {
		t.Errorf("uninterrupted exception has frames %q, want [at Uninterrupted.run()]", frames)
	}
	if len(entries) != 3 || entries[2].Line.Text != "\tat Second.run()" {
		t.Errorf("the first frame after the gap should start its own entry; got %d entries", len(entries))
	}
}

// Lines that trickle in within a frame of each other are drawn together, so
// a steady stream costs a redraw per frame, not one per line or two.
func TestWaitForLineGathersAFrame(t *testing.T) {
	t.Parallel()
	ch := make(chan fleet.Line, 16)
	go func() {
		for i := range 5 {
			ch <- fleet.Line{Serial: "a", Text: fmt.Sprint(i)}
			time.Sleep(lineBatchWindow / 10)
		}
	}()
	got := waitForLine(ch)().(linesMsg)
	if len(got) < 3 {
		t.Errorf("a wait took %d of 5 lines arriving within one frame", len(got))
	}

	// A lone line is not held much past the window.
	lone := make(chan fleet.Line, 1)
	lone <- fleet.Line{Serial: "a", Text: "alone"}
	start := time.Now()
	if got := waitForLine(lone)().(linesMsg); len(got) != 1 {
		t.Errorf("lone wait took %d lines", len(got))
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a lone line waited %v", took)
	}
}
