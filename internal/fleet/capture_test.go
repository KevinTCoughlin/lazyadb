package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The testdata logs are real lines from a Pixel 10 on Android 17, the same
// lines in logcat's brief form (what a tail reads) and its time form (what
// a dump reads). They include padded tags, a message that itself starts
// with ": ", errors, and one message logged over many lines.
func readLog(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

func TestParseRealLogcat(t *testing.T) {
	t.Parallel()
	brief := readLog(t, "logcat-brief-pixel10.txt")
	stamped := readLog(t, "logcat-time-pixel10.txt")
	if len(brief) != len(stamped) {
		t.Fatalf("%d brief lines, %d time lines", len(brief), len(stamped))
	}
	for i, raw := range brief {
		b := parseLine("s", raw)
		ts := parseStampedLine("s", stamped[i])
		if strings.HasPrefix(raw, "--------- ") {
			if b.Level != 0 || b.Text != raw {
				t.Errorf("marker %q parsed as %+v", raw, b)
			}
			continue
		}
		if b.Level == 0 || b.Tag == "" || b.PID <= 0 || strings.HasSuffix(b.Tag, " ") {
			t.Errorf("line %d %q parsed as level %q tag %q pid %d", i, raw, b.Level, b.Tag, b.PID)
		}
		if ts.Stamp == "" || ts.Level != b.Level || ts.Tag != b.Tag || ts.PID != b.PID || ts.Text != b.Text {
			t.Errorf("line %d: time form %+v differs from brief %+v", i, ts, b)
		}
	}

	for raw, want := range map[string]Line{
		"I/Telecom ( 1980): : isInEmergencyCall: false: TSI.iIEC@7iM":                    {Level: 'I', Tag: "Telecom", PID: 1980, Text: ": isInEmergencyCall: false: TSI.iIEC@7iM"},
		"E/Icing   (15502): Failed to remove thing with error code :error uri not found": {Level: 'E', Tag: "Icing", PID: 15502, Text: "Failed to remove thing with error code :error uri not found"},
		"I/BluetoothQualityReportNativeCallback(15971):   }":                             {Level: 'I', Tag: "BluetoothQualityReportNativeCallback", PID: 15971, Text: "  }"},
	} {
		got := parseLine("s", raw)
		if got.Level != want.Level || got.Tag != want.Tag || got.PID != want.PID || got.Text != want.Text {
			t.Errorf("parseLine(%q) = %+v, want %+v", raw, got, want)
		}
	}
}
