package adb

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// scriptADB writes a fake adb that records its arguments, one per line, to
// the returned log file and then runs body.
func scriptADB(t *testing.T, body string) (bin, argLog string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "adb")
	argLog = filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + argLog + "'; done\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argLog
}

func readArgs(t *testing.T, argLog string) []string {
	t.Helper()
	raw, err := os.ReadFile(argLog)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func TestNewDefaultsToADBOnPath(t *testing.T) {
	if got := New("").Binary; got != DefaultBinary {
		t.Errorf("New(\"\").Binary = %q, want %q", got, DefaultBinary)
	}
}

func TestPing(t *testing.T) {
	ctx := context.Background()

	err := New(filepath.Join(t.TempDir(), "no-such-adb")).Ping(ctx)
	if err == nil || !strings.Contains(err.Error(), "adb not found") {
		t.Errorf("missing binary: err = %v", err)
	}

	bin, args := scriptADB(t, "exit 0")
	if err := New(bin).Ping(ctx); err != nil {
		t.Errorf("Ping = %v", err)
	}
	if got := readArgs(t, args); !slices.Equal(got, []string{"start-server"}) {
		t.Errorf("args = %q", got)
	}

	bin, _ = scriptADB(t, `echo "* daemon failed to start" >&2; exit 1`)
	err = New(bin).Ping(ctx)
	if err == nil || !strings.Contains(err.Error(), "start-server") || !strings.Contains(err.Error(), "daemon failed to start") {
		t.Errorf("failing server: err = %v, want adb's reason", err)
	}
}

func TestDevices(t *testing.T) {
	bin, args := scriptADB(t, `printf 'List of devices attached\r\nR5CT30 device usb:1-1 product:a model:Galaxy_A16 device:a transport_id:3\r\n10.0.0.5:5555\toffline transport_id:4\r\n'`)
	got, err := New(bin).Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := readArgs(t, args); !slices.Equal(a, []string{"devices", "-l"}) {
		t.Errorf("args = %q", a)
	}
	want := []Device{
		{Serial: "R5CT30", State: "device", Model: "Galaxy_A16", Product: "a", Device: "a", TransportID: "3"},
		{Serial: "10.0.0.5:5555", State: "offline", TransportID: "4"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Devices = %+v\nwant %+v", got, want)
	}
}

func TestDevicesErrorCarriesStderr(t *testing.T) {
	// The reason is cleaned before it reaches the terminal.
	bin, _ := scriptADB(t, `printf 'cannot connect to daemon\033[2J\n' >&2; exit 1`)
	_, err := New(bin).Devices(context.Background())
	if err == nil {
		t.Fatal("Devices succeeded")
	}
	if !strings.Contains(err.Error(), "cannot connect to daemon") || strings.Contains(err.Error(), "\033") {
		t.Errorf("err = %q, want adb's reason without the escape", err)
	}
}

func TestInstallArguments(t *testing.T) {
	bin, args := scriptADB(t, `echo "Performing Streamed Install"; echo Success`)
	out, err := New(bin).Install(context.Background(), "R5CT30", "/tmp/app.apk", InstallOptions{Reinstall: true, ExtraArgs: []string{"-g", "-d"}})
	if err != nil {
		t.Fatalf("Install = %v", err)
	}
	if !strings.HasSuffix(out, "Success") {
		t.Errorf("output = %q", out)
	}
	want := []string{"-s", "R5CT30", "install", "-r", "-g", "-d", "/tmp/app.apk"}
	if got := readArgs(t, args); !slices.Equal(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestInstallFailureOnStdoutWithZeroExit(t *testing.T) {
	bin, args := scriptADB(t, `echo "Failure [INSTALL_FAILED_VERSION_DOWNGRADE]"`)
	_, err := New(bin).Install(context.Background(), "s", "a.apk", InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "INSTALL_FAILED_VERSION_DOWNGRADE") {
		t.Errorf("err = %v", err)
	}
	if got := readArgs(t, args); slices.Contains(got, "-r") {
		t.Errorf("args %q carry -r without Reinstall", got)
	}
}

func TestInstallFailureOnStderr(t *testing.T) {
	// adb install mixes streams; CombinedOutput keeps the reason either way.
	bin, _ := scriptADB(t, `echo "adb: failed to install a.apk: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]" >&2; exit 1`)
	out, err := New(bin).Install(context.Background(), "s", "a.apk", InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "INSUFFICIENT_STORAGE") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(out, "INSUFFICIENT_STORAGE") {
		t.Errorf("output = %q, want adb's text for the detail view", out)
	}
}

func TestLogcatStreamsCleanLines(t *testing.T) {
	bin, args := scriptADB(t, `printf 'I/ActivityManager( 123): start\r\nE/Bad( 1): \033]52;c;x\007boom\n'`)
	stream, err := New(bin).Logcat(context.Background(), "R5CT30", "-T", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()

	var lines []string
	if err := stream.Scan(func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatalf("Scan = %v", err)
	}
	if len(lines) != 2 || strings.ContainsAny(strings.Join(lines, ""), "\033\007\r") {
		t.Errorf("lines = %q, want two lines with control characters neutralised", lines)
	}
	want := []string{"-s", "R5CT30", "logcat", "-v", "brief", "-T", "1"}
	if got := readArgs(t, args); !slices.Equal(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
}

func TestLogcatEndsCleanlyWhenADBExitsNonZero(t *testing.T) {
	// A device unplugged mid-stream makes adb exit 1. The stream just ends;
	// the fleet notices the device is gone on its next refresh.
	bin, _ := scriptADB(t, `echo "I/x( 1): last"; echo "error: device offline" >&2; exit 1`)
	stream, err := New(bin).Logcat(context.Background(), "s")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := stream.Scan(func(string) { n++ }); err != nil {
		t.Errorf("Scan = %v, want nil at end of stream", err)
	}
	if n != 1 {
		t.Errorf("got %d lines, want 1", n)
	}
}

func TestLogcatCloseStopsAHungStream(t *testing.T) {
	bin, _ := scriptADB(t, `echo "I/x( 1): first"; exec sleep 30`)
	stream, err := New(bin).Logcat(context.Background(), "s")
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- stream.Scan(func(string) {
			select {
			case first <- struct{}{}:
			default:
			}
		})
	}()
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("no line from the stream")
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Scan after Close = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Scan did not return after Close")
	}
}

func TestLogcatStartFailure(t *testing.T) {
	_, err := New(filepath.Join(t.TempDir(), "missing")).Logcat(context.Background(), "s")
	if err == nil || !strings.Contains(err.Error(), "logcat") {
		t.Errorf("err = %v", err)
	}
}

func TestLogcatDump(t *testing.T) {
	bin, args := scriptADB(t, `printf '12-15 10:00:00.000 I/a( 1): one\r\n\r\n12-15 10:00:01.000 W/b( 2): two\r\n'`)
	got, err := New(bin).LogcatDump(context.Background(), "s", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.HasSuffix(got[0], "one") || !strings.HasSuffix(got[1], "two") {
		t.Errorf("lines = %q", got)
	}
	// A zero or negative count still asks for one line: -t 0 is an adb error.
	want := []string{"-s", "s", "logcat", "-d", "-t", "1", "-v", "time"}
	if a := readArgs(t, args); !slices.Equal(a, want) {
		t.Errorf("args = %q, want %q", a, want)
	}

	bin, _ = scriptADB(t, `echo "adb: device 's' not found" >&2; exit 1`)
	_, err = New(bin).LogcatDump(context.Background(), "s", 50)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %v, want adb's reason", err)
	}
}

// A carriage return inside a message is part of that log line. Turned into a
// line break, it made one entry two, the second without its time, level, tag
// or PID, so a level or process filter hid the rest of the message.
func TestLogcatDumpKeepsLineWithCarriageReturnWhole(t *testing.T) {
	bin, _ := scriptADB(t, `printf '12-15 10:00:00.000 E/a( 1): 10%%\r20%% failed\r\n12-15 10:00:01.000 W/b( 2): \033[2Jtwo\n'`)
	got, err := New(bin).LogcatDump(context.Background(), "s", 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"12-15 10:00:00.000 E/a( 1): 10%20% failed", "12-15 10:00:01.000 W/b( 2): ␛[2Jtwo"}
	if !slices.Equal(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestMDNSServicesAndCheck(t *testing.T) {
	ctx := context.Background()
	bin, _ := scriptADB(t, `case "$2" in
services) printf 'List of discovered mdns services\nadb-ABC-xyz\t_adb-tls-connect._tcp\t10.0.0.5:37000\n' ;;
check) echo "mdns daemon version [Openscreen discovery 0.0.0]" ;;
esac`)
	c := New(bin)
	svcs, err := c.MDNSServices(ctx)
	if err != nil || len(svcs) != 1 || svcs[0].DeviceID() != "ABC" || !svcs[0].Connectable() {
		t.Errorf("MDNSServices = %+v, %v", svcs, err)
	}
	if v, err := c.MDNSCheck(ctx); err != nil || !strings.Contains(v, "Openscreen") {
		t.Errorf("MDNSCheck = %q, %v", v, err)
	}

	bin, _ = scriptADB(t, `echo "error: no mdns" >&2; exit 1`)
	c = New(bin)
	if _, err := c.MDNSServices(ctx); err == nil || !strings.Contains(err.Error(), "mdns services") {
		t.Errorf("MDNSServices err = %v", err)
	}
	if _, err := c.MDNSCheck(ctx); err == nil || !strings.Contains(err.Error(), "mdns check") {
		t.Errorf("MDNSCheck err = %v", err)
	}
}

func TestPair(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, body, wantErr string
	}{
		{"success", `echo "Successfully paired to 10.0.0.5:41000 [guid=adb-ABC-xyz]"`, ""},
		// adb pair exits 0 on a wrong code; the text is the only signal.
		{"wrong code, exit 0", `echo "Failed: Wrong password or connection was dropped."`, "Wrong password"},
		{"silent exit 0", `exit 0`, "pairing failed"},
		{"exit 1 with reason on stderr", `echo "Failed: Unable to start pairing client." >&2; exit 1`, "Unable to start pairing client"},
		// The reason on stdout was dropped when adb also exited non-zero,
		// leaving only "exit status 1".
		{"exit 1 with reason on stdout", `echo "Failed: Wrong password or connection was dropped."; exit 1`, "Wrong password"},
		{"exit 1 with trailing diagnostic", `echo "Failed: Wrong password"; echo "retry later"; exit 1`, "Wrong password"},
		{"exit 1 with daemon startup on stdout and reason on stderr", `echo "* daemon not running; starting now at tcp:5037"; echo "* daemon started successfully"; echo "Failed: Unable to start pairing client." >&2; exit 1`, "Unable to start pairing client"},
		{"exit 1 with daemon failed to start on stdout", `echo "* daemon failed to start"; exit 1`, "daemon failed to start"},
		{"exit 0 with only daemon startup on stdout", `echo "* daemon started successfully"`, "pairing failed"},
		// adb's own text for a pairing the server did not confirm: it holds
		// the words that mark a success.
		{"failed after the handshake, exit 0", `echo "Failed: Successfully paired but server returned unknown response=7"`, "unknown response"},
		{"daemon start-up lines first", `echo "* daemon started successfully"; echo "Successfully paired to 10.0.0.5:41000 [guid=adb-ABC-xyz]"`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, args := scriptADB(t, tc.body)
			_, err := New(bin).Pair(ctx, "10.0.0.5:41000", "123456")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Pair = %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if got := readArgs(t, args); !slices.Equal(got, []string{"pair", "10.0.0.5:41000", "123456"}) {
				t.Errorf("args = %q", got)
			}
		})
	}
}

func TestConnect(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, body, wantErr string
	}{
		{"connected", `echo "connected to 10.0.0.5:37000"`, ""},
		{"already connected", `echo "already connected to 10.0.0.5:37000"`, ""},
		{"failed, exit 0", `echo "failed to connect to '10.0.0.5:37000': Connection refused"`, "Connection refused"},
		{"cannot connect, exit 0", `echo "cannot connect to 10.0.0.5:37000: No route to host"`, "No route to host"},
		{"exit 1 with reason on stderr", `echo "error: unknown host service" >&2; exit 1`, "unknown host service"},
		{"failed, exit 1", `echo "failed to connect to '10.0.0.5:37000': No route to host"; exit 1`, "No route to host"},
		{"exit 1 with trailing diagnostic", `echo "failed to connect to 10.0.0.5:37000: Connection refused"; echo "retry later"; exit 1`, "Connection refused"},
		{"exit 1 with daemon startup on stdout and reason on stderr", `echo "* daemon not running; starting now at tcp:5037"; echo "* daemon started successfully"; echo "error: cannot connect to daemon" >&2; exit 1`, "cannot connect to daemon"},
		{"exit 1 with daemon failed to start on stdout", `echo "* daemon failed to start"; exit 1`, "daemon failed to start"},
		{"exit 0 with only daemon startup on stdout", `echo "* daemon started successfully"`, "adb connect failed"},
		// A device that has not accepted this computer's key: adb reaches
		// it, exits 0, and the device is listed as unauthorized.
		{"failed to authenticate, exit 0", `echo "failed to authenticate to 10.0.0.5:37000"`, "failed to authenticate"},
		{"empty address, exit 0", `echo "empty address"`, "empty address"},
		{"bad port, exit 0", `echo "bad port number '99999' in '10.0.0.5:99999'"`, "bad port number"},
		{"silent exit 0", `exit 0`, "printed nothing"},
		{"daemon start-up lines first", `echo "* daemon started successfully"; echo "connected to 10.0.0.5:37000"`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, _ := scriptADB(t, tc.body)
			_, err := New(bin).Connect(ctx, "10.0.0.5:37000")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Connect = %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// Windows and WSL adb builds end their error lines with \r\n. The reason
// must reach the caller with the carriage returns and any surrounding
// whitespace and ANSI escapes trimmed: a leaked \r would reposition the
// cursor in the terminal, and strings.TrimSpace alone would not drop it
// (it trims only the outer ends, while a "Failed:\r\n..." line splits on
// \n leaving the \r inside the line).
func TestPairAndConnectTrimWindowsErrorLines(t *testing.T) {
	cases := []struct {
		name   string
		method string
		body   string
		want   string
	}{
		{
			name:   "pair exit 1 stderr CRLF with surrounding whitespace",
			method: "pair",
			body:   `printf '  Failed: Unable to start pairing client. \r\n  '; exit 1`,
			want:   "Failed: Unable to start pairing client.",
		},
		{
			name:   "pair exit 1 stdout CRLF",
			method: "pair",
			body:   `printf 'Failed: Wrong password or connection was dropped.\r\n'; exit 1`,
			want:   "Failed: Wrong password or connection was dropped.",
		},
		{
			name:   "pair exit 1 stderr ANSI prefix and CRLF",
			method: "pair",
			body:   `printf '\033[31mFailed: \033[0m pairing dropped\r\n' >&2; exit 1`,
			// The escape becomes its visible picture (␛), never an ESC byte.
			want:   "␛[31mFailed: ␛[0m pairing dropped",
		},
		{
			name:   "pair exit 0 wrong code over CRLF",
			method: "pair",
			body:   `printf 'Failed: Wrong password or connection was dropped.\r\n'`,
			want:   "Failed: Wrong password or connection was dropped.",
		},
		{
			name:   "connect exit 1 stderr CRLF with surrounding whitespace",
			method: "connect",
			body:   `printf '  error: unknown host service \r\n'; exit 1`,
			want:   "unknown host service",
		},
		{
			name:   "connect exit 1 stdout CRLF",
			method: "connect",
			body:   `printf 'failed to connect to '\''10.0.0.5:37000'\'': No route to host\r\n'; exit 1`,
			want:   "No route to host",
		},
		{
			name:   "connect exit 1 stderr ANSI prefix and CRLF",
			method: "connect",
			body:   `printf '\033[2Jerror: cannot connect to daemon\r\n' >&2; exit 1`,
			want:   "cannot connect to daemon",
		},
		{
			name:   "connect exit 0 failure over CRLF",
			method: "connect",
			body:   `printf 'failed to authenticate to 10.0.0.5:37000\r\n'`,
			want:   "failed to authenticate to 10.0.0.5:37000",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			bin, _ := scriptADB(t, tc.body)
			c := New(bin)
			var (
				out string
				err error
			)
			if tc.method == "pair" {
				out, err = c.Pair(ctx, "10.0.0.5:41000", "123456")
			} else {
				out, err = c.Connect(ctx, "10.0.0.5:37000")
			}
			if err == nil {
				t.Fatalf("%s = nil error, want %q", tc.method, tc.want)
			}
			// The reason must be exact, not merely contained: whatever
			// else adb printed must not leak into the reported line.
			if got := err.Error(); !strings.HasSuffix(got, tc.want) {
				t.Errorf("err = %q, want it to end with %q", got, tc.want)
			}
			if strings.ContainsRune(err.Error(), '\r') {
				t.Errorf("err = %q, want no carriage return", err)
			}
			// ESC is neutralised to its visible picture (␛), never passed
			// through as a raw control byte.
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Errorf("err = %q, want no raw escape byte", err)
			}
			if strings.ContainsRune(out, '\r') || strings.ContainsRune(out, 0x1b) {
				t.Errorf("output = %q, want no carriage return or raw escape byte", out)
			}
		})
	}
}

func TestDisconnect(t *testing.T) {
	bin, args := scriptADB(t, `echo "disconnected 10.0.0.5:37000"`)
	if err := New(bin).Disconnect(context.Background(), "10.0.0.5:37000"); err != nil {
		t.Errorf("Disconnect = %v", err)
	}
	if got := readArgs(t, args); !slices.Equal(got, []string{"disconnect", "10.0.0.5:37000"}) {
		t.Errorf("args = %q", got)
	}
	bin, _ = scriptADB(t, `echo "error: no such device '10.0.0.5:37000'" >&2; exit 1`)
	if err := New(bin).Disconnect(context.Background(), "10.0.0.5:37000"); err == nil || !strings.Contains(err.Error(), "no such device") {
		t.Errorf("err = %v", err)
	}
}

func TestOutputHonoursContext(t *testing.T) {
	bin, _ := scriptADB(t, `exec sleep 30`)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := New(bin).Devices(ctx); err == nil {
		t.Error("Devices succeeded past its deadline")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Devices took %v after its context expired", elapsed)
	}
}

// A line far longer than logd ever stores is cut to MaxLineBytes, on a rune
// boundary, and marked; the lines around it come through whole.
func TestLogcatCapsLongLines(t *testing.T) {
	dir := t.TempDir()
	long := "I/Long( 1): " + strings.Repeat("é", 32<<10) // 64 KiB of two-byte runes
	if err := os.WriteFile(filepath.Join(dir, "log"), []byte("I/x( 1): before\n"+long+"\nI/x( 1): after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin, _ := scriptADB(t, "cat '"+filepath.Join(dir, "log")+"'")
	stream, err := New(bin).Logcat(context.Background(), "s")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := stream.Scan(func(line string) { got = append(got, line) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != "I/x( 1): before" || got[2] != "I/x( 1): after" {
		t.Fatalf("lines = %d, around the long one: %q", len(got), []string{got[0], got[len(got)-1]})
	}
	cut := got[1]
	if !strings.HasPrefix(long, strings.TrimSuffix(cut, "…")) || !strings.HasSuffix(cut, "…") {
		t.Errorf("long line not cut to a marked prefix")
	}
	if n := len(strings.TrimSuffix(cut, "…")); n > MaxLineBytes || n < MaxLineBytes-utf8.UTFMax {
		t.Errorf("kept %d bytes, want just under %d", n, MaxLineBytes)
	}
	if !utf8.ValidString(cut) {
		t.Error("the cut split a rune")
	}
}

// A line the scanner cannot hold ends the stream rather than wedging it:
// adb is still running and has more to write, and with nothing reading its
// pipe Scan used to wait on it for good.
func TestLogcatEndsOnALineTooLongToScan(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log"), []byte("I/x( 1): before\n"+strings.Repeat("x", 2<<20)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin, _ := scriptADB(t, "cat '"+filepath.Join(dir, "log")+"'\nexec sleep 30")
	c := New(bin)
	stream, err := c.Logcat(context.Background(), "s")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()

	done := make(chan error, 1)
	var got []string
	go func() { done <- stream.Scan(func(line string) { got = append(got, line) }) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Scan reported a clean end for a line it could not read")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Scan is still waiting on adb after a line too long to read")
	}
	if len(got) != 1 || got[0] != "I/x( 1): before" {
		t.Errorf("lines before the long one = %q", got)
	}
	if !c.Settle(5 * time.Second) {
		t.Error("adb was left running")
	}
}
