package adb

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Processes returns the name of every running process on serial, by PID. For
// an app this is its process name: the package name, or "package:name" for a
// process the manifest names (android:process=":name").
//
// Android 8 and later ship toybox ps, which lists only the shell's own
// processes unless asked for all of them. Older releases ship toolbox ps,
// which lists everything by default and prints just its header when given
// flags it does not know. So when the first form fails or lists nothing,
// plain ps is tried.
//
// An empty listing is an error, never an answer: the caller would take it to
// mean that every process it asked about has exited.
func (c *Client) Processes(ctx context.Context, serial string) (map[int]string, error) {
	out, err := c.output(ctx, "-s", serial, "shell", "ps", "-A", "-o", "PID,NAME")
	if err == nil {
		if procs := parseProcesses(out); len(procs) > 0 {
			return procs, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("adb -s %s shell ps: %w", serial, err)
	}
	out, err = c.output(ctx, "-s", serial, "shell", "ps")
	if err != nil {
		return nil, fmt.Errorf("adb -s %s shell ps: %w", serial, err)
	}
	procs := parseProcesses(out)
	if len(procs) == 0 {
		return nil, fmt.Errorf("adb -s %s shell ps: no processes listed", serial)
	}
	return procs, nil
}

// parseProcesses reads either ps layout. The PID column is found from the
// header. With the two-column "PID NAME" header the name is the rest of the
// row, because a kernel thread's name can contain spaces. In the wider
// toolbox layout the name is the last field: its rows carry a state letter
// the header has no column for, so the header cannot index it.
func parseProcesses(out string) map[int]string {
	procs := make(map[int]string)
	pidCol, columns := -1, 0
	for _, row := range strings.Split(out, "\n") {
		fields := strings.Fields(row)
		if len(fields) == 0 {
			continue
		}
		if pidCol == -1 {
			for i, name := range fields {
				if name == "PID" {
					pidCol, columns = i, len(fields)
				}
			}
			// Anything before the header (a linker warning, say) is skipped.
			continue
		}
		if len(fields) <= pidCol || len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[pidCol])
		if err != nil || pid <= 0 {
			continue
		}
		name := fields[len(fields)-1]
		if columns == 2 {
			name = strings.Join(fields[1:], " ")
		}
		procs[pid] = name
	}
	return procs
}
