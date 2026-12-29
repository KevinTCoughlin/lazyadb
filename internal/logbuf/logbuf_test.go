package logbuf

import (
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func line(serial string, level byte, tag, text string) fleet.Line {
	return fleet.Line{Serial: serial, Level: level, Tag: tag, Text: text}
}

// The reason this package exists: two devices crashing at once interleave
// line by line, and a naive buffer leaves both traces unreadable.
func TestInterleavedTracesStayIntact(t *testing.T) {
	b := New(100)

	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("B", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.run(Foo.java:1)"))
	b.Append(line("B", 'E', "AndroidRuntime", "\tat com.b.Bar.run(Bar.java:9)"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.main(Foo.java:2)"))
	b.Append(line("B", 'E', "AndroidRuntime", "\t... 3 more"))

	entries := b.View({})
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2 (one trace per device): %+v", len(entries), entries)
	}

	a, bEntry := entries[0], entries[1]
	if a.Line.Serial != "A" || bEntry.Line.Serial != "B" {
		t.Fatalf("entries in wrong order: %q, %q", a.Line.Serial, bEntry.Line.Serial)
	}
	if len(a.Frames) != 2 {
		t.Errorf("device A frames = %+v, want 2", a.Frames)
	}
	if len(bEntry.Frames) != 2 {
		t.Errorf("device B frames = %+v, want 2", bEntry.Frames)
	}
	// Crucially, no frame crossed between devices.
	for _, f := range a.Frames {
		if f == "at com.b.Bar.run(Bar.java:9)" {
			t.Error("device B's frame attached to device A's trace")
		}
	}
}

func TestContinuationNeedsMatchingTag(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("A", 'E', "SomethingElse", "\tat com.other.Thing.run(T.java:1)"))

	if got := b.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2: a different tag is a different record", got)
	}
}

func TestContinuationNeedsMatchingLevel(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "App", "java.lang.IllegalStateException"))
	frame := "\tat com.example.App.run(App.java:42)"
	b.Append(line("A", 'E', "App", frame))
	info := "\tat startup the cache is empty"
	b.Append(line("A", 'I', "App", info))

	entries := b.View({})
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want the error trace and a separate info record", len(entries))
	}
	if got := entries[1].Line; got.Text != info || got.Level != 'I' {
		t.Errorf("second record = %q at level %c, want %q at level I", got.Text, got.Level, info)
	}
	if got := entries[0].Frames; !slices.Equal(got, []string{strings.TrimSpace(frame)}) {
		t.Errorf("error frames = %q, want only the error-level frame", got)
	}
}

func TestUnindentedLineIsNotAFrame(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("A", 'E', "AndroidRuntime", "at the end of the day we shipped"))

	if got := b.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2: prose starting with \"at \" is not a stack frame", got)
	}
}

// Info-level chatter is not a throwable, so indented text under it is its own
// record rather than a frame.
func TestFramesOnlyAttachToPlausibleThrowables(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'I', "ActivityManager", "Start proc"))
	b.Append(line("A", 'I', "ActivityManager", "\tat com.a.Foo.run(Foo.java:1)"))

	if got := b.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2", got)
	}
}

func TestCausedByAndMoreAttach(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.run(Foo.java:1)"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tCaused by: java.lang.NullPointerException"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tSuppressed: java.io.IOException"))
	b.Append(line("A", 'E', "AndroidRuntime", "\t... 12 more"))

	entries := b.View({})
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	if len(entries[0].Frames) != 4 {
		t.Errorf("Frames = %+v, want 4", entries[0].Frames)
	}
	if !entries[0].IsTrace() {
		t.Error("IsTrace() = false")
	}
}

// Java prints a chained cause at the left margin: only the frames and the
// "... N more" lines under it are indented. This is a real crash as logcat's
// brief format hands it to us, after the "E/AndroidRuntime( 1234): " prefix
// is stripped.
func TestUnindentedCausedByStaysInTrace(t *testing.T) {
	b := New(100)
	for _, text := range []string{
		"java.lang.RuntimeException: Unable to start activity ComponentInfo{com.a/com.a.Main}",
		"\tat android.app.ActivityThread.performLaunchActivity(ActivityThread.java:3449)",
		"\tat android.os.Looper.loop(Looper.java:223)",
		"Caused by: java.lang.NullPointerException: Attempt to invoke virtual method on a null object reference",
		"\tat com.a.Main.onCreate(Main.java:42)",
		"\t... 11 more",
	} {
		b.Append(line("A", 'E', "AndroidRuntime", text))
	}

	entries := b.View({})
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1 (the cause split off): %+v", len(entries), entries)
	}
	if got := len(entries[0].Frames); got != 5 {
		t.Errorf("Frames = %+v, want 5", entries[0].Frames)
	}
	// The root cause is usually what you are searching for.
	if got := b.View({Text: "NullPointerException"}); len(got) != 1 || got[0] != entries[0] {
		t.Errorf("searching for the cause found %+v, want the whole trace", got)
	}
}

// An unindented "Caused by:" only continues a trace already in progress; on
// its own it is an ordinary message.
func TestUnindentedCausedByNeedsATrace(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "App", "request failed"))
	b.Append(line("A", 'E', "App", "Caused by: timeout"))

	if got := b.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2", got)
	}
}

func TestEvictionDoesNotStrandContinuationTargets(t *testing.T) {
	b := New(2)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("B", 'I', "Tag", "one"))
	b.Append(line("C", 'I', "Tag", "two")) // evicts device A's entry

	// A late frame must not attach to an entry that is no longer in the
	// buffer, or it would vanish from the view entirely.
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.run(Foo.java:1)"))

	entries := b.View({})
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2 (cap)", len(entries))
	}
	last := entries[len(entries)-1]
	if last.Line.Serial != "A" {
		t.Fatalf("last entry serial = %q, want the orphaned frame kept as its own entry", last.Line.Serial)
	}
}

func TestBufferCap(t *testing.T) {
	b := New(3)
	for i := 0; i < 10; i++ {
		b.Append(line("A", 'I', "Tag", string(rune('a'+i))))
	}
	if got := b.Len(); got != 3 {
		t.Errorf("Len() = %d, want 3", got)
	}
	if got := b.View({})[0].Line.Text; got != "h" {
		t.Errorf("oldest kept = %q, want \"h\"", got)
	}
}

func TestEvictionReleasesDroppedEntries(t *testing.T) {
	b := New(3)
	for i := range 3 {
		b.Append(line("A", 'I', "Tag", string(rune('a'+i))))
	}
	origCap := cap(b.entries)
	if origCap <= len(b.entries) {
		t.Fatalf("expected spare backing capacity after filling ring, got len=%d cap=%d", len(b.entries), origCap)
	}
	backing := b.entries[:origCap]
	dropped := backing[0]

	b.Append(line("A", 'I', "Tag", "d"))
	if got := b.Len(); got != 3 {
		t.Fatalf("Len() = %d, want 3", got)
	}
	if slices.Contains(backing, dropped) {
		t.Fatalf("evicted entry %q remains reachable in backing array", dropped.Line.Text)
	}
	if cap(b.entries) != origCap {
		t.Fatalf("cap(b.entries) = %d, want %d (backing array shifted instead of compacting in place)", cap(b.entries), origCap)
	}
	for i := len(b.entries); i < len(backing); i++ {
		if backing[i] != nil {
			t.Fatalf("backing[%d] = %+v, want nil", i, backing[i])
		}
	}
	if got := []string{b.entries[0].Line.Text, b.entries[1].Line.Text, b.entries[2].Line.Text}; !slices.Equal(got, []string{"b", "c", "d"}) {
		t.Fatalf("retained entries = %q, want [b c d]", got)
	}
}

// A device that logs frames without end under one tag must not grow one
// entry without end: the ring bounds entries, not lines, so the frames past
// maxFrames start new entries that the ring can evict.
func TestEndlessFramesStayBounded(t *testing.T) {
	b := New(4)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	for range 10 * maxFrames {
		b.Append(line("A", 'E', "AndroidRuntime", "\tat com.example.Loop.run(Loop.java:1)"))
	}
	if got := b.Len(); got != 4 {
		t.Errorf("Len() = %d, want the ring full at 4", got)
	}
	for i, e := range b.View({}) {
		if len(e.Frames) > maxFrames {
			t.Fatalf("entry %d holds %d frames, over %d", i, len(e.Frames), maxFrames)
		}
	}

	// A real trace under the cap still folds into its one entry.
	b = New(4)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	for range maxFrames {
		b.Append(line("A", 'E', "AndroidRuntime", "\tat a.b(c.java:1)"))
	}
	if b.Len() != 1 || len(b.View({})[0].Frames) != maxFrames {
		t.Errorf("a %d-frame trace became %d entries", maxFrames, b.Len())
	}
}

func TestFilterByDevice(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'I', "Tag", "from a"))
	b.Append(line("B", 'I', "Tag", "from b"))

	got := b.View({Serial: "B"})
	if len(got) != 1 || got[0].Line.Text != "from b" {
		t.Errorf("View(Serial: B) = %+v", got)
	}
}

func TestFilterByLevel(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'V', "Tag", "verbose"))
	b.Append(line("A", 'I', "Tag", "info"))
	b.Append(line("A", 'W', "Tag", "warn"))
	b.Append(line("A", 'E', "Tag", "error"))
	b.Append(line("A", 0, "", "--------- beginning of main"))

	got := b.View({MinLevel: 'W'})
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2 (warn and error): %+v", len(got), got)
	}
	for _, e := range got {
		if e.Line.Level != 'W' && e.Line.Level != 'E' {
			t.Errorf("level %q survived MinLevel W", e.Line.Level)
		}
	}
}

// Searching for a class name that only appears deep in a trace is the common
// case, so a filter has to see inside folded frames.
func TestFilterMatchesInsideFoldedFrames(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.example.deep.Widget.inflate(Widget.java:42)"))

	if got := b.View({Text: "widget"}); len(got) != 1 {
		t.Errorf("View(Text: widget) = %+v, want the trace whose frame matches", got)
	}
	if got := b.View({Text: "nothing-here"}); len(got) != 0 {
		t.Errorf("View(Text: nothing-here) = %+v, want none", got)
	}
}

func TestFilterMatchesTag(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'I', "ActivityManager", "start"))
	b.Append(line("A", 'I', "OtherTag", "start"))

	if got := b.View({Text: "activitymanager"}); len(got) != 1 {
		t.Errorf("tag filter = %+v, want 1", got)
	}
}

func TestClear(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.Clear()
	if b.Len() != 0 {
		t.Fatal("Clear did not empty the buffer")
	}
	// A frame arriving after a clear must not resurrect the cleared entry.
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.run(Foo.java:1)"))
	if b.Len() != 1 {
		t.Errorf("Len() = %d, want 1", b.Len())
	}
	if b.View({})[0].IsTrace() {
		t.Error("frame attached to a cleared entry")
	}
}

func pidLine(serial string, pid int, text string) fleet.Line {
	return fleet.Line{Serial: serial, Level: 'I', Tag: "T", PID: pid, Text: text}
}

func TestPIDFilter(t *testing.T) {
	b := New(100)
	b.Append(pidLine("A", 3121, "from the app"))
	b.Append(pidLine("A", 914, "from system_server"))
	b.Append(pidLine("A", 3150, "from the app's :remote process"))
	b.Append(line("A", 0, "", "--------- beginning of main"))

	got := b.View({PIDs: []int{3121}})
	if len(got) != 1 || got[0].Line.Text != "from the app" {
		t.Errorf("pid 3121 = %+v, want only the app's line", got)
	}

	got = b.View({PIDs: []int{3121, 3150}})
	if len(got) != 2 {
		t.Errorf("pids 3121,3150 matched %d entries, want 2", len(got))
	}

	// PID combines with text rather than replacing it.
	got = b.View({PIDs: []int{3121, 3150}, Text: "remote"})
	if len(got) != 1 || got[0].Line.PID != 3150 {
		t.Errorf("pid + text = %+v, want the :remote line", got)
	}

	if got := b.View({}); len(got) != 4 {
		t.Errorf("no PID filter kept %d entries, want 4 (including the pid-less line)", len(got))
	}
}

func procLine(serial string, pid int, proc, text string) fleet.Line {
	return fleet.Line{Serial: serial, Level: 'I', Tag: "T", PID: pid, Proc: proc, Text: text}
}

func texts(entries []*Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Line.Text
	}
	return out
}

func TestPkgFilterSpansDevicesAndRestarts(t *testing.T) {
	b := New(100)
	// The same app on two phones has two unrelated PIDs, and a third after
	// it crashes and restarts on the first phone.
	b.Append(procLine("A", 3121, "com.example.app", "A before crash"))
	b.Append(procLine("B", 8800, "com.example.app", "B running"))
	b.Append(procLine("A", 914, "system_server", "A system"))
	b.Append(procLine("B", 3121, "com.other.app", "B other app with A's pid"))
	b.Append(procLine("A", 4500, "com.example.app", "A after restart"))
	b.Append(procLine("A", 4520, "com.example.app:remote", "A remote process"))
	b.Append(procLine("A", 4600, "com.example.app.debug", "A debug build"))
	b.Append(procLine("A", 4700, "com.example.application", "A longer name"))
	b.Append(procLine("B", 77, "", "B unnamed process"))

	tests := []struct {
		name   string
		filter Filter
		want   []string
	}{
		{
			name:   "one package, every device, every pid it has had",
			filter: {Pkgs: []string{"com.example.app"}},
			want:   []string{"A before crash", "B running", "A after restart", "A remote process"},
		},
		{
			name:   "trailing star is a prefix",
			filter: {Pkgs: []string{"com.example.app*"}},
			want: []string{"A before crash", "B running", "A after restart", "A remote process",
				"A debug build", "A longer name"},
		},
		{
			name:   "two packages",
			filter: {Pkgs: []string{"com.other.app", "system_server"}},
			want:   []string{"A system", "B other app with A's pid"},
		},
		{
			name:   "scoped to one device",
			filter: {Pkgs: []string{"com.example.app"}, Serial: "B"},
			want:   []string{"B running"},
		},
		{
			name:   "combined with text",
			filter: {Pkgs: []string{"com.example.app"}, Text: "restart"},
			want:   []string{"A after restart"},
		},
		{
			name:   "a pid adds to the packages rather than narrowing them",
			filter: {Pkgs: []string{"com.other.app"}, PIDs: []int{77}},
			want:   []string{"B other app with A's pid", "B unnamed process"},
		},
		{
			name:   "a bare star still needs a named process",
			filter: {Pkgs: []string{"*"}},
			want: []string{"A before crash", "B running", "A system", "B other app with A's pid",
				"A after restart", "A remote process", "A debug build", "A longer name"},
		},
		{
			name:   "unknown package",
			filter: {Pkgs: []string{"com.example"}},
			want:   []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := texts(b.View(tt.filter)); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestPkgFilterIgnoresCase(t *testing.T) {
	b := New(10)
	b.Append(procLine("A", 1, "com.Example.App", "hello"))
	if got := b.View(ParseQuery("PKG:COM.example.APP")); len(got) != 1 {
		t.Errorf("matched %d entries, want 1", len(got))
	}
}

func TestParseQueryPkg(t *testing.T) {
	tests := []struct {
		query string
		text  string
		pkgs  []string
		pids  []int
	}{
		{"pkg:com.example.app", "", []string{"com.example.app"}, nil},
		{"crash pkg:com.example.app  now", "crash now", []string{"com.example.app"}, nil},
		{"pkg:a.b pkg:c.d*", "", []string{"a.b", "c.d*"}, nil},
		{"pkg:a.b pid:12 x", "x", []string{"a.b"}, []int{12}},
		{"pkg:", "pkg:", nil, nil},
		{"mypkg:a.b", "mypkg:a.b", nil, nil},
	}
	for _, tt := range tests {
		got := ParseQuery(tt.query)
		if got.Text != tt.text || !slices.Equal(got.Pkgs, tt.pkgs) || !slices.Equal(got.PIDs, tt.pids) {
			t.Errorf("ParseQuery(%q) = text %q pkgs %v pids %v, want text %q pkgs %v pids %v",
				tt.query, got.Text, got.Pkgs, got.PIDs, tt.text, tt.pkgs, tt.pids)
		}
	}
}

func TestParseQuery(t *testing.T) {
	tests := []struct {
		query string
		text  string
		pids  []int
	}{
		{"", "", nil},
		{"  NullPointer  ", "NullPointer", nil},
		{"two  spaces", "two  spaces", nil},
		{"pid:3121", "", []int{3121}},
		{"PID:3121 crash", "crash", []int{3121}},
		{"okhttp pid:3121 pid:3150 GET", "okhttp GET", []int{3121, 3150}},
		{"pid:abc", "pid:abc", nil},
		{"pid:0", "pid:0", nil},
		{"pid:", "pid:", nil},
	}
	for _, tt := range tests {
		got := ParseQuery(tt.query)
		if got.Text != tt.text {
			t.Errorf("ParseQuery(%q).Text = %q, want %q", tt.query, got.Text, tt.text)
		}
		if len(got.PIDs) != len(tt.pids) {
			t.Errorf("ParseQuery(%q).PIDs = %v, want %v", tt.query, got.PIDs, tt.pids)
			continue
		}
		for i := range tt.pids {
			if got.PIDs[i] != tt.pids[i] {
				t.Errorf("ParseQuery(%q).PIDs = %v, want %v", tt.query, got.PIDs, tt.pids)
			}
		}
	}
}

func TestMutedDeviceLinesAreDropped(t *testing.T) {
	b := New(100)
	b.SetMuted("noisy", true)

	b.Append(line("noisy", 'I', "Spam", "spam 1"))
	b.Append(line("quiet", 'I', "App", "useful"))
	b.Append(line("noisy", 'I', "Spam", "spam 2"))

	got := b.View({})
	if len(got) != 1 || got[0].Line.Serial != "quiet" {
		t.Fatalf("entries = %+v, want only the unmuted device's line", got)
	}
	if !b.Muted("noisy") || b.Muted("quiet") {
		t.Error("Muted() does not reflect SetMuted")
	}

	// Unmuting resumes from now on; what arrived while muted is gone.
	b.SetMuted("noisy", false)
	b.Append(line("noisy", 'I', "Spam", "spam 3"))
	if got := b.View({Serial: "noisy"}); len(got) != 1 || got[0].Line.Text != "spam 3" {
		t.Errorf("after unmute = %+v, want only the line logged after unmuting", got)
	}
}

// Frames that arrive after an unmute must not fold onto a trace from before
// the mute: the lines in between were dropped.
func TestUnmuteDoesNotFoldOntoPreMuteTrace(t *testing.T) {
	b := New(100)
	b.Append(line("A", 'E', "AndroidRuntime", "FATAL EXCEPTION: main"))
	b.SetMuted("A", true)
	b.SetMuted("A", false)
	b.Append(line("A", 'E', "AndroidRuntime", "\tat com.a.Foo.run(Foo.java:1)"))

	if got := b.Len(); got != 2 {
		t.Errorf("Len() = %d, want 2: a post-unmute frame is a new record", got)
	}
}

func TestMuteSurvivesClear(t *testing.T) {
	b := New(100)
	b.SetMuted("A", true)
	b.Clear()
	b.Append(line("A", 'I', "T", "x"))
	if b.Len() != 0 {
		t.Error("Clear() unmuted the device")
	}
}

func traceLine(serial string, pid int, level byte, tag, text string) fleet.Line {
	return fleet.Line{Serial: serial, PID: pid, Level: level, Tag: tag, Text: text}
}

// A crash's lines reach logcat in a burst, but on a busy device another
// process's lines land among them. The trace still folds onto the line that
// threw: its frames are told apart by the process that logged them.
func TestTraceSurvivesAnotherProcessLoggingOnTheSameDevice(t *testing.T) {
	b := New(100)
	b.Append(traceLine("a", 100, 'E', "AndroidRuntime", "java.lang.IllegalStateException: boom"))
	b.Append(traceLine("a", 100, 'E', "AndroidRuntime", "\tat com.example.A.one(A.java:1)"))
	b.Append(traceLine("a", 200, 'I', "ActivityManager", "Process com.example (pid 100) has died"))
	b.Append(traceLine("a", 100, 'E', "AndroidRuntime", "\tat com.example.A.two(A.java:2)"))
	b.Append(traceLine("a", 100, 'E', "AndroidRuntime", "Caused by: java.io.IOException: disk"))

	entries := b.View({})
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want the trace and the line among it: %+v", len(entries), entries)
	}
	if got := len(entries[0].Frames); got != 3 {
		t.Errorf("trace holds %d frames, want 3: %q", got, entries[0].Frames)
	}
	if entries[1].IsTrace() {
		t.Errorf("the other process's line took frames: %q", entries[1].Frames)
	}
}

// Every app's printStackTrace goes to the System.err tag, so the tag does
// not tell two apps' traces apart. Each keeps its own frames, and a pid:
// filter shows one app's trace whole and none of the other's.
func TestTracesOfTwoProcessesUnderOneTagStayApart(t *testing.T) {
	b := New(100)
	b.Append(traceLine("a", 100, 'W', "System.err", "java.io.IOException: first app"))
	b.Append(traceLine("a", 200, 'W', "System.err", "java.net.SocketException: second app"))
	b.Append(traceLine("a", 100, 'W', "System.err", "\tat com.first.Main.run(Main.java:10)"))
	b.Append(traceLine("a", 200, 'W', "System.err", "\tat com.second.Net.read(Net.java:20)"))
	b.Append(traceLine("a", 100, 'W', "System.err", "\tat com.first.Main.main(Main.java:5)"))

	entries := b.View({})
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(entries), entries)
	}
	first, second := entries[0], entries[1]
	if len(first.Frames) != 2 || !strings.Contains(first.Frames[0], "com.first") || !strings.Contains(first.Frames[1], "com.first") {
		t.Errorf("first app's frames = %q", first.Frames)
	}
	if len(second.Frames) != 1 || !strings.Contains(second.Frames[0], "com.second") {
		t.Errorf("second app's frames = %q", second.Frames)
	}
	if got := b.View({PIDs: []int{200}, Text: "com.first"}); len(got) != 0 {
		t.Errorf("pid:200 shows the first app's frames: %+v", got)
	}
}

// Muting a device forgets where each of its processes' traces were.
func TestUnmuteDoesNotFoldOntoAnyProcessPreMuteTrace(t *testing.T) {
	b := New(100)
	b.Append(traceLine("a", 100, 'E', "T", "boom"))
	b.Append(traceLine("a", 200, 'E', "T", "bang"))
	b.SetMuted("a", true)
	b.SetMuted("a", false)
	b.Append(traceLine("a", 100, 'E', "T", "\tat late.One"))
	b.Append(traceLine("a", 200, 'E', "T", "\tat late.Two"))
	for _, e := range b.View({}) {
		if e.IsTrace() {
			t.Errorf("%q took a frame logged after the mute: %q", e.Line.Text, e.Frames)
		}
	}
}

func TestFilterMatchesGreekFinalSigma(t *testing.T) {
	e := &Entry{Line: line("a", 'I', "App", "Status: Τέλος!")}
	if !ParseQuery("ΤΈΛΟΣ").Matches(e) {
		t.Fatal("uppercase query missed message with final sigma")
	}
}
