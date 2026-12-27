// Package collate reports one shell command run across a fleet. Running the
// command everywhere is the easy part; a shell loop does that. What a loop
// does not give you is the answer to "did it work, and where did it not":
// the exit status and time per device, devices whose output is identical
// shown once, and a count of ok, failed and unreachable devices.
package collate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// Outcome is how the command went on one device.
type Outcome string

const (
	// OK means the command exited 0.
	OK Outcome = "ok"
	// Failed means the command ran and exited non-zero.
	Failed Outcome = "failed"
	// Unreachable means the device could not be asked, or its connection
	// was lost before the command's exit status came back.
	Unreachable Outcome = "unreachable"
	// TimedOut means the command was still running at the per-device
	// timeout.
	TimedOut Outcome = "timeout"
	// Canceled means the run was interrupted before the device finished.
	Canceled Outcome = "canceled"
)

// Stream is one captured output stream of one device.
type Stream struct {
	// Text is the output, cleaned of control characters. It is empty for
	// binary output.
	Text string `json:"text"`
	// Bytes is how much the device sent.
	Bytes int64 `json:"bytes"`
	// Truncated is true when only the first KeptBytes are in Text.
	Truncated bool `json:"truncated,omitempty"`
	KeptBytes int  `json:"kept_bytes"`
	// Binary output is measured and hashed (SHA256, of the kept bytes)
	// rather than shown.
	Binary bool   `json:"binary,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

func newStream(o adb.Output) *Stream {
	return &Stream{
		Text:      o.Text,
		Bytes:     o.Bytes,
		Truncated: o.Truncated(),
		KeptBytes: o.Kept,
		Binary:    o.Binary,
		SHA256:    o.SHA256,
	}
}

func (s *Stream) empty() bool { return s == nil || s.Bytes == 0 }

// Device is one device's line in the report.
type Device struct {
	Serial  string  `json:"serial"`
	State   string  `json:"state"`
	Model   string  `json:"model,omitempty"`
	Outcome Outcome `json:"outcome"`
	// ExitCode is the command's exit status, or nil when it is not known
	// (the device was unreachable, timed out, or the run was cancelled).
	ExitCode *int `json:"exit_code"`
	// DurationMS is how long the device took; 0 when it was not asked.
	DurationMS int64 `json:"duration_ms"`
	// Error says why the exit status is not known.
	Error string `json:"error,omitempty"`
	// Stdout and Stderr are nil for a device that was never asked. A
	// device that was cut off keeps what it sent before that.
	Stdout *Stream `json:"stdout,omitempty"`
	Stderr *Stream `json:"stderr,omitempty"`

	duration time.Duration
	ran      bool
}

// Group is a set of devices that ran the command with the same result:
// the same outcome, exit status, stdout and stderr.
type Group struct {
	Devices  []string `json:"devices"`
	Outcome  Outcome  `json:"outcome"`
	ExitCode *int     `json:"exit_code"`

	first   int // index of its first device in Report.Devices
	indices []int
}

// Summary counts devices by outcome.
type Summary struct {
	Devices     int `json:"devices"`
	OK          int `json:"ok"`
	Failed      int `json:"failed"`
	Unreachable int `json:"unreachable"`
	TimedOut    int `json:"timed_out"`
	Canceled    int `json:"canceled"`
}

// Report is one command's run across the fleet.
type Report struct {
	Command   string   `json:"command"`
	ElapsedMS int64    `json:"elapsed_ms"`
	Summary   Summary  `json:"summary"`
	Devices   []Device `json:"devices"`
	Groups    []Group  `json:"groups"`
	elapsed   time.Duration
}

// Build makes a report from per-device results, keeping their order.
// elapsed is the wall time of the whole run.
func Build(command string, results []fleet.ShellResult, elapsed time.Duration) Report {
	r := Report{Command: command, elapsed: elapsed, ElapsedMS: elapsed.Milliseconds()}
	for _, res := range results {
		d := Device{
			Serial:     res.Device.Serial,
			State:      res.Device.State,
			Model:      res.Device.Model,
			duration:   res.Duration,
			DurationMS: res.Duration.Milliseconds(),
			ran:        res.Ran,
		}
		if res.Ran {
			d.Stdout = newStream(res.Result.Stdout)
			d.Stderr = newStream(res.Result.Stderr)
		}
		switch {
		case res.Err == nil && res.Result.ExitCode == 0:
			d.Outcome = OK
		case res.Err == nil:
			d.Outcome = Failed
		case res.TimedOut:
			d.Outcome = TimedOut
		case errors.Is(res.Err, context.Canceled):
			d.Outcome = Canceled
		default:
			d.Outcome = Unreachable
		}
		if res.Err == nil {
			code := res.Result.ExitCode
			d.ExitCode = &code
		} else {
			d.Error = res.Err.Error()
		}
		r.Devices = append(r.Devices, d)
		r.Summary.add(d.Outcome)
	}
	r.Groups = group(r.Devices)
	return r
}

func (s *Summary) add(o Outcome) {
	s.Devices++
	switch o {
	case OK:
		s.OK++
	case Failed:
		s.Failed++
	case Unreachable:
		s.Unreachable++
	case TimedOut:
		s.TimedOut++
	case Canceled:
		s.Canceled++
	}
}

// Reached is how many devices ran the command to an exit status or to the
// timeout.
func (s Summary) Reached() int { return s.OK + s.Failed + s.TimedOut }

// NotOK is how many reached devices did not exit 0, counting the
// interrupted ones: what makes the run a failure.
func (s Summary) NotOK() int { return s.Failed + s.TimedOut + s.Canceled }

// String is the summary line, e.g. "3 ok, 1 failed, 0 unreachable". Timed
// out and cancelled devices are only mentioned when there are some.
func (s Summary) String() string {
	line := fmt.Sprintf("%d ok, %d failed, %d unreachable", s.OK, s.Failed, s.Unreachable)
	if s.TimedOut > 0 {
		line += fmt.Sprintf(", %d timed out", s.TimedOut)
	}
	if s.Canceled > 0 {
		line += fmt.Sprintf(", %d canceled", s.Canceled)
	}
	return line
}

// group collects the devices that were asked into groups of identical
// results. The biggest group comes first, so the odd ones out are next to
// the summary; groups of the same size keep device order.
func group(devices []Device) []Group {
	var groups []Group
	index := make(map[string]int)
	for i, d := range devices {
		if !d.ran {
			continue
		}
		key := groupKey(d)
		g, ok := index[key]
		if !ok {
			g = len(groups)
			index[key] = g
			groups = append(groups, Group{Outcome: d.Outcome, ExitCode: d.ExitCode, first: i})
		}
		groups[g].Devices = append(groups[g].Devices, d.Serial)
		groups[g].indices = append(groups[g].indices, i)
	}
	slices.SortStableFunc(groups, func(a, b Group) int { return len(b.Devices) - len(a.Devices) })
	return groups
}

func groupKey(d Device) string {
	code := -1
	if d.ExitCode != nil {
		code = *d.ExitCode
	}
	return fmt.Sprintf("%s %d %s %s", d.Outcome, code, streamKey(d.Stdout), streamKey(d.Stderr))
}

func streamKey(s *Stream) string {
	if s == nil {
		return "-"
	}
	return fmt.Sprintf("%d/%d/%t/%s/%q", s.Bytes, s.KeptBytes, s.Binary, s.SHA256, s.Text)
}

// WriteJSON writes the report as one JSON document.
func (r Report) WriteJSON(w io.Writer) error {
	if r.Devices == nil {
		r.Devices = []Device{}
	}
	if r.Groups == nil {
		r.Groups = []Group{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText writes the report for a person: a line per device with its
// exit status and time, then the output of each group of devices that
// produced the same result, then the summary. maxOutputFlag names the flag
// that raises the output cap, for the truncation marker.
func (r Report) WriteText(w io.Writer, maxOutputFlag string) error {
	tw := &textWriter{w: w}

	serialWidth, statusWidth := 0, 0
	for _, d := range r.Devices {
		serialWidth = max(serialWidth, len(d.Serial))
		statusWidth = max(statusWidth, len(status(d)))
	}
	for _, d := range r.Devices {
		took := ""
		if d.ran {
			took = seconds(d.duration)
		}
		line := fmt.Sprintf("  %-*s  %-*s  %6s", serialWidth, d.Serial, statusWidth, status(d), took)
		if d.Error != "" && d.Outcome != TimedOut {
			line += "  " + d.Error
		}
		tw.printf("%s\n", strings.TrimRight(line, " "))
	}

	for _, g := range r.Groups {
		d := r.Devices[g.first]
		if d.Outcome == Unreachable && d.Stdout.empty() && r.allStderrShownInError(g) {
			// All it printed was adb's own complaint, which the device
			// table already shows.
			continue
		}
		who := strings.Join(g.Devices, ", ")
		if len(g.Devices) > 1 && len(g.Devices) == len(r.Devices) {
			who = fmt.Sprintf("all %d devices", len(g.Devices))
		}
		what := status(d)
		if d.ExitCode == nil {
			what += ", partial output"
		}
		tw.printf("\n==> %s (%s) <==\n", who, what)
		switch {
		case d.Stdout.empty() && d.Stderr.empty():
			tw.printf("(no output)\n")
		case d.Stderr.empty():
			writeStream(tw, d.Stdout, maxOutputFlag)
		default:
			writeStream(tw, d.Stdout, maxOutputFlag)
			tw.printf("[stderr]\n")
			writeStream(tw, d.Stderr, maxOutputFlag)
		}
	}

	tw.printf("\n%s (%s, %s)\n", r.Summary, plural(r.Summary.Devices, "device"), seconds(r.elapsed))
	return tw.err
}

// status is a device's outcome in a few words: "exit 0", "unreachable".
func status(d Device) string {
	switch {
	case d.ExitCode != nil:
		return fmt.Sprintf("exit %d", *d.ExitCode)
	case d.Outcome == TimedOut:
		return "timed out"
	default:
		return string(d.Outcome)
	}
}

func (r Report) allStderrShownInError(g Group) bool {
	if len(g.indices) == 0 {
		return stderrShownInError(r.Devices[g.first])
	}
	for _, idx := range g.indices {
		if !stderrShownInError(r.Devices[idx]) {
			return false
		}
	}
	return true
}

// stderrShownInError reports whether d.Stderr carries nothing beyond what
// d.Error already shows in the device table. Binary or truncated stderr
// always needs its own group block so the hash or truncation notice is not
// dropped.
func stderrShownInError(d Device) bool {
	if d.Stderr.empty() {
		return true
	}
	if d.Stderr.Binary || d.Stderr.Truncated {
		return false
	}
	trimmed := strings.TrimSpace(d.Stderr.Text)
	return trimmed != "" && strings.Contains(d.Error, trimmed)
}

func writeStream(tw *textWriter, s *Stream, maxOutputFlag string) {
	if s.empty() {
		return
	}
	if s.Binary {
		if s.Truncated {
			tw.printf("[binary output: %d bytes; sha256 of the first %d: %s]\n", s.Bytes, s.KeptBytes, s.SHA256)
		} else {
			tw.printf("[binary output: %d bytes, sha256 %s]\n", s.Bytes, s.SHA256)
		}
		return
	}
	tw.printf("%s", s.Text)
	if !strings.HasSuffix(s.Text, "\n") {
		if s.Truncated {
			tw.printf("\n")
		} else {
			tw.printf("\n[no newline at end of output]\n")
		}
	}
	if s.Truncated {
		tw.printf("[... truncated: showing the first %d of %d bytes; raise %s to see more]\n",
			s.KeptBytes, s.Bytes, maxOutputFlag)
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// seconds formats d for a column of times: "0.21s", "12.3s", "95s".
func seconds(d time.Duration) string {
	s := d.Seconds()
	switch {
	case s < 10:
		return fmt.Sprintf("%.2fs", s)
	case s < 100:
		return fmt.Sprintf("%.1fs", s)
	default:
		return fmt.Sprintf("%.0fs", s)
	}
}

// textWriter keeps the first write error, so the report reads as a list of
// lines rather than a list of error checks.
type textWriter struct {
	w   io.Writer
	err error
}

func (t *textWriter) printf(format string, args ...any) {
	if t.err == nil {
		_, t.err = fmt.Fprintf(t.w, format, args...)
	}
}
