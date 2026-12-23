package adb

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testMarker = markerPrefix + "0123456789abcdef:"

func TestParseExitMarker(t *testing.T) {
	tests := []struct {
		name   string
		out    string
		at     int
		code   int
		wantOK bool
	}{
		{"plain", "36\n" + testMarker + "0\n", 3, 0, true},
		{"no output", testMarker + "0\n", 0, 0, true},
		{"output without a final newline", "hi" + testMarker + "3\n", 2, 3, true},
		{"pty CRLF", "36\r\n" + testMarker + "127\r\n", 4, 127, true},
		{"pty CRCRLF", "36\r\r\n" + testMarker + "1\r\r\n", 5, 1, true},
		{"output that quotes a marker earlier", testMarker + "0\nx\n" + testMarker + "2\n", len(testMarker) + 4, 2, true},
		{"no marker", "36\n", 0, 0, false},
		{"marker cut off before its status", "36\n" + testMarker, 0, 0, false},
		{"marker cut off before its line ends", "36\n" + testMarker + "0", 0, 0, false},
		{"output after the marker", testMarker + "0\nlate\n", 0, 0, false},
		{"not a number", testMarker + "x\n", 0, 0, false},
		{"too many digits", testMarker + "1234\n", 0, 0, false},
		{"another nonce", markerPrefix + "ffffffffffffffff:0\n", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at, code, ok := parseExitMarker([]byte(tt.out), testMarker)
			if ok != tt.wantOK || (ok && (at != tt.at || code != tt.code)) {
				t.Errorf("parseExitMarker(%q) = %d, %d, %v; want %d, %d, %v", tt.out, at, code, ok, tt.at, tt.code, tt.wantOK)
			}
		})
	}
}

// Whatever the output's length and however it arrives, split finds the
// marker and the output's true length, and keeps the first limit bytes.
func TestCaptureSplit(t *testing.T) {
	const limit = 16
	for _, n := range []int{0, 1, limit - 1, limit, limit + 1, limit + maxMarkerLen - 25, limit + maxMarkerLen, 3*limit + maxMarkerLen, 5000} {
		for _, chunk := range []int{1, 7, 64, 1 << 20} {
			body := strings.Repeat("abcdefghij", n/10+1)[:n]
			stream := body + testMarker + "42\n"
			c := &capture{limit: limit + maxMarkerLen, tail: maxMarkerLen}
			for s := stream; s != ""; {
				k := min(chunk, len(s))
				_, _ = c.Write([]byte(s[:k]))
				s = s[k:]
			}
			kept, total, code, ok := c.split(testMarker)
			if !ok || code != 42 || total != int64(n) {
				t.Fatalf("n=%d chunk=%d: split = total %d, code %d, %v", n, chunk, total, code, ok)
			}
			out := makeOutput(kept, total, limit)
			if want := body[:min(n, limit)]; out.Text != want || out.Truncated() != (n > limit) {
				t.Fatalf("n=%d chunk=%d: output %+v, want text %q", n, chunk, out, want)
			}
		}
	}
}

func TestMakeOutput(t *testing.T) {
	tests := []struct {
		name, raw string
		total     int64
		text      string
		binary    bool
	}{
		{"CRLF from a pty", "a\r\nb\r\r\n", 8, "a\nb\n", false},
		{"lone CR becomes a line break", "50%\r100%\n", 9, "50%\n100%\n", false},
		{"escape sequences are shown, not obeyed", "\x1b]52;c;evil\x07ok\n", 15, "␛]52;c;evil␇ok\n", false},
		{"NUL means binary", "PNG\x00\x01", 5, "", true},
		{"invalid UTF-8 means binary", "\xff\xfe", 2, "", true},
		{"a character cut by truncation is not binary", "h\xc3\xa9\xe2\x82", 100, "hé", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := makeOutput([]byte(tt.raw), tt.total, 1024)
			if o.Binary != tt.binary || (!tt.binary && o.Text != tt.text) {
				t.Errorf("makeOutput(%q) = %+v; want text %q, binary %v", tt.raw, o, tt.text, tt.binary)
			}
			if tt.binary && len(o.SHA256) != 64 {
				t.Errorf("binary output has sha256 %q", o.SHA256)
			}
		})
	}
}

func TestMakeOutputTruncatedBinaryAndUTF8(t *testing.T) {
	tests := []struct {
		name   string
		raw    []byte
		total  int64
		binary bool
		text   string
	}{
		{"truncated JPEG magic is binary", []byte{0xff, 0xd8, 0xff}, 100, true, ""},
		{"truncated invalid tail after ASCII is binary", []byte("ok\xff\xfe"), 100, true, ""},
		{"truncated bare continuation bytes are binary", []byte("ok\x80\x81\x82"), 100, true, ""},
		{"truncated overlong UTF-8 prefix is binary", []byte("ok\xe0\x80"), 100, true, ""},
		{"truncated UTF-16 surrogate prefix is binary", []byte("ok\xed\xa0"), 100, true, ""},
		{"truncated 2-byte UTF-8 trims cut tail cleanly", []byte("ok\xc3"), 100, false, "ok"},
		{"truncated 3-byte UTF-8 trims cut tail cleanly", []byte("h\xc3\xa9\xe2\x82"), 100, false, "hé"},
		{"truncated 4-byte UTF-8 trims cut tail cleanly", []byte("hi\xf0\x9f\x98"), 100, false, "hi"},
		{"untruncated incomplete UTF-8 at EOF is binary", []byte("h\xc3\xa9\xe2\x82"), 5, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := makeOutput(tt.raw, tt.total, 1024)
			if o.Binary != tt.binary {
				t.Fatalf("makeOutput(%x, total=%d).Binary = %v, want %v (output=%+v)", tt.raw, tt.total, o.Binary, tt.binary, o)
			}
			if o.Kept != len(tt.raw) {
				t.Fatalf("makeOutput(%x).Kept = %d, want %d", tt.raw, o.Kept, len(tt.raw))
			}
			if !tt.binary && o.Text != tt.text {
				t.Fatalf("makeOutput(%x).Text = %q, want %q", tt.raw, o.Text, tt.text)
			}
			if tt.binary && len(o.SHA256) != 64 {
				t.Fatalf("binary output has sha256 %q", o.SHA256)
			}
		})
	}
}

// The quoted text, run by a real sh, is exactly the original string.
func TestShellQuote(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, s := range []string{"", "plain", "it's", "''", `a"b`, `$HOME $(id) ` + "`id`", "x\\y", "tab\there", "two\nlines", "*", "-n"} {
		out, err := exec.Command("sh", "-c", "printf %s "+shellQuote(s)).Output()
		if err != nil || string(out) != s {
			t.Errorf("shellQuote(%q) through sh = %q, %v", s, out, err)
		}
	}
}

// shellADB writes a fake adb for `adb -s SERIAL shell CMD`. Most serials run
// CMD with the host's sh, which tests the quoting and the exit marker end
// to end; DEV is set to the serial so a command can tell devices apart.
func shellADB(t *testing.T) *Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
serial=$2; cmd=$4
case "$serial" in
  v2) DEV=$serial exec sh -c "$cmd" ;;
  pty) DEV=$serial sh -c "$cmd" 2>&1 | awk '{ printf "%s\r\n", $0 }' ;;
  old) echo "error: device offline" ;;
  drops) printf 'partial\n'; echo "error: closed" >&2; exit 1 ;;
  hangs) exec sleep 30 ;;
  hangs-child) sleep 30 ;;
  *) echo "adb: device '$serial' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return New(path)
}

func TestShell(t *testing.T) {
	c := shellADB(t)
	tests := []struct {
		name, serial, cmd string
		code              int
		stdout, stderr    string
	}{
		{"exit 0", "v2", "echo hi", 0, "hi\n", ""},
		{"exit status from the command", "v2", "echo out; echo err >&2; exit 3", 3, "out\n", "err\n"},
		{"quotes survive", "v2", `echo 'it'"'"'s' "$DEV"`, 0, "it's v2\n", ""},
		{"no final newline", "v2", "printf hi", 0, "hi", ""},
		{"command not found", "v2", "no-such-command-xyz", 127, "", ""},
		{"stdin is not forwarded", "v2", "cat; echo done", 0, "done\n", ""},
		// The leading -n is a command that is not found, as with adb
		// shell, not an option that stops the inner sh from running at all.
		{"a command that starts with a dash", "v2", "-n; echo ran", 0, "ran\n", ""},
		{"pty device: CRLF and merged stderr", "pty", "echo a; echo b >&2; exit 4", 4, "a\nb\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := c.Shell(context.Background(), tt.serial, tt.cmd, ShellOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !r.Exited || r.ExitCode != tt.code || r.Stdout.Text != tt.stdout {
				t.Errorf("Shell(%q) = exited %v, code %d, stdout %q; want %d, %q", tt.cmd, r.Exited, r.ExitCode, r.Stdout.Text, tt.code, tt.stdout)
			}
			if tt.stderr != "" && r.Stderr.Text != tt.stderr {
				t.Errorf("stderr = %q, want %q", r.Stderr.Text, tt.stderr)
			}
		})
	}
}

func TestShellTruncatesAndStillFindsTheExitStatus(t *testing.T) {
	r, err := shellADB(t).Shell(context.Background(), "v2", "i=0; while [ $i -lt 2000 ]; do echo line $i; i=$((i+1)); done; exit 5", ShellOptions{MaxOutput: 100})
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 5 || r.Stdout.Kept != 100 || r.Stdout.Bytes < 10000 || !strings.HasPrefix(r.Stdout.Text, "line 0\nline 1\n") {
		t.Errorf("result = code %d, stdout %+v", r.ExitCode, r.Stdout)
	}
	if strings.Contains(r.Stdout.Text, markerPrefix) {
		t.Errorf("the marker leaked into the output: %q", r.Stdout.Text)
	}
}

func TestShellBinaryOutput(t *testing.T) {
	r, err := shellADB(t).Shell(context.Background(), "v2", `printf 'PNG\000\001\002'`, ShellOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Stdout.Binary || r.Stdout.Bytes != 6 || r.Stdout.Text != "" {
		t.Errorf("stdout = %+v", r.Stdout)
	}
}

func TestShellFailures(t *testing.T) {
	c := shellADB(t)
	tests := []struct {
		serial, want, partial string
	}{
		{"old", "no exit status from the device: error: device offline", "error: device offline\n"},
		{"drops", "exit status 1: error: closed", "partial\n"},
		{"gone", "not found", ""},
	}
	for _, tt := range tests {
		t.Run(tt.serial, func(t *testing.T) {
			r, err := c.Shell(context.Background(), tt.serial, "echo hi", ShellOptions{})
			if err == nil || r.Exited {
				t.Fatalf("Shell() = %+v, %v; want an error", r, err)
			}
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "adb -s "+tt.serial) {
				t.Errorf("error %q does not name the device and mention %q", err, tt.want)
			}
			if r.Stdout.Text != tt.partial {
				t.Errorf("partial output = %q, want %q", r.Stdout.Text, tt.partial)
			}
		})
	}
}

// A command that outlives its context is cut off promptly, even when adb
// left something behind holding its output open.
func TestShellTimeout(t *testing.T) {
	c := shellADB(t)
	for _, serial := range []string{"hangs", "hangs-child"} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		start := time.Now()
		_, err := c.Shell(ctx, serial, "echo hi", ShellOptions{})
		cancel()
		if err == nil || !strings.Contains(err.Error(), "deadline") {
			t.Errorf("%s: err = %v, want a deadline error", serial, err)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("%s: took %v", serial, elapsed)
		}
	}
}
