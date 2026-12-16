package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A disk that fills part-way through a screenshot leaves no file behind: a
// cut-short PNG under a screenshot's name would pass for one. A file size
// limit stands in for the full disk (the write fails with EFBIG rather than
// ENOSPC, by the same path). Not parallel: the limit is the whole process's.
func TestSaveNewOnAFullDiskLeavesNoFile(t *testing.T) {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	data := make([]byte, 64<<10)

	limit := old
	limit.Cur = 4 << 10
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Skip(err)
	}
	path, err := saveNew(dir, "Pixel_10_FAKE10SERIAL01_20261216-063724", data)
	if rerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); rerr != nil {
		t.Fatal(rerr)
	}

	if err == nil || !errors.Is(err, syscall.EFBIG) {
		t.Fatalf("saveNew = %q, %v; want EFBIG", path, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Errorf("a failed write left %q", left)
	}

	// With room again, the same name is free and the whole image lands.
	path, err = saveNew(dir, "Pixel_10_FAKE10SERIAL01_20261216-063724", data)
	if err != nil || filepath.Base(path) != "Pixel_10_FAKE10SERIAL01_20261216-063724.png" {
		t.Fatalf("after: %q, %v", path, err)
	}
	if got, _ := os.ReadFile(path); len(got) != len(data) {
		t.Errorf("saved %d of %d bytes", len(got), len(data))
	}
}
