package groups

import (
	"slices"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

func TestResolve(t *testing.T) {
	cfg, err := Parse("g.toml", []byte(`
[groups.lab]
serials = ["R5CT30XXXXX", "3A2B1C", "GONE1"]

[groups.samsungs]
match = ["manufacturer=samsung"]

[groups.usb]
match = ["transport=usb"]

[groups.both]
serials = ["R5CT30XXXXX"]
match = ["manufacturer=samsung", "transport=emulator"]

[groups.empty]
`))
	if err != nil {
		t.Fatal(err)
	}
	devices := []adb.Device{
		{Serial: "192.168.1.40:41234", State: "device"},
		{Serial: "R5CT30XXXXX", State: "device"},
		{Serial: "ZY22XXXXXX", State: "unauthorized"},
		{Serial: "emulator-5554", State: "device"},
	}
	props := map[string]map[string]string{
		"192.168.1.40:41234": {"ro.serialno": "3A2B1C", "ro.product.manufacturer": "Google"},
		"R5CT30XXXXX":        {"ro.serialno": "R5CT30XXXXX", "ro.product.manufacturer": "samsung"},
		"emulator-5554":      {"ro.serialno": "EMULATOR35X1X11X0", "ro.product.manufacturer": "Google"},
	}
	gs, err := cfg.Lookup(cfg.Names())
	if err != nil {
		t.Fatal(err)
	}
	if !NeedsProps(gs, devices) {
		t.Errorf("NeedsProps = false")
	}
	got := map[string][]string{}
	missing := map[string][]string{}
	for _, r := range Resolve(gs, devices, props) {
		for _, m := range r.Members {
			got[r.Group.Name] = append(got[r.Group.Name], m.Device.Serial+" "+m.Why)
		}
		missing[r.Group.Name] = r.Missing
	}
	want := map[string][]string{
		// The wifi device answers to its ro.serialno, whatever its port.
		"lab":      {"192.168.1.40:41234 ro.serialno 3A2B1C", "R5CT30XXXXX serial"},
		"samsungs": {"R5CT30XXXXX manufacturer=samsung"},
		// The unauthorized device is still known to be on usb.
		"usb": {"R5CT30XXXXX transport=usb", "ZY22XXXXXX transport=usb"},
		// A device in by serial and by rule is listed once.
		"both": {"R5CT30XXXXX serial", "emulator-5554 transport=emulator"},
	}
	for name, w := range want {
		if !slices.Equal(got[name], w) {
			t.Errorf("%s = %q, want %q", name, got[name], w)
		}
	}
	if len(got["empty"]) != 0 {
		t.Errorf("empty = %q", got["empty"])
	}
	if !slices.Equal(missing["lab"], []string{"GONE1"}) {
		t.Errorf("lab missing = %q", missing["lab"])
	}
}

func TestResolveListsEachSerialOnce(t *testing.T) {
	wifi := adb.Device{Serial: "192.168.1.40:41234", State: "device"}
	usb := adb.Device{Serial: "USB", State: "device"}
	groups := []Group{
		{Name: "lab", Serials: []string{"USB", "SAVED", "GONE", "AWAY", "GONE"}},
		{Name: "desk", Serials: []string{"USB"}},
	}
	props := map[string]map[string]string{wifi.Serial: {SerialNoProp: "SAVED"}}
	got := Resolve(groups, []adb.Device{wifi, usb, wifi, usb}, props)
	if want := []Member{{Device: wifi, Why: "ro.serialno SAVED"}, {Device: usb, Why: "serial"}}; !slices.Equal(got[0].Members, want) {
		t.Errorf("lab members = %+v, want %+v", got[0].Members, want)
	}
	if want := []string{"GONE", "AWAY"}; !slices.Equal(got[0].Missing, want) {
		t.Errorf("lab missing = %q, want %q", got[0].Missing, want)
	}
	if want := []Member{{Device: usb, Why: "serial"}}; !slices.Equal(got[1].Members, want) {
		t.Errorf("desk members = %+v, want %+v", got[1].Members, want)
	}
}

func TestNeedsPropsOnlyWhenItMust(t *testing.T) {
	cfg, err := Parse("g.toml", []byte("[groups.a]\nserials = [\"A\"]\nmatch = [\"transport=usb\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := cfg.Lookup([]string{"a"})
	if NeedsProps(gs, []adb.Device{{Serial: "A", State: "device"}}) {
		t.Errorf("attached serial and a transport rule should not need getprop")
	}
	if !NeedsProps(gs, []adb.Device{{Serial: "B", State: "device"}}) {
		t.Errorf("an unattached serial may be a ro.serialno")
	}
}

func TestResolvePrefersOnlineDuplicate(t *testing.T) {
	groups := []Group{{Serials: []string{"A"}}}
	online := adb.Device{Serial: "A", State: "device", Model: "Pixel"}
	offline := adb.Device{Serial: "A", State: "offline"}
	for _, devices := range [][]adb.Device{{offline, online}, {online, offline}} {
		got := Resolve(groups, devices, nil)[0].Members
		want := []Member{{Device: online, Why: "serial"}}
		if !slices.Equal(got, want) {
			t.Errorf("members = %+v, want %+v", got, want)
		}
	}
}
