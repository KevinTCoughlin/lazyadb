package fleet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// ShellResult is what one command did on one device.
type ShellResult struct {
	Device adb.Device
	// Ran is true when adb was started for the device; false when it was
	// not online, or the run was cancelled before its turn.
	Ran bool
	// Result holds the exit status and whatever output arrived, even when
	// Err is set.
	Result adb.ShellResult
	// Err is why the exit status is unknown: the device was not online,
	// dropped, or did not finish in time. A command that exits non-zero is
	// not an error; see Result.ExitCode.
	Err error
	// TimedOut is true when the per-device timeout cut the command off.
	TimedOut bool
	// Duration is how long the device took, from starting adb to its exit.
	Duration time.Duration
}

// Shell runs command on each device in parallel, the way Props reads
// properties: every device gets a result, in serial order, and one that is
// unauthorized, offline, drops part-way, or hangs past timeout reports its
// own error while the rest carry on. timeout bounds each device (<= 0 means
// none); concurrency caps simultaneous commands (<= 0 means one per device).
func (f *Fleet) Shell(ctx context.Context, devices []adb.Device, command string, opts adb.ShellOptions,
	timeout time.Duration, concurrency int) []ShellResult {
	devices = sortedBySerial(devices)
	results := make([]ShellResult, len(devices))
	forEachDevice(ctx, devices, timeout, concurrency, func(runCtx context.Context, i int, skip error) {
		r := &results[i]
		r.Device = devices[i]
		if skip != nil {
			r.Err = skip
			return
		}
		r.Ran = true
		start := time.Now()
		r.Result, r.Err = f.client.Shell(runCtx, r.Device.Serial, command, opts)
		r.Duration = time.Since(start)
		if r.Err != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			r.TimedOut = true
			r.Err = fmt.Errorf("timed out after %s", timeout)
		}
	})
	return results
}
