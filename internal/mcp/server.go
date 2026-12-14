// Package mcp serves the fleet to an agent over the Model Context Protocol:
// `lazyadb mcp`. Its tools are the CLI's fan-outs (getprop, the props diff,
// shell) plus device and group listings and a logcat snapshot, each one a
// thin layer over the same packages the CLI uses, so a device selection and
// a report mean the same thing to an agent as to a person.
//
// Tools that only read are always there. run_shell, which can change
// anything on a device, is registered only with Options.AllowShell, and even
// then needs the devices named: it never runs on the whole fleet by default.
package mcp

import (
	"context"
	"errors"
	"io"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// serverName identifies this server to connecting clients.
const serverName = "lazyadb"

// instructions is what a client is told about the server as a whole.
const instructions = `lazyadb drives a fleet of Android devices over adb.

Start with list_devices (and list_groups when the user names a group).
Fan-out tools take "serials" and "groups": serials are adb serials, groups
are names from the user's groups.toml, and the two add up. Naming neither
selects every attached device, except for run_shell, which always needs
devices named. A serial adb does not list is reported as "not attached".

Every fan-out answers per device: one device that is unauthorized, offline,
or fails does not fail the call; its entry says why. A call fails as a whole
only when it cannot run at all (adb missing, an unknown group, no device
selected).`

// Options configures a server.
type Options struct {
	// Client runs adb.
	Client *adb.Client
	// GroupsPath is the groups file; empty when there is none to find.
	GroupsPath string
	// AllowShell registers run_shell, which runs arbitrary commands on
	// devices. Off by default: see registerShellTool.
	AllowShell bool
	// Version is reported to clients as this server's version.
	Version string
}

// NewServer builds the MCP server with its tools registered.
func NewServer(opts Options) *sdk.Server {
	server := sdk.NewServer(&sdk.Implementation{Name: serverName, Version: opts.Version},
		&sdk.ServerOptions{Instructions: instructions})
	t := &tools{client: opts.Client, groupsPath: opts.GroupsPath}
	registerReadOnlyTools(server, t)
	if opts.AllowShell {
		registerShellTool(server, t)
	}
	return server
}

// Run serves MCP on in and out (stdin and stdout for `lazyadb mcp`) until
// the client disconnects or ctx ends; both of those are a clean exit.
// Nothing else may write to out: it is the protocol channel.
func Run(ctx context.Context, opts Options, in io.ReadCloser, out io.WriteCloser) error {
	err := NewServer(opts).Run(ctx, &sdk.IOTransport{Reader: in, Writer: out})
	if err != nil && (ctx.Err() != nil || errors.Is(err, io.EOF)) {
		return nil
	}
	return err
}
