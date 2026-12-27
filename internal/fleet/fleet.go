// Package fleet tracks every attached device at once and merges their logcat
// output into a single stream. This is the part that makes lazyadb a fleet
// tool rather than another single-device dashboard: tails are started and
// stopped as devices come and go, and every line carries the serial it came
// from so the UI can render a device column.
package fleet

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// Line is one logcat line, tagged with its origin.
type Line struct {
	Serial string
	Level  byte // V, D, I, W, E, F, or 0 when unparsed
	Tag    string
	// PID is the process that logged the line, or 0 when the line carried
	// none. It is the device's PID: the same number on two devices is two
	// unrelated processes.
	PID int
	// Proc is the name of that process when the tail could resolve it: for
	// an app, its package name, or "package:name" for a named process.
	// Unlike PID it means the same thing on every device and survives the
	// app restarting. Empty when unknown.
	Proc string
	Text string
	At   time.Time
	// Stamp is the device's own time for the line, as logcat printed it
	// ("12-14 10:00:00.123", device local time, no year). Only a Dump sets
	// it; a tail's lines carry At, when they arrived.
	Stamp string
}

// firstAttachBacklog is how many retained lines the first tail of a device
// replays, so opening lazyadb isn't an empty screen. Later tails of the same
// serial start at the newest line instead: wireless devices drop and return
// routinely, and replaying the whole ring buffer on every return floods the
// merged view and evicts the other devices' recent lines from the log buffer.
const firstAttachBacklog = 200

// procScanTimeout bounds one process listing. The tail waits on it, so a
// device whose shell stops answering holds its log for this long per attempt;
// the process table spaces failed attempts out.
const procScanTimeout = 3 * time.Second

// Fleet owns one logcat tail per online device.
type Fleet struct {
	client *adb.Client
	lines  chan Line

	mu      sync.Mutex
	devices []adb.Device
	tails   map[string]*tailHandle
	// attached holds every serial that has been tailed this session, so a
	// reattach can be told apart from a first attach.
	attached map[string]bool
	// lastSeen is the last line each serial's most recent tail read, which
	// a reattach's -T 1 may replay.
	lastSeen map[string]string
	dropped  int
}

// tailHandle identifies one running tail, so a tail that ends on its own can
// remove itself from the map without clobbering a newer tail for the same
// serial.
type tailHandle struct {
	cancel context.CancelFunc
}

// New returns a Fleet that buffers up to buffer merged lines.
func New(client *adb.Client, buffer int) *Fleet {
	if buffer <= 0 {
		buffer = 1024
	}
	return &Fleet{
		client:   client,
		lines:    make(chan Line, buffer),
		tails:    make(map[string]*tailHandle),
		attached: make(map[string]bool),
		lastSeen: make(map[string]string),
	}
}

// Lines is the merged stream across every tailed device.
func (f *Fleet) Lines() <-chan Line { return f.lines }

// Devices returns the last known device set.
func (f *Fleet) Devices() []adb.Device {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]adb.Device(nil), f.devices...)
}

// Dropped is the number of lines discarded because the consumer fell behind.
// A busy fleet can out-produce the UI, and dropping is better than blocking
// the tail goroutines.
func (f *Fleet) Dropped() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dropped
}

// Refresh re-enumerates devices, starting tails for ones that appeared and
// cancelling tails for ones that went away. ctx governs the tails it starts,
// so cancelling it shuts the whole fleet down.
func (f *Fleet) Refresh(ctx context.Context) ([]adb.Device, error) {
	found, err := listWithin(ctx, "adb devices", f.client.Devices)
	if err != nil {
		return nil, err
	}

	online := make(map[string]bool, len(found))
	for _, d := range found {
		if d.Online() {
			online[d.Serial] = true
		}
	}

	f.mu.Lock()
	f.devices = found
	for serial, h := range f.tails {
		if !online[serial] {
			h.cancel()
			delete(f.tails, serial)
		}
	}
	for serial := range online {
		if _, tailing := f.tails[serial]; !tailing {
			tailCtx, cancel := context.WithCancel(ctx)
			h := &tailHandle{cancel: cancel}
			f.tails[serial] = h
			go f.tail(tailCtx, h, serial, f.logcatArgs(serial), f.lastSeen[serial])
		}
	}
	f.mu.Unlock()

	return found, nil
}

// listTimeout bounds one device listing or mDNS sweep. Both answer in
// milliseconds from a working adb server, and both are repeated on a timer,
// so one that hangs (a wedged server answers nothing) is killed rather than
// waited on: otherwise its adb process lived as long as the session did.
var listTimeout = 10 * time.Second

// listWithin runs list under listTimeout, naming what timed out when it
// does; the error from a killed adb is only "signal: killed".
func listWithin[T any](ctx context.Context, what string, list func(context.Context) (T, error)) (T, error) {
	listCtx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	found, err := list(listCtx)
	if err != nil && ctx.Err() == nil && errors.Is(listCtx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("%s: no answer in %s", what, listTimeout)
	}
	return found, err
}

// Close stops every running tail.
func (f *Fleet) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for serial, h := range f.tails {
		h.cancel()
		delete(f.tails, serial)
	}
}

// logcatArgs picks where a new tail of serial starts. f.mu must be held.
func (f *Fleet) logcatArgs(serial string) []string {
	if f.attached[serial] {
		return []string{"-T", "1"}
	}
	f.attached[serial] = true
	return []string{"-T", strconv.Itoa(firstAttachBacklog)}
}

// tail streams serial's log into the fleet until ctx ends or logcat does.
// seen is the last line the serial's previous tail read, empty on its first.
func (f *Fleet) tail(ctx context.Context, h *tailHandle, serial string, args []string, seen string) {
	var last string
	// adb's logcat exits when the device drops. If the device is back before
	// the next Refresh notices it was gone, Refresh still sees this tail in
	// the map and would never start another, so a tail that ends for any
	// reason removes itself and the next Refresh reattaches.
	defer func() {
		h.cancel()
		f.mu.Lock()
		if last != "" {
			f.lastSeen[serial] = last
		}
		if f.tails[serial] == h {
			delete(f.tails, serial)
		}
		f.mu.Unlock()
	}()

	stream, err := f.client.Logcat(ctx, serial, args...)
	if err != nil {
		f.emit({Serial: serial, Level: 'E', Tag: "lazyadb", Text: err.Error(), At: time.Now()})
		return
	}
	// Closing is how the tail is torn down, from either side; by then there
	// is nothing useful to do with a close error.
	defer func() { _ = stream.Close() }()

	go func() {
		<-ctx.Done()
		_ = stream.Close()
	}()

	procs := newProcTable(func() (map[int]string, bool) {
		scanCtx, cancel := context.WithTimeout(ctx, procScanTimeout)
		defer cancel()
		found, err := f.client.Processes(scanCtx, serial)
		return found, err == nil
	})
	// A reattach's -T 1 replays the newest line the device holds. When the
	// device logged nothing while its tail was down, a wifi blip or adb
	// restarting, that is the line the last tail ended on, which was shown
	// already; showing it twice reads as the event happening twice, a crash
	// line most of all. A line that differs is one logged in the gap, and
	// is new.
	//
	// The replayed line is not the first thing logcat prints, though: its
	// own "--------- beginning of main" comes ahead of the first line from
	// each buffer. Taken for the replayed line, the divider used up the
	// one comparison and the line behind it was shown again after all. A
	// reattach passes over the dividers until the first line of the log,
	// and no divider is ever the line a tail is remembered to have ended on.
	replay := seen != ""
	_ = stream.Scan(func(raw string) {
		divider := isDivider(raw)
		if replay {
			if divider {
				return
			}
			replay = false
			if raw == seen {
				last = raw
				return
			}
		}
		if !divider {
			last = raw
		}
		line := parseLine(serial, raw)
		procs.stamp(&line)
		f.emit(line)
	})
}

// isDivider reports whether raw is one of logcat's own lines between
// buffers, "--------- beginning of main" or "--------- switch to system",
// rather than a line a process logged. Every logged line starts with its
// level and tag, in the brief format and after the time in the time format,
// so nothing logged can pass for one.
func isDivider(raw string) bool { return strings.HasPrefix(raw, "--------- ") }

func (f *Fleet) emit(line Line) {
	select {
	case f.lines <- line:
	default:
		f.mu.Lock()
		f.dropped++
		f.mu.Unlock()
	}
}

// parseLine understands logcat's "brief" format: "I/Tag( 1234): message".
// logcat pads the PID to five columns, hence the space. Anything that doesn't
// match is kept verbatim rather than dropped.
//
// The tag ends at the PID group, not at the first ": ": a tag may contain
// ": " itself (a Pixel's "pixelstats: MmMetrics( 5176): kernel: ..."), and
// cutting there would lose the PID and file the line under the wrong tag.
func parseLine(serial, raw string) Line {
	line := Line{Serial: serial, Text: raw, At: time.Now()}
	if len(raw) < 2 || raw[1] != '/' {
		return line
	}
	switch raw[0] {
	case 'V', 'D', 'I', 'W', 'E', 'F':
		line.Level = raw[0]
	default:
		return line
	}
	rest := raw[2:]
	head, msg, ok := strings.Cut(rest, ": ")
	if !ok {
		return line
	}
	tag, pid, hasPID := splitPID(head)
	if !hasPID {
		// No PID where the first ": " falls, so it may be inside the tag:
		// the first "(PID): " further on ends it instead.
		for at := len(head) + 2; ; {
			end := strings.Index(rest[at:], "): ")
			if end == -1 {
				break
			}
			end += at
			if t, p, found := splitPID(rest[:end+1]); found {
				tag, pid, msg = t, p, rest[end+3:]
				break
			}
			at = end + 3
		}
	}
	line.Tag = strings.TrimSpace(tag)
	line.PID = pid
	line.Text = msg
	return line
}

// splitPID splits a brief-format head, "Tag( 1234)", into its tag and PID.
// The PID group is the last parenthesised part, so a tag that itself
// contains "(" still splits correctly. The boolean distinguishes an explicit
// PID of 0 from a missing or invalid PID group.
func splitPID(head string) (tag string, pid int, found bool) {
	open := strings.LastIndexByte(head, '(')
	if open == -1 {
		return head, 0, false
	}
	digits, ok := strings.CutSuffix(head[open+1:], ")")
	if !ok {
		return head, 0, false
	}
	if n, err := strconv.ParseUint(strings.TrimSpace(digits), 10, strconv.IntSize-1); err == nil {
		return head[:open], int(n), true
	}
	return head[:open], 0, false
}
