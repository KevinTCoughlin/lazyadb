package fleet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

func encodePNG(t testing.TB, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// screencapADB is an adb whose screencap sends a 6×4 PNG for ok-* serials,
// half of one for cut-*, fails for bad-*, and hangs for slow-*.
func screencapADB(t *testing.T) (bin string, image []byte) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	image = encodePNG(t, 6, 4)
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), image, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "half.png"), image[:len(image)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "adb")
	script := `#!/bin/sh
d='` + dir + `'
[ "$1 $3 $4 $5" = "-s exec-out screencap -p" ] || { echo "unexpected: $*" >&2; exit 64; }
case "$2" in
ok-*) cat "$d/screen.png" ;;
cut-*) cat "$d/half.png" ;;
bad-*) echo "error: device '$2' not found" >&2; exit 1 ;;
slow-*) exec sleep 30 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, image
}

var shotTime = time.Date(2026, 12, 16, 3, 15, 0, 0, time.Local)

func TestScreenshotSaves(t *testing.T) {
	t.Parallel()
	bin, want := screencapADB(t)
	f := New(adb.New(bin), 1)
	dir := t.TempDir()

	shot, err := f.Screenshot(t.Context(), "ok-1", "Pixel_10", dir, shotTime)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(dir, "Pixel_10_ok-1_20261216-031500.png")
	if shot != (Shot{Serial: "ok-1", Path: wantPath, Bytes: len(want), Width: 6, Height: 4}) {
		t.Errorf("shot = %+v", shot)
	}
	if got, err := os.ReadFile(wantPath); err != nil || !bytes.Equal(got, want) {
		t.Errorf("file: %d bytes, %v", len(got), err)
	}

	// The same name again never replaces the first file.
	for i := 1; i <= 2; i++ {
		again, err := f.Screenshot(t.Context(), "ok-1", "Pixel_10", dir, shotTime)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, fmt.Sprintf("Pixel_10_ok-1_20261216-031500_%03d.png", i)); again.Path != want {
			t.Errorf("capture %d saved as %s, want %s", i+1, again.Path, want)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 3 {
		t.Errorf("%d files, want 3", len(entries))
	}
}

// A capture that fails, or that sends less than a whole PNG, leaves nothing
// behind; the error says why.
func TestScreenshotFailuresWriteNothing(t *testing.T) {
	t.Parallel()
	bin, _ := screencapADB(t)
	f := New(adb.New(bin), 1)
	dir := t.TempDir()
	for serial, want := range map[string]string{
		"bad-1": "error: device 'bad-1' not found",
		"cut-1": "PNG cut short",
	} {
		_, err := f.Screenshot(t.Context(), serial, "", dir, shotTime)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", serial, err, want)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files left behind: %v", entries)
	}

	// A directory that cannot be written to is the save's error.
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		locked := filepath.Join(t.TempDir(), "locked")
		if err := os.Mkdir(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Screenshot(t.Context(), "ok-1", "", locked, shotTime); !errors.Is(err, os.ErrPermission) {
			t.Errorf("read-only dir: err = %v", err)
		}
	}
}

// Cancelling says so, rather than reporting adb's "signal: killed".
func TestScreenshotCancelled(t *testing.T) {
	t.Parallel()
	bin, _ := screencapADB(t)
	f := New(adb.New(bin), 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := f.Screenshot(ctx, "slow-1", "", t.TempDir(), shotTime)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancel did not stop the capture")
	}
}

// Devices saving into one directory at once never take the same name.
func TestSaveNewIsExclusive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const n = 24
	paths := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			path, err := saveNew(dir, "same", []byte{byte(i)})
			if err != nil {
				t.Error(err)
			}
			paths[i] = path
		})
	}
	wg.Wait()
	slices.Sort(paths)
	if len(slices.Compact(paths)) != n {
		t.Fatalf("names reused: %v", paths)
	}
	seen := make(map[byte]bool)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil || len(data) != 1 || seen[data[0]] {
			t.Fatalf("%s: %v %v", p, data, err)
		}
		seen[data[0]] = true
	}

	// Every name taken: an error, and nothing overwritten.
	full := t.TempDir()
	for i := range 1000 {
		name := "x.png"
		if i > 0 {
			name = fmt.Sprintf("x_%03d.png", i)
		}
		if err := os.WriteFile(filepath.Join(full, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := saveNew(full, "x", []byte("new")); err == nil || !strings.Contains(err.Error(), "every name") {
		t.Errorf("full: err = %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(full, "x.png")); len(data) != 0 {
		t.Error("x.png was overwritten")
	}
}

func TestScreenshotDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	nested := filepath.Join(base, "a", "b")
	if got, err := ScreenshotDir(nested); err != nil || got != nested {
		t.Errorf("nested: %q, %v", got, err)
	}
	if info, err := os.Stat(nested); err != nil || !info.IsDir() {
		t.Errorf("not created: %v", err)
	}

	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ScreenshotDir(file); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("file: err = %v", err)
	}
	if _, err := ScreenshotDir(filepath.Join(file, "under")); err == nil {
		t.Error("a directory under a file")
	}
	if _, err := ScreenshotDir(""); err == nil {
		t.Error("empty dir accepted")
	}
	if got, err := ScreenshotDir("."); err != nil || !filepath.IsAbs(got) {
		t.Errorf("relative: %q, %v", got, err)
	}
}

func TestShotName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ model, serial, want string }{
		{"Pixel_10", "57220DLCR001SH", "Pixel_10_57220DLCR001SH_20261216-031500"},
		{"", "emulator-5554", "emulator-5554_20261216-031500"},
		{"SM-A166U1", "192.168.1.40:37155", "SM-A166U1_192.168.1.40_37155_20261216-031500"},
		{"", "adb-57220DLCR001SH-x._adb-tls-connect._tcp", "adb-57220DLCR001SH-x._adb-tls-connect._tcp_20261216-031500"},
		{"../../etc", "-rf", "etc_rf_20261216-031500"},
		{"测试 phone", ".hidden.", "phone_hidden_20261216-031500"},
		{"", "", "device_20261216-031500"},
		{"...", "__", "device_20261216-031500"},
		{strings.Repeat("a", 100), "s", strings.Repeat("a", maxNamePart) + "_s_20261216-031500"},
	} {
		if got := ShotName(tc.model, tc.serial, shotTime); got != tc.want {
			t.Errorf("ShotName(%q, %q) = %q, want %q", tc.model, tc.serial, got, tc.want)
		}
	}
}
