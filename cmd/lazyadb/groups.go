package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
)

const groupsUsage = `usage: lazyadb [global flags] groups [list]
       lazyadb [global flags] groups save [-replace] NAME SERIAL...

list (the default) shows every group in the groups file and the attached
devices each one comes to now, with members that are not attached.

save writes a group of these serials. A serial that is a wifi address
(host:port, or an adb mDNS name) is saved as the device's ro.serialno when
the device is attached, because the port changes on every reconnect. The
file is appended to, never re-encoded, so comments and layout stay; with
-replace, an existing group has only its serials line rewritten.

Use a group with -g NAME on props and shell. The file is TOML:

  [groups.lab]
  description = "the USB hub"
  serials = ["R5CT30XXXXX", "ZY22XXXXXX"]

  [groups.samsungs]
  match = ["manufacturer=samsung transport=usb", "transport=emulator"]

A device is in a group if it is named in serials or matches any one match
rule; every KEY=VALUE term of a rule must hold. Keys: transport (usb, wifi,
emulator), model, manufacturer, serialno, or a property name with a dot,
such as ro.build.type. Values ignore case, a trailing * matches any rest,
and a value with spaces is quoted: model='Pixel 8*'.

Flags:
`

// propsTimeout bounds reading one device's properties to match groups.
const propsTimeout = 15 * time.Second

// selection is the -s and -g flags shared by props and shell.
type selection struct {
	serials []string
	groups  []string
}

// addFlags registers -s SERIAL and -g/-group NAME on fs.
func (s *selection) addFlags(fs *flag.FlagSet, verb string) {
	fs.Func("s", "only `SERIAL` (repeatable, or comma-separated)", func(value string) error {
		s.serials = append(s.serials, splitList(value)...)
		return nil
	})
	group := func(value string) error {
		s.groups = append(s.groups, splitList(value)...)
		return nil
	}
	fs.Func("g", verb+" the devices of group `NAME` (repeatable, or comma-separated; see lazyadb groups)", group)
	fs.Func("group", "the same as -g `NAME`", group)
}

func splitList(value string) []string {
	var out []string
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// pick narrows devices to the selection: the serials (see selectDevices),
// then every member of the groups. With neither, it is every device.
// Notes about groups that come to nothing go to stderr.
func (s *selection) pick(ctx context.Context, client *adb.Client, groupsPath string, devices []adb.Device, stderr io.Writer) ([]adb.Device, error) {
	if len(s.groups) == 0 {
		return selectDevices(devices, s.serials), nil
	}
	cfg, err := loadGroups(groupsPath)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range s.groups {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	gs, err := cfg.Lookup(names)
	if err != nil {
		return nil, err
	}
	resolved := groups.Resolve(gs, devices, readGroupProps(ctx, client, gs, devices, stderr))

	var picked []adb.Device
	if len(s.serials) > 0 {
		picked = selectDevices(devices, s.serials)
	}
	seen := make(map[string]bool)
	for _, d := range picked {
		seen[d.Serial] = true
	}
	add := func(d adb.Device) {
		if !seen[d.Serial] {
			seen[d.Serial] = true
			picked = append(picked, d)
		}
	}
	for _, r := range resolved {
		switch {
		case r.Group.Empty():
			_, _ = fmt.Fprintf(stderr, "lazyadb: group %q is empty: it has no serials and no match rules\n", r.Group.Name)
		case len(r.Members) == 0 && len(r.Missing) == 0:
			_, _ = fmt.Fprintf(stderr, "lazyadb: group %q matches no attached device\n", r.Group.Name)
		}
		for _, m := range r.Members {
			add(m.Device)
		}
		for _, serial := range r.Missing {
			add(adb.Device{Serial: serial, State: "not attached"})
		}
	}
	return picked, nil
}

// loadGroups reads the groups file; with no path configured there are no
// groups to find.
func loadGroups(path string) (*groups.Config, error) {
	if path == "" {
		return nil, errors.New("no groups file: the user config directory is unknown, so pass -groups-file")
	}
	return groups.Load(path)
}

// readGroupProps reads the properties of every online device when the
// groups need them (see groups.NeedsProps), keyed by serial. A device that
// cannot be read is left out, so property rules skip it; stderr says so.
func readGroupProps(ctx context.Context, client *adb.Client, gs []groups.Group, devices []adb.Device, stderr io.Writer) map[string]map[string]string {
	if !groups.NeedsProps(gs, devices) {
		return nil
	}
	var online []adb.Device
	for _, d := range devices {
		if d.Online() {
			online = append(online, d)
		}
	}
	props := make(map[string]map[string]string, len(online))
	for _, r := range fleet.New(client, 1).Props(ctx, online, propsTimeout, 0) {
		if r.Err != nil {
			_, _ = fmt.Fprintf(stderr, "lazyadb: cannot match %s against groups: %v\n", r.Device.Serial, r.Err)
			continue
		}
		props[r.Device.Serial] = r.Props
	}
	return props
}

// runGroups is the groups subcommand: list groups, or save one.
func runGroups(ctx context.Context, client *adb.Client, groupsPath string, args []string, stdout, stderr io.Writer) error {
	usage := func() { _, _ = fmt.Fprint(stderr, groupsUsage) }
	if len(args) > 0 {
		switch args[0] {
		case "list":
			args = args[1:]
		case "save":
			return runGroupsSave(ctx, client, groupsPath, args[1:], stdout, stderr)
		case "-h", "-help", "--help":
			usage()
			return nil
		}
	}
	if len(args) > 0 {
		usage()
		_, _ = fmt.Fprintf(stderr, "\nlazyadb groups: unexpected %q\n", args[0])
		return errUsage
	}

	cfg, err := loadGroups(groupsPath)
	if err != nil {
		return err
	}
	if len(cfg.Groups) == 0 {
		if cfg.Exists {
			_, _ = fmt.Fprintf(stdout, "%s defines no groups\n", cfg.Path)
		} else {
			_, _ = fmt.Fprintf(stdout, "no groups yet: create %s with lazyadb groups save NAME SERIAL...\n", cfg.Path)
		}
		return nil
	}
	if err := client.Ping(ctx); err != nil {
		return err
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return err
	}
	gs, _ := cfg.Lookup(cfg.Names())
	resolved := groups.Resolve(gs, devices, readGroupProps(ctx, client, gs, devices, stderr))
	return writeGroups(stdout, cfg.Path, resolved)
}

// writeGroups lists each group with the devices it comes to.
func writeGroups(w io.Writer, path string, resolved []groups.Resolution) error {
	tw := &lineWriter{w: w}
	tw.printf("groups in %s\n", path)
	serialWidth, stateWidth := 0, len("not attached")
	for _, r := range resolved {
		for _, m := range r.Members {
			serialWidth = max(serialWidth, len(shown(m.Device.Serial)))
			stateWidth = max(stateWidth, len(m.Device.State))
		}
		for _, s := range r.Missing {
			serialWidth = max(serialWidth, len(shown(s)))
		}
	}
	for _, r := range resolved {
		g := r.Group
		tw.printf("\n%s", shown(g.Name))
		attached := len(r.Members)
		switch total := attached + len(r.Missing); {
		case g.Empty():
			tw.printf("  empty: no serials and no match rules")
		case total == 0:
			tw.printf("  no attached device")
		case len(r.Missing) > 0:
			tw.printf("  %d of %d attached", attached, total)
		case attached == 1:
			tw.printf("  1 device")
		default:
			tw.printf("  %d devices", attached)
		}
		if g.Description != "" {
			tw.printf("  (%s)", shown(g.Description))
		}
		tw.printf("\n")
		for _, rule := range g.Rules {
			tw.printf("  match %s\n", rule)
		}
		for _, m := range r.Members {
			line := fmt.Sprintf("  %-*s  %-*s  %-20s  %s", serialWidth, shown(m.Device.Serial), stateWidth, m.Device.State,
				shown(m.Device.Model), memberReason(m.Why))
			tw.printf("%s\n", strings.TrimRight(line, " "))
		}
		for _, s := range r.Missing {
			tw.printf("  %-*s  not attached\n", serialWidth, shown(s))
		}
	}
	return tw.err
}

func memberReason(why string) string {
	switch {
	case why == "serial":
		return ""
	case strings.HasPrefix(why, groups.SerialNoProp+" "):
		return "via " + why
	default:
		return "by " + why
	}
}

// shown keeps text from the file or from adb from steering the terminal.
func shown(s string) string {
	if strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	return strconv.Quote(s)
}

// lineWriter keeps the first write error, so a report can be written
// without checking every line.
type lineWriter struct {
	w   io.Writer
	err error
}

func (l *lineWriter) printf(format string, args ...any) {
	if l.err == nil {
		_, l.err = fmt.Fprintf(l.w, format, args...)
	}
}

// runGroupsSave is `lazyadb groups save [-replace] NAME SERIAL...`.
func runGroupsSave(ctx context.Context, client *adb.Client, groupsPath string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("groups save", flag.ContinueOnError)
	fs.SetOutput(stderr)
	replace := fs.Bool("replace", false, "overwrite the serials of an existing group")
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), groupsUsage)
		fs.PrintDefaults()
	}
	var words []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return errUsage
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		words = append(words, rest[0])
		rest = rest[1:]
	}
	if len(words) < 2 {
		_, _ = fmt.Fprintln(stderr, "lazyadb groups save: want a group name and at least one serial")
		return errUsage
	}
	name := words[0]
	if !groups.ValidName(name) {
		return fmt.Errorf("group name %q: use letters, digits, _ and -, at most 64", name)
	}
	var serials []string
	for _, w := range words[1:] {
		for _, s := range splitList(w) {
			if !slices.Contains(serials, s) {
				serials = append(serials, s)
			}
		}
	}
	if groupsPath == "" {
		_, err := loadGroups("")
		return err
	}

	serials, notes := stableSerials(ctx, client, serials, stderr)
	if err := groups.SaveGroup(groupsPath, name, serials, notes, *replace); err != nil {
		return err
	}
	noun := "serials"
	if len(serials) == 1 {
		noun = "serial"
	}
	_, err := fmt.Fprintf(stdout, "saved group %s (%d %s) to %s\n", name, len(serials), noun, groupsPath)
	return err
}

// stableSerials swaps each attached wifi serial for the device's
// ro.serialno, which survives the port change of the next reconnect, and
// returns a note for each swap. Serials adb is not needed for are left
// alone without starting it.
func stableSerials(ctx context.Context, client *adb.Client, serials []string, stderr io.Writer) ([]string, []string) {
	if !slices.ContainsFunc(serials, groups.Wireless) {
		return serials, nil
	}
	online := make(map[string]bool)
	if client.Ping(ctx) == nil {
		if devices, err := client.Devices(ctx); err == nil {
			for _, d := range devices {
				online[d.Serial] = d.Online()
			}
		}
	}
	var out, notes []string
	for _, s := range serials {
		if !groups.Wireless(s) {
			out = append(out, s)
			continue
		}
		var serialno string
		if online[s] {
			readCtx, cancel := context.WithTimeout(ctx, propsTimeout)
			props, err := client.Getprop(readCtx, s)
			cancel()
			if err == nil {
				serialno = props[groups.SerialNoProp]
			}
		}
		if serialno == "" || serialno == "unknown" || strings.ContainsFunc(serialno, unicode.IsControl) {
			_, _ = fmt.Fprintf(stderr, "lazyadb: %s is a wifi address, and its port changes when the device reconnects; saved as given. Save it while it is attached to store its ro.serialno instead.\n", s)
			out = append(out, s)
			continue
		}
		_, _ = fmt.Fprintf(stderr, "lazyadb: saving %s as its ro.serialno %s, which outlasts the port\n", s, serialno)
		notes = append(notes, groups.Note(serialno, oneLine(s)))
		out = append(out, serialno)
	}
	// The same device named by its USB serial and its wifi address.
	var unique []string
	for _, s := range out {
		if !slices.Contains(unique, s) {
			unique = append(unique, s)
		}
	}
	return unique, notes
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
