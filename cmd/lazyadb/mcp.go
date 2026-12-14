package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/mcp"
)

const mcpUsage = `usage: lazyadb [global flags] mcp [-allow-shell]

Serve the fleet to an agent (Claude Code, Claude Desktop, or any MCP
client) over the Model Context Protocol on stdin and stdout. The client
starts this command itself; see the README for its configuration.

Read-only tools are always there: list_devices, list_groups, get_props,
diff_props, and read_logcat. run_shell, which runs any command on the
devices it is given, is only there with -allow-shell, and even then it
needs serials or groups: it never runs on every device by default.

Global flags such as -adb and -groups-file go before mcp.

Flags:
`

// runMCP is the mcp subcommand: an MCP server on stdin and stdout until
// the client disconnects.
func runMCP(ctx context.Context, client *adb.Client, groupsPath string, args []string, stdin io.ReadCloser, stdout io.WriteCloser, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	allowShell := fs.Bool("allow-shell", false, "also offer run_shell, which runs arbitrary commands on the devices an agent names")
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), mcpUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "lazyadb mcp: unexpected %q\n", fs.Arg(0))
		fs.Usage()
		return errUsage
	}
	// stdout is the protocol channel: everything for a person goes to
	// stderr, which MCP clients keep in their logs.
	shell := "off (start with -allow-shell to offer run_shell)"
	if *allowShell {
		shell = "on: run_shell can run any command on the devices an agent names"
	}
	_, _ = fmt.Fprintf(stderr, "lazyadb mcp: serving on stdio; shell %s\n", shell)
	v, _, _ := buildInfo()
	return mcp.Run(ctx, mcp.Options{
		Client:     client,
		GroupsPath: groupsPath,
		AllowShell: *allowShell,
		Version:    v,
	}, stdin, stdout)
}
