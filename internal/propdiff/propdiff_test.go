package propdiff

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func fixture() []fleet.PropsResult {
	return []fleet.PropsResult{
		{
			Device: adb.Device{Serial: "R5CT30", State: "device", Model: "SM_S908B"},
			Props: map[string]string{
				"ro.build.version.sdk":   "34",
				"ro.product.cpu.abi":     "arm64-v8a",
				"ro.product.model":       "SM-S908B",
				"ro.debuggable":          "0",
				"ro.same":                "x",
				"ro.only.here":           "",
				"persist.sys.boot.multi": "one\ntwo",
			},
		},
		{
			Device: adb.Device{Serial: "ZY22", State: "unauthorized"},
			Err:    errors.New("unauthorized"),
		},
		{
			Device: adb.Device{Serial: "emulator-5554", State: "device", Model: "sdk_gphone64_x86_64"},
			Props: map[string]string{
				"ro.build.version.sdk":   "35",
				"ro.product.cpu.abi":     "arm64-v8a",
				"ro.product.model":       "sdk_gphone64_x86_64",
				"ro.debuggable":          "1",
				"ro.same":                "x",
				"persist.sys.boot.multi": "one\ntwo",
			},
		},
	}
}

func names(r Report) []string {
	var out []string
	for _, p := range r.Properties {
		out = append(out, p.Name)
	}
	return out
}

func TestCompare(t *testing.T) {
	r := Compare(fixture(), Options{})

	// Curated first in Curated order (only those some device has), then
	// the differing rest by name. ro.same and the identical multi-line
	// value are left out.
	if got, want := strings.Join(names(r), " "), "ro.product.model ro.build.version.sdk ro.product.cpu.abi ro.debuggable ro.only.here"; got != want {
		t.Fatalf("properties = %q, want %q", got, want)
	}

	byName := make(map[string]Property)
	for _, p := range r.Properties {
		byName[p.Name] = p
	}
	if p := byName["ro.product.cpu.abi"]; !p.Curated || p.Differs {
		t.Errorf("abi = %+v, want curated and not differing (the unread device does not count)", p)
	}
	if p := byName["ro.build.version.sdk"]; !p.Differs || p.Values["R5CT30"] != "34" || p.Values["emulator-5554"] != "35" {
		t.Errorf("sdk = %+v", p)
	}
	// Set to "" on one device and absent on the other is a difference.
	if p := byName["ro.only.here"]; !p.Differs || len(p.Values) != 1 {
		t.Errorf("only.here = %+v", p)
	}
	if _, ok := byName["ro.only.here"].Values["emulator-5554"]; ok {
		t.Error("a missing property must have no entry, not an empty one")
	}
	if r.ReadCount() != 2 || r.Devices[1].Read() || r.Devices[1].Error != "unauthorized" {
		t.Errorf("devices = %+v", r.Devices)
	}
}

func TestCompareAllAndPrefix(t *testing.T) {
	all := Compare(fixture(), Options{All: true})
	if got, want := strings.Join(names(all), " "), "ro.product.model ro.build.version.sdk ro.product.cpu.abi persist.sys.boot.multi ro.debuggable ro.only.here ro.same"; got != want {
		t.Errorf("All: properties = %q, want %q", got, want)
	}

	filtered := Compare(fixture(), Options{All: true, Prefixes: []string{"ro.product.", "persist."}})
	if got, want := strings.Join(names(filtered), " "), "ro.product.model ro.product.cpu.abi persist.sys.boot.multi"; got != want {
		t.Errorf("Prefixes: properties = %q, want %q", got, want)
	}
}

func TestCompareSingleDeviceNeverDiffers(t *testing.T) {
	r := Compare(fixture()[:1], Options{})
	for _, p := range r.Properties {
		if p.Differs || !p.Curated {
			t.Errorf("%+v: one device has nothing to differ from", p)
		}
	}
}

func TestWriteText(t *testing.T) {
	var b bytes.Buffer
	opts := Options{}
	if err := Compare(fixture(), opts).WriteText(&b, opts); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"2 of 3 devices read\n",
		"  ZY22           not read: unauthorized\n",
		"  emulator-5554  sdk_gphone64_x86_64\n",
		"KEY PROPERTIES\n",
		"* ro.build.version.sdk\n    R5CT30         34\n    emulator-5554  35\n",
		"  ro.product.cpu.abi  arm64-v8a  (all)\n",
		"OTHER DIFFERENCES (2)\n",
		"* ro.only.here\n    R5CT30         \"\"\n    emulator-5554  (unset)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report is missing %q:\n%s", want, got)
		}
	}
}

func TestWriteTextMultiLineValue(t *testing.T) {
	results := fixture()
	results[2].Props["persist.sys.boot.multi"] = "three"
	var b bytes.Buffer
	if err := Compare(results, Options{}).WriteText(&b, Options{}); err != nil {
		t.Fatal(err)
	}
	// The second line sits under the first, not at the left margin where
	// it would read as a property of its own.
	want := "    R5CT30         one\n                   two\n    emulator-5554  three\n"
	if !strings.Contains(b.String(), want) {
		t.Errorf("report is missing %q:\n%s", want, b.String())
	}
}

func TestWriteTextNothingRead(t *testing.T) {
	var b bytes.Buffer
	if err := Compare(fixture()[1:2], Options{}).WriteText(&b, Options{}); err != nil {
		t.Fatal(err)
	}
	if got, want := b.String(), "0 of 1 devices read\n  ZY22  not read: unauthorized\n"; got != want {
		t.Errorf("report = %q, want %q", got, want)
	}
}

func TestWriteJSON(t *testing.T) {
	var b bytes.Buffer
	if err := Compare(fixture(), Options{}).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Devices []struct {
			Serial, State, Error string
		}
		Properties []struct {
			Name    string
			Curated bool
			Differs bool
			Values  map[string]string
		}
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if len(got.Devices) != 3 || got.Devices[1].Error != "unauthorized" {
		t.Errorf("devices = %+v", got.Devices)
	}
	if len(got.Properties) != 5 || got.Properties[1].Name != "ro.build.version.sdk" || got.Properties[1].Values["emulator-5554"] != "35" {
		t.Errorf("properties = %+v", got.Properties)
	}

	// An empty report is still a document with both arrays.
	b.Reset()
	if err := Compare(nil, Options{}).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `"devices": []`) || !strings.Contains(b.String(), `"properties": []`) {
		t.Errorf("empty report = %s", b.String())
	}
}
