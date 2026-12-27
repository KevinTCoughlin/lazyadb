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
	"unicode"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
	"github.com/kevintcoughlin/lazyadb/internal/selection"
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

// selectFlags is the -s and -g flags shared by props and shell.
type selectFlags struct {
	serials []string
	groups  []string
}

// addFlags registers -s SERIAL and -g/-group NAME on fs.
func (s *selectFlags) addFlags(fs *flag.FlagSet, verb string) {
	fs.Func("s", "only `SERIAL` (repeatable, or comma-separated)", func(value string) error {
		serials := selection.SplitList(value)
		if len(serials) == 0 {
			return errors.New("expected at least one serial")
		}
		s.serials = append(s.serials, serials...)
		return nil
	})
	group := func(value string) error {
		groups := selection.SplitList(value)
		if len(groups) == 0 {
			return errors.New("expected at least one group name")
		}
		s.groups = append(s.groups, groups...)
		return nil
	}
	fs.Func("g", verb+" the devices of group `NAME` (repeatable, or comma-separated; see lazyadb groups)", group)
	fs.Func("group", "the same as -g `NAME`", group)
}

// pick narrows devices to the selection (see selection.Selection.Pick),
// with its notes on stderr.
func (s *selectFlags) pick(ctx context.Context, client *adb.Client, groupsPath string, devices []adb.Device, stderr io.Writer) ([]adb.Device, error) {
	picked, notes, err := selection.Selection{Serials: s.serials, Groups: s.groups}.Pick(ctx, client, groupsPath, devices)
	printNotes(stderr, notes)
	return picked, err
}

func printNotes(stderr io.Writer, notes []string) {
	for _, note := range notes {
		_, _ = fmt.Fprintln(stderr, "lazyadb:", note)
	}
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

	cfg, err := selection.LoadGroups(groupsPath)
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
	props, notes := selection.GroupProps(ctx, client, gs, devices)
	printNotes(stderr, notes)
	resolved := groups.Resolve(gs, devices, props)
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
			tw.printf("  match %s\n", shown(rule.String()))
		}
		for _, m := range r.Members {
			line := fmt.Sprintf("  %-*s  %-*s  %-20s  %s", serialWidth, shown(m.Device.Serial), stateWidth, m.Device.State,
				shown(m.Device.Model), shown(memberReason(m.Why)))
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
	words, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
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
		for _, s := range selection.SplitList(w) {
			if !slices.Contains(serials, s) {
				serials = append(serials, s)
			}
		}
	}
	if groupsPath == "" {
		_, err := selection.LoadGroups("")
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
	_, err = fmt.Fprintf(stdout, "saved group %s (%d %s) to %s\n", name, len(serials), noun, groupsPath)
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
				if d.Online() {
					online[d.Serial] = true
				}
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
			readCtx, cancel := context.WithTimeout(ctx, selection.PropsTimeout)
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
