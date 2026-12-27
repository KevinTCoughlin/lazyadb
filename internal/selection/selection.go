// Package selection works out which devices a fan-out runs on: the serials
// and the device groups that were named, or every attached device when
// neither was. The CLI (-s and -g) and the MCP server share it, so a
// selection means the same thing to a person and to an agent.
package selection

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
)

// PropsTimeout bounds reading one device's properties to match groups.
const PropsTimeout = 15 * time.Second

// NotAttached is the state given to a named serial adb does not list.
const NotAttached = "not attached"

// Selection is the serials and groups a command was given.
type Selection struct {
	Serials []string
	Groups  []string
}

// Empty reports whether nothing was named, which selects every device.
func (s Selection) Empty() bool { return len(s.Serials) == 0 && len(s.Groups) == 0 }

// SplitList splits a comma-separated value, trimming each item and dropping
// empty ones.
func SplitList(value string) []string {
	var out []string
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Pick narrows devices to the selection: the serials (see Serials), then
// every member of the groups, each device once. With neither, it is every
// device. The notes are about groups that come to nothing and devices that
// could not be matched against them; the CLI prints them on stderr. An
// unknown group or an unreadable groups file is an error, before anything
// runs.
func (s Selection) Pick(ctx context.Context, client *adb.Client, groupsPath string, devices []adb.Device) ([]adb.Device, []string, error) {
	if len(s.Groups) == 0 {
		return Serials(devices, s.Serials), nil, nil
	}
	cfg, err := LoadGroups(groupsPath)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	for _, name := range s.Groups {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	gs, err := cfg.Lookup(names)
	if err != nil {
		return nil, nil, err
	}
	props, notes := GroupProps(ctx, client, gs, devices)
	resolved := groups.Resolve(gs, devices, props)

	var picked []adb.Device
	if len(s.Serials) > 0 {
		picked = Serials(devices, s.Serials)
	}
	seen := make(map[string]bool)
	for _, d := range picked {
		seen[d.Serial] = true
	}
	add := func(d adb.Device) {
		if !seen[d.Serial] {
			seen[d.Serial] = true
			picked = append(picked, d)
		}
	}
	for _, r := range resolved {
		switch {
		case r.Group.Empty():
			notes = append(notes, fmt.Sprintf("group %q is empty: it has no serials and no match rules", r.Group.Name))
		case len(r.Members) == 0 && len(r.Missing) == 0:
			notes = append(notes, fmt.Sprintf("group %q matches no attached device", r.Group.Name))
		}
		for _, m := range r.Members {
			add(m.Device)
		}
		for _, serial := range r.Missing {
			add({Serial: serial, State: NotAttached})
		}
	}
	return picked, notes, nil
}

// Serials keeps the devices named by serial. A serial adb does not list is
// kept as a device in the "not attached" state, so a report says so rather
// than silently leaving it out. For duplicate serials, prefer the first
// online row (or the first row if none are online). With no serials, every
// device is selected.
func Serials(devices []adb.Device, serials []string) []adb.Device {
	if len(serials) == 0 {
		return devices
	}
	bySerial := make(map[string]adb.Device, len(devices))
	for _, d := range devices {
		if prev, seen := bySerial[d.Serial]; !seen || (!prev.Online() && d.Online()) {
			bySerial[d.Serial] = d
		}
	}
	var selected []adb.Device
	seen := make(map[string]bool, len(serials))
	for _, serial := range serials {
		if seen[serial] {
			continue
		}
		seen[serial] = true
		d, ok := bySerial[serial]
		if !ok {
			d = {Serial: serial, State: NotAttached}
		}
		selected = append(selected, d)
	}
	return selected
}

// LoadGroups reads the groups file; with no path configured there are no
// groups to find.
func LoadGroups(path string) (*groups.Config, error) {
	if path == "" {
		return nil, errors.New("no groups file: the user config directory is unknown, so pass -groups-file")
	}
	return groups.Load(path)
}

// GroupProps reads the properties of every online device when the groups
// need them (see groups.NeedsProps), keyed by serial. A device that cannot
// be read is left out, so property rules skip it, and a note says so.
func GroupProps(ctx context.Context, client *adb.Client, gs []groups.Group, devices []adb.Device) (map[string]map[string]string, []string) {
	if !groups.NeedsProps(gs, devices) {
		return nil, nil
	}
	var online []adb.Device
	for _, d := range devices {
		if d.Online() {
			online = append(online, d)
		}
	}
	var notes []string
	props := make(map[string]map[string]string, len(online))
	for _, r := range fleet.New(client, 1).Props(ctx, online, PropsTimeout, 0) {
		if r.Err != nil {
			notes = append(notes, fmt.Sprintf("cannot match %s against groups: %v", r.Device.Serial, r.Err))
			continue
		}
		props[r.Device.Serial] = r.Props
	}
	return props, notes
}
