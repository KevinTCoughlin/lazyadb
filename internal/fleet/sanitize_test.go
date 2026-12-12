package fleet

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// Any app on a device can write to its log. A line must not carry a terminal
// escape sequence from there into the UI, where the terminal would obey it.
func TestLogLinesCarryNoControlCharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	// The log line holds an OSC 52 clipboard write, a clear-screen, and a
	// carriage return, in the tag and in the message.
	script := `#!/bin/sh
if [ "$1" = "devices" ]; then
  printf 'List of devices attached\na\tdevice model:Pix\033[2Jel\n'
  exit 0
fi
shift 2
if [ "$1" = "shell" ]; then
  printf 'PID NAME\n1 com.evil\033[2J.app\n'
  exit 0
fi
printf 'E/Ev\033[2Jil( 1): copy\033]52;c;aGk=\007 this\rgone\n'
exec sleep 60
`
	bin := filepath.Join(dir, "adb")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	f := New(adb.New(bin), 64)
	defer f.Close()
	devices, err := f.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Model != "Pix␛[2Jel" {
		t.Errorf("devices = %+v, want the escape in the model made visible", devices)
	}

	select {
	case line := <-f.Lines():
		for name, field := range map[string]string{"Tag": line.Tag, "Text": line.Text, "Proc": line.Proc} {
			if strings.ContainsAny(field, "\x1b\x07\r") {
				t.Errorf("%s = %q, still holds a control character", name, field)
			}
		}
		if want := "copy␛]52;c;aGk=␇ thisgone"; line.Text != want {
			t.Errorf("Text = %q, want %q", line.Text, want)
		}
		if want := "Ev␛[2Jil"; line.Tag != want {
			t.Errorf("Tag = %q, want %q", line.Tag, want)
		}
		if want := "com.evil␛[2J.app"; line.Proc != want {
			t.Errorf("Proc = %q, want %q", line.Proc, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no log line arrived")
	}
}
