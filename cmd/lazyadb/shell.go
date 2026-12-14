package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/collate"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

const shellUsage = `usage: lazyadb [global flags] shell [flags] [--] COMMAND [ARG ...]

Run one shell command on every attached device (or the serials given with
-s) at once, then report per device: exit status, time, and output. Devices
whose output is identical are shown once, under the list of those devices.
The words of COMMAND are joined with spaces and run by the device's sh, as
'adb shell' does, so quote pipes and redirections to keep them from your own
shell: lazyadb shell 'dumpsys battery | grep level'.

Nothing is sent to the command's stdin. Output past -max-output is counted
but not kept, and binary output is summarized by size and SHA-256.

Exit status: 0 when the command exited 0 on every device that could be
reached; 1 when it failed or timed out on any of them, or when no device
could be reached at all. An unreachable device (unauthorized, offline, not
attached, or dropped mid-run) is reported, but on its own does not fail the
run, as with props.

Flags:
`

// runShell is the shell subcommand: one command fanned out across the
// fleet, reported per device.
func runShell(ctx context.Context, client *adb.Client, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("shell", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "write the report as JSON")
	timeout := fs.Duration("timeout", 30*time.Second, "give up on a device whose command has not finished after this long (0 for never)")
	maxOutput := fs.Int("max-output", adb.DefaultMaxOutput, "keep at most this many `bytes` of stdout, and of stderr, per device")
	var serials []string
	fs.Func("s", "run only on `SERIAL` (repeatable, or comma-separated)", func(value string) error {
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				serials = append(serials, s)
			}
		}
		return nil
	})
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), shellUsage)
		fs.PrintDefaults()
	}
	// Flags stop at the command: in `lazyadb shell ls -l`, -l is ls's.
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
	}
	if fs.NArg() == 0 {
		_, _ = fmt.Fprintln(stderr, "lazyadb shell: no command given")
		fs.Usage()
		return errUsage
	}
	if *maxOutput <= 0 {
		_, _ = fmt.Fprintln(stderr, "lazyadb shell: -max-output must be positive")
		return errUsage
	}
	command := strings.Join(fs.Args(), " ")

	if err := client.Ping(ctx); err != nil {
		return err
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	devices = selectDevices(devices, serials)
	if len(devices) == 0 {
		return errors.New("no devices attached")
	}

	start := time.Now()
	results := fleet.New(client, 1).Shell(ctx, devices, command, adb.ShellOptions{MaxOutput: *maxOutput}, *timeout, 0)
	report := collate.Build(command, results, time.Since(start))
	if *asJSON {
		err = report.WriteJSON(stdout)
	} else {
		err = report.WriteText(stdout, "-max-output")
	}
	if err != nil {
		return err
	}
	switch s := report.Summary; {
	case s.Reached() == 0:
		return errors.New("no device could be reached")
	case s.NotOK() > 0:
		return fmt.Errorf("the command did not succeed on %d of %d devices", s.NotOK(), s.Devices)
	}
	return nil
}
