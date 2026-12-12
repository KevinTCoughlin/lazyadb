package fleet

import (
	"testing"
	"time"
)

// fakeDevice stands in for `ps` on one device and counts how often it ran.
type fakeDevice struct {
	procs map[int]string
	down  bool
	scans int
}

func (d *fakeDevice) scan() (map[int]string, bool) {
	d.scans++
	if d.down {
		return nil, false
	}
	out := make(map[int]string, len(d.procs))
	for pid, name := range d.procs {
		out[pid] = name
	}
	return out, true
}

func stamped(p *procTable, now time.Time, raw string) Line {
	line := parseLine("a", raw)
	p.stamp(&line, now)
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
	p := newProcTable(dev.scan)
	now := time.Now()

	if got := stamped(p, now, "D/App( 3121): hello").Proc; got != "com.example.app" {
		t.Errorf("first line proc = %q, want com.example.app", got)
	}
	// The same scan named every other running process too.
	if got := stamped(p, now, "I/ActivityManager(  914): Displayed").Proc; got != "system_server" {
		t.Errorf("second line proc = %q, want system_server", got)
	}
	if dev.scans != 1 {
		t.Errorf("scans = %d, want 1", dev.scans)
	}
}

func TestRestartIsFollowedFromTheStartProcLine(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{3121: "com.example.app", 914: "system_server"}}
	p := newProcTable(dev.scan)
	now := time.Now()
	stamped(p, now, "D/App( 3121): before the crash")

	// The app dies and ActivityManager starts it again under a new PID. No
	// scan is allowed this soon after the last one, and none is needed.
	now = now.Add(100 * time.Millisecond)
	stamped(p, now, "I/ActivityManager(  914): Start proc 4500:com.example.app/u0a57 for activity {com.example.app/.Main}")
	if got := stamped(p, now, "D/App( 4500): after the restart").Proc; got != "com.example.app" {
		t.Errorf("restarted process proc = %q, want com.example.app", got)
	}
	// A late line from the dead process is still its own.
	if got := stamped(p, now, "E/AndroidRuntime( 3121): FATAL EXCEPTION: main").Proc; got != "com.example.app" {
		t.Errorf("dead process proc = %q, want com.example.app", got)
	}
	if dev.scans != 1 {
		t.Errorf("scans = %d, want 1", dev.scans)
	}
}

func TestStartProcRenamesAReusedPID(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{3121: "com.example.old", 914: "system_server"}}
	p := newProcTable(dev.scan)
	now := time.Now()
	stamped(p, now, "D/Old( 3121): hello")

	stamped(p, now, "I/ActivityManager(  914): Start proc 3121:com.example.new/u0a58 for service {com.example.new/.Sync}")
	if got := stamped(p, now, "D/New( 3121): hello").Proc; got != "com.example.new" {
		t.Errorf("proc = %q, want com.example.new", got)
	}
}

func TestScansAreRateLimited(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}}
	p := newProcTable(dev.scan)
	now := time.Now()
	stamped(p, now, "D/A(   10): one")

	// A new process appears with no start line. Inside the window its lines
	// go out unnamed and do not cost a scan each.
	dev.procs[20] = "b"
	for range 5 {
		if got := stamped(p, now.Add(scanInterval/2), "D/B(   20): early").Proc; got != "" {
			t.Errorf("proc inside the window = %q, want none", got)
		}
	}
	if dev.scans != 1 {
		t.Errorf("scans inside the window = %d, want 1", dev.scans)
	}
	if got := stamped(p, now.Add(scanInterval), "D/B(   20): later").Proc; got != "b" {
		t.Errorf("proc after the window = %q, want b", got)
	}
	if dev.scans != 2 {
		t.Errorf("scans = %d, want 2", dev.scans)
	}
}

func TestPIDThatPsDoesNotListIsLeftAloneForAWhile(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}}
	p := newProcTable(dev.scan)
	now := time.Now()

	// PID 99 logged and exited before anything could name it.
	for i := range 4 {
		at := now.Add(time.Duration(i) * scanInterval)
		if got := stamped(p, at, "D/Gone(   99): bye").Proc; got != "" {
			t.Errorf("proc = %q, want none", got)
		}
	}
	if dev.scans != 1 {
		t.Errorf("scans while marked gone = %d, want 1", dev.scans)
	}

	// The PID is handed to a new process later; once the mark expires it is
	// looked up again.
	dev.procs[99] = "c"
	if got := stamped(p, now.Add(goneFor), "D/C(   99): hi").Proc; got != "c" {
		t.Errorf("proc after the mark expired = %q, want c", got)
	}
}

func TestFailedScanIsRetriedNotRemembered(t *testing.T) {
	dev := &fakeDevice{procs: map[int]string{10: "a"}, down: true}
	p := newProcTable(dev.scan)
	now := time.Now()
	if got := stamped(p, now, "D/A(   10): one").Proc; got != "" {
		t.Errorf("proc with the device down = %q, want none", got)
	}

	// A failed scan says nothing about PID 10, so it is not marked gone.
	dev.down = false
	if got := stamped(p, now.Add(scanInterval), "D/A(   10): two").Proc; got != "a" {
		t.Errorf("proc once the device answers = %q, want a", got)
	}
}

func TestLineWithoutAPIDNeverScans(t *testing.T) {
	dev := &fakeDevice{}
	p := newProcTable(dev.scan)
	stamped(p, time.Now(), "--------- beginning of main")
	if dev.scans != 0 {
		t.Errorf("scans = %d, want 0", dev.scans)
	}
}
