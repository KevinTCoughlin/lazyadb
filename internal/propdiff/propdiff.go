// Package propdiff compares system properties across a fleet. A device has
// over a thousand properties and most of them match across a fleet, so the
// useful report is the few that do not, plus the handful that say what each
// device is (API level, ABI, build) whether or not they match.
package propdiff

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// Curated are the properties that describe a device at a glance. They lead
// the report, in this order, even when every device agrees.
var Curated = []string{
	"ro.product.manufacturer",
	"ro.product.model",
	"ro.build.version.release",
	"ro.build.version.sdk",
	"ro.build.version.security_patch",
	"ro.product.cpu.abi",
	"ro.product.cpu.abilist",
	"ro.build.fingerprint",
	"ro.build.type",
}

// Options choose which properties a report includes.
type Options struct {
	// All includes properties every device agrees on, not only the ones
	// that differ.
	All bool
	// Prefixes, when set, keep only properties whose name starts with one
	// of them. They apply to the curated properties too.
	Prefixes []string
}

// Device is one device in a report.
type Device struct {
	Serial string `json:"serial"`
	State  string `json:"state"`
	Model  string `json:"model,omitempty"`
	// Error says why the device was not read; empty when it was.
	Error string `json:"error,omitempty"`

	props map[string]string
}

// Read reports whether the device's properties were read.
func (d Device) Read() bool { return d.Error == "" }

// Property is one row of a report.
type Property struct {
	Name    string `json:"name"`
	Curated bool   `json:"curated"`
	// Differs is true when the devices that were read do not all hold the
	// same value, counting a device without the property as different.
	Differs bool `json:"differs"`
	// Values maps each read device's serial to its value. A device that
	// does not have the property has no entry, which is not the same as an
	// entry with an empty value.
	Values map[string]string `json:"values"`
}

// Report is a comparison of one fleet's properties.
type Report struct {
	Devices    []Device   `json:"devices"`
	Properties []Property `json:"properties"`
}

// Compare builds a report from per-device getprop results, in the order
// given.
func Compare(results []fleet.PropsResult, opts Options) Report {
	var report Report
	names := make(map[string]bool)
	for _, r := range results {
		d := Device{Serial: r.Device.Serial, State: r.Device.State, Model: r.Device.Model}
		if r.Err != nil {
			d.Error = r.Err.Error()
		} else {
			d.props = r.Props
			for name := range r.Props {
				names[name] = true
			}
		}
		report.Devices = append(report.Devices, d)
	}

	curated := make(map[string]bool, len(Curated))
	for _, name := range Curated {
		curated[name] = true
		if names[name] && matches(name, opts.Prefixes) {
			report.Properties = append(report.Properties, report.property(name, true))
		}
	}

	others := make([]string, 0, len(names))
	for name := range names {
		if !curated[name] && matches(name, opts.Prefixes) {
			others = append(others, name)
		}
	}
	sort.Strings(others)
	for _, name := range others {
		if p := report.property(name, false); p.Differs || opts.All {
			report.Properties = append(report.Properties, p)
		}
	}
	return report
}

func (r Report) property(name string, curated bool) Property {
	p := Property{Name: name, Curated: curated, Values: make(map[string]string)}
	first, seen := "", false
	for _, d := range r.Devices {
		if !d.Read() {
			continue
		}
		value, ok := d.props[name]
		if !ok {
			p.Differs = true
			continue
		}
		p.Values[d.Serial] = value
		if seen && value != first {
			p.Differs = true
		}
		first, seen = value, true
	}
	return p
}

func matches(name string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// ReadCount is how many devices were read.
func (r Report) ReadCount() int {
	n := 0
	for _, d := range r.Devices {
		if d.Read() {
			n++
		}
	}
	return n
}

// WriteJSON writes the report as one JSON document.
func (r Report) WriteJSON(w io.Writer) error {
	if r.Devices == nil {
		r.Devices = []Device{}
	}
	if r.Properties == nil {
		r.Properties = []Property{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText writes the report for a person: the devices and whether each
// was read, then the curated properties, then every other property that
// differs (or, with Options.All, every other property). A property the read
// devices agree on is one line; one they do not is listed per device.
func (r Report) WriteText(w io.Writer, opts Options) error {
	tw := &textWriter{w: w}
	read := r.ReadCount()
	tw.printf("%d of %d devices read\n", read, len(r.Devices))

	serialWidth := 0
	for _, d := range r.Devices {
		serialWidth = max(serialWidth, len(d.Serial))
	}
	for _, d := range r.Devices {
		switch {
		case !d.Read():
			tw.printf("  %-*s  not read: %s\n", serialWidth, d.Serial, d.Error)
		case d.Model != "":
			tw.printf("  %-*s  %s\n", serialWidth, d.Serial, d.Model)
		default:
			tw.printf("  %s\n", d.Serial)
		}
	}
	if read == 0 {
		return tw.err
	}

	var curated, others []Property
	nameWidth := 0
	for _, p := range r.Properties {
		if p.Curated {
			curated = append(curated, p)
		} else {
			others = append(others, p)
		}
		if !p.Differs {
			nameWidth = max(nameWidth, len(p.Name))
		}
	}

	if len(curated) > 0 {
		tw.printf("\nKEY PROPERTIES\n")
		r.writeProperties(tw, curated, nameWidth, serialWidth, read)
	}
	heading := "OTHER DIFFERENCES"
	if opts.All {
		heading = "OTHER PROPERTIES"
	}
	switch {
	case len(others) > 0:
		tw.printf("\n%s (%d)\n", heading, len(others))
		r.writeProperties(tw, others, nameWidth, serialWidth, read)
	case read > 1:
		tw.printf("\n%s: none\n", heading)
	}
	return tw.err
}

func (r Report) writeProperties(tw *textWriter, props []Property, nameWidth, serialWidth, read int) {
	for _, p := range props {
		if !p.Differs {
			value := ""
			for _, v := range p.Values {
				value = v
				break
			}
			suffix := ""
			if read > 1 {
				suffix = "  (all)"
			}
			tw.printf("  %-*s  %s%s\n", nameWidth, p.Name, display(value, 4+nameWidth), suffix)
			continue
		}
		tw.printf("* %s\n", p.Name)
		for _, d := range r.Devices {
			if !d.Read() {
				continue
			}
			value, ok := p.Values[d.Serial]
			shown := "(unset)"
			if ok {
				shown = display(value, 6+serialWidth)
			}
			tw.printf("    %-*s  %s\n", serialWidth, d.Serial, shown)
		}
	}
}

// display shows a value on one line of the report. An empty value is
// spelled out so it cannot be mistaken for a missing column, and the lines
// of a multi-line value after the first are indented under it.
func display(value string, indent int) string {
	if value == "" {
		return `""`
	}
	return strings.ReplaceAll(value, "\n", "\n"+strings.Repeat(" ", indent))
}

// textWriter keeps the first write error, so the report reads as a list of
// lines rather than a list of error checks.
type textWriter struct {
	w   io.Writer
	err error
}

func (t *textWriter) printf(format string, args ...any) {
	if t.err == nil {
		_, t.err = fmt.Fprintf(t.w, format, args...)
	}
}
