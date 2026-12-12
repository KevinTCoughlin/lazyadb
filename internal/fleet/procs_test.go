package fleet

import (
	"testing"
	"time"
)

// fakeDevice stands in for `ps` on one device and counts how often it ran.
// It is also the clock: a scan takes `takes` of it.
type fakeDevice struct {
	procs map[int]string
	down  bool
	scans int
	clock time.Time
	takes time.Duration
}

func (d *fakeDevice) table() *procTable {
	d.clock = time.Unix(1_800_000_000, 0)
	p := newProcTable(d.scan)
	p.now = func() time.Time { return d.clock }
	return p
}

func (d *fakeDevice) scan() (map[int]string, bool) {
	d.scans++
	d.clock = d.clock.Add(d.takes)
	if d.down {
		return nil, false
	}
	out := make(map[int]string, len(d.procs))
	for pid, name := range d.procs {
		out[pid] = name
	}
	return out, true
}

// stamped feeds one raw line through the table at time now. A time earlier
// than the fake clock (a scan moved it on) leaves the clock where it is.
func (d *fakeDevice) stamped(p *procTable, now time.Time, raw string) Line {
	if now.After(d.clock) {
		d.clock = now
	}
	line := parseLine("a", raw)
	p.stamp(&line)
	return line
}

func TestParseStartProc(t *testing.T) {
	tests := []struct {
		text string
		pid  int
		name string
		ok   bool
	}{
		{"Start proc 30505:com.android.providers.calendar/u0a110 for content provider {com.android.providers.calendar/.CalendarProvider2}", 30505, "com.android.providers.calendar", true},
		{"Start proc 30954:com.example.app:remote/u0a211 for broadcast {com.example.app/.Receiver}", 30954, "com.example.app:remote", true},
		{"Start proc com.example.app for activity com.example.app/.Main: pid=3121 uid=10057 gids={50057, 3003}", 3121, "com.example.app", true},
		{"Start proc com.example.app for service com.example.app/.Sync: pid=3121 uid=10057 gids={50057, 9997} abi=arm64-v8a", 3121, "com.example.app", true},
		{"Start proc 0:com.example.app/u0a1 for activity", 0, "com.example.app", false},
		{"Process com.example.app (pid 3121) has died: fg  TOP", 0, "", false},
		{"Start proc", 0, "", false},
	}
	for _, tt := range tests {
		pid, name, ok := parseStartProc(tt.text)
		if pid != tt.pid || name != tt.name || ok != tt.ok {
			t.Errorf("parseStartProc(%q) = %d, %q, %v; want %d, %q, %v", tt.text, pid, name, ok, tt.pid, tt.name, tt.ok)
		}
	}
}

func TestUnknownPIDIsResolvedByOneScan(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{3121: "com.example.app", 914: "system_server"}}
	p := dev.table()
	now := dev.clock

	if got := dev.stamped(p, now, "D/App( 3121): hello").Proc; got != "com.example.app" {
		t.Errorf("first line proc = %q, want com.example.app", got)
	}
	// The same scan named every other running process too.
	if got := dev.stamped(p, now, "I/ActivityManager(  914): Displayed").Proc; got != "system_server" {
		t.Errorf("second line proc = %q, want system_server", got)
	}
	if dev.scans != 1 {
		t.Errorf("scans = %d, want 1", dev.scans)
	}
}

func TestRestartIsFollowedFromTheStartProcLine(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{3121: "com.example.app", 914: "system_server"}}
	p := dev.table()
	now := dev.clock
	dev.stamped(p, now, "D/App( 3121): before the crash")

	// The app dies and ActivityManager starts it again under a new PID. No
	// scan is allowed this soon after the last one, and none is needed.
	now = now.Add(100 * time.Millisecond)
	dev.stamped(p, now, "I/ActivityManager(  914): Start proc 4500:com.example.app/u0a57 for activity {com.example.app/.Main}")
	if got := dev.stamped(p, now, "D/App( 4500): after the restart").Proc; got != "com.example.app" {
		t.Errorf("restarted process proc = %q, want com.example.app", got)
	}
	// A late line from the dead process is still its own.
	if got := dev.stamped(p, now, "E/AndroidRuntime( 3121): FATAL EXCEPTION: main").Proc; got != "com.example.app" {
		t.Errorf("dead process proc = %q, want com.example.app", got)
	}
	if dev.scans != 1 {
		t.Errorf("scans = %d, want 1", dev.scans)
	}
}

func TestStartProcRenamesAReusedPID(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{3121: "com.example.old", 914: "system_server"}}
	p := dev.table()
	now := dev.clock
	dev.stamped(p, now, "D/Old( 3121): hello")

	dev.stamped(p, now, "I/ActivityManager(  914): Start proc 3121:com.example.new/u0a58 for service {com.example.new/.Sync}")
	if got := dev.stamped(p, now, "D/New( 3121): hello").Proc; got != "com.example.new" {
		t.Errorf("proc = %q, want com.example.new", got)
	}
}

func TestScansAreRateLimited(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}}
	p := dev.table()
	now := dev.clock
	dev.stamped(p, now, "D/A(   10): one")

	// A new process appears with no start line. Inside the window its lines
	// go out unnamed and do not cost a scan each.
	dev.procs[20] = "b"
	for range 5 {
		if got := dev.stamped(p, now.Add(scanInterval/2), "D/B(   20): early").Proc; got != "" {
			t.Errorf("proc inside the window = %q, want none", got)
		}
	}
	if dev.scans != 1 {
		t.Errorf("scans inside the window = %d, want 1", dev.scans)
	}
	if got := dev.stamped(p, now.Add(scanInterval), "D/B(   20): later").Proc; got != "b" {
		t.Errorf("proc after the window = %q, want b", got)
	}
	if dev.scans != 2 {
		t.Errorf("scans = %d, want 2", dev.scans)
	}
}

func TestPIDThatPsDoesNotListIsLeftAloneForAWhile(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}}
	p := dev.table()
	now := dev.clock

	// PID 99 logged and exited before anything could name it.
	for i := range 4 {
		at := now.Add(time.Duration(i) * scanInterval)
		if got := dev.stamped(p, at, "D/Gone(   99): bye").Proc; got != "" {
			t.Errorf("proc = %q, want none", got)
		}
	}
	if dev.scans != 1 {
		t.Errorf("scans while marked gone = %d, want 1", dev.scans)
	}

	// The PID is handed to a new process later; once the mark expires it is
	// looked up again.
	dev.procs[99] = "c"
	if got := dev.stamped(p, now.Add(goneFor), "D/C(   99): hi").Proc; got != "c" {
		t.Errorf("proc after the mark expired = %q, want c", got)
	}
}

func TestFailedScanIsRetriedNotRemembered(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}, down: true}
	p := dev.table()
	now := dev.clock
	if got := dev.stamped(p, now, "D/A(   10): one").Proc; got != "" {
		t.Errorf("proc with the device down = %q, want none", got)
	}

	// A failed scan says nothing about PID 10, so it is not marked gone.
	dev.down = false
	if got := dev.stamped(p, now.Add(scanInterval), "D/A(   10): two").Proc; got != "a" {
		t.Errorf("proc once the device answers = %q, want a", got)
	}
}

func TestLineWithoutAPIDNeverScans(t *testing.T) {
	dev := &fakeDevice{}
	p := dev.table()
	dev.stamped(p, dev.clock, "--------- beginning of main")
	if dev.scans != 0 {
		t.Errorf("scans = %d, want 0", dev.scans)
	}
}

func TestHungShellBacksOffInsteadOfStallingTheLog(t *testing.T) {
	// Every scan runs into its timeout, which is longer than scanInterval.
	dev := &fakeDevice{down: true, takes: procScanTimeout}
	p := dev.table()
	start := dev.clock

	// A chatty device: an unknown PID logs every 100ms for a minute. Each
	// scan holds the log for its whole timeout, so they must stay rare.
	for at := start; at.Before(start.Add(time.Minute)); at = at.Add(100 * time.Millisecond) {
		dev.stamped(p, at, "D/A(   10): line")
	}
	// Waits of 2s, 4s, 8s, 16s after each 3s scan fill the minute by the
	// fifth scan; a table that retried on every line would run twenty.
	if dev.scans > 5 {
		t.Errorf("scans in a minute against a hung shell = %d, want at most 5", dev.scans)
	}

	// The shell comes back: the next allowed scan succeeds and the wait
	// drops back to scanInterval.
	dev.down, dev.takes = false, 0
	dev.procs = map[int]string{10: "a"}
	at := dev.clock.Add(maxScanBackoff)
	if got := dev.stamped(p, at, "D/A(   10): line").Proc; got != "a" {
		t.Errorf("proc once the shell answers = %q, want a", got)
	}
	dev.procs[20] = "b"
	if got := dev.stamped(p, at.Add(scanInterval), "D/B(   20): line").Proc; got != "b" {
		t.Errorf("proc one interval after a good scan = %q, want b", got)
	}
}

func TestSlowScanDoesNotUseUpItsOwnInterval(t *testing.T) {
	// The scan works but takes longer than scanInterval.
	dev := &fakeDevice{procs: map[int]string{10: "a"}, takes: scanInterval + time.Second}
	p := dev.table()
	dev.stamped(p, dev.clock, "D/A(   10): one")

	// The line queued behind that scan is from a PID it did not list. It
	// must not start another scan the moment the first one returns.
	dev.procs[20] = "b"
	dev.stamped(p, dev.clock, "D/B(   20): queued behind the scan")
	if dev.scans != 1 {
		t.Errorf("scans = %d, want 1", dev.scans)
	}
}

func TestScanDoesNotReplaceARealNameWithAZygotePlaceholder(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{914: "system_server", 700: "zygote64"}}
	p := dev.table()
	now := dev.clock
	dev.stamped(p, now, "I/ActivityManager(  914): Displayed")

	// The app is relaunched. ps still shows the fork under the zygote's
	// name when an unrelated new PID asks for a scan.
	now = now.Add(scanInterval)
	dev.stamped(p, now, "I/ActivityManager(  914): Start proc 4500:com.example.app/u0a57 for activity {com.example.app/.Main}")
	dev.procs[4500] = "zygote64"
	dev.procs[5000] = "logd"
	dev.stamped(p, now, "I/logd( 5000): hello")
	if dev.scans != 2 {
		t.Fatalf("scans = %d, want 2", dev.scans)
	}
	if got := dev.stamped(p, now, "D/App( 4500): after the restart").Proc; got != "com.example.app" {
		t.Errorf("relaunched app proc = %q, want com.example.app", got)
	}
	// The zygote itself keeps its name: it had no other.
	if got := dev.stamped(p, now, "D/Zygote(  700): forked").Proc; got != "zygote64" {
		t.Errorf("zygote proc = %q, want zygote64", got)
	}
}

func TestStartProcReplacesAPlaceholderLearnedFirst(t *testing.T) {
	// The fork logs before ActivityManager has announced it.
	dev := &fakeDevice{procs: map[int]string{914: "system_server", 4500: "<pre-initialized>"}}
	p := dev.table()
	now := dev.clock
	if got := dev.stamped(p, now, "D/App( 4500): early").Proc; got != "<pre-initialized>" {
		t.Errorf("proc before the start line = %q, want the placeholder", got)
	}
	dev.stamped(p, now, "I/ActivityManager(  914): Start proc 4500:com.example.app/u0a57 for activity {com.example.app/.Main}")
	if got := dev.stamped(p, now, "D/App( 4500): later").Proc; got != "com.example.app" {
		t.Errorf("proc after the start line = %q, want com.example.app", got)
	}
}
