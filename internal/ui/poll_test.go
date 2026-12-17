package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// While a device listing is still running, the poll timer does not start
// another: a hung adb used to gain one more waiting adb process per poll
// interval for the rest of the session.
func TestPollSkipsWhileAListingRuns(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m.interval = time.Millisecond

	answered := m.polls.start(&m.polls.listing) // a listing still running
	next, cmd := m.Update(tickMsg(time.Now()))
	m = next.(Model)
	if _, batch := cmd().(tea.BatchMsg); batch {
		t.Fatal("a tick started another listing while one was running")
	}

	// Once it answers, the next tick lists again.
	answered()
	_, cmd = m.Update(tickMsg(time.Now()))
	if _, batch := cmd().(tea.BatchMsg); !batch {
		t.Fatal("a tick after the listing answered did not list again")
	}
}

// The same holds for the pairing panel's mDNS sweeps.
func TestDiscoverTickSkipsWhileASweepRuns(t *testing.T) {
	t.Parallel()
	m := modelWithLines(t, 0)
	m.pairPanel = true

	answered := m.polls.start(&m.polls.sweeping)
	_, cmd := m.Update(discoverTickMsg{seq: m.discoverSeq})
	if cmd == nil {
		t.Fatal("the sweep timer stopped")
	}
	// The timer alone blocks for discoverInterval; runQuick gives up on it.
	if _, batch := runQuick(cmd).(tea.BatchMsg); batch {
		t.Fatal("a tick started another sweep while one was running")
	}

	answered()
	_, cmd = m.Update(discoverTickMsg{seq: m.discoverSeq})
	if _, batch := runQuick(cmd).(tea.BatchMsg); !batch {
		t.Fatal("a tick after the sweep answered did not sweep again")
	}
}

// runQuick runs cmd unless it is a timer that would block the test, in
// which case it reports nil.
func runQuick(cmd tea.Cmd) tea.Msg {
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		return msg
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}
