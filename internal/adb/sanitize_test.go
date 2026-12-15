package adb

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanLineMakesControlCharactersVisible(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain text is untouched", "I/Tag( 12): hello", "I/Tag( 12): hello"},
		{"non-ASCII text is untouched", "naïve — 日本語 🙂", "naïve — 日本語 🙂"},
		{"a tab is kept for stack frames", "\tat com.example.Main", "\tat com.example.Main"},
		{"OSC 52 clipboard write", "a\x1b]52;c;aGk=\x07b", "a␛]52;c;aGk=␇b"},
		{"CSI clear screen", "\x1b[2J\x1b[H", "␛[2J␛[H"},
		{"carriage return is dropped", "real\rfake", "realfake"},
		{"Windows line ending", "line\r", "line"},
		{"newline inside a line", "a\nb", "a␊b"},
		{"NUL and DEL", "a\x00b\x7fc", "a␀b␡c"},
		{"C1 CSI as a code point", "a\u009b2Jb", "a�2Jb"},
		{"raw 8-bit CSI byte", "a\x9b2Jb", "a�2Jb"},
		{"truncated UTF-8", "caf\xc3", "caf�"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanLine(tt.in); got != tt.want {
				t.Errorf("cleanLine(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCleanOutputKeepsLineBreaks(t *testing.T) {
	in := "List of devices attached\r\nabc\tdevice model:Pixel\x1b[31m\n[ 50%] app.apk\rFailure [INSTALL_FAILED]"
	want := "List of devices attached\n\nabc\tdevice model:Pixel␛[31m\n[ 50%] app.apk\nFailure [INSTALL_FAILED]"
	if got := cleanOutput(in); got != want {
		t.Errorf("cleanOutput(%q) = %q, want %q", in, got, want)
	}
	// The carriage return split the progress text from the failure, so the
	// failure is found.
	if got := failureReason(cleanOutput(in)); got != "Failure [INSTALL_FAILED]" {
		t.Errorf("failureReason = %q", got)
	}
}

// Parsed results carry no control characters, whatever adb printed.
func TestParsedOutputIsClean(t *testing.T) {
	devices := parseDevices(cleanOutput("List of devices attached\nSER\x1b]0;x\x07IAL\tdevice model:Pix\x1b[2Jel\n"))
	if len(devices) != 1 || devices[0].Serial != "SER␛]0;x␇IAL" || devices[0].Model != "Pix␛[2Jel" {
		t.Errorf("devices = %+v", devices)
	}
	services := parseMDNSServices(cleanOutput("adb-evil\x1b[2J-x\t_adb-tls-connect._tcp\t10.0.0.9:5555\n"))
	if len(services) != 1 || services[0].Name != "adb-evil␛[2J-x" {
		t.Errorf("services = %+v", services)
	}
}

func FuzzClean(f *testing.F) {
	for _, seed := range []string{"", "plain", "a\x1b]52;c;aGk=\x07b", "x\r\ny\tz", "\xff\xfe", "a\u009bb", "日本語"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		for _, keepNewlines := range []bool{false, true} {
			out := clean(in, keepNewlines)
			if !utf8.ValidString(out) {
				t.Fatalf("clean(%q) = %q, not valid UTF-8", in, out)
			}
			for _, r := range out {
				if r == '\t' || (keepNewlines && r == '\n') {
					continue
				}
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
					t.Fatalf("clean(%q) = %q, still holds control character %U", in, out, r)
				}
			}
			if again := clean(out, keepNewlines); again != out {
				t.Fatalf("clean is not stable: %q then %q", out, again)
			}
			if !strings.ContainsFunc(in, func(r rune) bool { return r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == utf8.RuneError }) && out != in {
				t.Fatalf("clean(%q) changed clean text to %q", in, out)
			}
		}
	})
}

func TestCleanLineIsExported(t *testing.T) {
	if got := CleanLine("Evil\x1b]0;x\x07\ttab"); got != "Evil␛]0;x␇\ttab" {
		t.Errorf("CleanLine = %q", got)
	}
}
