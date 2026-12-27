package selection

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

func TestSplitList(t *testing.T) {
	if got := SplitList(" a, ,b,,c "); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("SplitList = %q", got)
	}
	if got := SplitList(" , "); got != nil {
		t.Errorf("SplitList of nothing = %q", got)
	}
}

func TestSerials(t *testing.T) {
	devices := []adb.Device{{Serial: "a", State: "device"}, {Serial: "b", State: "offline"}}
	if got := Serials(devices, nil); !slices.Equal(got, devices) {
		t.Errorf("no serials = %+v", got)
	}
	got := Serials(devices, []string{"b", "gone", "b"})
	if len(got) != 2 || got[0] != devices[1] || got[1] != (adb.Device{Serial: "gone", State: NotAttached}) {
		t.Errorf("Serials = %+v", got)
	}
}

func TestSerialsPrefersOnlineForDuplicates(t *testing.T) {
	onlineFirst := []adb.Device{
		{Serial: "a", State: "device", Model: "Pixel"},
		{Serial: "a", State: "offline"},
	}
	if got := Serials(onlineFirst, []string{"a"}); len(got) != 1 || got[0] != onlineFirst[0] {
		t.Errorf("online-first duplicates = %+v, want %+v", got, onlineFirst[:1])
	}

	offlineFirst := []adb.Device{
		{Serial: "a", State: "offline"},
		{Serial: "a", State: "device", Model: "Pixel"},
	}
	if got := Serials(offlineFirst, []string{"a"}); len(got) != 1 || got[0] != offlineFirst[1] {
		t.Errorf("offline-first duplicates = %+v, want %+v", got, offlineFirst[1:])
	}

	twoOnline := []adb.Device{
		{Serial: "a", State: "device", Model: "First"},
		{Serial: "a", State: "device", Model: "Second"},
	}
	if got := Serials(twoOnline, []string{"a"}); len(got) != 1 || got[0] != twoOnline[0] {
		t.Errorf("two online duplicates = %+v, want %+v", got, twoOnline[:1])
	}
}

func TestPickWithoutGroupsFile(t *testing.T) {
	sel := Selection{Groups: []string{"lab"}}
	if sel.Empty() || (Selection{}).Empty() == false {
		t.Error("Empty")
	}
	// A stand-in that leaves a mark if anything runs it: with no groups
	// file there is nothing to resolve, and a test must never reach the
	// real adb on PATH (a phone may be attached).
	client, ran := trapADB(t)
	_, _, err := sel.Pick(context.Background(), client, "", nil)
	if err == nil || !strings.Contains(err.Error(), "no groups file") {
		t.Errorf("err = %v", err)
	}
	if ran() {
		t.Error("Pick ran adb without a groups file")
	}
}

// trapADB is an adb that does nothing but record that it was run.
func trapADB(t *testing.T) (*adb.Client, func() bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	script := "#!/bin/sh\ntouch '" + mark + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return adb.New(filepath.Join(dir, "adb")), func() bool {
		_, err := os.Stat(mark)
		return err == nil
	}
}
