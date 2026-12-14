package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// Tool arguments come from an agent, and the SDK checks only their JSON
// types against the schema. What lazyadb then makes of them (splitting
// serials and groups, defaulting and capping timeouts, line counts and
// output caps, reading a level) must hold for anything that decodes.
func FuzzToolArguments(f *testing.F) {
	for _, seed := range []string{
		`{}`,
		`{"serials":["R5CT30,ZY22"," emulator-5554 ",""],"groups":["lab",",,"]}`,
		`{"serials":["a","a"],"timeout_seconds":-1,"lines":-5,"max_output_bytes":0}`,
		`{"timeout_seconds":1e308,"lines":9999999,"max_output_bytes":9999999999}`,
		`{"timeout_seconds":1e-9,"min_level":"warn","filter":"pkg:com.example* pid:12 text"}`,
		`{"min_level":"\u0000","command":"reboot","names":["ro.x"],"prefixes":["ro."]}`,
		`{"groups":["été, x"],"all":true}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var sel selectArgs
		if json.Unmarshal(data, &sel) == nil {
			s := sel.selection()
			for _, list := range [][]string{s.Serials, s.Groups} {
				seen := map[string]bool{}
				for _, item := range list {
					if item == "" || item != strings.TrimSpace(item) || strings.Contains(item, ",") || seen[item] {
						t.Fatalf("selection item %q from %s", item, data)
					}
					seen[item] = true
				}
			}
			if s.Empty() != (len(s.Serials) == 0 && len(s.Groups) == 0) {
				t.Fatal("Empty disagrees with the lists")
			}
		}

		var args struct {
			TimeoutSeconds float64 `json:"timeout_seconds"`
			Lines          int     `json:"lines"`
			MaxOutputBytes int     `json:"max_output_bytes"`
			MinLevel       string  `json:"min_level"`
		}
		if json.Unmarshal(data, &args) != nil {
			return
		}
		for _, def := range []time.Duration{propsTimeout, shellTimeout} {
			if d := timeoutArg(args.TimeoutSeconds, def); d < time.Millisecond || d > maxTimeout {
				t.Fatalf("timeout %v from %v", d, args.TimeoutSeconds)
			}
		}
		if n := boundedArg(args.Lines, defaultLines, maxLines); n < 1 || n > maxLines {
			t.Fatalf("lines %d from %d", n, args.Lines)
		}
		if n := boundedArg(args.MaxOutputBytes, adb.DefaultMaxOutput, maxOutputLimit); n < 1 || n > maxOutputLimit {
			t.Fatalf("max output %d from %d", n, args.MaxOutputBytes)
		}
		level, err := parseLevel(args.MinLevel)
		switch {
		case err != nil && level != 0:
			t.Fatalf("level %q with an error", level)
		case err == nil && level == 0 && strings.TrimSpace(args.MinLevel) != "":
			t.Fatalf("min_level %q read as no level", args.MinLevel)
		case err == nil && level != 0 && !strings.ContainsRune("VDIWEF", rune(level)):
			t.Fatalf("level %q", level)
		}

		// Each tool's own argument type decodes the same input without
		// panicking.
		for _, into := range []any{&groupsArgs{}, &getPropsArgs{}, &diffPropsArgs{}, &logcatArgs{}, &shellArgs{}} {
			_ = json.Unmarshal(data, into)
		}
	})
}
