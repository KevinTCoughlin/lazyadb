package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// fakeFleet writes a fake adb and a groups file. The fleet:
//
//   - R5CT30, a Samsung on USB, with a short log; any other shell command
//     runs on the host's sh with DEV set to the serial
//   - emulator-5554, a Google emulator, the same
//   - ZY22, unauthorized
//   - 10.0.0.9:5555, on wifi, whose connection drops on every command
//   - with slow set, SLOW1, on USB, which never answers
//
// Every adb call is logged to the returned file.
func fakeFleet(t *testing.T, slow bool) (client *adb.Client, groupsPath, calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	slowFlag := ""
	if slow {
		slowFlag = "1"
	}
	script := `#!/bin/sh
SLOW=` + slowFlag + `
echo "$*" >> '` + calls + `'
case "$*" in
  start-server) exit 0 ;;
  "devices -l") printf 'List of devices attached\nR5CT30 device usb:1-1 product:a16 model:SM_A166U1 device:a16 transport_id:3\nZY22 unauthorized usb:1-2 transport_id:4\nemulator-5554 device product:sdk model:sdk_gphone64 device:emu64 transport_id:5\n10.0.0.9:5555 device model:Pixel_8 transport_id:6\n'; [ -n "$SLOW" ] && echo 'SLOW1 device model:Slow transport_id:7'; exit 0 ;;
  "-s R5CT30 shell getprop") printf '[ro.product.manufacturer]: [samsung]\n[ro.product.model]: [SM-A166U1]\n[ro.build.version.sdk]: [36]\n[ro.build.type]: [user]\n[ro.serialno]: [R5CT30]\n[persist.only.here]: [1]\n'; exit 0 ;;
  "-s emulator-5554 shell getprop") printf '[ro.product.manufacturer]: [Google]\n[ro.product.model]: [sdk_gphone64]\n[ro.build.version.sdk]: [35]\n[ro.build.type]: [userdebug]\n[ro.serialno]: [EMULATOR1]\n'; exit 0 ;;
  "-s R5CT30 logcat -d -t "*" -v time") printf '%s\n' \
    '--------- beginning of main' \
    '12-14 10:00:00.100 I/ActivityManager(  500): Start proc 3121:com.example.app/u0a57 for activity' \
    '12-14 10:00:01.000 D/Example( 3121): hello from the app' \
    '12-14 10:00:02.000 E/AndroidRuntime( 3121): FATAL EXCEPTION: main' \
    '12-14 10:00:02.001 E/AndroidRuntime( 3121): 	at com.example.Foo.bar(Foo.java:42)' \
    '12-14 10:00:03.000 W/Thermal(  777): warm' ; exit 0 ;;
  "-s emulator-5554 logcat -d -t "*" -v time") printf '12-14 09:00:00.000 I/Emu( 42): emulator line\n'; exit 0 ;;
  "-s R5CT30 shell ps -A -o PID,NAME"|"-s emulator-5554 shell ps -A -o PID,NAME") printf 'PID NAME\n500 system_server\n777 thermald\n42 emud\n'; exit 0 ;;
esac
case "$2" in
  R5CT30|emulator-5554) DEV=$2 exec sh -c "$4" ;;
  10.0.0.9:5555) echo "error: closed" >&2; exit 1 ;;
  SLOW1) exec sleep 30 ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(dir, "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	groupsPath = filepath.Join(dir, "groups.toml")
	const file = `[groups.lab]
description = "the hub"
serials = ["R5CT30", "GONE1"]

[groups.emus]
match = ["transport=emulator"]

[groups.samsungs]
match = ["manufacturer=samsung"]

[groups.empty]
`
	if err := os.WriteFile(groupsPath, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	return adb.New(path), groupsPath, calls
}

// connect serves opts on an in-memory transport and returns a connected
// client session.
func connect(t *testing.T, opts Options) *sdk.ClientSession {
	t.Helper()
	ctx := t.Context()
	server := NewServer(opts)
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func fleetSession(t *testing.T, allowShell bool) (*sdk.ClientSession, string) {
	t.Helper()
	return slowFleetSession(t, allowShell, false)
}

// slowFleetSession is fleetSession with SLOW1 attached as well when slow
// is set. It is left out otherwise: group rules read every online device's
// properties, and SLOW1 would hold each such call for the full 15 seconds.
func slowFleetSession(t *testing.T, allowShell, slow bool) (*sdk.ClientSession, string) {
	t.Helper()
	client, groupsPath, calls := fakeFleet(t, slow)
	return connect(t, Options{Client: client, GroupsPath: groupsPath, AllowShell: allowShell, Version: "test"}), calls
}

// call calls a tool and returns its text, failing on a protocol error.
func call(t *testing.T, s *sdk.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d content blocks", name, len(res.Content))
	}
	text, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("%s: content is %T", name, res.Content[0])
	}
	if !res.IsError {
		// The structured content is the same JSON as the text.
		structured, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(structured, &a) != nil || json.Unmarshal([]byte(text.Text), &b) != nil {
			t.Fatalf("%s: result is not JSON:\n%s", name, text.Text)
		}
		if !jsonEqual(a, b) {
			t.Fatalf("%s: structured content differs from the text:\n%s\n%s", name, structured, text.Text)
		}
	}
	return text.Text, res.IsError
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// callJSON calls a tool that must succeed and decodes its result.
func callJSON(t *testing.T, s *sdk.ClientSession, name string, args any, into any) {
	t.Helper()
	text, isErr := call(t, s, name, args)
	if isErr {
		t.Fatalf("%s(%v) failed: %s", name, args, text)
	}
	if err := json.Unmarshal([]byte(text), into); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, text)
	}
}

// callError calls a tool that must fail as a whole and returns why.
func callError(t *testing.T, s *sdk.ClientSession, name string, args any) string {
	t.Helper()
	text, isErr := call(t, s, name, args)
	if !isErr {
		t.Fatalf("%s(%v) succeeded:\n%s", name, args, text)
	}
	return text
}

func toolList(t *testing.T, s *sdk.ClientSession) map[string]*sdk.Tool {
	t.Helper()
	res, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	tools := make(map[string]*sdk.Tool, len(res.Tools))
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

var readOnlyTools = []string{"list_devices", "list_groups", "get_props", "diff_props", "read_logcat"}

func TestInitialize(t *testing.T) {
	s, _ := fleetSession(t, false)
	init := s.InitializeResult()
	if init.ServerInfo.Name != "lazyadb" || init.ServerInfo.Version != "test" {
		t.Errorf("server info = %+v", init.ServerInfo)
	}
	if !strings.Contains(init.Instructions, "run_shell") || init.Capabilities.Tools == nil {
		t.Errorf("initialize = %+v", init)
	}
}

func TestToolsReadOnlyByDefault(t *testing.T) {
	s, calls := fleetSession(t, false)
	tools := toolList(t, s)
	if len(tools) != len(readOnlyTools) {
		t.Errorf("%d tools, want %d", len(tools), len(readOnlyTools))
	}
	for _, name := range readOnlyTools {
		tool := tools[name]
		if tool == nil {
			t.Errorf("read-only tool %q missing", name)
			continue
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", name)
		}
	}
	if tools["run_shell"] != nil {
		t.Error("run_shell registered without -allow-shell")
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("listing tools ran adb")
	}
}

func TestToolsShellOptIn(t *testing.T) {
	s, _ := fleetSession(t, true)
	tools := toolList(t, s)
	shell := tools["run_shell"]
	if shell == nil {
		t.Fatal("run_shell missing with -allow-shell")
	}
	if !strings.HasPrefix(shell.Description, "STATE-CHANGING") {
		t.Errorf("run_shell description does not lead with the warning: %q", shell.Description)
	}
	if a := shell.Annotations; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Errorf("run_shell annotations = %+v", a)
	}
	for _, name := range readOnlyTools {
		if tools[name] == nil {
			t.Errorf("%s missing with -allow-shell", name)
		}
	}
}

func TestListDevices(t *testing.T) {
	s, _ := fleetSession(t, false)
	var out struct {
		Devices []struct {
			Serial, State, Transport, Model, Product, Device string
			TransportID                                      string `json:"transport_id"`
		}
	}
	callJSON(t, s, "list_devices", nil, &out)
	var got []string
	for _, d := range out.Devices {
		got = append(got, d.Serial+"/"+d.State+"/"+d.Transport+"/"+d.Model+"/"+d.TransportID)
	}
	want := "R5CT30/device/usb/SM_A166U1/3 ZY22/unauthorized/usb//4 emulator-5554/device/emulator/sdk_gphone64/5 " +
		"10.0.0.9:5555/device/wifi/Pixel_8/6"
	if strings.Join(got, " ") != want {
		t.Errorf("devices = %v", got)
	}
}

func TestListGroups(t *testing.T) {
	s, _ := fleetSession(t, false)
	type member struct{ Serial, State, Why string }
	type group struct {
		Name, Description       string
		Serials, Match, Missing []string
		Members                 []member
	}
	var out struct {
		Path   string
		Exists bool
		Groups []group
		Notes  []string
	}
	callJSON(t, s, "list_groups", map[string]any{}, &out)
	if !out.Exists || !strings.HasSuffix(out.Path, "groups.toml") {
		t.Errorf("path = %q, exists = %v", out.Path, out.Exists)
	}
	byName := map[string]group{}
	var names []string
	for _, g := range out.Groups {
		byName[g.Name] = g
		names = append(names, g.Name)
	}
	if strings.Join(names, " ") != "empty emus lab samsungs" {
		t.Errorf("groups = %v", names)
	}
	lab := byName["lab"]
	if lab.Description != "the hub" || len(lab.Members) != 1 || lab.Members[0] != (member{"R5CT30", "device", "serial"}) ||
		!slices.Equal(lab.Missing, []string{"GONE1"}) {
		t.Errorf("lab = %+v", lab)
	}
	if sam := byName["samsungs"]; len(sam.Members) != 1 || sam.Members[0].Why != "manufacturer=samsung" {
		t.Errorf("samsungs = %+v", sam)
	}
	if empty := byName["empty"]; empty.Serials == nil || empty.Match == nil || empty.Members == nil || empty.Missing == nil {
		t.Errorf("empty lists should be [], not null: %+v", empty)
	}
	// The property rules read getprop; the devices that cannot be read are
	// named rather than failing the call.
	joined := strings.Join(out.Notes, "\n")
	if !strings.Contains(joined, "cannot match 10.0.0.9:5555 against groups: adb -s 10.0.0.9:5555 shell getprop") {
		t.Errorf("notes = %q", out.Notes)
	}

	var one struct{ Groups []group }
	callJSON(t, s, "list_groups", map[string]any{"groups": []string{"emus"}}, &one)
	if len(one.Groups) != 1 || len(one.Groups[0].Members) != 1 || one.Groups[0].Members[0].Serial != "emulator-5554" {
		t.Errorf("emus = %+v", one.Groups)
	}

	if msg := callError(t, s, "list_groups", map[string]any{"groups": []string{"nope"}}); !strings.Contains(msg, `unknown group "nope"`) ||
		!strings.Contains(msg, "empty, emus, lab, samsungs") {
		t.Errorf("unknown group: %s", msg)
	}
}

func TestListGroupsWithoutAFile(t *testing.T) {
	client, _, _ := fakeFleet(t, false)
	missing := filepath.Join(t.TempDir(), "groups.toml")
	s := connect(t, Options{Client: client, GroupsPath: missing})
	var out struct {
		Exists bool
		Groups []any
	}
	callJSON(t, s, "list_groups", nil, &out)
	if out.Exists || out.Groups == nil || len(out.Groups) != 0 {
		t.Errorf("out = %+v", out)
	}

	s = connect(t, Options{Client: client})
	if msg := callError(t, s, "list_groups", nil); !strings.Contains(msg, "no groups file") {
		t.Errorf("no path: %s", msg)
	}
	if msg := callError(t, s, "get_props", map[string]any{"groups": []string{"lab"}}); !strings.Contains(msg, "no groups file") {
		t.Errorf("no path, with a group: %s", msg)
	}
}

type propsDevice struct {
	Serial, State, Error string
	Props                map[string]string
}

func TestGetProps(t *testing.T) {
	s, _ := fleetSession(t, false)
	var out struct {
		Devices []propsDevice
		Notes   []string
	}
	args := map[string]any{
		"serials":         []string{"R5CT30,ZY22", "emulator-5554", "10.0.0.9:5555", "GONE1", " R5CT30 "},
		"names":           []string{"ro.build.version.sdk", "persist.only.here"},
		"prefixes":        []string{"ro.product."},
		"timeout_seconds": 5,
	}
	callJSON(t, s, "get_props", args, &out)
	bySerial := map[string]propsDevice{}
	var order []string
	for _, d := range out.Devices {
		bySerial[d.Serial] = d
		order = append(order, d.Serial)
	}
	if got := strings.Join(order, " "); got != "10.0.0.9:5555 GONE1 R5CT30 ZY22 emulator-5554" {
		t.Errorf("devices = %q", got)
	}
	r5 := bySerial["R5CT30"]
	if r5.Error != "" || len(r5.Props) != 4 || r5.Props["persist.only.here"] != "1" || r5.Props["ro.product.manufacturer"] != "samsung" {
		t.Errorf("R5CT30 = %+v", r5)
	}
	emu := bySerial["emulator-5554"]
	if _, ok := emu.Props["persist.only.here"]; ok || emu.Props["ro.build.version.sdk"] != "35" {
		t.Errorf("emulator = %+v", emu)
	}
	for serial, want := range map[string]string{"10.0.0.9:5555": "error: closed", "GONE1": "not attached", "ZY22": "unauthorized"} {
		if d := bySerial[serial]; !strings.Contains(d.Error, want) || d.Props != nil {
			t.Errorf("%s = %+v, want error %q", serial, d, want)
		}
	}
}

func TestGetPropsEverything(t *testing.T) {
	s, _ := fleetSession(t, false)
	var out struct{ Devices []propsDevice }
	callJSON(t, s, "get_props", map[string]any{"serials": []string{"emulator-5554"}}, &out)
	if len(out.Devices) != 1 || len(out.Devices[0].Props) != 5 {
		t.Errorf("devices = %+v", out.Devices)
	}
}

// diff_props answers in the shape `lazyadb props -json` writes.
func TestDiffProps(t *testing.T) {
	s, _ := fleetSession(t, false)
	var out struct {
		Devices []struct {
			Serial, State, Model, Error string
		}
		Properties []struct {
			Name             string
			Curated, Differs bool
			Values           map[string]string
		}
		Notes []string
	}
	args := map[string]any{"groups": []string{"lab", "emus", "empty"}, "serials": []string{"ZY22"}}
	callJSON(t, s, "diff_props", args, &out)
	var devices []string
	for _, d := range out.Devices {
		devices = append(devices, d.Serial+"="+d.Error)
	}
	if got := strings.Join(devices, " "); got != "GONE1=not attached R5CT30= ZY22=unauthorized emulator-5554=" {
		t.Errorf("devices = %q", got)
	}
	found := false
	for _, p := range out.Properties {
		if p.Name == "ro.build.version.sdk" {
			found = true
			if !p.Curated || !p.Differs || p.Values["R5CT30"] != "36" || p.Values["emulator-5554"] != "35" {
				t.Errorf("sdk = %+v", p)
			}
		}
		if p.Name == "persist.only.here" {
			if _, ok := p.Values["emulator-5554"]; ok || !p.Differs {
				t.Errorf("a property one device lacks = %+v", p)
			}
		}
	}
	if !found {
		t.Errorf("no ro.build.version.sdk in %+v", out.Properties)
	}
	if !slices.Contains(out.Notes, `group "empty" is empty: it has no serials and no match rules`) {
		t.Errorf("notes = %q", out.Notes)
	}

	var narrowed struct {
		Properties []struct{ Name string }
	}
	callJSON(t, s, "diff_props", map[string]any{"serials": []string{"R5CT30", "emulator-5554"}, "prefixes": []string{"ro.build.type"}, "all": true}, &narrowed)
	if len(narrowed.Properties) != 1 || narrowed.Properties[0].Name != "ro.build.type" {
		t.Errorf("prefix = %+v", narrowed.Properties)
	}
}

type logDevice struct {
	Serial, Error string
	LinesRead     int `json:"lines_read"`
	Entries       []struct {
		Time, Level, Tag, Proc, Text string
		PID                          int
		Frames                       []string
	}
}

func TestReadLogcat(t *testing.T) {
	s, calls := fleetSession(t, false)
	var out struct{ Devices []logDevice }
	callJSON(t, s, "read_logcat", map[string]any{"serials": []string{"R5CT30", "ZY22", "10.0.0.9:5555"}, "lines": 50}, &out)
	if len(out.Devices) != 3 {
		t.Fatalf("devices = %+v", out.Devices)
	}
	wifi, r5, zy := out.Devices[0], out.Devices[1], out.Devices[2]
	if !strings.Contains(wifi.Error, "error: closed") || wifi.Entries == nil {
		t.Errorf("dropped device = %+v", wifi)
	}
	if zy.Error != "unauthorized" {
		t.Errorf("unauthorized device = %+v", zy)
	}
	if r5.Error != "" || r5.LinesRead != 5 || len(r5.Entries) != 4 {
		t.Fatalf("R5CT30 = %+v", r5)
	}
	crash := r5.Entries[2]
	if crash.Time != "12-14 10:00:02.000" || crash.Level != "E" || crash.Tag != "AndroidRuntime" || crash.PID != 3121 ||
		crash.Proc != "com.example.app" || crash.Text != "FATAL EXCEPTION: main" ||
		!slices.Equal(crash.Frames, []string{"at com.example.Foo.bar(Foo.java:42)"}) {
		t.Errorf("crash = %+v", crash)
	}
	if r5.Entries[3].Proc != "thermald" {
		t.Errorf("a PID ps knows was not named: %+v", r5.Entries[3])
	}
	log, _ := os.ReadFile(calls)
	if !strings.Contains(string(log), "-s R5CT30 logcat -d -t 50 -v time\n") {
		t.Errorf("calls:\n%s", log)
	}
}

func TestReadLogcatFilters(t *testing.T) {
	s, calls := fleetSession(t, false)
	for _, tc := range []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"filter": "pkg:com.example.app"}, []string{"hello from the app", "FATAL EXCEPTION: main"}},
		{map[string]any{"filter": "foo.java"}, []string{"FATAL EXCEPTION: main"}},
		{map[string]any{"min_level": "warn"}, []string{"FATAL EXCEPTION: main", "warm"}},
		{map[string]any{"min_level": "E", "filter": "pid:777"}, nil},
	} {
		tc.args["serials"] = []string{"R5CT30"}
		var out struct{ Devices []logDevice }
		callJSON(t, s, "read_logcat", tc.args, &out)
		var got []string
		for _, e := range out.Devices[0].Entries {
			got = append(got, e.Text)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v: entries = %q, want %q", tc.args, got, tc.want)
		}
	}
	// Too many lines is capped, not refused.
	var out struct{ Devices []logDevice }
	callJSON(t, s, "read_logcat", map[string]any{"serials": []string{"R5CT30"}, "lines": 1000000}, &out)
	log, _ := os.ReadFile(calls)
	if !strings.Contains(string(log), "-s R5CT30 logcat -d -t 2000 -v time\n") {
		t.Errorf("calls:\n%s", log)
	}
	if msg := callError(t, s, "read_logcat", map[string]any{"min_level": "loud"}); !strings.Contains(msg, `min_level "loud"`) {
		t.Errorf("bad level: %s", msg)
	}
}

// Every read-only fan-out with no selection reads every device, and a hung
// device costs the call its timeout, not the whole call.
func TestReadOnlyToolsTimeOutPerDevice(t *testing.T) {
	s, _ := slowFleetSession(t, false, true)
	for _, name := range []string{"get_props", "diff_props", "read_logcat"} {
		start := time.Now()
		text, isErr := call(t, s, name, map[string]any{"timeout_seconds": 0.3})
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("%s took %s", name, elapsed)
		}
		var out struct {
			Devices []struct{ Serial, Error string }
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Devices) != 5 {
			t.Errorf("%s: %d devices, want all 5", name, len(out.Devices))
		}
		for _, d := range out.Devices {
			if d.Serial == "SLOW1" && !strings.Contains(d.Error, "deadline exceeded") {
				t.Errorf("%s: SLOW1 error = %q", name, d.Error)
			}
		}
	}
}

func TestSelectionErrors(t *testing.T) {
	s, _ := fleetSession(t, false)
	if msg := callError(t, s, "diff_props", map[string]any{"groups": []string{"emus", "nope"}}); !strings.Contains(msg, `unknown group "nope"`) {
		t.Errorf("unknown group: %s", msg)
	}
	if msg := callError(t, s, "get_props", map[string]any{"groups": []string{"empty"}}); msg != "the groups selected no devices" {
		t.Errorf("empty group: %s", msg)
	}
}

// Passing a non-empty serials or groups list whose items are all blank/commas
// must fail rather than silently widening to the entire fleet or all groups.
func TestRejectEmptySelectors(t *testing.T) {
	s, calls := fleetSession(t, true)
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_props", map[string]any{"serials": []string{""}}, "serials"},
		{"get_props", map[string]any{"groups": []string{" , "}}, "groups"},
		{"diff_props", map[string]any{"serials": []string{",,"}}, "serials"},
		{"diff_props", map[string]any{"groups": []string{""}}, "groups"},
		{"read_logcat", map[string]any{"serials": []string{"   "}}, "serials"},
		{"read_logcat", map[string]any{"groups": []string{", ,"}}, "groups"},
		{"list_groups", map[string]any{"groups": []string{" , "}}, "groups"},
		{"run_shell", map[string]any{"command": "echo hi", "serials": []string{"R5CT30"}, "groups": []string{" , "}}, "groups"},
	} {
		if msg := callError(t, s, tc.tool, tc.args); !strings.Contains(msg, tc.want) {
			t.Errorf("%s(%v): got error %q, want mention of %q", tc.tool, tc.args, msg, tc.want)
		}
	}
	if _, err := os.Stat(calls); err == nil {
		log, _ := os.ReadFile(calls)
		t.Errorf("empty selector calls ran adb:\n%s", log)
	}
}

// Passing a non-empty names or prefixes list whose items are all blank/commas
// must fail rather than silently returning every property on every device.
func TestRejectEmptyPropertyFilters(t *testing.T) {
	s, calls := fleetSession(t, true)
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_props", map[string]any{"names": []string{""}}, "names"},
		{"get_props", map[string]any{"names": []string{" , "}}, "names"},
		{"get_props", map[string]any{"prefixes": []string{",,"}}, "prefixes"},
		{"get_props", map[string]any{"prefixes": []string{"   "}}, "prefixes"},
		{"diff_props", map[string]any{"prefixes": []string{""}}, "prefixes"},
		{"diff_props", map[string]any{"prefixes": []string{" , "}}, "prefixes"},
	} {
		if msg := callError(t, s, tc.tool, tc.args); !strings.Contains(msg, tc.want) {
			t.Errorf("%s(%v): got error %q, want mention of %q", tc.tool, tc.args, msg, tc.want)
		}
	}
	if _, err := os.Stat(calls); err == nil {
		log, _ := os.ReadFile(calls)
		t.Errorf("empty property filter calls ran adb:\n%s", log)
	}
}

func TestNoDevicesAttached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$1\" = devices ] && echo 'List of devices attached'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := connect(t, Options{Client: adb.New(path)})
	var out struct{ Devices []any }
	callJSON(t, s, "list_devices", nil, &out)
	if out.Devices == nil || len(out.Devices) != 0 {
		t.Errorf("devices = %+v, want []", out.Devices)
	}
	if msg := callError(t, s, "get_props", nil); msg != "no devices attached" {
		t.Errorf("get_props: %s", msg)
	}
}

func TestAdbMissing(t *testing.T) {
	s := connect(t, Options{Client: adb.New(filepath.Join(t.TempDir(), "no-adb-here"))})
	for _, name := range []string{"list_devices", "get_props", "read_logcat"} {
		if msg := callError(t, s, name, nil); !strings.Contains(msg, "adb not found") {
			t.Errorf("%s: %s", name, msg)
		}
	}
}

func TestMalformedArguments(t *testing.T) {
	s, calls := fleetSession(t, true)
	for _, tc := range []struct {
		tool string
		args any
		want string
	}{
		{"get_props", map[string]any{"serials": "R5CT30"}, "serials"},
		{"get_props", map[string]any{"serials": []any{1, 2}}, "serials"},
		{"read_logcat", map[string]any{"lines": "lots"}, "lines"},
		{"read_logcat", map[string]any{"lines": 1.5}, "lines"},
		{"diff_props", map[string]any{"all": "yes"}, "all"},
		{"diff_props", map[string]any{"timeout_seconds": "soon"}, "timeout_seconds"},
		{"run_shell", map[string]any{"serials": []string{"R5CT30"}}, "command"},
		{"run_shell", map[string]any{"serials": []string{"R5CT30"}, "command": 7}, "command"},
		{"list_groups", map[string]any{"groups": map[string]any{}}, "groups"},
	} {
		if msg := callError(t, s, tc.tool, tc.args); !strings.Contains(msg, tc.want) {
			t.Errorf("%s(%v): %s", tc.tool, tc.args, msg)
		}
	}
	if _, err := os.Stat(calls); err == nil {
		log, _ := os.ReadFile(calls)
		t.Errorf("malformed calls ran adb:\n%s", log)
	}
	if _, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: "reboot_everything"}); err == nil {
		t.Error("an unknown tool did not fail")
	}
}

// run_shell is not there without -allow-shell, so calling it fails.
func TestShellNotCallableByDefault(t *testing.T) {
	s, calls := fleetSession(t, false)
	if _, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: "run_shell",
		Arguments: map[string]any{"serials": []string{"R5CT30"}, "command": "reboot"}}); err == nil {
		t.Error("run_shell ran without -allow-shell")
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("adb ran")
	}
}

type shellOut struct {
	Command string
	Summary struct {
		Devices, OK, Failed, Unreachable int
		TimedOut                         int `json:"timed_out"`
	}
	Devices []struct {
		Serial, State, Outcome, Error string
		ExitCode                      *int `json:"exit_code"`
		Stdout                        *struct {
			Text      string
			Bytes     int
			Truncated bool
		}
	}
	Groups []struct{ Devices []string }
	Notes  []string
}

func TestRunShell(t *testing.T) {
	s, _ := slowFleetSession(t, true, true)
	var out shellOut
	args := map[string]any{
		"groups":          []string{"emus"},
		"serials":         []string{"R5CT30", "GONE1", "ZY22", "10.0.0.9:5555", "SLOW1"},
		"command":         `echo "sdk on $DEV"; [ "$DEV" = emulator-5554 ] && exit 3; true`,
		"timeout_seconds": 0.5,
	}
	callJSON(t, s, "run_shell", args, &out)
	var got []string
	for _, d := range out.Devices {
		code := "-"
		if d.ExitCode != nil {
			code = string(rune('0' + *d.ExitCode))
		}
		got = append(got, d.Serial+"="+d.Outcome+"/"+code)
	}
	want := "10.0.0.9:5555=unreachable/- GONE1=unreachable/- R5CT30=ok/0 SLOW1=timeout/- ZY22=unreachable/- emulator-5554=failed/3"
	if strings.Join(got, " ") != want {
		t.Errorf("devices = %q\nwant      %q", got, want)
	}
	if out.Summary.Devices != 6 || out.Summary.OK != 1 || out.Summary.Failed != 1 || out.Summary.Unreachable != 3 || out.Summary.TimedOut != 1 {
		t.Errorf("summary = %+v", out.Summary)
	}
	for _, d := range out.Devices {
		if d.Serial == "R5CT30" && (d.Stdout == nil || d.Stdout.Text != "sdk on R5CT30\n") {
			t.Errorf("R5CT30 stdout = %+v", d.Stdout)
		}
	}
	if out.Command != args["command"] || out.Groups == nil {
		t.Errorf("report = %+v", out)
	}
}

func TestRunShellCapsOutput(t *testing.T) {
	s, _ := fleetSession(t, true)
	var out shellOut
	callJSON(t, s, "run_shell", map[string]any{"serials": []string{"R5CT30"}, "command": "echo 0123456789", "max_output_bytes": 4}, &out)
	if so := out.Devices[0].Stdout; so == nil || so.Text != "0123" || so.Bytes != 11 || !so.Truncated {
		t.Errorf("stdout = %+v", so)
	}
}

func TestRunShellNeedsDevicesNamed(t *testing.T) {
	s, calls := fleetSession(t, true)
	for _, args := range []map[string]any{
		{"command": "reboot"},
		{"command": "reboot", "serials": []string{}, "groups": []string{" , "}},
	} {
		if msg := callError(t, s, "run_shell", args); !strings.Contains(msg, "needs serials or groups") {
			t.Errorf("%v: %s", args, msg)
		}
	}
	if msg := callError(t, s, "run_shell", map[string]any{"command": "  ", "serials": []string{"R5CT30"}}); msg != "command is empty" {
		t.Errorf("blank command: %s", msg)
	}
	if msg := callError(t, s, "run_shell", map[string]any{"command": "reboot", "groups": []string{"empty"}}); msg != "the groups selected no devices" {
		t.Errorf("empty group: %s", msg)
	}
	log, _ := os.ReadFile(calls)
	if strings.Contains(string(log), "shell") {
		t.Errorf("a refused run_shell reached a device:\n%s", log)
	}
}

func TestArgumentHelpers(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want time.Duration
	}{
		{0, propsTimeout}, {-1, propsTimeout}, {0.0000001, time.Millisecond}, {2.5, 2500 * time.Millisecond},
		{600, maxTimeout}, {1e300, maxTimeout},
	} {
		if got := timeoutArg(tc.in, propsTimeout); got != tc.want {
			t.Errorf("timeoutArg(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if boundedArg(0, 200, 2000) != 200 || boundedArg(-3, 200, 2000) != 200 || boundedArg(5, 200, 2000) != 5 || boundedArg(9999, 200, 2000) != 2000 {
		t.Error("boundedArg")
	}
	for in, want := range map[string]byte{"": 0, "v": 'V', "Debug": 'D', " info ": 'I', "WARNING": 'W', "e": 'E', "assert": 'F'} {
		if got, err := parseLevel(in); err != nil || got != want {
			t.Errorf("parseLevel(%q) = %q, %v", in, got, err)
		}
	}
	if got := splitAll([]string{"a,b", " a ", "", ",c,", "b"}); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("splitAll = %q", got)
	}
}
