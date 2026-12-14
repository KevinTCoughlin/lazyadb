package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// serveMCP runs runMCP with args on in-memory pipes standing in for stdin
// and stdout, connects an MCP client to them, and returns the session and
// a channel that gets runMCP's result.
func serveMCP(t *testing.T, args []string, stderr io.Writer) (*sdk.ClientSession, <-chan error) {
	t.Helper()
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- runMCP(t.Context(), shellFleet(t), "", args, serverIn, serverOut, stderr)
	}()
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client"}, nil)
	session, err := client.Connect(t.Context(), &sdk.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return session, done
}

func TestRunMCP(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		withShell bool
	}{{nil, false}, {[]string{"-allow-shell"}, true}} {
		var stderr bytes.Buffer
		session, done := serveMCP(t, tc.args, &stderr)
		init := session.InitializeResult()
		if init.ServerInfo.Name != "lazyadb" || init.ServerInfo.Version == "" {
			t.Errorf("server info = %+v", init.ServerInfo)
		}
		tools, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools.Tools {
			names = append(names, tool.Name)
		}
		if got := strings.Contains(strings.Join(names, " "), "run_shell"); got != tc.withShell {
			t.Errorf("%v: tools = %v", tc.args, names)
		}
		res, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "list_devices"})
		if err != nil || res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"serial": "R5CT30"`) {
			t.Errorf("list_devices = %+v, %v", res, err)
		}
		// The client hanging up is a clean exit.
		_ = session.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%v: runMCP = %v", tc.args, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v: runMCP did not return after the client hung up", tc.args)
		}
		if !strings.Contains(stderr.String(), "lazyadb mcp: serving on stdio") {
			t.Errorf("stderr = %q", stderr.String())
		}
	}
}

func TestRunMCPStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	serverIn, _ := io.Pipe()
	_, serverOut := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- runMCP(ctx, shellFleet(t), "", nil, serverIn, serverOut, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("runMCP = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runMCP did not return when its context ended")
	}
}

func TestRunMCPUsage(t *testing.T) {
	for _, args := range [][]string{{"-nope"}, {"extra"}} {
		var stderr bytes.Buffer
		err := runMCP(context.Background(), shellFleet(t), "", args, io.NopCloser(strings.NewReader("")), nopWriteCloser{io.Discard}, &stderr)
		if err != errUsage || !strings.Contains(stderr.String(), "usage: lazyadb [global flags] mcp") {
			t.Errorf("runMCP(%q) = %v\n%s", args, err, stderr.String())
		}
	}
	var stderr bytes.Buffer
	if err := runMCP(context.Background(), shellFleet(t), "", []string{"-h"}, nil, nil, &stderr); err != nil || !strings.Contains(stderr.String(), "-allow-shell") {
		t.Errorf("-h = %v\n%s", err, stderr.String())
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
