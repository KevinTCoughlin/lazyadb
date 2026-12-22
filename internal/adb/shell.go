package adb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// DefaultMaxOutput is how much of each stream Shell keeps per device when
// ShellOptions.MaxOutput is not set.
const DefaultMaxOutput = 64 * 1024

// ShellOptions tunes one Shell call.
type ShellOptions struct {
	// MaxOutput caps how many bytes of stdout, and separately of stderr,
	// are kept. The rest is read and counted, so the device is never
	// stalled, but not stored. <= 0 means DefaultMaxOutput.
	MaxOutput int
}

// ShellResult is what one command did on one device.
type ShellResult struct {
	// ExitCode is the command's exit status on the device. It is only
	// meaningful when Exited is true.
	ExitCode int
	// Exited is true when the device reported the command's exit status.
	// It is false when the command was cut off: the device dropped, adb
	// failed, or the context ended first.
	Exited bool
	Stdout Output
	Stderr Output
}

// Output is one captured stream, ready to show.
type Output struct {
	// Text is the stream as text, cleaned of control characters, with
	// CRLF line endings turned into LF. It is empty for binary output.
	Text string
	// Binary is true when the stream held a NUL byte or bytes that are not
	// UTF-8. Such output is not shown, only measured.
	Binary bool
	// Bytes is how many bytes the device sent, whether or not they were
	// kept.
	Bytes int64
	// Kept is how many of those bytes Text (or SHA256) covers. It is less
	// than Bytes when the stream was longer than ShellOptions.MaxOutput.
	Kept int
	// SHA256 is the hex digest of the kept bytes of binary output, so
	// devices that sent the same bytes can be recognised as such.
	SHA256 string
}

// Truncated reports whether some of the stream was dropped.
func (o Output) Truncated() bool { return int64(o.Kept) < o.Bytes }

// Shell runs command on serial with `adb shell` and reports its output and
// exit status.
//
// The command is one string for the device's sh, just as `adb shell CMD`
// treats it, so pipes, redirections and globs are the device's. It runs in
// a child `sh -c --` with its text single-quoted, and the outer shell then
// prints a marker line holding $? and a nonce. That is how the exit status
// is learned on every device: adb only passes the remote status on as its
// own when both ends speak the shell protocol (Android 7.0+), and on an
// older device it exits 0 whatever the command did. The nonce is new for
// every call, so nothing the command prints can pass for the marker, and the
// child shell means `exit 3` in the command still reaches it.
//
// Nothing is sent on the command's stdin: adb gets /dev/null, so a command
// that reads stdin sees end-of-file at once.
//
// The error is nil exactly when the exit status is known, and a non-zero
// exit status is not an error. On an error the result still holds whatever
// output arrived before the command was cut off.
func (c *Client) Shell(ctx context.Context, serial, command string, opts ShellOptions) (ShellResult, error) {
	limit := opts.MaxOutput
	if limit <= 0 {
		limit = DefaultMaxOutput
	}
	nonce := newNonce()
	marker := shellMarker(nonce)
	wrapped := wrapCommand(command, marker)

	stdout := &capture{limit: limit + maxMarkerLen, tail: maxMarkerLen}
	stderr := &capture{limit: limit}
	cmd, done := c.command(ctx, "-s", serial, "shell", wrapped)
	defer done()
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// If adb is killed (timeout) while something it started still holds
	// the pipes, stop waiting for them rather than hang.
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()

	body, total, code, exited := stdout.split(marker)
	result := ShellResult{
		ExitCode: code,
		Exited:   exited,
		Stdout:   makeOutput(body, total, limit),
		Stderr:   makeOutput(stderr.head, stderr.total, limit),
	}
	if exited {
		return result, nil
	}

	prefix := "adb -s " + serial + " shell"
	switch {
	case ctx.Err() != nil:
		return result, fmt.Errorf("%s: %w", prefix, ctx.Err())
	case runErr != nil:
		if msg := lastLine(result.Stderr.Text); msg != "" {
			return result, fmt.Errorf("%s: %w: %s", prefix, runErr, msg)
		}
		return result, fmt.Errorf("%s: %w", prefix, runErr)
	}
	// adb exited 0 without the marker. Old adb does that after printing
	// "error: device offline", and so does a pre-7.0 device whose
	// connection closed part-way.
	if msg := lastLine(result.Stderr.Text); msg != "" {
		return result, fmt.Errorf("%s: no exit status from the device: %s", prefix, msg)
	}
	if msg := lastLine(result.Stdout.Text); strings.HasPrefix(msg, "error:") {
		return result, fmt.Errorf("%s: no exit status from the device: %s", prefix, msg)
	}
	return result, fmt.Errorf("%s: no exit status from the device (connection lost?)", prefix)
}

// markerPrefix starts the line that carries the exit status.
const markerPrefix = "lazyadb-exit-"

// maxMarkerLen bounds the marker line: the prefix, a 16-digit nonce, ":",
// a status, and a line ending a pty may have doubled up. Shell keeps this
// much of the end of stdout however long it is, so the marker survives
// truncation.
const maxMarkerLen = 64

func newNonce() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func shellMarker(nonce string) string { return markerPrefix + nonce + ":" }

// wrapCommand is the line Shell has the device's sh run: command in a child
// sh, then the marker with its exit status. "--" ends the child's options,
// so a command that starts with "-" is run as a command, as adb shell runs
// it, rather than read as options to sh.
func wrapCommand(command, marker string) string {
	return "sh -c -- " + shellQuote(command) + `; echo "` + marker + `$?"`
}

// shellQuote quotes s as one word for a POSIX shell. Inside single quotes
// nothing is special except the closing quote, which is written as '\”.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseExitMarker finds the exit-status line Shell appends to the end of
// stdout. It returns where the line starts, so that out[:at] is what the
// command printed, and the status. The marker must be the last thing in the
// output, followed by nothing but the line ending (LF, or CRLF and the like
// from a pty); if output ends any other way the status is unknown.
//
// The marker is preceded by whatever the command printed, with no line
// break of ours in between: a command whose output does not end in a line
// break gets the marker on the end of its last line, and out[:at] is still
// exactly what it printed.
func parseExitMarker(out []byte, marker string) (at, code int, ok bool) {
	at = bytes.LastIndex(out, []byte(marker))
	if at < 0 {
		return 0, 0, false
	}
	rest := out[at+len(marker):]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	// $? is 0-255, or a little more for a shell that reports a signal as
	// 256+n. Three digits is all a real status needs.
	if digits == 0 || digits > 3 {
		return 0, 0, false
	}
	ending := bytes.TrimLeft(rest[digits:], "\r")
	if len(ending) != 1 || ending[0] != '\n' {
		return 0, 0, false
	}
	code, err := strconv.Atoi(string(rest[:digits]))
	if err != nil {
		return 0, 0, false
	}
	return at, code, true
}

// capture is an io.Writer that keeps the first limit bytes written to it
// and, when tail > 0, the last tail bytes, and counts the rest.
type capture struct {
	limit int
	tail  int

	head  []byte
	end   []byte
	total int64
}

func (c *capture) Write(p []byte) (int, error) {
	n := len(p)
	c.total += int64(n)
	if room := c.limit - len(c.head); room > 0 {
		c.head = append(c.head, p[:min(room, len(p))]...)
	}
	if c.tail > 0 {
		// end is the last tail bytes of the whole stream, whether or not
		// they are in head too.
		if len(p) > c.tail {
			p = p[len(p)-c.tail:]
		}
		c.end = append(c.end, p...)
		if over := len(c.end) - c.tail; over > 0 {
			c.end = append(c.end[:0], c.end[over:]...)
		}
	}
	return n, nil
}

// split separates the command's output from the exit marker. body is the
// start of the output (up to limit bytes of it) and total is how long the
// whole of it was, marker excluded. Without a marker the whole stream is
// output.
//
// The marker is short and always last, so when the stream did not fit in
// head it is wholly inside end, the stream's last maxMarkerLen bytes.
func (c *capture) split(marker string) (body []byte, total int64, code int, ok bool) {
	if c.total == int64(len(c.head)) {
		at, code, ok := parseExitMarker(c.head, marker)
		if !ok {
			return c.head, c.total, 0, false
		}
		return c.head[:at], int64(at), code, true
	}
	at, code, ok := parseExitMarker(c.end, marker)
	if !ok {
		return c.head, c.total, 0, false
	}
	return c.head, c.total - int64(len(c.end)-at), code, true
}

// makeOutput turns up to limit bytes of a stream that was total bytes long
// into something safe to show.
func makeOutput(raw []byte, total int64, limit int) Output {
	if len(raw) > limit {
		raw = raw[:limit]
	}
	o := Output{Bytes: total, Kept: len(raw)}
	text := raw
	if o.Truncated() {
		text = trimIncompleteUTF8(raw)
	}
	if isBinary(text, false) {
		sum := sha256.Sum256(raw)
		o.Binary = true
		o.SHA256 = hex.EncodeToString(sum[:])
		return o
	}
	o.Text = cleanOutput(normalizeNewlines(string(text)))
	return o
}

// isBinary reports whether raw looks like something other than text: it has
// a NUL byte, or bytes that are not UTF-8. When raw was cut short, a
// character the cut split in two does not count.
func isBinary(raw []byte, cut bool) bool {
	if bytes.IndexByte(raw, 0) >= 0 {
		return true
	}
	if cut {
		raw = trimIncompleteUTF8(raw)
	}
	return !utf8.Valid(raw)
}

// trimIncompleteUTF8 drops a single valid incomplete multi-byte UTF-8 sequence
// (1 to 3 bytes) from the end of raw. Invalid non-UTF-8 tails are left intact
// so truncated binary output is not misclassified as text.
func trimIncompleteUTF8(raw []byte) []byte {
	for n := 1; n <= 3 && n <= len(raw); n++ {
		if !utf8.FullRune(raw[len(raw)-n:]) {
			return raw[:len(raw)-n]
		}
	}
	return raw
}

// normalizeNewlines turns the line endings a pty produces (CRLF, and the
// CRCRLF some older devices send) into LF. A carriage return anywhere else
// is left for cleanOutput, which makes it a line break of its own.
func normalizeNewlines(s string) string {
	if !strings.Contains(s, "\r\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for {
		i := strings.Index(s, "\r\n")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(strings.TrimRight(s[:i], "\r"))
		b.WriteByte('\n')
		s = s[i+2:]
	}
}
