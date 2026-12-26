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
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/propdiff"
)

const propsUsage = `usage: lazyadb [global flags] props [flags] [serial ...]

Read getprop from every attached device (or just the serials named, and the
devices of the groups given with -g) and show
the properties that differ between them, after a curated set (model, Android
release, API level, security patch, ABIs, build fingerprint) that is always
shown. A device that cannot be read is reported and the rest still are; the
command fails only when no device could be read.

Flags:
`

// runProps is the props subcommand: a getprop diff across the fleet.
func runProps(ctx context.Context, client *adb.Client, groupsPath string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("props", flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool("all", false, "also list properties every device agrees on")
	asJSON := fs.Bool("json", false, "write the report as JSON")
	timeout := fs.Duration("timeout", 15*time.Second, "give up on a device that has not answered after this long")
	var prefixes []string
	fs.Func("prefix", "only properties starting with `PREFIX` (repeatable, or comma-separated), e.g. ro.build.", func(value string) error {
		for _, p := range strings.Split(value, ",") {
			if p = strings.TrimSpace(p); p != "" {
				prefixes = append(prefixes, p)
			}
		}
		return nil
	})
	var sel selectFlags
	sel.addFlags(fs, "read")
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), propsUsage)
		fs.PrintDefaults()
	}

	// Flags may come after serials too: `lazyadb props SERIAL -json`.
	serials, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
	}
	for _, s := range serials {
		if strings.TrimSpace(s) == "" {
			_, _ = fmt.Fprintln(stderr, "lazyadb props: expected a non-empty serial")
			return errUsage
		}
	}
	sel.serials = append(sel.serials, serials...)

	if err := client.Ping(ctx); err != nil {
		return err
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	devices, err = sel.pick(ctx, client, groupsPath, devices, stderr)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return errors.New(noDevices(sel))
	}

	results := fleet.New(client, 1).Props(ctx, devices, *timeout, 0)
	opts := propdiff.Options{All: *all, Prefixes: prefixes}
	report := propdiff.Compare(results, opts)
	if *asJSON {
		err = report.WriteJSON(stdout)
	} else {
		err = report.WriteText(stdout, opts)
	}
	if err != nil {
		return err
	}
	if report.ReadCount() == 0 {
		return errors.New("no device could be read")
	}
	return nil
}

// noDevices explains an empty selection.
func noDevices(sel selectFlags) string {
	if len(sel.groups) > 0 {
		return "the groups selected no devices"
	}
	return "no devices attached"
}
