package collate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func ran(serial string, code int, stdout string, d time.Duration) fleet.ShellResult {
	return fleet.ShellResult{
		Device:   {Serial: serial, State: "device"},
		Ran:      true,
		Result:   {Exited: true, ExitCode: code, Stdout: text(stdout)},
		Duration: d,
	}
}

func text(s string) adb.Output { return adb.Output{Text: s, Bytes: int64(len(s)), Kept: len(s)} }

func fixture() []fleet.ShellResult {
	dropped := ran("drops", 0, "part", 300*time.Millisecond)
	dropped.Result.Exited = false
	dropped.Err = errors.New("adb -s drops shell: exit status 1: error: closed")
	slow := ran("slow", 0, "", 2*time.Second)
	slow.Result.Exited = false
	slow.Err, slow.TimedOut = errors.New("timed out after 2s"), true
	bad := ran("emulator-5556", 1, "", 150*time.Millisecond)
	bad.Result.Stderr = text("getprop: not found\n")
	return []fleet.ShellResult{
		ran("R5CT30", 0, "36\n", 210*time.Millisecond),
		{Device: {Serial: "ZY22", State: "unauthorized"}, Err: errors.New("unauthorized")},
		dropped,
		ran("emulator-5554", 0, "36\n", 180*time.Millisecond),
		bad,
		slow,
		ran("emulator-5558", 0, "35\n", 170*time.Millisecond),
	}
}

func TestBuildOutcomesAndGroups(t *testing.T) {
	r := Build("getprop ro.build.version.sdk", fixture(), 2*time.Second)
	want := Summary{Devices: 7, OK: 3, Failed: 1, Unreachable: 2, TimedOut: 1}
	if r.Summary != want {
		t.Errorf("summary = %+v, want %+v", r.Summary, want)
	}
	if got := r.Summary.String(); got != "3 ok, 1 failed, 2 unreachable, 1 timed out" {
		t.Errorf("summary line = %q", got)
	}
	var groups []string
	for _, g := range r.Groups {
		groups = append(groups, strings.Join(g.Devices, ","))
	}
	// The two devices that printed the same thing share a group, which
	// comes first; the never-asked ZY22 is in none.
	if got, want := strings.Join(groups, " "), "R5CT30,emulator-5554 drops emulator-5556 slow emulator-5558"; got != want {
		t.Errorf("groups = %q, want %q", got, want)
	}
}

// Same output but a different exit status is a different result.
func TestGroupsSplitOnExitStatus(t *testing.T) {
	r := Build("x", []fleet.ShellResult{ran("a", 0, "same\n", 0), ran("b", 2, "same\n", 0), ran("c", 0, "same\n", 0)}, 0)
	if len(r.Groups) != 2 || len(r.Groups[0].Devices) != 2 || *r.Groups[1].ExitCode != 2 {
		t.Errorf("groups = %+v", r.Groups)
	}
}

func TestCanceled(t *testing.T) {
	res := fleet.ShellResult{Device: {Serial: "a", State: "device"}, Err: fmt.Errorf("adb -s a shell: %w", context.Canceled)}
	r := Build("x", []fleet.ShellResult{res}, 0)
	if r.Devices[0].Outcome != Canceled || r.Summary.NotOK() != 1 || r.Summary.Reached() != 0 {
		t.Errorf("report = %+v", r)
	}
}

func TestWriteText(t *testing.T) {
	var buf bytes.Buffer
	if err := Build("getprop ro.build.version.sdk", fixture(), 2*time.Second).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	want := `  R5CT30         exit 0        0.21s
  ZY22           unreachable          unauthorized
  drops          unreachable   0.30s  adb -s drops shell: exit status 1: error: closed
  emulator-5554  exit 0        0.18s
  emulator-5556  exit 1        0.15s
  slow           timed out     2.00s
  emulator-5558  exit 0        0.17s

==> R5CT30, emulator-5554 (exit 0) <==
36

==> drops (unreachable, partial output) <==
part
[no newline at end of output]

==> emulator-5556 (exit 1) <==
[stderr]
getprop: not found

==> slow (timed out, partial output) <==
(no output)

==> emulator-5558 (exit 0) <==
35

3 ok, 1 failed, 2 unreachable, 1 timed out (7 devices, 2.00s)
`
	if got := buf.String(); got != want {
		t.Errorf("WriteText:\n%s\nwant:\n%s", got, want)
	}
}

func TestWriteTextOneGroupTruncatedAndBinary(t *testing.T) {
	long := adb.Output{Text: "line 0\nline 1\nli", Bytes: 9000, Kept: 16}
	a, b := ran("a", 0, "", 0), ran("b", 0, "", 0)
	a.Result.Stdout, b.Result.Stdout = long, long
	var buf bytes.Buffer
	if err := Build("x", []fleet.ShellResult{a, b}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"==> all 2 devices (exit 0) <==\nline 0\nline 1\nli\n[... truncated: showing the first 16 of 9000 bytes; raise -max-output to see more]\n",
		"2 ok, 0 failed, 0 unreachable (2 devices,",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, buf.String())
		}
	}

	bin := ran("a", 0, "", 0)
	bin.Result.Stdout = adb.Output{Binary: true, Bytes: 6, Kept: 6, SHA256: "abc123"}
	buf.Reset()
	if err := Build("x", []fleet.ShellResult{bin}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "[binary output: 6 bytes, sha256 abc123]\n") || !strings.Contains(buf.String(), "(1 device,") {
		t.Errorf("binary output:\n%s", buf.String())
	}
}

func TestWriteTextUnreachablePreservesBinaryAndTruncatedStderr(t *testing.T) {
	// Binary stderr on a dropped device has empty Text; WriteText must still
	// emit the group block rather than treating "" as already shown in Error.
	binDropped := ran("bin-drop", 0, "", 100*time.Millisecond)
	binDropped.Result.Exited = false
	binDropped.Result.Stderr = adb.Output{Binary: true, Bytes: 12, Kept: 12, SHA256: "deadbeef"}
	binDropped.Err = errors.New("adb -s bin-drop shell: exit status 1")

	var buf bytes.Buffer
	if err := Build("x", []fleet.ShellResult{binDropped}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"==> bin-drop (unreachable, partial output) <==\n",
		"[stderr]\n",
		"[binary output: 12 bytes, sha256 deadbeef]\n",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("binary stderr dropped; missing %q in:\n%s", want, buf.String())
		}
	}

	// Truncated stderr whose kept prefix appears in Error must still print the
	// group block so the truncation notice and byte counts are not lost.
	truncDropped := ran("trunc-drop", 0, "", 100*time.Millisecond)
	truncDropped.Result.Exited = false
	truncDropped.Result.Stderr = adb.Output{Text: "boom", Bytes: 5000, Kept: 4}
	truncDropped.Err = errors.New("adb -s trunc-drop shell: exit status 1: boom")

	buf.Reset()
	if err := Build("x", []fleet.ShellResult{truncDropped}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"==> trunc-drop (unreachable, partial output) <==\n",
		"[stderr]\n",
		"[... truncated: showing the first 4 of 5000 bytes; raise -max-output to see more]\n",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("truncated stderr dropped; missing %q in:\n%s", want, buf.String())
		}
	}

	// Complete single-line adb error stderr and empty stderr on unreachable
	// devices stay suppressed because the device table already carries the error.
	adbErr := ran("adb-err", 0, "", 100*time.Millisecond)
	adbErr.Result.Exited = false
	adbErr.Result.Stderr = text("error: closed\n")
	adbErr.Err = errors.New("adb -s adb-err shell: exit status 1: error: closed")

	emptyErr := ran("empty-err", 0, "", 100*time.Millisecond)
	emptyErr.Result.Exited = false
	emptyErr.Err = errors.New("adb -s empty-err shell: exit status 1")

	buf.Reset()
	if err := Build("x", []fleet.ShellResult{adbErr, emptyErr}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "==> ") {
		t.Errorf("expected redundant unreachable blocks to stay suppressed:\n%s", buf.String())
	}

	// When two unreachable devices share identical stderr, only suppress the
	// group if EVERY device's Error already includes that stderr. Otherwise
	// the second device's stderr would be silently dropped.
	otherErr := ran("other-err", 0, "", 100*time.Millisecond)
	otherErr.Result.Exited = false
	otherErr.Result.Stderr = text("error: closed\n")
	otherErr.Err = errors.New("connection lost")

	buf.Reset()
	if err := Build("x", []fleet.ShellResult{adbErr, otherErr}, 0).WriteText(&buf, "-max-output"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"==> all 2 devices (unreachable, partial output) <==\n",
		"[stderr]\n",
		"error: closed\n",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("unshown stderr for other-err dropped; missing %q in:\n%s", want, buf.String())
		}
	}
}

func TestWriteJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := Build("getprop ro.build.version.sdk", fixture(), 2*time.Second).WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Command string
		Summary Summary
		Devices []struct {
			Serial   string
			Outcome  Outcome
			ExitCode *int `json:"exit_code"`
			Error    string
			Stdout   *Stream
		}
		Groups []Group
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, buf.String())
	}
	if doc.Command != "getprop ro.build.version.sdk" || doc.Summary.Failed != 1 || len(doc.Devices) != 7 || len(doc.Groups) != 5 {
		t.Errorf("document = %+v", doc)
	}
	zy, r5 := doc.Devices[1], doc.Devices[0]
	if zy.ExitCode != nil || zy.Stdout != nil || zy.Outcome != Unreachable || zy.Error != "unauthorized" {
		t.Errorf("unreachable device = %+v", zy)
	}
	if r5.ExitCode == nil || *r5.ExitCode != 0 || r5.Stdout.Text != "36\n" {
		t.Errorf("ok device = %+v", r5)
	}
	if !strings.Contains(buf.String(), `"exit_code": null`) {
		t.Errorf("an unknown exit status should be null:\n%s", buf.String())
	}

	buf.Reset()
	if err := Build("x", nil, 0).WriteJSON(&buf); err != nil || !strings.Contains(buf.String(), `"devices": []`) {
		t.Errorf("empty report: %v\n%s", err, buf.String())
	}
}
