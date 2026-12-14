package fleet

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// DumpResult is the newest lines of one device's log, or why they could not
// be read.
type DumpResult struct {
	Device adb.Device
	Lines  []Line
	Err    error
}

// Dump reads the newest lines of each device's log in parallel, the way
// Props reads properties: every device gets a result, in serial order, and
// one that is unauthorized, offline, drops, or hangs past timeout reports its
// own error while the rest still answer. Lines are parsed as a tail's are,
// and stamped with their process names the same way, so "pkg:" filters work
// on a dump too. timeout bounds each device (<= 0 means none); concurrency
// caps simultaneous reads (<= 0 means one per device).
func (f *Fleet) Dump(ctx context.Context, devices []adb.Device, lines int, timeout time.Duration, concurrency int) []DumpResult {
	devices = sortedBySerial(devices)
	results := make([]DumpResult, len(devices))
	forEachDevice(ctx, devices, timeout, concurrency, func(ctx context.Context, i int, skip error) {
		r := &results[i]
		r.Device = devices[i]
		if skip != nil {
			r.Err = skip
			return
		}
		serial := r.Device.Serial
		raw, err := f.client.LogcatDump(ctx, serial, lines)
		if err != nil {
			r.Err = err
			if ctx.Err() != nil {
				r.Err = fmt.Errorf("adb -s %s logcat -d: %w", serial, ctx.Err())
			}
			return
		}
		procs := newProcTable(func() (map[int]string, bool) {
			scanCtx, cancel := context.WithTimeout(ctx, procScanTimeout)
			defer cancel()
			found, err := f.client.Processes(scanCtx, serial)
			return found, err == nil
		})
		for _, text := range raw {
			if strings.HasPrefix(text, "--------- ") {
				// "--------- beginning of main": logcat's own marker.
				continue
			}
			line := parseStampedLine(serial, text)
			procs.stamp(&line)
			r.Lines = append(r.Lines, line)
		}
	})
	return results
}

// stampPrefix is the device time logcat's "time" format puts ahead of the
// brief form: "12-14 10:00:00.123 ".
var stampPrefix = regexp.MustCompile(`^(\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?) +`)

// parseStampedLine parses one line of `logcat -v time`. A line without the
// time prefix is parsed as brief, which keeps anything it does not
// understand verbatim.
func parseStampedLine(serial, raw string) Line {
	m := stampPrefix.FindStringSubmatch(raw)
	if m == nil {
		return parseLine(serial, raw)
	}
	line := parseLine(serial, raw[len(m[0]):])
	line.Stamp = m[1]
	return line
}
