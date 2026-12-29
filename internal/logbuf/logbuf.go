// Package logbuf holds the merged fleet log and the logic that makes it
// readable.
//
// Merging is what creates the hard problem. A Java stack trace is many
// consecutive logcat lines, and interleaving two devices' output shreds both
// of them: you get a frame from one phone, a frame from the other, and
// neither trace can be followed. So the buffer groups each trace back onto
// the line that started it, per device, and the UI can then show it as one
// collapsible entry regardless of what else was arriving at the time.
package logbuf

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/cases"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// Entry is one logical log record: a primary line plus any continuation
// lines (stack frames) that belong to it.
type Entry struct {
	Line fleet.Line
	// Frames are the continuation lines, with their original leading
	// whitespace trimmed.
	Frames []string
	// Expanded is view state, owned by the UI. It lives here so a trace stays
	// open as new lines arrive underneath it.
	Expanded bool
}

// IsTrace reports whether this entry carries a folded stack trace.
func (e *Entry) IsTrace() bool { return len(e.Frames) > 0 }

// maxFrames caps the continuation lines one entry holds. The ring is
// bounded in entries, so without it a device logging indented "at" lines
// under one tag, without end, grew a single entry until memory ran out. A
// frame past the cap starts a new entry, which the ring then bounds; the
// deepest real traces (a StackOverflowError) are around this long.
const maxFrames = 1024

// Buffer is a bounded ring of entries.
type Buffer struct {
	entries []*Entry
	max     int
	// last is the most recent entry per process, so a continuation can find
	// the line it belongs to even when other devices, or other processes on
	// its own device, logged in between.
	last map[source]*Entry
	// muted devices have their lines dropped on arrival. Dropped, not held
	// back: muting means "I don't care about this right now", and revealing a
	// backlog on unmute would flood the view and need its own eviction rules.
	muted map[string]bool
}

// source is what a trace belongs to: one process on one device. A trace's
// lines all come from the process that threw, so that is where a frame
// looks for its line. Keyed by device alone, a line from any other process
// on the device ended the trace above it and its remaining frames became
// loose entries, and two processes logging traces under one tag (every
// app's printStackTrace goes to System.err) had their frames folded into
// each other's, where a pid: or pkg: filter then showed them as the wrong
// app's. Lines that carry no PID share source{serial, 0}.
type source struct {
	serial string
	pid    int
}

func sourceOf(line fleet.Line) source { return {line.Serial, line.PID} }

// Skip marks a line as dropped without changing stored entries. Later frames
// from that process must not fold into an entry from before the gap.
func (b *Buffer) Skip(line fleet.Line) {
	delete(b.last, sourceOf(line))
}

// New returns a Buffer holding at most max entries.
func New(max int) *Buffer {
	if max <= 0 {
		max = 1000
	}
	return &Buffer{max: max, last: make(map[source]*Entry), muted: make(map[string]bool)}
}

// SetMuted mutes or unmutes one device. The device's tail keeps running; the
// buffer just stops accepting its lines.
func (b *Buffer) SetMuted(serial string, muted bool) {
	if !muted {
		delete(b.muted, serial)
		return
	}
	b.muted[serial] = true
	// Whatever the device logs after unmuting must not be folded onto an
	// entry from before the mute: the frames in between were dropped, so
	// they would join two unrelated records.
	for src := range b.last {
		if src.serial == serial {
			delete(b.last, src)
		}
	}
}

// Muted reports whether a device's lines are being dropped.
func (b *Buffer) Muted(serial string) bool { return b.muted[serial] }

// Len is the number of entries held.
func (b *Buffer) Len() int { return len(b.entries) }

// Clear drops every entry. Mutes are a view preference, not content, and
// survive it.
func (b *Buffer) Clear() {
	b.entries = nil
	b.last = make(map[source]*Entry)
}

// Append adds a line, folding it into the preceding entry when it is a
// continuation of that device's trace.
func (b *Buffer) Append(line fleet.Line) {
	if b.muted[line.Serial] {
		return
	}
	src := sourceOf(line)
	if prev, ok := b.last[src]; ok && len(prev.Frames) < maxFrames && isContinuation(prev, line) {
		prev.Frames = append(prev.Frames, strings.TrimSpace(line.Text))
		return
	}

	entry := &Entry{Line: line}
	b.entries = append(b.entries, entry)
	b.last[src] = entry

	if len(b.entries) > b.max {
		n := len(b.entries) - b.max
		dropped := b.entries[:n]
		// Evicted entries must not stay reachable as continuation targets,
		// or a late frame would attach to an entry no longer in the buffer.
		for _, old := range dropped {
			if src := sourceOf(old.Line); b.last[src] == old {
				delete(b.last, src)
			}
		}
		// Compact in place and clear the vacated tail so dropped entries
		// are eligible for GC immediately and cap does not shrink.
		copy(b.entries, b.entries[n:])
		clear(b.entries[b.max:])
		b.entries = b.entries[:b.max]
	}
}

// isContinuation decides whether line extends prev. Append already matched
// the device and PID. The tag and level must also match, so a frame-shaped
// message from a different log level doesn't inherit the trace's level.
func isContinuation(prev *Entry, line fleet.Line) bool {
	if prev.Line.Tag != line.Tag || prev.Line.Level != line.Level {
		return false
	}
	if !looksLikeFrame(line.Text) {
		// Java prints a chained cause at the left margin, unlike the frames
		// around it, so it is only recognisable by following a trace that
		// is already accumulating frames.
		return prev.IsTrace() && strings.HasPrefix(line.Text, "Caused by:")
	}
	// Only attach to something that could plausibly have thrown: a warning
	// or worse, or an entry already accumulating frames.
	return prev.IsTrace() || isThrowable(prev.Line.Level)
}

func looksLikeFrame(text string) bool {
	// Frames are indented in logcat; an unindented line is a new record.
	if text == "" || (text[0] != ' ' && text[0] != '\t') {
		return false
	}
	trimmed := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(trimmed, "at "):
		return true
	case strings.HasPrefix(trimmed, "Caused by:"):
		return true
	case strings.HasPrefix(trimmed, "Suppressed:"):
		return true
	case strings.HasPrefix(trimmed, "... ") && strings.HasSuffix(trimmed, " more"):
		return true
	}
	return false
}

func isThrowable(level byte) bool { return level == 'W' || level == 'E' || level == 'F' }

// levelRank orders severities for filtering. Lines we could not parse a level
// from rank lowest, so raising the minimum level hides them along with the
// verbose chatter they sit among.
func levelRank(level byte) int {
	switch level {
	case 'V':
		return 1
	case 'D':
		return 2
	case 'I':
		return 3
	case 'W':
		return 4
	case 'E':
		return 5
	case 'F':
		return 6
	}
	return 0
}

// Filter narrows the view.
type Filter struct {
	// Serial limits to one device; empty means the whole fleet.
	Serial string
	// Text is a case-insensitive substring matched against the message, the
	// tag, and any folded frames.
	Text string
	// MinLevel hides anything less severe. Zero keeps everything.
	MinLevel byte
	// PIDs limits to lines logged by any of these processes. A PID is only
	// meaningful per device, so across the whole fleet this can also match
	// unrelated processes elsewhere.
	PIDs []int
	// Pkgs limits to lines logged by any of these packages' processes, on
	// every device at once: see matchPkg. A line the tail could not name a
	// process for matches none of them.
	//
	// PIDs and Pkgs both pick processes, and a line passes when either one
	// picks its process. Both empty keeps every process.
	Pkgs []string
}

// ParseQuery splits what was typed at the filter prompt into the text
// substring and the process tokens, "pid:N" and "pkg:NAME". Either may
// repeat (an app with a ":remote" process has two PIDs; two apps talking to
// each other are two packages). A token with nothing usable after the colon,
// such as "pid:abc" or "pkg:", is kept as ordinary text. When process tokens
// are present the remaining words are rejoined with single spaces.
func ParseQuery(query string) Filter {
	var f Filter
	var words []string
	for _, word := range strings.Fields(query) {
		lower := strings.ToLower(word)
		if rest, ok := strings.CutPrefix(lower, "pid:"); ok {
			if pid, err := strconv.Atoi(rest); err == nil && pid > 0 {
				f.PIDs = append(f.PIDs, pid)
				continue
			}
		}
		// The lowered form is kept: matching ignores case, as the text
		// filter does.
		if rest, ok := strings.CutPrefix(lower, "pkg:"); ok && rest != "" {
			f.Pkgs = append(f.Pkgs, rest)
			continue
		}
		words = append(words, word)
	}
	if len(f.PIDs) == 0 && len(f.Pkgs) == 0 {
		f.Text = strings.TrimSpace(query)
		return f
	}
	f.Text = strings.Join(words, " ")
	return f
}

// matchPkg reports whether the process named proc belongs to the package a
// "pkg:" token named. pattern must already be lower case.
//
// A package's processes are the one named after it and any the manifest
// names relative to it, "package:name". A manifest can also give a process
// an unrelated global name, and a debug or flavoured build usually changes
// the package name itself; a trailing "*" turns the pattern into a prefix
// for those ("com.example.app*" also matches "com.example.app.debug").
func matchPkg(pattern, proc string) bool {
	if proc == "" {
		return false
	}
	proc = strings.ToLower(proc)
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(proc, prefix)
	}
	return proc == pattern || strings.HasPrefix(proc, pattern+":")
}

// matchesProcess applies the PIDs and Pkgs selectors.
func (f Filter) matchesProcess(line fleet.Line) bool {
	if len(f.PIDs) == 0 && len(f.Pkgs) == 0 {
		return true
	}
	if slices.Contains(f.PIDs, line.PID) {
		return true
	}
	return slices.ContainsFunc(f.Pkgs, func(pattern string) bool {
		return matchPkg(pattern, line.Proc)
	})
}

// Case folding unifies variants such as Greek σ and ς that lowercasing leaves distinct.
var textFold = cases.Fold()

// Matches reports whether an entry survives the filter.
func (f Filter) Matches(e *Entry) bool {
	if f.Serial != "" && e.Line.Serial != f.Serial {
		return false
	}
	if f.MinLevel != 0 && levelRank(e.Line.Level) < levelRank(f.MinLevel) {
		return false
	}
	if !f.matchesProcess(e.Line) {
		return false
	}
	if f.Text == "" {
		return true
	}

	needle := textFold.String(f.Text)
	if strings.Contains(textFold.String(e.Line.Text), needle) ||
		strings.Contains(textFold.String(e.Line.Tag), needle) {
		return true
	}
	// A trace must stay findable by anything inside it — searching for a
	// class name that only appears three frames down is the common case.
	for _, frame := range e.Frames {
		if strings.Contains(textFold.String(frame), needle) {
			return true
		}
	}
	return false
}

// View returns the entries passing f, oldest first.
func (b *Buffer) View(f Filter) []*Entry {
	out := make([]*Entry, 0, len(b.entries))
	for _, e := range b.entries {
		if f.Matches(e) {
			out = append(out, e)
		}
	}
	return out
}
