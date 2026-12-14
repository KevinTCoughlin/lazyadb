package propdiff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// fuzzFleet builds up to four devices from spec, one "D NAME=VALUE" per
// line: D is the device (its byte mod 4), and a device whose line is just
// "D!" could not be read. NAME may be a curated property.
func fuzzFleet(spec string) []fleet.PropsResult {
	results := make([]fleet.PropsResult, 4)
	for i := range results {
		results[i].Device = adb.Device{Serial: fmt.Sprintf("dev%d", i), State: "device"}
		results[i].Props = map[string]string{}
	}
	for _, line := range strings.Split(spec, "\n") {
		if line == "" {
			continue
		}
		r := &results[int(line[0])%4]
		rest := line[1:]
		if rest == "!" {
			r.Props, r.Err = nil, errors.New("unauthorized")
			continue
		}
		name, value, _ := strings.Cut(strings.TrimPrefix(rest, " "), "=")
		if name == "" {
			continue
		}
		if len(name) == 2 && name[0] == 'c' && name[1] >= '0' && name[1] <= '9' {
			// "c3" stands for the fourth curated property, so curated
			// names turn up often.
			name = Curated[int(name[1]-'0')%len(Curated)]
		}
		if r.Err == nil {
			r.Props[name] = strings.ReplaceAll(value, `\n`, "\n")
		}
	}
	return results
}

// FuzzCompare checks the diff against a direct reading of what it should
// say: a property differs exactly when the read devices do not all hold the
// same value; curated properties lead in their order; the rest are sorted
// and include every differing property (and, with All, every property)
// that the prefixes let through; and both writers take any report.
func FuzzCompare(f *testing.F) {
	f.Add("0 ro.a=1\n1 ro.a=2\n2 c0=x\n3!", false, "")
	f.Add("0 ro.a=1\n1 ro.a=1\n0 ro.b=\n1 ro.b=x\\ny", true, "ro.")
	f.Add("0 c1=Pixel\n1 c1=Pixel\n2 c1=Pixel\n3 c1=Pixel", false, "ro.product.")
	f.Add("0!\n1!\n2!\n3!", true, "")
	f.Fuzz(func(t *testing.T, spec string, all bool, prefix string) {
		results := fuzzFleet(spec)
		var prefixes []string
		if prefix != "" {
			prefixes = strings.Split(prefix, ",")
		}
		opts := Options{All: all, Prefixes: prefixes}
		r := Compare(results, opts)

		if len(r.Devices) != len(results) {
			t.Fatalf("%d devices in the report, %d given", len(r.Devices), len(results))
		}
		var read []fleet.PropsResult
		for i, res := range results {
			if r.Devices[i].Serial != res.Device.Serial || r.Devices[i].Read() != (res.Err == nil) {
				t.Fatalf("device %d is %+v for %+v", i, r.Devices[i], res)
			}
			if res.Err == nil {
				read = append(read, res)
			}
		}

		// What the report should hold, worked out directly.
		differs := func(name string) bool {
			for _, res := range read {
				v, ok := res.Props[name]
				if !ok || v != read[0].Props[name] {
					return true
				}
			}
			return false
		}
		listed := map[string]bool{}
		var curatedSeen []string
		var others []string
		for _, p := range r.Properties {
			if listed[p.Name] {
				t.Fatalf("%s listed twice", p.Name)
			}
			listed[p.Name] = true
			if !matches(p.Name, prefixes) {
				t.Fatalf("%s listed despite prefixes %q", p.Name, prefixes)
			}
			if p.Differs != differs(p.Name) {
				t.Fatalf("%s: Differs = %v, values %q", p.Name, p.Differs, p.Values)
			}
			for _, res := range read {
				v, ok := res.Props[p.Name]
				got, gotOK := p.Values[res.Device.Serial]
				if ok != gotOK || v != got {
					t.Fatalf("%s on %s: %q (%v), want %q (%v)", p.Name, res.Device.Serial, got, gotOK, v, ok)
				}
			}
			if len(p.Values) > len(read) {
				t.Fatalf("%s has values for devices that were not read: %q", p.Name, p.Values)
			}
			if p.Curated != slices.Contains(Curated, p.Name) {
				t.Fatalf("%s: Curated = %v", p.Name, p.Curated)
			}
			if p.Curated {
				if len(others) > 0 {
					t.Fatalf("curated %s after %q", p.Name, others)
				}
				curatedSeen = append(curatedSeen, p.Name)
			} else {
				if !all && !p.Differs {
					t.Fatalf("%s listed though the devices agree", p.Name)
				}
				others = append(others, p.Name)
			}
		}
		if !slices.IsSorted(others) {
			t.Fatalf("others out of order: %q", others)
		}
		want := slices.DeleteFunc(slices.Clone(Curated), func(name string) bool { return !listed[name] })
		if !slices.Equal(curatedSeen, want) {
			t.Fatalf("curated %q, want them in Curated order", curatedSeen)
		}
		// Nothing that should be there is missing.
		for _, res := range read {
			for name := range res.Props {
				if !matches(name, prefixes) || listed[name] {
					continue
				}
				if slices.Contains(Curated, name) || all || differs(name) {
					t.Fatalf("%s is missing from the report", name)
				}
			}
		}

		if err := r.WriteText(io.Discard, opts); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := r.WriteJSON(&b); err != nil {
			t.Fatal(err)
		}
		if !json.Valid([]byte(b.String())) {
			t.Fatalf("invalid JSON: %s", b.String())
		}
	})
}
