// Command lazyadb is a terminal UI for working with a whole fleet of Android
// devices at once.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	v, c, d = version, commit, date
	if info, ok := debug.ReadBuildInfo(); ok {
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

// errUsage reports bad command-line arguments that the flag package has
// already explained, so main exits without printing them again.
var errUsage = errors.New("usage")

const usage = `usage: lazyadb [flags]               open the fleet TUI
       lazyadb [flags] props [...]   diff getprop across devices (lazyadb props -h)
       lazyadb [flags] shell CMD     run CMD on every device, report per device (lazyadb shell -h)
       lazyadb [flags] groups        list device groups, or save one (lazyadb groups -h)
       lazyadb [flags] mcp           serve the fleet to an agent over MCP on stdio (lazyadb mcp -h)

Flags:
`

func main() {
	if err := run(); err != nil {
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

func run() error {
	binary := flag.String("adb", "", "path to the adb binary (default: adb on PATH)")
	poll := flag.Duration("poll", 2*time.Second, "how often to re-scan for attached devices")
	buffer := flag.Int("buffer", 4096, "merged log channel buffer; lines are dropped when the UI falls behind")
	reinstall := flag.Bool("reinstall", true, "pass -r when installing, keeping app data")
	installArgs := flag.String("install-args", "", "extra space-separated flags for adb install, e.g. \"-g -d\"")
	jobs := flag.Int("jobs", 0, "max simultaneous installs; 0 means one per device")
	knownPath := flag.String("known", "", "path to the known wireless devices file (default: user config dir)")
	groupsFile := flag.String("groups-file", "", "path to the device groups file (default: groups.toml in the user config dir)")
	mouse := flag.Bool("mouse", false, "scroll with the mouse wheel; most terminals then need a modifier (often shift) to select text")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = func() {
		_, _ = fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println(versionLine())
		return nil
	}

	client := adb.New(*binary)
	if flag.NArg() > 0 {
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		groupsPath := *groupsFile
		if groupsPath == "" {
			// Unknown only without a home directory; loadGroups says so
			// if a command then needs the file.
			groupsPath, _ = groups.DefaultPath()
		}
		switch flag.Arg(0) {
		case "props":
			return runProps(ctx, client, groupsPath, flag.Args()[1:], os.Stdout, os.Stderr)
		case "shell":
			return runShell(ctx, client, groupsPath, flag.Args()[1:], os.Stdout, os.Stderr)
		case "groups":
			return runGroups(ctx, client, groupsPath, flag.Args()[1:], os.Stdout, os.Stderr)
		case "mcp":
			return runMCP(ctx, client, groupsPath, flag.Args()[1:], os.Stdin, os.Stdout, os.Stderr)
		default:
			flag.Usage()
			return fmt.Errorf("unknown command %q", flag.Arg(0))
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
		fmt.Fprintln(os.Stderr, "lazyadb:", err)
	}

	programOpts := []tea.ProgramOption{tea.WithAltScreen()}
	if *mouse {
		programOpts = append(programOpts, tea.WithMouseCellMotion())
	}
	program := tea.NewProgram(ui.New(ctx, f, *poll, opts, *jobs, store), programOpts...)
	if _, err := program.Run(); err != nil {
		return err
	}
	return nil
}
