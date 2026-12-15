package known

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Forget runs in a tea.Cmd goroutine while Update may be calling Remember,
// so writes can overlap. Each one snapshots the map and renames a temp file
// over the store; unserialized, an older snapshot could land last and drop
// a device that was just remembered.
func TestConcurrentWritesKeepEveryChange(t *testing.T) {
	const writers = 16
	for round := range 40 {
		path := filepath.Join(t.TempDir(), "known.json")
		store, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Remember(Device{DeviceID: "gone", Addr: "10.0.0.9:5555"}); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		for i := range writers {
			wg.Go(func() {
				if err := store.Remember(Device{DeviceID: fmt.Sprintf("D%02d", i), Addr: "10.0.0.1:5555"}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Go(func() {
			if err := store.Forget("gone"); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()

		reloaded, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		got := reloaded.List()
		if len(got) != writers {
			t.Fatalf("round %d: %d devices on disk, want %d: %+v", round, len(got), writers, got)
		}
		for _, d := range got {
			if d.DeviceID == "gone" {
				t.Fatalf("round %d: forgotten device is back on disk", round)
			}
		}
	}
}

// A failed write keeps the old file whole and leaves no temp file behind,
// and the in-memory store still has the change for this session.
func TestSaveFailureKeepsStoreIntact(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "known.json")
	store, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Remember(Device{DeviceID: "A", Addr: "10.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := store.Remember(Device{DeviceID: "B", Addr: "10.0.0.2:2"}); err == nil {
		t.Fatal("Remember into a read-only directory succeeded")
	}
	if got := len(store.List()); got != 2 {
		t.Errorf("in-memory store has %d devices after a failed save, want 2", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("store file changed by a failed save:\n%s", after)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".known-") {
			t.Errorf("temp file %s left behind", e.Name())
		}
	}
}

func TestSaveFailsWhenParentIsAFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Load reports ENOTDIR but still hands back an empty store to run with.
	store, _ := Load(filepath.Join(blocker, "known.json"))
	if err := store.Forget("x"); err == nil {
		t.Error("save under a regular file succeeded")
	}
}

func TestLoadUnreadablePathReportsError(t *testing.T) {
	dir := t.TempDir() // a directory: ReadFile fails, but not with ErrNotExist
	store, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "read ") {
		t.Fatalf("Load(dir) error = %v, want a read error", err)
	}
	if store == nil || len(store.List()) != 0 {
		t.Errorf("Load(dir) store = %+v, want an empty usable store", store)
	}
}

func TestLoadSkipsEntriesWithoutDeviceID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	raw := `[{"device_id":"","addr":"1.2.3.4:5"},{"device_id":"OK","addr":"1.2.3.4:6"}]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.List(); len(got) != 1 || got[0].DeviceID != "OK" {
		t.Errorf("List = %+v, want only OK", got)
	}
}

func TestListTiesBreakByDeviceID(t *testing.T) {
	store, _ := Load("")
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, id := range []string{"c", "a", "b"} {
		if err := store.Remember(Device{DeviceID: id, LastConnected: at}); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for _, d := range store.List() {
		ids = append(ids, d.DeviceID)
	}
	if got := strings.Join(ids, ","); got != "a,b,c" {
		t.Errorf("order = %s, want a,b,c", got)
	}
}

func TestRememberStampsZeroTime(t *testing.T) {
	store, _ := Load("") // no path: in memory only, save is a no-op
	before := time.Now()
	if err := store.Remember(Device{DeviceID: "A"}); err != nil {
		t.Fatal(err)
	}
	if got := store.List()[0].LastConnected; got.Before(before) {
		t.Errorf("LastConnected = %v, want stamped with now", got)
	}
}

func TestDefaultPath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME is Linux-specific")
	}
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/cfg", "lazyadb", "known.json"); got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
}
