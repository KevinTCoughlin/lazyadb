package selection

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// pickADB is a fake adb answering `-s SERIAL shell getprop`: "usb1" is a
// Samsung, "10.0.0.5:41000" is a Pixel on wifi whose ro.serialno is
// WIFISERIAL, and "flaky" cannot be read.
func pickADB(t *testing.T) *adb.Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake adb script is POSIX-only")
	}
	script := `#!/bin/sh
case "$2" in
  usb1) printf '[ro.product.manufacturer]: [samsung]\n[ro.serialno]: [usb1]\n' ;;
  10.0.0.5:41000) printf '[ro.product.manufacturer]: [Google]\n[ro.serialno]: [WIFISERIAL]\n' ;;
  *) echo "error: device '$2' offline" >&2; exit 1 ;;
esac
`
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return adb.New(path)
}

func groupsFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "groups.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const pickGroups = `
[groups.lab]
serials = ["usb1", "WIFISERIAL", "unplugged"]

[groups.samsungs]
match = ["manufacturer=samsung"]

[groups.empty]

[groups.nobody]
match = ["manufacturer=nokia"]
`

var pickDevices = []adb.Device{
	{Serial: "10.0.0.5:41000", State: "device"},
	{Serial: "flaky", State: "device"},
	{Serial: "usb1", State: "device"},
	{Serial: "usb2", State: "unauthorized"},
}

func serialsOf(devices []adb.Device) string {
	var out []string
	for _, d := range devices {
		out = append(out, d.Serial+"="+d.State)
	}
	return strings.Join(out, " ")
}

func TestPickGroupsResolvesMembers(t *testing.T) {
	sel := Selection{Groups: []string{"lab", "samsungs", "lab"}}
	picked, notes, err := sel.Pick(context.Background(), pickADB(t), groupsFile(t, pickGroups), pickDevices)
	if err != nil {
		t.Fatal(err)
	}
	// Members come in device order; usb1 is in both groups but picked once;
	// the wifi device is found by its ro.serialno; a member that is not
	// attached is still reported, after the attached ones.
	if got, want := serialsOf(picked), "10.0.0.5:41000=device usb1=device unplugged=not attached"; got != want {
		t.Errorf("picked = %s\nwant      %s", got, want)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "cannot match flaky") {
		t.Errorf("notes = %q, want one about the unreadable device", notes)
	}
}

func TestPickSerialsComeFirstAndAreNotRepeated(t *testing.T) {
	sel := Selection{Serials: []string{"usb2", "usb1"}, Groups: []string{"samsungs"}}
	picked, _, err := sel.Pick(context.Background(), pickADB(t), groupsFile(t, pickGroups), pickDevices)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := serialsOf(picked), "usb2=unauthorized usb1=device"; got != want {
		t.Errorf("picked = %s, want %s", got, want)
	}
}

func TestPickNotesGroupsThatComeToNothing(t *testing.T) {
	sel := Selection{Groups: []string{"empty", "nobody"}}
	picked, notes, err := sel.Pick(context.Background(), pickADB(t), groupsFile(t, pickGroups), pickDevices)
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 0 {
		t.Errorf("picked = %s, want nothing", serialsOf(picked))
	}
	joined := strings.Join(notes, "\n")
	for _, want := range []string{`group "empty" is empty`, `group "nobody" matches no attached device`} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q lack %q", notes, want)
		}
	}
}

func TestPickUnknownGroupIsAnError(t *testing.T) {
	sel := Selection{Groups: []string{"lab", "typo"}}
	_, _, err := sel.Pick(context.Background(), pickADB(t), groupsFile(t, pickGroups), pickDevices)
	if err == nil || !strings.Contains(err.Error(), "typo") {
		t.Errorf("err = %v, want one naming the unknown group", err)
	}
}

func TestPickUnreadableGroupsFileIsAnError(t *testing.T) {
	sel := Selection{Groups: []string{"lab"}}
	_, _, err := sel.Pick(context.Background(), pickADB(t), groupsFile(t, "[groups.lab\nserials = 1"), pickDevices)
	if err == nil {
		t.Error("Pick with a malformed groups file succeeded")
	}
}

func TestGroupPropsSkipsReadsSerialGroupsDoNotNeed(t *testing.T) {
	// A group of attached serials needs no properties, so no device is
	// asked (the client would fail if it were run).
	cfg, err := LoadGroups(groupsFile(t, "[groups.g]\nserials = [\"usb1\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	gs, err := cfg.Lookup([]string{"g"})
	if err != nil {
		t.Fatal(err)
	}
	props, notes := GroupProps(context.Background(), adb.New(filepath.Join(t.TempDir(), "missing")), gs, pickDevices)
	if props != nil || notes != nil {
		t.Errorf("GroupProps = %v, %q; want no reads", props, notes)
	}
}
