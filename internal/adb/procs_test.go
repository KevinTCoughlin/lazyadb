package adb

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseProcesses(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want map[int]string
	}{
		{
			name: "toybox ps -A -o PID,NAME",
			out: "  PID NAME                       \n" +
				"    1 init\n" +
				"  261 [irq/321-google HS]\n" +
				" 4036 com.android.systemui\n" +
				"30954 com.example.app:remote\r\n",
			want: map[int]string{
				1:     "init",
				261:   "[irq/321-google HS]",
				4036:  "com.android.systemui",
				30954: "com.example.app:remote",
			},
		},
		{
			name: "toolbox ps, with its unlabelled state column",
			out: "USER      PID   PPID  VSIZE  RSS   WCHAN              PC  NAME\n" +
				"root      1     0     8904   788   SyS_epoll_ 0000000000 S /init\n" +
				"u0_a57    3121  203   1500000 60000 SyS_epoll_ 0000000000 S com.example.app\n",
			want: map[int]string{1: "/init", 3121: "com.example.app"},
		},
		{
			name: "toolbox ps given flags it does not know prints only the header",
			out:  "USER      PID   PPID  VSIZE  RSS   WCHAN              PC  NAME\n",
			want: map[int]string{},
		},
		{
			name: "noise before the header and malformed rows are skipped",
			out: "WARNING: linker: something\n" +
				"PID NAME\n" +
				"abc broken\n" +
				"12\n" +
				"77 ok\n",
			want: map[int]string{77: "ok"},
		},
		{name: "empty", out: "", want: map[int]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseProcesses(tt.out); !maps.Equal(got, tt.want) {
				t.Errorf("parseProcesses() = %v, want %v", got, tt.want)
			}
		})
	}
}

// psADB writes a fake adb that answers `shell ps -A -o PID,NAME` with modern
// and plain `shell ps` with legacy.
func psADB(t *testing.T, modern, legacy string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nshift 2\nif [ \"$3\" = \"-A\" ]; then\n" + modern + "\nelse\n" + legacy + "\nfi\n"
	bin := filepath.Join(dir, "adb")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestProcessesFallsBackToPlainPs(t *testing.T) {
	legacy := `echo "USER PID PPID VSIZE RSS WCHAN PC NAME"
echo "u0_a57 3121 203 1500000 60000 SyS_epoll_ 0000000000 S com.example.app"`
	want := map[int]string{3121: "com.example.app"}

	tests := []struct {
		name   string
		modern string
	}{
		{"toolbox prints only its header for unknown flags", `echo "USER PID PPID VSIZE RSS WCHAN PC NAME"`},
		{"a ps that rejects the flags outright", `echo "ps: bad option" >&2; exit 1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := New(psADB(t, tt.modern, legacy)).Processes(context.Background(), "a")
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got, want) {
				t.Errorf("Processes() = %v, want %v", got, want)
			}
		})
	}
}

func TestProcessesPrefersTheModernListing(t *testing.T) {
	// Toybox's plain ps lists only the shell's own processes, so it must
	// not be what answers on a device that understands -A.
	bin := psADB(t, `echo "PID NAME"; echo "3121 com.example.app"`, `echo "USER PID PPID VSZ RSS WCHAN ADDR S NAME"; echo "shell 9 1 0 0 0 0 R ps"`)
	got, err := New(bin).Processes(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int]string{3121: "com.example.app"}; !maps.Equal(got, want) {
		t.Errorf("Processes() = %v, want %v", got, want)
	}
}

func TestProcessesTreatsAnEmptyListingAsAnError(t *testing.T) {
	header := `echo "USER PID PPID VSIZE RSS WCHAN PC NAME"`
	got, err := New(psADB(t, header, header)).Processes(context.Background(), "a")
	if err == nil {
		t.Errorf("Processes() = %v, nil; want an error for a listing with no rows", got)
	}
}
