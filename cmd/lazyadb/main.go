// Command lazyadb is a terminal UI for working with a whole fleet of Android
// devices at once.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
	"github.com/kevintcoughlin/lazyadb/internal/known"
	"github.com/kevintcoughlin/lazyadb/internal/ui"
)

// Build metadata, overridden at release time via -ldflags
// "-X main.version=...". See .goreleaser.yaml. Defaults keep `go build` and
// `go run` working; versionLine fills in module and VCS data when those are
// present, so `go install` still reports a real version.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func versionLine() string {
	v, c, d := buildInfo()
	return fmt.Sprintf("lazyadb %s (commit %s, built %s, %s/%s, %s)",
		v, c, d, runtime.GOOS, runtime.GOARCH, runtime.Version())
}

// buildInfo is the version, commit, and build date: the release -ldflags,
// or failing those the module and VCS data Go recorded.
func buildInfo() (v, c, d string) {
	info, _ := debug.ReadBuildInfo()
	return buildInfoFrom(info)
}

// buildInfoFrom is buildInfo over Go's record of the build, which is nil
// when the binary carries none.
func buildInfoFrom(info *debug.BuildInfo) (v, c, d string) {
	v, c, d = version, commit, date
	if info != nil {
		if v == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if c == "none" && setting.Value != "" {
					c = setting.Value
				}
			case "vcs.time":
				if d == "unknown" && setting.Value != "" {
					d = setting.Value
				}
			}
		}
	}
	return v, c, d
}

// stopSignals end a subcommand by cancelling its context, which kills the
// adb processes it started. Without that, a run ended by SIGTERM (a timeout
// wrapper, a cancelled CI job, an MCP client shutting its server down) or
// SIGHUP (a closed terminal) would leave its adb children running, and the
// commands they carry still running on the devices.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// settleTimeout bounds how long exiting waits for the adb processes still
// running to be killed and reaped.
const settleTimeout = 2 * time.Second

// errUsage reports bad command-line arguments that the flag package has
// already explained, so main exits without printing them again.
var errUsage = errors.New("usage")

// parseInterspersed parses flags on fs even when they appear after positional
// arguments, while stopping flag parsing once "--" appears as a standalone
// option terminator.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		after := fs.Args()
		consumed := len(rest) - len(after)
		if flagTerminated(fs, rest[:consumed]) {
			return append(positional, after...), nil
		}
		if len(after) == 0 {
			return positional, nil
		}
		positional = append(positional, after[0])
		rest = after[1:]
	}
}

// flagTerminated reports whether fs.Parse stopped at a standalone "--"
// terminator in consumed, rather than "--" passed as a flag's value.
func flagTerminated(fs *flag.FlagSet, consumed []string) bool {
	type boolFlagger interface{ IsBoolFlag() bool }
	for i := 0; i < len(consumed); i++ {
		arg := consumed[i]
		if arg == "--" {
			return true
		}
		if strings.Contains(arg, "=") {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		if f := fs.Lookup(name); f != nil {
			if bf, ok := f.Value.(boolFlagger); ok && bf.IsBoolFlag() {
				continue
			}
			i++
		}
	}
	return false
}

const usage = `usage: lazyadb [flags]               open the fleet TUI
       lazyadb [flags] props [...]   diff getprop across devices (lazyadb props -h)
       lazyadb [flags] shell CMD     run CMD on every device, report per device (lazyadb shell -h)
       lazyadb [flags] groups        list device groups, or save one (lazyadb groups -h)
       lazyadb [flags] mcp           serve the fleet to an agent over MCP on stdio (lazyadb mcp -h)

Flags:
`

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "lazyadb:", err)
		os.Exit(1)
	}
}

// loadKnown opens the known-devices store, falling back to an in-memory one
// if we cannot even work out where it should live.
func loadKnown(path string) (*known.Store, error) {
	if path == "" {
		resolved, err := known.DefaultPath()
		if err != nil {
			return known.Load("")
		}
		path = resolved
	}
	return known.Load(path)
}

// run is lazyadb with its arguments (after the program name) and standard
// streams. tui adds options to the TUI's program, so a test can hand it
// keys and a screen; lazyadb itself passes none, which keeps Bubble Tea's
// own terminal handling.
func run(args []string, stdin io.ReadCloser, stdout io.WriteCloser, stderr io.Writer, tui ...tea.ProgramOption) error {
	flags := flag.NewFlagSet("lazyadb", flag.ContinueOnError)
	flags.SetOutput(stderr)
	binary := flags.String("adb", "", "path to the adb binary (default: adb on PATH)")
	poll := flags.Duration("poll", 2*time.Second, "how often to re-scan for attached devices")
	buffer := flags.Int("buffer", 4096, "merged log channel buffer; lines are dropped when the UI falls behind")
	reinstall := flags.Bool("reinstall", true, "pass -r when installing, keeping app data")
	installArgs := flags.String("install-args", "", "extra space-separated flags for adb install, e.g. \"-g -d\"")
	jobs := flags.Int("jobs", 0, "max simultaneous installs; 0 means one per device")
	knownPath := flags.String("known", "", "path to the known wireless devices file (default: user config dir)")
	groupsFile := flags.String("groups-file", "", "path to the device groups file (default: groups.toml in the user config dir)")
	mouse := flags.Bool("mouse", false, "scroll with the mouse wheel; most terminals then need a modifier (often shift) to select text")
	showVersion := flags.Bool("version", false, "print version and exit")
	flags.Usage = func() {
		_, _ = fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		// The flag package has already printed the problem and the usage.
		return errUsage
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, versionLine())
		return nil
	}

	client := adb.New(*binary)
	// Runs last, after whatever was running has had its context cancelled:
	// every path below cancels its own on the way out. Exiting without
	// waiting could leave an adb process running on its own (see Settle).
	defer client.Settle(settleTimeout)
	groupsPath := *groupsFile
	if groupsPath == "" {
		// Unknown only without a home directory; loadGroups says so if a
		// command then needs the file, and the TUI then has no groups.
		groupsPath, _ = groups.DefaultPath()
	}
	if flags.NArg() > 0 {
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		rest := flags.Args()[1:]
		switch flags.Arg(0) {
		case "props":
			return runProps(ctx, client, groupsPath, rest, stdout, stderr)
		case "shell":
			return runShell(ctx, client, groupsPath, rest, stdout, stderr)
		case "groups":
			return runGroups(ctx, client, groupsPath, rest, stdout, stderr)
		case "mcp":
			return runMCP(ctx, client, groupsPath, rest, stdin, stdout, stderr)
		default:
			flags.Usage()
			return fmt.Errorf("unknown command %q", flags.Arg(0))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := client.Ping(ctx); err != nil {
		return err
	}

	f := fleet.New(client, *buffer)
	defer f.Close()

	opts := adb.InstallOptions{
		Reinstall: *reinstall,
		ExtraArgs: strings.Fields(*installArgs),
	}

	// A broken or missing known-devices file costs one re-pair, not a
	// session, so it is reported and otherwise ignored.
	store, err := loadKnown(*knownPath)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "lazyadb:", err)
	}

	programOpts := []tea.ProgramOption{tea.WithAltScreen()}
	if *mouse {
		programOpts = append(programOpts, tea.WithMouseCellMotion())
	}
	programOpts = append(programOpts, tui...)
	program := tea.NewProgram(ui.New(ctx, f, *poll, opts, *jobs, store).WithGroups(groupsPath), programOpts...)
	if _, err := program.Run(); err != nil {
		return err
	}
	return nil
}
