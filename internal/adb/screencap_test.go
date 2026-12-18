package adb

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testPNG encodes a w×h image, as screencap -p would send it.
func testPNG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		img.Set(x, 0, color.NRGBA{R: uint8(x), A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// chunk is one PNG chunk with a correct CRC.
func chunk(kind string, body []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	out = append(out, kind...)
	out = append(out, body...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(append([]byte(kind), body...)))
}

func ihdr(w, h uint32) []byte {
	body := binary.BigEndian.AppendUint32(nil, w)
	body = binary.BigEndian.AppendUint32(body, h)
	return chunk("IHDR", append(body, 8, 6, 0, 0, 0))
}

func pngOf(chunks ...[]byte) []byte {
	return slices.Concat(append([][]byte{pngSignature}, chunks...)...)
}

func TestParsePNG(t *testing.T) {
	t.Parallel()
	good := testPNG(t, 7, 3)
	info, err := ParsePNG(good)
	if err != nil || info != (PNGInfo{Width: 7, Height: 3}) {
		t.Fatalf("ParsePNG(good) = %+v, %v", info, err)
	}

	// Every truncation is caught: a capture cut short must not be saved.
	for n := range len(good) {
		if _, err := ParsePNG(good[:n]); err == nil {
			t.Fatalf("accepted the first %d of %d bytes", n, len(good))
		}
	}

	flipped := slices.Clone(good)
	flipped[len(flipped)-20] ^= 0x40 // inside the image data
	crlf := bytes.ReplaceAll(good, []byte("\n"), []byte("\r\n"))
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"empty":          {nil, "output was empty"},
		"text":           {[]byte("/system/bin/sh: screencap: not found\n"), "not a PNG (37 bytes)"},
		"bit flip":       {flipped, "fails its CRC"},
		"pty line ends":  {crlf, ""},
		"trailing bytes": {append(slices.Clone(good), "\nwarning\n"...), "9 bytes follow"},
		"IHDR not first": {pngOf(chunk("tEXt", []byte("a")), ihdr(1, 1), chunk("IEND", nil)), "does not start with an IHDR"},
		"short IHDR":     {pngOf(chunk("IHDR", []byte{0, 0, 0, 1}), chunk("IEND", nil)), "does not start with an IHDR"},
		"second IHDR":    {pngOf(ihdr(1, 1), ihdr(1, 1), chunk("IEND", nil)), "second IHDR"},
		"zero width":     {pngOf(ihdr(0, 5), chunk("IEND", nil)), "bad size 0×5"},
		"huge height":    {pngOf(ihdr(5, 1<<31), chunk("IEND", nil)), "bad size"},
		"bad chunk type": {pngOf(ihdr(1, 1), chunk("ID@T", nil), chunk("IEND", nil)), "bad type"},
		"no IEND":        {pngOf(ihdr(1, 1)), "cut short"},
		"length past end": {
			append(pngOf(ihdr(1, 1)), 0x7f, 0xff, 0xff, 0xff, 'I', 'D', 'A', 'T', 0, 0, 0, 0),
			"cut short",
		},
	} {
		_, err := ParsePNG(tc.data)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}

	// The smallest PNG the walk accepts: a header and an end, no data.
	if info, err := ParsePNG(pngOf(ihdr(2, 9), chunk("IEND", nil))); err != nil || info != (PNGInfo{2, 9}) {
		t.Errorf("minimal: %+v, %v", info, err)
	}
}

func TestScreencap(t *testing.T) {
	t.Parallel()
	good := testPNG(t, 4, 4)
	dir := t.TempDir()
	shot := filepath.Join(dir, "screen.png")
	if err := os.WriteFile(shot, good, 0o644); err != nil {
		t.Fatal(err)
	}
	half := filepath.Join(dir, "half.png")
	if err := os.WriteFile(half, good[:len(good)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	bin, args := scriptADB(t, "cat '"+shot+"'")
	data, info, err := New(bin).Screencap(ctx, "R3CN")
	if err != nil || !bytes.Equal(data, good) || info != (PNGInfo{4, 4}) {
		t.Fatalf("Screencap = %d bytes, %+v, %v", len(data), info, err)
	}
	if got := readArgs(t, args); !slices.Equal(got, []string{"-s", "R3CN", "exec-out", "screencap", "-p"}) {
		t.Errorf("args = %q", got)
	}

	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"offline": {
			`echo "error: device offline" >&2; exit 1`,
			[]string{"adb -s R3CN exec-out screencap", "exit status 1", "error: device offline"},
		},
		"reason on stdout": {
			`echo "screencap: permission denied"; exit 1`,
			[]string{"exit status 1", "screencap: permission denied"},
		},
		"no reason": {`exit 3`, []string{"exit status 3"}},
		// exec-out does not pass the command's exit status on: a device
		// without screencap exits 0 with the shell's complaint as output.
		"not found": {
			`printf '/system/bin/sh: screencap: not found\n'`,
			[]string{"screencap: /system/bin/sh: screencap: not found"},
		},
		"cut short":  {"cat '" + half + "'", []string{"PNG cut short"}},
		"empty":      {"exit 0", []string{"output was empty"}},
		"terminal":   {`printf '\033]52;c;eA==\007oops'`, []string{"oops"}},
		"binary out": {`printf 'x\000y'`, []string{"not a PNG (3 bytes)"}},
	} {
		bin, _ := scriptADB(t, tc.body)
		data, _, err := New(bin).Screencap(ctx, "R3CN")
		if err == nil || data != nil {
			t.Errorf("%s: %d bytes, err = %v", name, len(data), err)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %q, want %q", name, err, want)
			}
		}
		if strings.ContainsAny(err.Error(), "\x1b\x07\x00") {
			t.Errorf("%s: control characters reach the screen: %q", name, err)
		}
	}
}

func TestTextReason(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                       "",
		"\x89PNG\r\n\x1a\nabc":   "",
		"a\x00b":                 "",
		"\xff\xfe":               "",
		"  line one\n\nline two": "line one line two",
		strings.Repeat("é", 150): strings.Repeat("é", 100) + "…",
	} {
		if got := textReason([]byte(in)); got != want {
			t.Errorf("textReason(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCappedBuffer(t *testing.T) {
	t.Parallel()
	b := &cappedBuffer{limit: 5}
	for _, p := range []string{"abc", "defg", "hij"} {
		if n, err := b.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", p, n, err)
		}
	}
	if b.String() != "abcde" || !b.over {
		t.Errorf("kept %q, over = %v", b.String(), b.over)
	}
}

// multiDisplayWarning is what screencap prints on stderr, Android 14 and
// later, when the device has more than one display.
const multiDisplayWarning = "[Warning] Multiple displays were found, but no display id was specified! " +
	"Defaulting to the first display found, however this default is not guaranteed " +
	"to be consistent across captures. A display id should be specified.\n" +
	"A display ID can be specified with the [-d display-id] option.\n" +
	"See \"dumpsys SurfaceFlinger --display-id\" for valid display IDs.\n"

// exec-out has one stream, so the warning arrives ahead of the image. The
// capture is the PNG that follows it, not a failure.
func TestScreencapSkipsWarningBeforeImage(t *testing.T) {
	t.Parallel()
	good := testPNG(t, 4, 4)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ctx := context.Background()

	bin, _ := scriptADB(t, "cat '"+write("warned", append([]byte(multiDisplayWarning), good...))+"'")
	data, info, err := New(bin).Screencap(ctx, "R3CN")
	if err != nil || !bytes.Equal(data, good) || info != (PNGInfo{4, 4}) {
		t.Fatalf("Screencap = %d bytes, %+v, %v; want the %d-byte image", len(data), info, err, len(good))
	}

	// What follows the text must still be a whole image.
	bin, _ = scriptADB(t, "cat '"+write("cut", append([]byte(multiDisplayWarning), good[:len(good)/2]...))+"'")
	if _, _, err := New(bin).Screencap(ctx, "R3CN"); err == nil || !strings.Contains(err.Error(), "cut short") {
		t.Errorf("warning and half an image: err = %v", err)
	}
	// Bytes that are not text are not skipped over to find one.
	bin, _ = scriptADB(t, "cat '"+write("binary", append([]byte("\x00\x01\xff"), good...))+"'")
	if _, _, err := New(bin).Screencap(ctx, "R3CN"); err == nil || !strings.Contains(err.Error(), "not a PNG") {
		t.Errorf("binary before the image: err = %v", err)
	}
}
