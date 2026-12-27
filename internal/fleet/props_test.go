package fleet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// propsADB writes a fake adb that answers `-s SERIAL shell getprop` per
// serial: "a" and "c" list properties, "drops" fails part-way through, and
// "hangs" never answers.
func propsADB(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
case "$2" in
  a) printf '[ro.build.version.sdk]: [36]\n[ro.product.cpu.abi]: [arm64-v8a]\n' ;;
  c) printf '[ro.build.version.sdk]: [35]\r\n[ro.product.cpu.abi]: [x86_64]\r\n' ;;
  drops) printf '[ro.build.version.sdk]: [34]\n[ro.build.fing'; echo "error: closed" >&2; exit 1 ;;
  hangs) exec sleep 30 ;;
  *) echo "adb: device '$2' not found" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPropsReportsEveryDevice(t *testing.T) {
	f := New(adb.New(propsADB(t)), 1)
	devices := []adb.Device{
		{Serial: "c", State: "device"},
		{Serial: "drops", State: "device"},
		{Serial: "b", State: "unauthorized"},
		{Serial: "a", State: "device"},
		{Serial: "hangs", State: "device"},
		{Serial: "gone", State: "device"},
	}
	start := time.Now()
	results := f.Props(context.Background(), devices, 500*time.Millisecond, 0)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Props took %v; a hung device must not hold up the rest past its timeout", elapsed)
	}

	var serials []string
	for _, r := range results {
		serials = append(serials, r.Device.Serial)
	}
	if got, want := strings.Join(serials, " "), "a b c drops gone hangs"; got != want {
		t.Fatalf("results in order %q, want %q", got, want)
	}

	byserial := make(map[string]PropsResult)
	for _, r := range results {
		byserial[r.Device.Serial] = r
	}
	if r := byserial["a"]; r.Err != nil || r.Props["ro.build.version.sdk"] != "36" {
		t.Errorf("a = %+v", r)
	}
	if r := byserial["c"]; r.Err != nil || r.Props["ro.product.cpu.abi"] != "x86_64" {
		t.Errorf("c (CRLF) = %+v", r)
	}
	if r := byserial["b"]; r.Err == nil || r.Err.Error() != "unauthorized" {
		t.Errorf("unauthorized device = %+v, want its state as the error", r)
	}
	// Half a listing is not a listing: the device dropped, so it has no
	// properties rather than some of them.
	if r := byserial["drops"]; r.Err == nil || r.Props != nil || !strings.Contains(r.Err.Error(), "closed") {
		t.Errorf("device that dropped = %+v", r)
	}
	if r := byserial["hangs"]; r.Err == nil || !strings.Contains(r.Err.Error(), "deadline") {
		t.Errorf("hung device = %+v, want a deadline error", r)
	}
	if r := byserial["gone"]; r.Err == nil || !strings.Contains(r.Err.Error(), "not found") {
		t.Errorf("vanished device = %+v", r)
	}
}

func TestPropsConcurrencyLimitAndCancel(t *testing.T) {
	f := New(adb.New(propsADB(t)), 1)
	devices := []adb.Device{{Serial: "a", State: "device"}, {Serial: "c", State: "device"}}
	for _, r := range f.Props(context.Background(), devices, 0, 1) {
		if r.Err != nil {
			t.Errorf("%s: %v", r.Device.Serial, r.Err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, r := range f.Props(ctx, devices, 0, 1) {
		if r.Err == nil {
			t.Errorf("%s read after cancel", r.Device.Serial)
		}
	}
}

func TestPropsNoDevices(t *testing.T) {
	f := New(adb.New(propsADB(t)), 1)
	if results := f.Props(context.Background(), nil, 0, 0); len(results) != 0 {
		t.Errorf("Props(nil) = %v", results)
	}
}

func TestPropsCancelBeforeStartSkipsDevice(t *testing.T) {
	f := New(adb.New(filepath.Join(t.TempDir(), "unused-adb")), 1)
	devices := make([]adb.Device, 16)
	for i := range devices {
		devices[i] = adb.Device{Serial: fmt.Sprintf("dev-%02d", i), State: "device"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, concurrency := range []int{0, 1} {
		for _, r := range f.Props(ctx, devices, 0, concurrency) {
			if r.Err != context.Canceled {
				t.Errorf("concurrency=%d %s: Err = %v, want raw context.Canceled from skip", concurrency, r.Device.Serial, r.Err)
			}
		}
	}
}

func TestFanOutDeduplicatesSerials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$2 $3" >> '` + calls + `'
case "$3" in
  logcat) printf '12-14 10:00:00.000 I/Tag: ok\n' ;;
  *)
    case "$4" in
      getprop) printf '[ro.build.version.sdk]: [36]\n' ;;
      *) sh -c "$4" ;;
    esac
    ;;
esac
`
	adbPath := filepath.Join(dir, "adb")
	if err := os.WriteFile(adbPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := New(adb.New(adbPath), 1)
	devices := []adb.Device{
		{Serial: "b", State: "device"},
		{Serial: "a", State: "device"},
		{Serial: "b", State: "device"},
		{Serial: "a", State: "device"},
	}

	props := f.Props(context.Background(), devices, 0, 0)
	if len(props) != 2 || props[0].Device.Serial != "a" || props[1].Device.Serial != "b" {
		t.Fatalf("Props returned %d results (%+v), want unique [a, b]", len(props), props)
	}

	shell := f.Shell(context.Background(), devices, "echo ok", adb.ShellOptions{}, 0, 0)
	if len(shell) != 2 || shell[0].Device.Serial != "a" || shell[1].Device.Serial != "b" {
		t.Fatalf("Shell returned %d results (%+v), want unique [a, b]", len(shell), shell)
	}

	dump := f.Dump(context.Background(), devices, 10, 0, 0)
	if len(dump) != 2 || dump[0].Device.Serial != "a" || dump[1].Device.Serial != "b" {
		t.Fatalf("Dump returned %d results (%+v), want unique [a, b]", len(dump), dump)
	}

	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 6 {
		t.Fatalf("got %d adb calls, want 6 (one per serial per fan-out):\n%s", len(lines), raw)
	}
}

func TestFanOutPrefersOnlineDeviceForDuplicateSerials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$2 $3" >> '` + calls + `'
case "$3" in
  logcat) printf '12-14 10:00:00.000 I/Tag: ok\n' ;;
  *)
    case "$4" in
      getprop) printf '[ro.build.version.sdk]: [36]\n' ;;
      *) sh -c "$4" ;;
    esac
    ;;
esac
`
	adbPath := filepath.Join(dir, "adb")
	if err := os.WriteFile(adbPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := New(adb.New(adbPath), 1)
	devices := []adb.Device{
		{Serial: "a", State: "offline"},
		{Serial: "a", State: "device", Model: "Pixel"},
	}

	props := f.Props(context.Background(), devices, 0, 0)
	if len(props) != 1 || !props[0].Device.Online() || props[0].Device.Model != "Pixel" || props[0].Err != nil || props[0].Props["ro.build.version.sdk"] != "36" {
		t.Fatalf("Props = %+v, want single online Pixel result with sdk=36", props)
	}

	shell := f.Shell(context.Background(), devices, "echo ok", adb.ShellOptions{}, 0, 0)
	if len(shell) != 1 || !shell[0].Device.Online() || shell[0].Device.Model != "Pixel" || !shell[0].Ran || shell[0].Err != nil || shell[0].Result.ExitCode != 0 {
		t.Fatalf("Shell = %+v, want single online Pixel result exiting 0", shell)
	}

	dump := f.Dump(context.Background(), devices, 10, 0, 0)
	if len(dump) != 1 || !dump[0].Device.Online() || dump[0].Device.Model != "Pixel" || dump[0].Err != nil || len(dump[0].Lines) != 1 {
		t.Fatalf("Dump = %+v, want single online Pixel result with 1 line", dump)
	}

	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d adb calls, want 3 (one per fan-out):\n%s", len(lines), raw)
	}
}
