package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/collate"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
	"github.com/kevintcoughlin/lazyadb/internal/logbuf"
	"github.com/kevintcoughlin/lazyadb/internal/propdiff"
	"github.com/kevintcoughlin/lazyadb/internal/selection"
)

// Per-device timeouts. The defaults are the CLI's (`props -timeout`,
// `shell -timeout`); unlike the CLI there is no "never", so a hung device
// always hands the call back.
const (
	propsTimeout    = 15 * time.Second
	logcatTimeout   = 15 * time.Second
	shellTimeout    = 30 * time.Second
	maxTimeout      = 10 * time.Minute
	defaultLines    = 200
	maxLines        = 2000
	maxOutputLimit  = 1 << 20
	listDevicesWait = 30 * time.Second
)

// tools holds what every tool handler needs.
type tools struct {
	client     *adb.Client
	groupsPath string
}

// toolError reports a call that could not run at all as a tool result with
// IsError set, so the agent can read why, rather than as a protocol error.
// Per-device failures are never reported this way: they are part of the
// result.
func toolError(err error) (*sdk.CallToolResult, any, error) {
	return &sdk.CallToolResult{
		IsError: true,
		Content: []sdk.Content{&sdk.TextContent{Text: err.Error()}},
	}, nil, nil
}

// toolJSONResult is a tool's answer: v as indented JSON text, which is also
// the structured content. The shapes follow the CLI's -json output.
func toolJSONResult(v any) (*sdk.CallToolResult, any, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("encoding tool result: %w", err)
	}
	return &sdk.CallToolResult{
		Content: []sdk.Content{&sdk.TextContent{Text: string(data)}},
	}, v, nil
}

// selectArgs is the device selection every fan-out tool takes.
type selectArgs struct {
	Serials []string `json:"serials,omitempty" jsonschema:"adb serials, as listed by list_devices; a serial adb does not list is reported as not attached"`
	Groups  []string `json:"groups,omitempty" jsonschema:"device group names from list_groups; their members are added to the serials"`
}

// selection normalizes the arguments the way the CLI's -s and -g do: items
// may hold commas, blanks are dropped, and repeats count once.
func (a selectArgs) selection() selection.Selection {
	return {Serials: splitAll(a.Serials), Groups: splitAll(a.Groups)}
}

// validatedSelection normalizes the selection and rejects a non-empty serials
// or groups list that yields no usable values, so a blank selector never
// silently widens a call to the whole fleet.
func (a selectArgs) validatedSelection() (selection.Selection, error) {
	sel := a.selection()
	if len(a.Serials) > 0 && len(sel.Serials) == 0 {
		return {}, errors.New("serials: expected at least one serial")
	}
	if len(a.Groups) > 0 && len(sel.Groups) == 0 {
		return {}, errors.New("groups: expected at least one group name")
	}
	return sel, nil
}

func splitAll(items []string) []string {
	var out []string
	for _, item := range items {
		for _, s := range selection.SplitList(item) {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// nonEmptyList normalizes a list argument and rejects a non-empty slice that
// yields no usable values, so a blank filter never silently widens a call.
func nonEmptyList(items []string, field, noun string) ([]string, error) {
	out := splitAll(items)
	if len(items) > 0 && len(out) == 0 {
		return nil, fmt.Errorf("%s: expected at least one %s", field, noun)
	}
	return out, nil
}

// timeoutArg turns a timeout_seconds argument into a duration: the default
// when it is missing or not positive, and at most maxTimeout.
func timeoutArg(seconds float64, def time.Duration) time.Duration {
	if !(seconds > 0) {
		return def
	}
	if seconds >= maxTimeout.Seconds() {
		return maxTimeout
	}
	return max(time.Duration(seconds*float64(time.Second)), time.Millisecond)
}

// boundedArg is n when it is positive, def when it is not, and at most
// limit.
func boundedArg(n, def, limit int) int {
	if n <= 0 {
		return def
	}
	return min(n, limit)
}

// parseLevel reads a min_level argument: a logcat level letter or its name.
func parseLevel(s string) (byte, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return 0, nil
	case "v", "verbose":
		return 'V', nil
	case "d", "debug":
		return 'D', nil
	case "i", "info":
		return 'I', nil
	case "w", "warn", "warning":
		return 'W', nil
	case "e", "error":
		return 'E', nil
	case "f", "fatal", "a", "assert":
		return 'F', nil
	}
	return 0, fmt.Errorf("min_level %q: want one of V, D, I, W, E, F (or verbose, debug, info, warn, error, fatal)", s)
}

// attached lists the devices adb knows about.
func (t *tools) attached(ctx context.Context) ([]adb.Device, error) {
	ctx, cancel := context.WithTimeout(ctx, listDevicesWait)
	defer cancel()
	if err := t.client.Ping(ctx); err != nil {
		return nil, err
	}
	return t.client.Devices(ctx)
}

// pick resolves a selection against the attached devices. An empty result
// is an error, as it is for the CLI.
func (t *tools) pick(ctx context.Context, sel selection.Selection) ([]adb.Device, []string, error) {
	devices, err := t.attached(ctx)
	if err != nil {
		return nil, nil, err
	}
	picked, notes, err := sel.Pick(ctx, t.client, t.groupsPath, devices)
	if err != nil {
		return nil, notes, err
	}
	if len(picked) == 0 {
		if len(sel.Groups) > 0 {
			return nil, notes, errors.New("the groups selected no devices")
		}
		return nil, notes, errors.New("no devices attached")
	}
	return picked, notes, nil
}

// groupsArgs are list_groups' arguments.
type groupsArgs struct {
	Groups []string `json:"groups,omitempty" jsonschema:"only these groups (default: every group in the file)"`
}

// getPropsArgs are get_props' arguments.
type getPropsArgs struct {
	selectArgs
	Names          []string `json:"names,omitempty" jsonschema:"exact property names to return, e.g. ro.build.version.sdk"`
	Prefixes       []string `json:"prefixes,omitempty" jsonschema:"return properties starting with any of these, e.g. ro.build. (with neither names nor prefixes every property is returned, which is about a thousand per device)"`
	TimeoutSeconds float64  `json:"timeout_seconds,omitempty" jsonschema:"give up on a device after this long (default 15, max 600)"`
}

// diffPropsArgs are diff_props' arguments.
type diffPropsArgs struct {
	selectArgs
	Prefixes       []string `json:"prefixes,omitempty" jsonschema:"only properties starting with any of these, e.g. ro.build."`
	All            bool     `json:"all,omitempty" jsonschema:"also list properties every device agrees on"`
	TimeoutSeconds float64  `json:"timeout_seconds,omitempty" jsonschema:"give up on a device after this long (default 15, max 600)"`
}

// logcatArgs are read_logcat's arguments.
type logcatArgs struct {
	selectArgs
	Lines          int     `json:"lines,omitempty" jsonschema:"how many of the newest log entries to read from each device, before filtering (logcat -t; default 200, max 2000); an entry with line breaks prints as several lines"`
	Filter         string  `json:"filter,omitempty" jsonschema:"keep entries containing this text (in the message, tag, or a stack frame); pkg:NAME keeps an app's processes and pid:N one process, as in the TUI's filter"`
	MinLevel       string  `json:"min_level,omitempty" jsonschema:"hide entries less severe than this: V, D, I, W, E, or F"`
	TimeoutSeconds float64 `json:"timeout_seconds,omitempty" jsonschema:"give up on a device after this long (default 15, max 600)"`
}

// shellArgs are run_shell's arguments.
type shellArgs struct {
	selectArgs
	Command        string  `json:"command" jsonschema:"one command line for the device's sh, as adb shell takes it; pipes and redirections run on the device"`
	TimeoutSeconds float64 `json:"timeout_seconds,omitempty" jsonschema:"give up on a device whose command has not finished after this long (default 30, max 600)"`
	MaxOutputBytes int     `json:"max_output_bytes,omitempty" jsonschema:"keep at most this many bytes of stdout, and of stderr, per device (default 65536, max 1048576); the rest is counted"`
}

// deviceJSON is one device as list_devices shows it.
type deviceJSON struct {
	Serial      string `json:"serial"`
	State       string `json:"state"`
	Transport   string `json:"transport"`
	Model       string `json:"model,omitempty"`
	Product     string `json:"product,omitempty"`
	Device      string `json:"device,omitempty"`
	TransportID string `json:"transport_id,omitempty"`
}

func newDeviceJSON(d adb.Device) deviceJSON {
	return deviceJSON{
		Serial:      d.Serial,
		State:       d.State,
		Transport:   groups.Transport(d.Serial),
		Model:       d.Model,
		Product:     d.Product,
		Device:      d.Device,
		TransportID: d.TransportID,
	}
}

// groupJSON is one group as list_groups shows it.
type groupJSON struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Serials     []string     `json:"serials"`
	Match       []string     `json:"match"`
	Members     []memberJSON `json:"members"`
	Missing     []string     `json:"missing"`
}

type memberJSON struct {
	Serial string `json:"serial"`
	State  string `json:"state"`
	Model  string `json:"model,omitempty"`
	// Why is how the device got in: "serial", "ro.serialno SERIAL", or the
	// match rule.
	Why string `json:"why"`
}

// propsDeviceJSON is one device's properties as get_props shows them.
type propsDeviceJSON struct {
	Serial string            `json:"serial"`
	State  string            `json:"state"`
	Model  string            `json:"model,omitempty"`
	Error  string            `json:"error,omitempty"`
	Props  map[string]string `json:"props,omitempty"`
}

// logDeviceJSON is one device's log as read_logcat shows it.
type logDeviceJSON struct {
	Serial string `json:"serial"`
	State  string `json:"state"`
	Model  string `json:"model,omitempty"`
	Error  string `json:"error,omitempty"`
	// LinesRead is how many lines were read before filtering.
	LinesRead int        `json:"lines_read"`
	Entries   []logEntry `json:"entries"`
}

type logEntry struct {
	Time  string `json:"time,omitempty"`
	Level string `json:"level,omitempty"`
	Tag   string `json:"tag,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Proc  string `json:"proc,omitempty"`
	Text  string `json:"text"`
	// Frames are the stack frames folded onto the line that threw.
	Frames []string `json:"frames,omitempty"`
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

var readOnly = &sdk.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}

// registerReadOnlyTools registers the tools that are always there: they
// only read from devices and the groups file.
func registerReadOnlyTools(s *sdk.Server, t *tools) {
	sdk.AddTool(s, &sdk.Tool{
		Name: "list_devices",
		Description: "List every device adb knows about, online or not: serial, state (device, unauthorized, " +
			"offline, ...), transport (usb, wifi, emulator), and model. Only devices in state \"device\" can be read.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		devices, err := t.attached(ctx)
		if err != nil {
			return toolError(err)
		}
		out := make([]deviceJSON, 0, len(devices))
		for _, d := range devices {
			out = append(out, newDeviceJSON(d))
		}
		return toolJSONResult(map[string]any{"devices": out})
	})

	sdk.AddTool(s, &sdk.Tool{
		Name: "list_groups",
		Description: "List the device groups in the user's groups.toml and what each comes to on the devices " +
			"attached now: members (with why each is in), and listed serials that are not attached.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, args groupsArgs) (*sdk.CallToolResult, any, error) {
		names := splitAll(args.Groups)
		if len(args.Groups) > 0 && len(names) == 0 {
			return toolError(errors.New("groups: expected at least one group name"))
		}
		cfg, err := selection.LoadGroups(t.groupsPath)
		if err != nil {
			return toolError(err)
		}
		if len(names) == 0 {
			names = cfg.Names()
		}
		gs, err := cfg.Lookup(names)
		if err != nil {
			return toolError(err)
		}
		out := map[string]any{"path": cfg.Path, "exists": cfg.Exists}
		var resolved []groups.Resolution
		var notes []string
		if len(gs) > 0 {
			devices, err := t.attached(ctx)
			if err != nil {
				return toolError(err)
			}
			var props map[string]map[string]string
			props, notes = selection.GroupProps(ctx, t.client, gs, devices)
			resolved = groups.Resolve(gs, devices, props)
		}
		list := make([]groupJSON, 0, len(resolved))
		for _, r := range resolved {
			g := groupJSON{
				Name:        r.Group.Name,
				Description: r.Group.Description,
				Serials:     append([]string{}, r.Group.Serials...),
				Match:       []string{},
				Members:     []memberJSON{},
				Missing:     append([]string{}, r.Missing...),
			}
			for _, rule := range r.Group.Rules {
				g.Match = append(g.Match, rule.String())
			}
			for _, m := range r.Members {
				g.Members = append(g.Members, memberJSON{Serial: m.Device.Serial, State: m.Device.State, Model: m.Device.Model, Why: m.Why})
			}
			list = append(list, g)
		}
		out["groups"] = list
		if len(notes) > 0 {
			out["notes"] = notes
		}
		return toolJSONResult(out)
	})

	sdk.AddTool(s, &sdk.Tool{
		Name: "get_props",
		Description: "Read system properties (getprop) from the selected devices in parallel. A property a " +
			"device does not have is left out of its props. A device that cannot be read has an error instead.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, args getPropsArgs) (*sdk.CallToolResult, any, error) {
		sel, err := args.validatedSelection()
		if err != nil {
			return toolError(err)
		}
		names, err := nonEmptyList(args.Names, "names", "property name")
		if err != nil {
			return toolError(err)
		}
		prefixes, err := nonEmptyList(args.Prefixes, "prefixes", "prefix")
		if err != nil {
			return toolError(err)
		}
		devices, notes, err := t.pick(ctx, sel)
		if err != nil {
			return toolError(err)
		}
		results := fleet.New(t.client, 1).Props(ctx, devices, timeoutArg(args.TimeoutSeconds, propsTimeout), 0)
		out := make([]propsDeviceJSON, 0, len(results))
		for _, r := range results {
			d := propsDeviceJSON{Serial: r.Device.Serial, State: r.Device.State, Model: r.Device.Model, Error: errText(r.Err)}
			if r.Err == nil {
				d.Props = make(map[string]string)
				for name, value := range r.Props {
					if wantProp(name, names, prefixes) {
						d.Props[name] = value
					}
				}
			}
			out = append(out, d)
		}
		return toolJSONResult(withNotes(map[string]any{"devices": out}, notes))
	})

	sdk.AddTool(s, &sdk.Tool{
		Name: "diff_props",
		Description: "Compare getprop across the selected devices, as `lazyadb props -json` does: a curated set " +
			"(manufacturer, model, Android release, API level, security patch, ABIs, fingerprint, build type) " +
			"always, then every property that differs. A property a device lacks has no entry in that property's " +
			"values. Devices that cannot be read are listed with an error.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, args diffPropsArgs) (*sdk.CallToolResult, any, error) {
		sel, err := args.validatedSelection()
		if err != nil {
			return toolError(err)
		}
		prefixes, err := nonEmptyList(args.Prefixes, "prefixes", "prefix")
		if err != nil {
			return toolError(err)
		}
		devices, notes, err := t.pick(ctx, sel)
		if err != nil {
			return toolError(err)
		}
		results := fleet.New(t.client, 1).Props(ctx, devices, timeoutArg(args.TimeoutSeconds, propsTimeout), 0)
		report := propdiff.Compare(results, propdiff.Options{All: args.All, Prefixes: prefixes})
		if report.Devices == nil {
			report.Devices = []propdiff.Device{}
		}
		if report.Properties == nil {
			report.Properties = []propdiff.Property{}
		}
		return toolJSONResult(propsReport{Report: report, Notes: notes})
	})

	sdk.AddTool(s, &sdk.Tool{
		Name: "read_logcat",
		Description: "Read the newest lines of each selected device's log (logcat -d), once; it does not follow " +
			"the log. Java stack traces are folded onto the line that threw, and each entry is named with its " +
			"process where it can be. Times are the device's own clock.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, args logcatArgs) (*sdk.CallToolResult, any, error) {
		level, err := parseLevel(args.MinLevel)
		if err != nil {
			return toolError(err)
		}
		sel, err := args.validatedSelection()
		if err != nil {
			return toolError(err)
		}
		devices, notes, err := t.pick(ctx, sel)
		if err != nil {
			return toolError(err)
		}
		lines := boundedArg(args.Lines, defaultLines, maxLines)
		filter := logbuf.ParseQuery(args.Filter)
		filter.MinLevel = level
		results := fleet.New(t.client, 1).Dump(ctx, devices, lines, timeoutArg(args.TimeoutSeconds, logcatTimeout), 0)
		out := make([]logDeviceJSON, 0, len(results))
		for _, r := range results {
			d := logDeviceJSON{Serial: r.Device.Serial, State: r.Device.State, Model: r.Device.Model,
				Error: errText(r.Err), LinesRead: len(r.Lines), Entries: []logEntry{}}
			buf := logbuf.New(max(len(r.Lines), 1))
			for _, line := range r.Lines {
				buf.Append(line)
			}
			for _, e := range buf.View(filter) {
				d.Entries = append(d.Entries, newLogEntry(e))
			}
			out = append(out, d)
		}
		return toolJSONResult(withNotes(map[string]any{"devices": out}, notes))
	})
}

// propsReport is diff_props' answer: the `lazyadb props -json` report, plus
// the selection's notes.
type propsReport struct {
	propdiff.Report
	Notes []string `json:"notes,omitempty"`
}

// shellReport is run_shell's answer: the `lazyadb shell -json` report, plus
// the selection's notes.
type shellReport struct {
	collate.Report
	Notes []string `json:"notes,omitempty"`
}

func withNotes(out map[string]any, notes []string) map[string]any {
	if len(notes) > 0 {
		out["notes"] = notes
	}
	return out
}

func wantProp(name string, names, prefixes []string) bool {
	if len(names) == 0 && len(prefixes) == 0 {
		return true
	}
	if slices.Contains(names, name) {
		return true
	}
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

func newLogEntry(e *logbuf.Entry) logEntry {
	l := e.Line
	entry := logEntry{Time: l.Stamp, Tag: l.Tag, PID: l.PID, Proc: l.Proc, Text: l.Text, Frames: e.Frames}
	if l.Level != 0 {
		entry.Level = string(l.Level)
	}
	return entry
}

// registerShellTool registers run_shell. Only called with -allow-shell: an
// agent that can run any command on every phone is a different trust model
// from one that can read their logs, so it is opt-in, and even then the
// devices must be named.
func registerShellTool(s *sdk.Server, t *tools) {
	destructive := true
	sdk.AddTool(s, &sdk.Tool{
		Name: "run_shell",
		Description: "STATE-CHANGING: runs an arbitrary shell command on devices, which can install, delete, " +
			"reboot, or change settings. Enabled only because the server was started with -allow-shell. " +
			"Requires serials or groups: it never runs on every device by default. Runs on the named devices " +
			"in parallel and reports each one's outcome (ok, failed, unreachable, timeout), exit code, time, " +
			"and output, as `lazyadb shell -json` does; devices with identical results are grouped. Nothing is " +
			"sent on stdin.",
		Annotations: &sdk.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, args shellArgs) (*sdk.CallToolResult, any, error) {
		command := args.Command
		if strings.TrimSpace(command) == "" {
			return toolError(errors.New("command is empty"))
		}
		sel := args.selection()
		if sel.Empty() {
			return toolError(errors.New("run_shell needs serials or groups: it does not run on every device by default (list_devices shows the serials)"))
		}
		sel, err := args.validatedSelection()
		if err != nil {
			return toolError(err)
		}
		devices, notes, err := t.pick(ctx, sel)
		if err != nil {
			return toolError(err)
		}
		timeout := timeoutArg(args.TimeoutSeconds, shellTimeout)
		opts := adb.ShellOptions{MaxOutput: boundedArg(args.MaxOutputBytes, adb.DefaultMaxOutput, maxOutputLimit)}
		start := time.Now()
		results := fleet.New(t.client, 1).Shell(ctx, devices, command, opts, timeout, 0)
		report := collate.Build(command, results, time.Since(start))
		if report.Devices == nil {
			report.Devices = []collate.Device{}
		}
		if report.Groups == nil {
			report.Groups = []collate.Group{}
		}
		return toolJSONResult(shellReport{Report: report, Notes: notes})
	})
}
