package fleet

import (
	"regexp"
	"strconv"
	"time"
)

// A logcat line names its process only by PID, and a PID means nothing to
// someone who wants "my app, on every phone": it differs per device and
// changes each time the app restarts. So each tail keeps a PID-to-name table
// for its device and stamps every line with the process name as it arrives.
// Stamping on arrival, rather than resolving when a filter is typed, is what
// keeps lines from a process that has since died (the crash you are looking
// for) attributed to it.
//
// The table learns names two ways:
//
//   - ActivityManager logs "Start proc PID:name/uid" whenever it starts an
//     app process. That line is already in the stream, costs nothing, and
//     arrives before the new process can log much, so a restarted app is
//     picked up under its new PID with no polling.
//   - A line from a PID the table has not seen runs `ps` on the device, which
//     covers everything already running when the tail attached and anything
//     whose start line was missed.
//
// The scan runs on the tail goroutine, so the line that prompted it is held
// until its name is known and lines stay in order. That is roughly a quarter
// of a second of back-pressure on adb's pipe, and scanInterval bounds how
// often it can happen.
//
// A dead process keeps its name: its last lines can still be in the pipe.
// The cost is that a PID reused by a process ActivityManager did not start
// (a native daemon, a shell command) keeps the old name until the next scan
// lists it. PIDs are handed out in sequence, so that takes a full wrap.

const (
	// scanInterval is the least time between two ps runs on one device. A
	// line from an unknown PID inside that window goes out unnamed.
	scanInterval = 2 * time.Second
	// goneFor is how long a PID that ps did not list is left alone. Without
	// it, a process that logged and exited (or a line whose PID was never a
	// process) would ask for a scan on every one of its lines.
	goneFor = 30 * time.Second
)

var (
	// "Start proc 3121:com.example.app/u0a57 for activity ..." (Android 5+).
	startProc = regexp.MustCompile(`^Start proc (\d+):([^/\s]+)/`)
	// "Start proc com.example.app for activity ...: pid=3121 uid=10057 ..."
	// (Android 4.x).
	startProcLegacy = regexp.MustCompile(`^Start proc (\S+) for .*: pid=(\d+)\b`)
)

// procTable is one device's PID-to-process-name table. It belongs to that
// device's tail goroutine and is not safe for concurrent use.
type procTable struct {
	// scan lists the device's processes. It reports false when it could not
	// (the device dropped, the shell timed out).
	scan  func() (map[int]string, bool)
	names map[int]string
	// gone holds PIDs the last scan did not list, until the time they may
	// be looked up again.
	gone     map[int]time.Time
	lastScan time.Time
}

func newProcTable(scan func() (map[int]string, bool)) *procTable {
	return &procTable{scan: scan, names: make(map[int]string), gone: make(map[int]time.Time)}
}

// stamp sets line.Proc, learning from the line first when it announces a new
// process.
func (p *procTable) stamp(line *Line, now time.Time) {
	if line.Tag == "ActivityManager" {
		if pid, name, ok := parseStartProc(line.Text); ok {
			p.names[pid] = name
			delete(p.gone, pid)
		}
	}
	if line.PID <= 0 {
		return
	}
	if name, ok := p.names[line.PID]; ok {
		line.Proc = name
		return
	}
	if until, ok := p.gone[line.PID]; ok && now.Before(until) {
		return
	}
	if !p.lastScan.IsZero() && now.Sub(p.lastScan) < scanInterval {
		return
	}
	p.lastScan = now
	found, ok := p.scan()
	if !ok {
		return
	}
	// Merge rather than replace: see the note on dead processes above. A
	// scan does overwrite, so a reused PID is corrected here.
	for pid, name := range found {
		p.names[pid] = name
		delete(p.gone, pid)
	}
	for pid, until := range p.gone {
		if !now.Before(until) {
			delete(p.gone, pid)
		}
	}
	if name, ok := p.names[line.PID]; ok {
		line.Proc = name
		return
	}
	p.gone[line.PID] = now.Add(goneFor)
}

func parseStartProc(text string) (pid int, name string, ok bool) {
	if m := startProc.FindStringSubmatch(text); m != nil {
		pid, err := strconv.Atoi(m[1])
		return pid, m[2], err == nil && pid > 0
	}
	if m := startProcLegacy.FindStringSubmatch(text); m != nil {
		pid, err := strconv.Atoi(m[2])
		return pid, m[1], err == nil && pid > 0
	}
	return 0, "", false
}
