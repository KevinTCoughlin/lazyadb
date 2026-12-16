package fleet

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ScreenshotTimeout bounds one device's capture. A screenshot takes about a
// second over USB; a device that has not sent one in this long is not going
// to.
const ScreenshotTimeout = 30 * time.Second

// maxNamePart caps each part of a screenshot's file name.
const maxNamePart = 48

// Shot is one screenshot saved to disk.
type Shot struct {
	Serial string
	// Path is absolute.
	Path          string
	Bytes         int
	Width, Height int
}

// ScreenshotDir resolves dir to an absolute path and creates it if it is
// not there yet, so a run can fail once on a bad directory instead of once
// per device.
func ScreenshotDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("no directory given")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		if info, serr := os.Stat(abs); serr == nil && !info.IsDir() {
			return "", fmt.Errorf("%s is not a directory", abs)
		}
		return "", err
	}
	return abs, nil
}

// Screenshot captures serial's screen and saves it in dir (absolute, from
// ScreenshotDir) as MODEL_SERIAL_YYYYMMDD-HHMMSS.png, model being the
// device's adb model name, if any. A file already there is never replaced:
// the name gets _001, _002, and so on instead, which also keeps devices that
// share a model and a second apart. Nothing is written unless the device
// sent a whole PNG, and a write that fails leaves no file behind.
func (f *Fleet) Screenshot(ctx context.Context, serial, model, dir string, at time.Time) (Shot, error) {
	capCtx, cancel := context.WithTimeout(ctx, ScreenshotTimeout)
	defer cancel()
	data, info, err := f.client.Screencap(capCtx, serial)
	if err != nil {
		// A killed adb says "signal: killed"; say why it was killed.
		if ctx.Err() != nil {
			return Shot{}, ctx.Err()
		}
		if capCtx.Err() != nil {
			return Shot{}, fmt.Errorf("adb -s %s exec-out screencap: no screenshot after %s", serial, ScreenshotTimeout)
		}
		return Shot{}, err
	}
	path, err := saveNew(dir, ShotName(model, serial, at), data)
	if err != nil {
		return Shot{}, err
	}
	return Shot{Serial: serial, Path: path, Bytes: len(data), Width: info.Width, Height: info.Height}, nil
}

// saveNew writes data to dir/base.png, or to the first of base_001.png …
// base_999.png that does not exist. O_EXCL makes taking a name atomic, so
// two devices saving at once never land on the same file.
func saveNew(dir, base string, data []byte) (string, error) {
	for n := range 1000 {
		name := base + ".png"
		if n > 0 {
			name = fmt.Sprintf("%s_%03d.png", base, n)
		}
		path := filepath.Join(dir, name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = file.Write(data)
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("%s: every name from %s.png to %s_999.png is taken", dir, base, base)
}

// ShotName is a screenshot's file name without its extension: the model and
// serial, each cut down to characters that are safe in a file name on every
// system, then the time. A wifi serial's host:port becomes host_port.
func ShotName(model, serial string, at time.Time) string {
	parts := make([]string, 0, 3)
	for _, s := range []string{model, serial} {
		if s = namePart(s); s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "device")
	}
	return strings.Join(append(parts, at.Format("20060102-150405")), "_")
}

// namePart keeps ASCII letters, digits, dots, and dashes, turns every run of
// anything else into one underscore, and trims what would make the name
// hidden, look like a flag, or end oddly: leading dots, dashes, and
// underscores, and trailing dots and underscores (Windows drops a trailing
// dot).
func namePart(s string) string {
	var b strings.Builder
	under := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			b.WriteRune(r)
			under = false
		case !under:
			b.WriteByte('_')
			under = true
		}
		if b.Len() >= maxNamePart {
			break
		}
	}
	return strings.TrimRight(strings.TrimLeft(b.String(), "._-"), "._")
}
