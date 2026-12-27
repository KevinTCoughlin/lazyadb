package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// PropsResult is one device's system properties, or why they could not be
// read.
type PropsResult struct {
	Device adb.Device
	Props  map[string]string
	Err    error
}

// Props reads every property from each device in parallel. Like Install it
// never stops early: every device gets a result, in serial order, and a
// device that is unauthorized, offline, or drops part-way through reports
// its own error while the rest still answer. A device that is not online is
// not asked at all. timeout bounds each device (<= 0 means none);
// concurrency caps simultaneous reads (<= 0 means one per device).
func (f *Fleet) Props(ctx context.Context, devices []adb.Device, timeout time.Duration, concurrency int) []PropsResult {
	devices = sortedBySerial(devices)
	results := make([]PropsResult, len(devices))
	forEachDevice(ctx, devices, timeout, concurrency, func(ctx context.Context, i int, skip error) {
		r := &results[i]
		r.Device = devices[i]
		if skip != nil {
			r.Err = skip
			return
		}
		r.Props, r.Err = f.client.Getprop(ctx, r.Device.Serial)
		if r.Err != nil && ctx.Err() != nil {
			r.Err = fmt.Errorf("adb -s %s shell getprop: %w", r.Device.Serial, ctx.Err())
		}
	})
	return results
}

// sortedBySerial returns a copy of devices in serial order, with each serial
// kept once, the order every fan-out reports in. For duplicate serials, it
// prefers the first online row (or the first row if none are online).
func sortedBySerial(devices []adb.Device) []adb.Device {
	sorted := slices.Clone(devices)
	slices.SortStableFunc(sorted, func(a, b adb.Device) int {
		if cmp := strings.Compare(a.Serial, b.Serial); cmp != 0 {
			return cmp
		}
		if a.Online() != b.Online() {
			if a.Online() {
				return -1
			}
			return 1
		}
		return 0
	})
	return slices.CompactFunc(sorted, func(a, b adb.Device) bool { return a.Serial == b.Serial })
}

// forEachDevice is the fan-out behind Props and Shell. It calls do once for
// every device, in parallel, and returns when all of them have returned.
//
// For a device that is not online, do gets skip set to its state
// ("unauthorized", "offline", "not attached"), which says it all; it is not
// worth asking. The same goes for a device still waiting for one of the
// concurrency slots when ctx is cancelled: skip is ctx's error. Otherwise
// skip is nil and ctx is bounded by timeout (<= 0 means no bound).
// concurrency caps how many devices run at once (<= 0 means all of them).
func forEachDevice(ctx context.Context, devices []adb.Device, timeout time.Duration, concurrency int,
	do func(ctx context.Context, i int, skip error)) {
	if concurrency <= 0 || concurrency > len(devices) {
		concurrency = max(len(devices), 1)
	}
	slots := make(chan struct{}, concurrency)

	var wg sync.WaitGroup
	for i, d := range devices {
		if !d.Online() {
			do(ctx, i, errors.New(d.State))
			continue
		}
		wg.Go(func() {
			if err := ctx.Err(); err != nil {
				do(ctx, i, err)
				return
			}
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				do(ctx, i, ctx.Err())
				return
			}
			// Re-check after acquiring a slot: Go's select picks randomly when
			// both slots and ctx.Done() are ready.
			if err := ctx.Err(); err != nil {
				do(ctx, i, err)
				return
			}
			runCtx, cancel := ctx, context.CancelFunc(func() {})
			if timeout > 0 {
				runCtx, cancel = context.WithTimeout(ctx, timeout)
			}
			defer cancel()
			do(runCtx, i, nil)
		})
	}
	wg.Wait()
}
