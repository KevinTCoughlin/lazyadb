package selection

import (
	"context"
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

func TestPickWithoutGroupsFile(t *testing.T) {
	sel := Selection{Groups: []string{"lab"}}
	if sel.Empty() || (Selection{}).Empty() == false {
		t.Error("Empty")
	}
	_, _, err := sel.Pick(context.Background(), adb.New("adb"), "", nil)
	if err == nil || !strings.Contains(err.Error(), "no groups file") {
		t.Errorf("err = %v", err)
	}
}
