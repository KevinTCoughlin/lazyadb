package fleet

import "testing"

func TestParseLine(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		level byte
		tag   string
		pid   int
		text  string
	}{
		{
			name:  "signed number inside tag",
			raw:   "I/Counter(+1): Worker(  123): ready",
			level: 'I',
			tag:   "Counter(+1): Worker",
			pid:   123,
			text:  "ready",
		},
		{
			name:  "brief format",
			raw:   "I/ActivityManager(  914): Start proc com.example",
			level: 'I',
			tag:   "ActivityManager",
			pid:   914,
			text:  "Start proc com.example",
		},
		{
			name:  "error level",
			raw:   "E/AndroidRuntime( 3121): FATAL EXCEPTION: main",
			level: 'E',
			tag:   "AndroidRuntime",
			pid:   3121,
			text:  "FATAL EXCEPTION: main",
		},
		{
			name:  "unpadded five-digit pid",
			raw:   "D/OkHttp(12345): --> GET https://example.com",
			level: 'D',
			tag:   "OkHttp",
			pid:   12345,
			text:  "--> GET https://example.com",
		},
		{
			name:  "tag padded with spaces before the pid",
			raw:   "W/System.err  ( 7001): at Foo",
			level: 'W',
			tag:   "System.err",
			pid:   7001,
			text:  "at Foo",
		},
		{
			name:  "tag containing a parenthesis keeps it",
			raw:   "I/Weird(Tag)(  42): hello",
			level: 'I',
			tag:   "Weird(Tag)",
			pid:   42,
			text:  "hello",
		},
		{
			name:  "no pid group",
			raw:   "I/NoPid: hello",
			level: 'I',
			tag:   "NoPid",
			pid:   0,
			text:  "hello",
		},
		{
			name:  "no pid group with an unmatched parenthesis in the tag",
			raw:   "I/Worker(test: hello",
			level: 'I',
			tag:   "Worker(test",
			pid:   0,
			text:  "hello",
		},
		{
			name:  "no pid group with a parenthesis before the end of the tag",
			raw:   "I/Worker(test)-debug: hello",
			level: 'I',
			tag:   "Worker(test)-debug",
			pid:   0,
			text:  "hello",
		},
		{
			name:  "non-numeric pid is ignored",
			raw:   "I/Tag( abc): hello",
			level: 'I',
			tag:   "Tag",
			pid:   0,
			text:  "hello",
		},
		{
			// A real Pixel 10 tag: cutting at the first ": " filed this
			// under "pixelstats" with no PID.
			name:  "tag containing colon space",
			raw:   "I/pixelstats: MmMetrics( 5176): kernel: old PSI sysfs node.",
			level: 'I',
			tag:   "pixelstats: MmMetrics",
			pid:   5176,
			text:  "kernel: old PSI sysfs node.",
		},
		{
			name:  "tag containing colon space and parentheses",
			raw:   "W/a: b(c)( 12): x (3): y",
			level: 'W',
			tag:   "a: b(c)",
			pid:   12,
			text:  "x (3): y",
		},
		{
			name:  "zero pid does not consume the message",
			raw:   "I/Kernel(    0): worker (42): idle",
			level: 'I',
			tag:   "Kernel",
			pid:   0,
			text:  "worker (42): idle",
		},
		{
			name:  "zero pid after a colon in the tag",
			raw:   "I/Kernel: Worker(    0): idle",
			level: 'I',
			tag:   "Kernel: Worker",
			pid:   0,
			text:  "idle",
		},
		{
			name:  "empty message",
			raw:   "D/AOC     ( 1293): ",
			level: 'D',
			tag:   "AOC",
			pid:   1293,
			text:  "",
		},
		{
			name:  "tag with double colons",
			raw:   "I/ASvc::Module( 1004): updateScreenState: 1",
			level: 'I',
			tag:   "ASvc::Module",
			pid:   1004,
			text:  "updateScreenState: 1",
		},
		{
			name:  "unparsed line is kept verbatim",
			raw:   "--------- beginning of main",
			level: 0,
			tag:   "",
			text:  "--------- beginning of main",
		},
		{
			name:  "unknown level is kept verbatim",
			raw:   "X/Weird( 1): something",
			level: 0,
			tag:   "",
			text:  "X/Weird( 1): something",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseLine("serial123", tt.raw)
			if got.Serial != "serial123" {
				t.Errorf("Serial = %q", got.Serial)
			}
			if got.Level != tt.level {
				t.Errorf("Level = %q, want %q", got.Level, tt.level)
			}
			if got.Tag != tt.tag {
				t.Errorf("Tag = %q, want %q", got.Tag, tt.tag)
			}
			if got.PID != tt.pid {
				t.Errorf("PID = %d, want %d", got.PID, tt.pid)
			}
			if got.Text != tt.text {
				t.Errorf("Text = %q, want %q", got.Text, tt.text)
			}
		})
	}
}

func TestEmitDropsWhenFull(t *testing.T) {
	f := New(nil, 1)
	f.emit({Serial: "a"})
	f.emit({Serial: "b"})

	if got := f.Dropped(); got != 1 {
		t.Errorf("Dropped() = %d, want 1", got)
	}
	if line := <-f.Lines(); line.Serial != "a" {
		t.Errorf("buffered line = %q, want the first one", line.Serial)
	}
}
