package adb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"strings"
	"unicode/utf8"
)

// MaxScreencapBytes caps what one screenshot may send. A 4K screen is a few
// MiB as a PNG; anything past this is not a screenshot, and is not held in
// memory to find that out.
const MaxScreencapBytes = 64 << 20

// pngSignature opens every PNG file.
var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// Screencap returns a PNG of serial's screen: `adb exec-out screencap -p`.
// It is exec-out, not shell, because shell runs through a pty on older
// devices and turns every \n in the image into \r\n. The bytes are checked
// to be one whole PNG before they are returned, so a capture cut short, or
// an error message printed in place of the image, is an error and not a
// broken file.
func (c *Client) Screencap(ctx context.Context, serial string) ([]byte, PNGInfo, error) {
	cmd, done := c.command(ctx, "-s", serial, "exec-out", "screencap", "-p")
	defer done()
	stdout := &cappedBuffer{limit: MaxScreencapBytes}
	var stderr strings.Builder
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	prefix := "adb -s " + serial + " exec-out screencap"
	if stdout.over {
		return nil, PNGInfo{}, fmt.Errorf("%s: more than %d MiB of output", prefix, MaxScreencapBytes>>20)
	}
	data := stdout.Bytes()
	if err != nil {
		// The device's reason is on stderr from adb, or on stdout from
		// screencap itself (exec-out has no separate error stream).
		msg := strings.TrimSpace(cleanOutput(stderr.String()))
		if msg == "" {
			msg = textReason(data)
		}
		if msg != "" {
			return nil, PNGInfo{}, fmt.Errorf("%s: %w: %s", prefix, err, msg)
		}
		return nil, PNGInfo{}, fmt.Errorf("%s: %w", prefix, err)
	}
	data = skipLeadingText(data)
	info, perr := ParsePNG(data)
	if perr != nil {
		if msg := textReason(data); msg != "" {
			return nil, PNGInfo{}, fmt.Errorf("%s: %s", prefix, msg)
		}
		return nil, PNGInfo{}, fmt.Errorf("%s: %w", prefix, perr)
	}
	return data, info, nil
}

// maxLeadingText is how much text skipLeadingText looks through for the
// start of the image.
const maxLeadingText = 4 << 10

// skipLeadingText drops what screencap printed ahead of the image. exec-out
// has one stream, so anything screencap writes to stderr lands in front of
// the PNG. On a device with more than one display (a foldable, or a phone
// driving a monitor or a virtual display) Android 14 and later print
// "[Warning] Multiple displays were found, but no display id was
// specified! ..." there and then send the screenshot, and every capture
// from such a device failed as "not a PNG".
//
// Only text is dropped (no NUL, valid UTF-8, a few lines at most), and what
// follows it must still be one whole PNG to be saved.
func skipLeadingText(out []byte) []byte {
	if bytes.HasPrefix(out, pngSignature) {
		return out
	}
	at := bytes.Index(out[:min(len(out), maxLeadingText+len(pngSignature))], pngSignature)
	if at <= 0 {
		return out
	}
	if lead := out[:at]; bytes.IndexByte(lead, 0) >= 0 || !utf8.Valid(lead) {
		return out
	}
	return out[at:]
}

// textReason is out as one cleaned line when it reads as text, such as
// "/system/bin/sh: screencap: not found", and "" when it is binary.
func textReason(out []byte) string {
	if len(out) == 0 || bytes.HasPrefix(out, pngSignature) || bytes.IndexByte(out, 0) >= 0 || !utf8.Valid(out) {
		return ""
	}
	const most = 200
	text := strings.Join(strings.Fields(cleanOutput(string(out))), " ")
	if len(text) > most {
		cut := most
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

// cappedBuffer keeps the first limit bytes written to it, and notes that
// there were more rather than failing the write, so adb is not killed with
// a broken pipe before it exits.
type cappedBuffer struct {
	bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); len(p) > room {
		b.over = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// PNGInfo is what a screenshot's header says about it.
type PNGInfo struct {
	Width, Height int
}

// ParsePNG checks that data is exactly one PNG: the signature, an IHDR
// chunk first, every chunk whole with its CRC right, and IEND last with
// nothing after it. It does not decode the image; the chunk walk is what
// tells a complete capture from one cut short or mangled in transit.
func ParsePNG(data []byte) (PNGInfo, error) {
	if !bytes.HasPrefix(data, pngSignature) {
		if len(data) == 0 {
			return PNGInfo{}, errors.New("no image: the output was empty")
		}
		return PNGInfo{}, fmt.Errorf("not a PNG (%d bytes)", len(data))
	}
	var info PNGInfo
	for off, first := len(pngSignature), true; ; first = false {
		if len(data)-off < 12 {
			return PNGInfo{}, fmt.Errorf("PNG cut short at %d bytes", len(data))
		}
		length := binary.BigEndian.Uint32(data[off:])
		kind := data[off+4 : off+8]
		// The spec caps a chunk at 2^31-1 bytes; checking against what is
		// left also keeps the sum below from overflowing.
		if length > 1<<31-1 || uint64(length) > uint64(len(data)-off-12) {
			return PNGInfo{}, fmt.Errorf("PNG cut short at %d bytes", len(data))
		}
		for _, c := range kind {
			if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
				return PNGInfo{}, fmt.Errorf("PNG chunk at byte %d has a bad type", off)
			}
		}
		end := off + 8 + int(length)
		if binary.BigEndian.Uint32(data[end:]) != crc32.ChecksumIEEE(data[off+4:end]) {
			return PNGInfo{}, fmt.Errorf("PNG chunk %q at byte %d fails its CRC", kind, off)
		}
		body := data[off+8 : end]
		switch {
		case first:
			if string(kind) != "IHDR" || length != 13 {
				return PNGInfo{}, errors.New("PNG does not start with an IHDR chunk")
			}
			w, h := binary.BigEndian.Uint32(body), binary.BigEndian.Uint32(body[4:])
			if w == 0 || h == 0 || w > 1<<31-1 || h > 1<<31-1 {
				return PNGInfo{}, fmt.Errorf("PNG has a bad size %d×%d", w, h)
			}
			info = PNGInfo{Width: int(w), Height: int(h)}
		case string(kind) == "IHDR":
			return PNGInfo{}, errors.New("PNG has a second IHDR chunk")
		}
		off = end + 4
		if string(kind) == "IEND" {
			if off != len(data) {
				return PNGInfo{}, fmt.Errorf("%d bytes follow the PNG's end", len(data)-off)
			}
			return info, nil
		}
	}
}
