package fleet

import (
	"context"
	"errors"
	"fmt"
	"sort"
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
	results := make([]PropsResult, len(devices))
	for i, d := range devices {
		results[i].Device = d
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Device.Serial < results[j].Device.Serial })

	if concurrency <= 0 || concurrency > len(results) {
		concurrency = max(len(results), 1)
	}
	slots := make(chan struct{}, concurrency)

	var wg sync.WaitGroup
	for i := range results {
		r := &results[i]
		if !r.Device.Online() {
			// The state says it all: "unauthorized", "offline".
			r.Err = errors.New(r.Device.State)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				r.Err = ctx.Err()
				return
			}
			readCtx, cancel := ctx, context.CancelFunc(func() {})
			if timeout > 0 {
				readCtx, cancel = context.WithTimeout(ctx, timeout)
			}
			defer cancel()
			r.Props, r.Err = f.client.Getprop(readCtx, r.Device.Serial)
			if r.Err != nil && readCtx.Err() != nil {
				r.Err = fmt.Errorf("adb -s %s shell getprop: %w", r.Device.Serial, readCtx.Err())
			}
		}()
	}
	wg.Wait()
	return results
}
