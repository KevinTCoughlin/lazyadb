package collate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// failAfter is a writer that takes n bytes and then fails.
type failAfter struct{ n int }

var errFull = errors.New("disk full")

func (w *failAfter) Write(p []byte) (int, error) {
	if len(p) > w.n {
		n := w.n
		w.n = 0
		return n, errFull
	}
	w.n -= len(p)
	return len(p), nil
}

// FuzzReport builds a report from an arbitrary fleet's results. What each
// device printed is the device's own text, and any mix of outcomes can come
// back from one run. The report must count every device once, put the
// devices that were asked into groups that hold exactly the ones with the
// same result, and write both forms without panicking, whatever is in them.
func FuzzReport(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 0, 0, 1, 0, 1, 0, 1, 1, 2, 1, 4, 5, 0, 0, 3, 0, 2, 0, 0, 2, 5, 0, 0, 0, 4, 0, 6, 0, 0, 0, 0, 1}, "36\n|35\n|getprop: not found\n|part|error: closed|")
	f.Add([]byte{1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0}, "a|a\n|\n")
	f.Add([]byte{0, 0, 2, 2, 0, 1, 3, 0, 2, 2, 9, 3}, "x|\x00\xff|")
	f.Fuzz(func(t *testing.T, script []byte, text string) {
		if len(script) > 6*64 {
			script = script[:6*64]
		}
		words := strings.Split(text, "|")
		word := func(b byte) string { return words[int(b)%len(words)] }
		stream := func(b, flags byte) adb.Output {
			s := word(b)
			o := adb.Output{Text: s, Bytes: int64(len(s)), Kept: len(s)}
			if flags&1 != 0 {
				o.Bytes += int64(flags) // the device sent more than was kept
			}
			if flags&2 != 0 {
				o.Text, o.Binary, o.SHA256 = "", true, fmt.Sprintf("%064x", len(s))
			}
			return o
		}

		var results []fleet.ShellResult
		for i := 0; i+6 <= len(script); i += 6 {
			op := script[i : i+6]
			r := fleet.ShellResult{
				Device:   adb.Device{Serial: fmt.Sprintf("d%d", i/6), State: "device", Model: word(op[5])},
				Ran:      true,
				Duration: time.Duration(op[4]) * 700 * time.Millisecond,
			}
			r.Result.Stdout, r.Result.Stderr = stream(op[2], op[5]), stream(op[3], op[5]>>2)
			switch op[0] % 6 {
			case 0:
				r.Result.Exited = true
			case 1:
				r.Result.Exited, r.Result.ExitCode = true, int(op[1])
			case 2:
				r.Err = errors.New("adb -s x shell: exit status 1: " + word(op[1]))
			case 3:
				r.Err, r.TimedOut = errors.New("timed out after 2s"), true
			case 4:
				r.Err = fmt.Errorf("adb -s x shell: %w", context.Canceled)
			case 5:
				// Never asked: not online.
				r = fleet.ShellResult{Device: adb.Device{Serial: r.Device.Serial, State: "unauthorized"}, Err: errors.New(word(op[1]))}
			}
			results = append(results, r)
		}

		report := Build("cmd "+word(0), results, time.Duration(len(script))*time.Second)

		s := report.Summary
		if s.Devices != len(results) || s.OK+s.Failed+s.Unreachable+s.TimedOut+s.Canceled != len(results) {
			t.Fatalf("summary %+v for %d devices", s, len(results))
		}
		if len(report.Devices) != len(results) {
			t.Fatalf("%d devices reported of %d", len(report.Devices), len(results))
		}

		// Every device that was asked is in exactly one group, and no
		// other is in any.
		groupOf := map[string]int{}
		for g, group := range report.Groups {
			if len(group.Devices) == 0 {
				t.Fatalf("group %d is empty", g)
			}
			if g > 0 && len(group.Devices) > len(report.Groups[g-1].Devices) {
				t.Fatalf("group %d is bigger than the one before it", g)
			}
			for _, serial := range group.Devices {
				if _, twice := groupOf[serial]; twice {
					t.Fatalf("%s is in two groups", serial)
				}
				groupOf[serial] = g
			}
		}
		type result struct {
			outcome Outcome
			code    int
			out     Stream
			err     Stream
		}
		same := map[result]int{}
		for i, d := range report.Devices {
			g, grouped := groupOf[d.Serial]
			if grouped != results[i].Ran {
				t.Fatalf("%s: ran=%v, grouped=%v", d.Serial, results[i].Ran, grouped)
			}
			if (d.ExitCode != nil) != (results[i].Err == nil) {
				t.Fatalf("%s: exit code %v with error %q", d.Serial, d.ExitCode, d.Error)
			}
			if !grouped {
				continue
			}
			key := result{outcome: d.Outcome, code: -1, out: *d.Stdout, err: *d.Stderr}
			if d.ExitCode != nil {
				key.code = *d.ExitCode
			}
			// Devices are in one group exactly when their results are
			// the same.
			if want, seen := same[key]; seen && want != g {
				t.Fatalf("%s has the result of group %d but is in group %d", d.Serial, want, g)
			}
			same[key] = g
			if lead := report.Devices[report.Groups[g].first]; lead.Outcome != d.Outcome || !reflect.DeepEqual(lead.Stdout, d.Stdout) || !reflect.DeepEqual(lead.Stderr, d.Stderr) {
				t.Fatalf("%s is grouped with %s, whose result differs", d.Serial, lead.Serial)
			}
		}
		if len(same) != len(report.Groups) {
			t.Fatalf("%d distinct results in %d groups", len(same), len(report.Groups))
		}

		var js bytes.Buffer
		if err := report.WriteJSON(&js); err != nil {
			t.Fatalf("WriteJSON: %v", err)
		}
		var back struct {
			Summary Summary
			Devices []json.RawMessage
			Groups  []json.RawMessage
		}
		if err := json.Unmarshal(js.Bytes(), &back); err != nil {
			t.Fatalf("WriteJSON wrote invalid JSON: %v", err)
		}
		if back.Summary != s || len(back.Devices) != len(results) || len(back.Groups) != len(report.Groups) || back.Devices == nil || back.Groups == nil {
			t.Fatalf("JSON does not hold the report: %s", js.Bytes())
		}

		var txt bytes.Buffer
		if err := report.WriteText(&txt, "-max-output"); err != nil {
			t.Fatalf("WriteText: %v", err)
		}
		out := txt.String()
		if !strings.HasSuffix(out, "\n") || !strings.Contains(out, s.String()) {
			t.Fatalf("text report does not end with the summary: %q", out)
		}
		for _, d := range report.Devices {
			if !strings.Contains(out, "  "+d.Serial+" ") && !strings.Contains(out, "  "+d.Serial+"\n") {
				t.Fatalf("%s has no row in %q", d.Serial, out)
			}
		}
		// A write that fails part-way is reported, not swallowed.
		if txt.Len() > 0 {
			if err := report.WriteText(&failAfter{n: len(text) % txt.Len()}, "-max-output"); !errors.Is(err, errFull) {
				t.Fatalf("WriteText to a full disk = %v", err)
			}
		}
	})
}
