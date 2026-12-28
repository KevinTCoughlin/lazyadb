package adb

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The parsers in this package read text an attached device or the adb
// server produced. A device controls its model name, its mDNS instance name
// and its process names, so none of that input is trusted. These fuzz
// targets check that each parser never panics and that what it returns
// keeps the shape its callers rely on.

func FuzzParseDevices(f *testing.F) {
	for _, seed := range []string{
		"",
		"List of devices attached\n",
		"* daemon not running; starting now at tcp:5037\n* daemon started successfully\nList of devices attached\n",
		"List of devices attached\nemulator-5554          device product:sdk_gphone64_arm64 model:sdk_gphone64_arm64 device:emu64a transport_id:1\n",
		"List of devices attached\n192.168.1.20:37155 device product:husky model:Pixel_8_Pro device:husky transport_id:4\n",
		"List of devices attached\nR58M123ABC no permissions (user in plugdev group; are your udev rules wrong?); see [http://developer.android.com/tools/device.html]\n",
		"List of devices attached\nabc unauthorized usb:1-1 transport_id:2\nxyz offline\n",
		"serial device model: model::x transport_id:\r\n",
		"adb-X-y (2)._adb-tls-connect._tcp device model:Pixel_8 transport_id:4\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		devices := parseDevices(out)
		if len(devices) > strings.Count(out, "\n")+1 {
			t.Fatalf("%d devices from %d lines", len(devices), strings.Count(out, "\n")+1)
		}
		for _, d := range devices {
			// The serial is passed back to adb as `-s <serial>`: an empty one
			// or one with whitespace would address the wrong device. The one
			// space a real serial has is in a renamed mDNS name.
			serial := d.Serial
			if name, rest, ok := strings.Cut(serial, " "); ok && renamedSerial.MatchString(rest) {
				serial = name + rest
			}
			if serial == "" || strings.ContainsFunc(serial, unicode.IsSpace) {
				t.Fatalf("serial %q", d.Serial)
			}
			if d.State == "" {
				t.Fatalf("empty state for %q", d.Serial)
			}
			if d.Online() != (d.State == "device") {
				t.Fatalf("Online()=%v for state %q", d.Online(), d.State)
			}
			for _, v := range []string{d.Model, d.Product, d.Device, d.TransportID} {
				if strings.ContainsFunc(v, unicode.IsSpace) {
					t.Fatalf("field value %q contains whitespace", v)
				}
			}
		}
	})
}

func FuzzParseMDNSServices(f *testing.F) {
	for _, seed := range []string{
		"",
		"List of discovered mdns services\n",
		"List of discovered mdns services\nadb-39121FDJG004TC-vWgJpq\t_adb-tls-connect._tcp\t192.168.1.20:37155\n",
		"adb-X-y _adb-tls-pairing._tcp 10.0.0.2:41234\nbroken line\nname type noport\n",
		"a b [fe80::1]:5555\n",
		"adb-X-y\t_adb-tls-connect._tcp.\t10.0.0.2:41234\n",
		"0 . :",
		"adb-X-y (2)\t_adb-tls-connect._tcp\t10.0.0.2:41234\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		for _, s := range parseMDNSServices(out) {
			// Addr goes to `adb pair` / `adb connect` as host:port.
			if !strings.Contains(s.Addr, ":") {
				t.Fatalf("address %q has no port", s.Addr)
			}
			name := s.Name
			if base, rest, ok := strings.Cut(name, " "); ok && renamedInstance.MatchString(rest) {
				name = base
			}
			for _, v := range []string{name, s.Type, s.Addr} {
				if v == "" || strings.ContainsFunc(v, unicode.IsSpace) {
					t.Fatalf("field %q", v)
				}
			}
			if s.Pairable() && s.Connectable() {
				t.Fatalf("%+v is both pairable and connectable", s)
			}
			_ = s.DeviceID()
		}
	})
}

func FuzzParseMDNSCheck(f *testing.F) {
	for _, seed := range []string{
		"",
		"mdns daemon version [Openscreen discovery 0.0.0]\n",
		"ERROR: mdns discovery disabled\n",
		"mdns daemon unavailable",
		"\n\n  \n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		version, err := parseMDNSCheck(out)
		if err != nil {
			if version != "" {
				t.Fatalf("version %q returned with error %v", version, err)
			}
			return
		}
		if version == "" {
			t.Fatalf("empty version without an error for %q", out)
		}
	})
}

func FuzzParseProcesses(f *testing.F) {
	for _, seed := range []string{
		"",
		"PID NAME\n1 init\n2 [kthreadd]\n1234 com.example.app:remote\n",
		"USER           PID  PPID     VSZ    RSS WCHAN            ADDR S NAME\nroot             1     0 10913212  9800 0                   0 S init\n",
		"WARNING: linker: unused DT entry\nPID NAME\n77 [kworker/u16:2-events unbound]\n",
		"PID NAME\n0 swapper\n-5 neg\nabc def\n",
		"NAME PID\nfoo 12\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		for pid, name := range parseProcesses(out) {
			if pid <= 0 {
				t.Fatalf("pid %d", pid)
			}
			if strings.TrimSpace(name) == "" {
				t.Fatalf("pid %d has an empty name", pid)
			}
		}
	})
}

// Older adb reports an install failure on stdout with exit status 0, so the
// output alone has to decide success. A false success here is a fleet
// install that claims every device got the build.
func FuzzInstallError(f *testing.F) {
	for _, seed := range []string{
		"",
		"Performing Streamed Install\nSuccess\n",
		"Performing Streamed Install\nFailure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match]\n",
		"adb: failed to install app.apk: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]\n",
		"Error: unable to open file\n",
		"\n\n",
	} {
		f.Add(seed)
	}
	exitErr := errors.New("exit status 1")
	f.Fuzz(func(t *testing.T, output string) {
		reason := failureReason(output)
		err := installError(output, nil)
		if (err != nil) != (reason != "") {
			t.Fatalf("installError=%v but failureReason=%q", err, reason)
		}
		if err := installError(output, exitErr); err == nil {
			t.Fatal("a non-zero exit was reported as success")
		}
		_ = lastLine(output)
	})
}

// getpropSeeds are listings that exercise every branch of the parser, led by
// a slice of a real device's dump.
func getpropSeeds(f *testing.F) []string {
	raw, err := os.ReadFile(filepath.Join("testdata", "getprop-sm-a166u1.txt"))
	if err != nil {
		f.Fatal(err)
	}
	return []string{
		string(raw),
		strings.ReplaceAll(string(raw), "\n", "\r\n"),
		"",
		"[a]: []\n",
		"[vendor.gnss.psds]: [[42F3,Mon Dec 14 13:30:17 2026]]\n",
		"[multi]: [one\ntwo\n[not.a]: [prop\nthree]\n",
		"[cut]: [half",
		"[bad name]: [x]\n[]: [y]\n]\n[\n",
		"[ro.product.model]: [\x1b]52;c;x\x07]\r\r\n",
	}
}

func FuzzParseGetprop(f *testing.F) {
	for _, seed := range getpropSeeds(f) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		props := parseGetprop(out)
		// Each property needs its own line to start on.
		if lines := strings.Count(out, "\n") + 1; len(props) > lines {
			t.Fatalf("%d properties from %d lines", len(props), lines)
		}
		for key, value := range props {
			if !LegalPropertyName(key) {
				t.Fatalf("illegal property name %q", key)
			}
			// The value came from between the brackets of this property's
			// own line, so the output must hold its first line verbatim.
			first, _, _ := strings.Cut(value, "\n")
			if !strings.Contains(out, "["+key+"]: ["+first) {
				t.Fatalf("%s = %q is not in the output", key, value)
			}
		}
	})
}

// FuzzGetpropRoundTrip formats one property the way getprop does, between two
// neighbours, and checks the parser reads back exactly that value whenever
// the listing is unambiguous.
func FuzzGetpropRoundTrip(f *testing.F) {
	for _, seed := range []struct{ key, value string }{
		{"ro.build.version.sdk", "36"},
		{"ro.build.fingerprint", "samsung/a16xue/a16x:16/BP4A.251205.006/A166U1UESADZI2:user/release-keys"},
		{"vendor.gnss.psds", "[42F3,Mon Dec 14 13:30:17 2026]"},
		{"persist.sys.boot.reason.history", "reboot,device_locked_3days,1796922313\nreboot,device_locked_3days,1796574980"},
		{"nfc.fw.dfl", ""},
		{"a.b", "\n\n"},
		{"x", "]: [ ]: ["},
	} {
		f.Add(seed.key, seed.value)
	}
	f.Fuzz(func(t *testing.T, key, value string) {
		if !LegalPropertyName(key) || key == "before.prop" || key == "after.prop" || !unambiguousValue(value) {
			t.Skip()
		}
		out := "[before.prop]: [1]\n[" + key + "]: [" + value + "]\n[after.prop]: [2]\n"
		props := parseGetprop(out)
		if got, ok := props[key]; !ok || got != value {
			t.Fatalf("%s = %q (present %v), want %q\noutput: %q", key, got, ok, value, out)
		}
		if props["before.prop"] != "1" || props["after.prop"] != "2" {
			t.Fatalf("neighbours misread: %q", props)
		}
	})
}

// unambiguousValue reports whether getprop's listing of value can only be
// read one way: no carriage returns (stripped as line endings), and no line
// break after a line that would already close the value or that would open a
// new property.
func unambiguousValue(value string) bool {
	if strings.Contains(value, "\r") {
		return false
	}
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		last := i == len(lines)-1
		if !last && strings.HasSuffix(line, "]") {
			return false
		}
		if i > 0 {
			if last {
				line += "]"
			}
			if _, _, ok := propertyStart(line); ok {
				return false
			}
		}
	}
	return true
}

// FuzzParseExitMarker checks the reader of the exit-status line Shell
// appends: whatever the device printed, a status it finds is a real marker
// line at the very end, and the command's own output is left whole.
func FuzzParseExitMarker(f *testing.F) {
	for _, seed := range []string{
		"",
		"36\n" + testMarker + "0\n",
		"hi" + testMarker + "3\n",
		"36\r\r\n" + testMarker + "127\r\r\n",
		testMarker + "0\nlate\n",
		testMarker,
		markerPrefix + "ffffffffffffffff:0\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		at, code, ok := parseExitMarker(out, testMarker)
		if !ok {
			return
		}
		if at < 0 || at > len(out) || !strings.HasPrefix(string(out[at:]), testMarker) {
			t.Fatalf("marker at %d in %q", at, out)
		}
		if code < 0 || code > 999 {
			t.Fatalf("code %d", code)
		}
		if strings.Contains(string(out[at+len(testMarker):]), testMarker) {
			t.Fatalf("a later marker was passed over in %q", out)
		}
		if !strings.HasSuffix(string(out), "\n") {
			t.Fatalf("status read from %q, which does not end its line", out)
		}
	})
}

// FuzzShellCapture writes any output, followed by the marker Shell's
// wrapper prints, through the capture in any chunk size and with any cap,
// and checks that the exit status, the output's length, and its first bytes
// all come back exactly.
func FuzzShellCapture(f *testing.F) {
	f.Add([]byte("36\n"), uint8(0), uint16(3), uint8(1), false)
	f.Add([]byte("hi"), uint8(3), uint16(1), uint8(7), true)
	f.Add([]byte(strings.Repeat("x", 300)), uint8(255), uint16(100), uint8(13), false)
	f.Add([]byte(testMarker+"9\n"), uint8(1), uint16(64), uint8(2), false)
	f.Fuzz(func(t *testing.T, body []byte, code uint8, limit uint16, chunk uint8, pty bool) {
		lim := int(limit)%4096 + 1
		step := int(chunk)%64 + 1
		ending := "\n"
		if pty {
			ending = "\r\n"
		}
		stream := append(append([]byte{}, body...), testMarker+strconv.Itoa(int(code))+ending...)
		c := &capture{limit: lim + maxMarkerLen, tail: maxMarkerLen}
		for s := stream; len(s) > 0; {
			k := min(step, len(s))
			if n, err := c.Write(s[:k]); n != k || err != nil {
				t.Fatalf("Write = %d, %v", n, err)
			}
			s = s[k:]
		}
		kept, total, got, ok := c.split(testMarker)
		if !ok || got != int(code) || total != int64(len(body)) {
			t.Fatalf("split = %d bytes, code %d, %v; want %d, %d", total, got, ok, len(body), code)
		}
		if n := min(len(body), lim); !bytes.Equal(kept[:n], body[:n]) {
			t.Fatalf("kept %q, want a prefix of %q", kept, body)
		}
		o := makeOutput(kept, total, lim)
		if o.Kept != min(len(body), lim) || o.Bytes != int64(len(body)) {
			t.Fatalf("output %+v for %d bytes with cap %d", o, len(body), lim)
		}
		if strings.ContainsFunc(o.Text, func(r rune) bool { return r < 0x20 && r != '\n' && r != '\t' }) {
			t.Fatalf("control character in %q", o.Text)
		}
	})
}

// FuzzShellWrapper runs Shell's wrapper line with the host's sh, around a
// command that prints any text given to it as a quoted argument, so the
// text goes through both layers of quoting (the argument's, and the
// command's inside the wrapper). The text must come back byte for byte,
// followed by the marker with status 0: no quote, backslash, $, newline or
// "-" in it can end a quote early, run as code, or disturb the marker.
func FuzzShellWrapper(f *testing.F) {
	if runtime.GOOS == "windows" {
		f.Skip("needs a POSIX sh")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		f.Skip("no sh")
	}
	for _, seed := range []string{
		"", "hi", "it's", `'\''`, `"$HOME" $(id) ` + "`id`", "-x", "--", "a\nb\r\n", "\\", "'", "''", "%s %%",
		testMarker + "0\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if strings.IndexByte(text, 0) >= 0 {
			t.Skip("an argument cannot hold NUL")
		}
		command := "printf '%s' " + shellQuote(text)
		marker := shellMarker(newNonce())
		cmd := exec.Command(sh, "-c", wrapCommand(command, marker))
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("sh failed on %q: %v", text, err)
		}
		at, code, ok := parseExitMarker(out, marker)
		if !ok || code != 0 || string(out[:at]) != text {
			t.Fatalf("text %q came back as %q (status %d, marker found %v)", text, out, code, ok)
		}
	})
}

// FuzzParsePNG checks the screenshot check from both sides. Whatever a
// device sends, ParsePNG never panics, and what it accepts opens with the
// PNG signature and closes with an IEND chunk with nothing after it, so a
// capture cut short is never saved as a broken file. Real encodings of any
// size are accepted with their size, and any one of them cut short is not.
func FuzzParsePNG(f *testing.F) {
	f.Add([]byte(nil), uint16(1), uint16(1), uint16(0))
	f.Add(testPNG(f, 3, 2), uint16(3), uint16(2), uint16(10))
	f.Add([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR"), uint16(1080), uint16(2424), uint16(1))
	f.Add(pngOf(ihdr(1, 1), chunk("IEND", nil)), uint16(64), uint16(1), uint16(65535))
	f.Fuzz(func(t *testing.T, data []byte, w, h, cut uint16) {
		if info, err := ParsePNG(data); err == nil {
			if !bytes.HasPrefix(data, pngSignature) || !bytes.HasSuffix(data, []byte("IEND\xaeB`\x82")) {
				t.Fatalf("accepted %q", data)
			}
			if info.Width <= 0 || info.Height <= 0 {
				t.Fatalf("accepted a %d×%d image", info.Width, info.Height)
			}
		} else if strings.ContainsAny(err.Error(), "\x00\x1b") {
			t.Fatalf("error %q carries control bytes", err)
		}

		// Kept small: the encoder's time grows with the area.
		w, h = w%257+1, h%257+1
		good := testPNG(t, int(w), int(h))
		if info, err := ParsePNG(good); err != nil || info != (PNGInfo{Width: int(w), Height: int(h)}) {
			t.Fatalf("%d×%d encoding: %+v, %v", w, h, info, err)
		}
		if n := int(cut) % len(good); n > 0 {
			if _, err := ParsePNG(good[:len(good)-n]); err == nil {
				t.Fatalf("accepted %d×%d cut %d bytes short", w, h, n)
			}
		}
	})
}

// FuzzPairConnectOutput checks how adb's answer to pair and connect is read.
// Both exit 0 whatever happened, so the text decides, and it is partly the
// device's: a failure must never read as a success. Whatever else adb
// prints, a "Failed:" line means not paired, and only one of the two lines
// adb prints for an attached device means connected.
func FuzzPairConnectOutput(f *testing.F) {
	for _, seed := range []string{
		"",
		"Successfully paired to 192.168.1.40:37113 [guid=adb-39121FDJG004TC-vWgJpq]",
		"Failed: Wrong password or connection was dropped.",
		"Failed: Successfully paired but server returned unknown response=7",
		"Failed: Unable to start pairing client.",
		"connected to 192.168.1.40:42137",
		"already connected to 192.168.1.40:42137",
		"failed to connect to '192.168.1.40:42137': Connection refused",
		"failed to connect to 192.168.1.40:42137",
		"failed to authenticate to 192.168.1.40:5555",
		"cannot connect to 192.168.1.40:5555: No route to host",
		"empty address",
		"bad port number '99999' in '192.168.1.40:99999'",
		"* daemon not running; starting now at tcp:5037\n* daemon started successfully\nconnected to 192.168.1.40:42137",
		"not connected to anything\r\n\tconnected to",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		out = strings.TrimSpace(cleanOutput(out))
		lines := strings.Split(out, "\n")
		starts := func(prefix string) bool {
			for _, line := range lines {
				if strings.HasPrefix(strings.TrimSpace(line), prefix) {
					return true
				}
			}
			return false
		}

		if got, want := paired(out), starts("Successfully paired") && !starts("Failed:"); got != want {
			t.Fatalf("paired(%q) = %v, want %v", out, got, want)
		}
		if paired(out + "\nFailed: x") {
			t.Fatalf("paired with a Failed: line after %q", out)
		}
		if got, want := connected(out), starts("connected to ") || starts("already connected to "); got != want {
			t.Fatalf("connected(%q) = %v, want %v", out, got, want)
		}
		for _, bad := range []string{"failed to connect to ", "failed to authenticate to ", "cannot connect to ", "unable to connect to "} {
			if only := bad + strings.ReplaceAll(out, "\n", " "); connected(only) {
				t.Fatalf("connected(%q)", only)
			}
		}

		// The reason shown is one line of what adb printed, and when
		// anything was printed it is not blank.
		reason := failedLine(out)
		if strings.Contains(reason, "\n") {
			t.Fatalf("reason %q spans lines", reason)
		}
		if out != "" && (reason == "" || !strings.Contains(out, reason)) {
			t.Fatalf("reason %q for %q", reason, out)
		}
	})
}

// FuzzSkipLeadingText checks what Screencap drops from the front of a
// capture. It only ever drops a short run of text that the PNG signature
// follows, so what is saved is still exactly what the device sent as the
// image; and an image behind any text of that kind is found.
func FuzzSkipLeadingText(f *testing.F) {
	good := testPNG(f, 3, 2)
	f.Add([]byte(nil), "")
	f.Add(good, "")
	f.Add(good, "[Warning] Multiple displays were found, but no display id was specified!\nSee \"dumpsys SurfaceFlinger --display-id\" for valid display IDs.\n")
	f.Add([]byte("/system/bin/sh: screencap: not found\n"), "WARNING: linker: libfoo.so has text relocations\r\n")
	f.Add(append([]byte("\x00"), good...), "x")
	f.Add(pngSignature, "\x89PNG")
	f.Fuzz(func(t *testing.T, data []byte, lead string) {
		rest := skipLeadingText(data)
		dropped := len(data) - len(rest)
		if dropped < 0 || !bytes.Equal(data[dropped:], rest) {
			t.Fatalf("result is not the end of the input")
		}
		if dropped > 0 {
			if !bytes.HasPrefix(rest, pngSignature) {
				t.Fatalf("dropped %d bytes ahead of something that is not a PNG", dropped)
			}
			if head := data[:dropped]; dropped > maxLeadingText || !utf8.Valid(head) || bytes.IndexByte(head, 0) >= 0 {
				t.Fatalf("dropped %d bytes that are not a little text: %q", dropped, head)
			}
		}
		if bytes.HasPrefix(data, pngSignature) && dropped != 0 {
			t.Fatalf("dropped %d bytes of an image", dropped)
		}

		// Text of the kind a device prints, then a real image.
		lead = cleanOutput(lead)
		if len(lead) > maxLeadingText || strings.Contains(lead, string(pngSignature)) {
			return
		}
		if got := skipLeadingText(append([]byte(lead), good...)); !bytes.Equal(got, good) {
			t.Fatalf("image not found behind %q", lead)
		}
	})
}
