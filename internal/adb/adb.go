// Package adb is a thin, dumb wrapper around the adb binary. It knows how to
// enumerate devices and open a logcat stream; it holds no state about the
// fleet and makes no decisions about what to do with a device.
package adb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// DefaultBinary is used when no explicit adb path is configured.
const DefaultBinary = "adb"

// Client runs adb subcommands.
type Client struct {
	Binary string
	// running counts the adb processes started and not yet waited for; see
	// Settle.
	running atomic.Int64
}

// command is exec.CommandContext for adb. The process counts as running,
// for Settle, until done is called, which must come after it has been
// waited for (or failed to start).
func (c *Client) command(ctx context.Context, args ...string) (cmd *exec.Cmd, done func()) {
	c.running.Add(1)
	var once sync.Once
	return exec.CommandContext(ctx, c.Binary, args...), func() { once.Do(func() { c.running.Add(-1) }) }
}

// Settle waits, up to timeout, until every adb process the client started
// has exited and been reaped, and reports whether they all had. Call it
// after cancelling their contexts, before the program exits.
//
// A cancelled context's process is killed from a goroutine of the exec
// package's, which the program exiting can beat. That process then runs on
// with nothing left to stop it: a device listing a wedged adb server never
// answers, or a logcat of a device that has gone quiet, outlived lazyadb.
func (c *Client) Settle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for c.running.Load() > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

// New returns a Client bound to binary, or to adb on PATH when binary is empty.
func New(binary string) *Client {
	if binary == "" {
		binary = DefaultBinary
	}
	return &Client{Binary: binary}
}

// Device is one entry from `adb devices -l`.
type Device struct {
	Serial      string
	State       string
	Model       string
	Product     string
	Device      string
	TransportID string
}

// Online reports whether the device is in a state we can talk to. Devices that
// are unauthorized, offline, or still booting are listed but not tailable.
func (d Device) Online() bool { return d.State == "device" }

// Label is the friendliest name we have for the device.
func (d Device) Label() string {
	if d.Model != "" {
		return strings.ReplaceAll(d.Model, "_", " ")
	}
	return d.Serial
}

// Ping verifies the adb binary is usable, starting the server if needed.
func (c *Client) Ping(ctx context.Context) error {
	if _, err := exec.LookPath(c.Binary); err != nil {
		return fmt.Errorf("adb not found (looked for %q): install the Android platform-tools or pass -adb", c.Binary)
	}
	if _, err := c.output(ctx, "start-server"); err != nil {
		return fmt.Errorf("adb start-server: %w", err)
	}
	return nil
}

// Devices returns every device adb currently knows about, online or not.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	out, err := c.output(ctx, "devices", "-l")
	if err != nil {
		return nil, fmt.Errorf("adb devices: %w", err)
	}
	return parseDevices(out), nil
}

// renamedSerial is what follows the space in the serial of a phone attached
// by its mDNS name after the name was changed to avoid a clash:
// "adb-SERIAL-xyz (2)._adb-tls-connect._tcp". It is the only serial with a
// space in it.
var renamedSerial = regexp.MustCompile(`^\(\d+\)\._adb`)

func parseDevices(out string) []Device {
	var devices []Device
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if serial := fields[0] + " " + fields[1]; len(fields) > 2 && renamedSerial.MatchString(fields[1]) && strings.HasPrefix(line, serial) {
			fields = append([]string{serial}, fields[2:]...)
		}
		d := Device{Serial: fields[0], State: fields[1]}
		rest := fields[2:]
		// The one multi-word state. Its help text that follows has no
		// key:value fields we know, so the loop below skips it.
		if d.State == "no" && len(rest) > 0 && rest[0] == "permissions" {
			d.State = "no permissions"
			rest = rest[1:]
		}
		for _, kv := range rest {
			key, value, ok := strings.Cut(kv, ":")
			if !ok {
				continue
			}
			switch key {
			case "model":
				d.Model = value
			case "product":
				d.Product = value
			case "device":
				d.Device = value
			case "transport_id":
				d.TransportID = value
			}
		}
		devices = append(devices, d)
	}
	return devices
}

// InstallOptions tunes a single `adb install`.
type InstallOptions struct {
	// Reinstall passes -r, keeping app data. This is the normal case in a
	// dev loop; without it adb fails outright when the package is present.
	Reinstall bool
	// ExtraArgs are passed through verbatim before the apk path, e.g. -g to
	// grant runtime permissions or -d to allow a downgrade.
	ExtraArgs []string
}

// Install pushes apk to serial. It returns adb's combined output either way,
// so the caller can show the real failure reason rather than "exit status 1".
func (c *Client) Install(ctx context.Context, serial, apk string, opts InstallOptions) (string, error) {
	args := []string{"-s", serial, "install"}
	if opts.Reinstall {
		args = append(args, "-r")
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, apk)

	cmd, done := c.command(ctx, args...)
	defer done()
	raw, err := cmd.CombinedOutput()
	output := strings.TrimSpace(cleanOutput(string(raw)))
	return output, installError(output, err)
}

// installError normalizes adb's two failure conventions. Older adb exits 0
// and prints "Failure [INSTALL_FAILED_...]"; newer adb exits non-zero. Both
// must be treated as failures, or a fleet install reports false success.
func installError(output string, err error) error {
	if failure := failureReason(output); failure != "" {
		return fmt.Errorf("%s", failure)
	}
	if err != nil {
		if output != "" {
			return fmt.Errorf("%w: %s", err, lastLine(output))
		}
		return err
	}
	return nil
}

func failureReason(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Failure") || strings.HasPrefix(line, "Error:") {
			return line
		}
		if strings.HasPrefix(line, "adb: failed to install") {
			return strings.TrimPrefix(line, "adb: ")
		}
	}
	return ""
}

func lastLine(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Stream is a running `adb logcat` against one device.
type Stream struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	// done ends the process's count in its Client, once Scan has waited
	// for it.
	done func()

	once sync.Once
}

// Logcat starts tailing logcat on serial. The caller owns the returned Stream
// and must Close it; cancelling ctx also tears the subprocess down.
func (c *Client) Logcat(ctx context.Context, serial string, extra ...string) (*Stream, error) {
	args := append([]string{"-s", serial, "logcat", "-v", "brief"}, extra...)
	cmd, done := c.command(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		done()
		return nil, err
	}
	// logcat is chatty on stderr about buffer switches; we don't want it
	// interleaved into the fleet view.
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		done()
		return nil, fmt.Errorf("adb -s %s logcat: %w", serial, err)
	}
	return &Stream{cmd: cmd, stdout: stdout, done: done}, nil
}

// LogcatDump returns the newest lines of serial's log and exits, rather
// than following it: `adb logcat -d -t LINES -v time`. Each line carries
// the device's own timestamp ahead of logcat's "brief" form. Unlike a
// Logcat stream, a device adb cannot reach is an error with adb's reason.
func (c *Client) LogcatDump(ctx context.Context, serial string, lines int) ([]string, error) {
	// Raw, because output turns a carriage return into a line break, which
	// would split a message holding one into two entries.
	out, err := c.rawOutput(ctx, "-s", serial, "logcat", "-d", "-t", strconv.Itoa(max(lines, 1)), "-v", "time")
	if err != nil {
		return nil, fmt.Errorf("adb -s %s logcat -d: %w", serial, err)
	}
	var kept []string
	for _, line := range strings.Split(out, "\n") {
		if line = cleanLine(capLine([]byte(line))); line != "" {
			kept = append(kept, line)
		}
	}
	return kept, nil
}

// MaxLineBytes is the longest log line a Stream passes on whole; a longer
// one is cut there and ends in "…". logd stores at most about 4 KiB per
// entry, so a real line never comes near it. Something that writes far
// longer lines to adb's pipe, though, made every one of the log buffer's
// thousands of entries as long: 64 KiB lines held over a gigabyte.
const MaxLineBytes = 8 << 10

// capLine is a line of at most MaxLineBytes, plus the "…" marking a cut.
// The cut lands on a rune boundary, so it adds no invalid UTF-8.
func capLine(b []byte) string {
	if len(b) <= MaxLineBytes {
		return string(b)
	}
	cut := MaxLineBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return string(b[:cut]) + "…"
}

// Scan calls fn for every line until the stream ends or is closed. It returns
// nil on a clean end-of-stream, including the case where Close killed the
// subprocess.
func (s *Stream) Scan(fn func(string)) error {
	scanner := bufio.NewScanner(s.stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		fn(cleanLine(capLine(scanner.Bytes())))
	}
	err := scanner.Err()
	if err != nil && !errors.Is(err, os.ErrClosed) {
		// The scanner gave up with adb still running: a line past its
		// 1 MiB limit, or a failed read. Nothing reads the pipe any more,
		// so adb would block on it and Wait would never return, and the
		// device's log would stand still for the rest of the session with
		// its tail still counted as running. Stop adb; the caller sees
		// the stream end and can start another.
		_ = s.Close()
	}
	waitErr := s.cmd.Wait()
	s.done()
	// Close shuts the pipe under a blocked read, which surfaces here as
	// os.ErrClosed. That is the documented way to stop a stream, not a
	// read failure.
	if err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	// A killed subprocess is the normal shutdown path, not a failure.
	if waitErr != nil && !errors.Is(waitErr, context.Canceled) {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return nil
		}
		return waitErr
	}
	return nil
}

// Close stops the underlying adb process. It is safe to call more than once.
func (s *Stream) Close() error {
	s.once.Do(func() {
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.stdout.Close()
	})
	return nil
}

func (c *Client) output(ctx context.Context, args ...string) (string, error) {
	out, err := c.rawOutput(ctx, args...)
	if err != nil {
		return "", err
	}
	return cleanOutput(out), nil
}

// reasonOutput is output for commands that print their reason for failing
// on stdout and may still exit non-zero (connect, pair): it keeps stdout
// when the command fails, where output drops it.
func (c *Client) reasonOutput(ctx context.Context, args ...string) (string, error) {
	cmd, done := c.command(ctx, args...)
	defer done()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(cleanOutput(stderr.String())); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
	}
	return cleanOutput(string(out)), err
}

// rawOutput is output without cleaning stdout, for callers whose parser
// needs the carriage returns and line breaks exactly as adb sent them. They
// must clean what they parse out of it before it can reach the terminal.
func (c *Client) rawOutput(ctx context.Context, args ...string) (string, error) {
	cmd, done := c.command(ctx, args...)
	defer done()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(cleanOutput(stderr.String())); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return string(out), nil
}
