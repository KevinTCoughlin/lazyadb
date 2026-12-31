package groups

import (
	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// Member is one device a group resolved to.
type Member struct {
	Device adb.Device
	// Why says how it got in: "serial", "ro.serialno", or the rule.
	Why string
}

// Resolution is what one group comes to on the devices attached now.
type Resolution struct {
	Group   Group
	Members []Member
	// Missing lists each serial that no attached device answers to once, in
	// the order it first appears in the group.
	Missing []string
}

// SerialNoProp is the property a saved wifi device is matched by.
const SerialNoProp = "ro.serialno"

// NeedsProps reports whether resolving groups against devices has to read
// device properties: some group has a property rule, or names a serial
// that is not an attached adb serial and so may be a wifi device's
// ro.serialno.
func NeedsProps(groups []Group, devices []adb.Device) bool {
	attached := make(map[string]bool, len(devices))
	for _, d := range devices {
		attached[d.Serial] = true
	}
	for _, g := range groups {
		for _, r := range g.Rules {
			if r.NeedsProps() {
				return true
			}
		}
		for _, s := range g.Serials {
			if !attached[s] {
				return true
			}
		}
	}
	return false
}

// Resolve works out each group's members among devices. props holds each
// device's properties by adb serial; a device missing from it (not online,
// or not read) never matches a property rule or a ro.serialno.
//
// A serial matches the device with that adb serial; failing that, the
// devices whose ro.serialno it is, which is how a wifi device is found
// again after its port changes. Members are in device order, each device
// once, under the first reason that took it in. For duplicate serials,
// prefer the first online row without changing the serial's position.
func Resolve(groups []Group, devices []adb.Device, props map[string]map[string]string) []Resolution {
	online := make(map[string]adb.Device)
	for _, d := range devices {
		if _, seen := online[d.Serial]; d.Online() && !seen {
			online[d.Serial] = d
		}
	}
	out := make([]Resolution, 0, len(groups))
	for _, g := range groups {
		res := Resolution{Group: g}
		why := make(map[string]string)
		seen := make(map[string]bool, len(g.Serials))
		for _, s := range g.Serials {
			if seen[s] {
				continue
			}
			seen[s] = true
			found := false
			for _, d := range devices {
				if d.Serial == s {
					found = true
					if why[d.Serial] == "" {
						why[d.Serial] = "serial"
					}
				}
			}
			if found {
				continue
			}
			for _, d := range devices {
				if p, ok := props[d.Serial]; ok && p[SerialNoProp] == s {
					found = true
					if why[d.Serial] == "" {
						why[d.Serial] = SerialNoProp + " " + s
					}
				}
			}
			if !found {
				res.Missing = append(res.Missing, s)
			}
		}
		for _, r := range g.Rules {
			for _, d := range devices {
				if why[d.Serial] == "" && r.Match(d, props[d.Serial]) {
					why[d.Serial] = r.String()
				}
			}
		}
		for _, d := range devices {
			if w := why[d.Serial]; w != "" {
				if live, ok := online[d.Serial]; ok {
					d = live
				}
				res.Members = append(res.Members, Member{Device: d, Why: w})
				// Duplicate device rows share a serial and should be reported once.
				delete(why, d.Serial)
			}
		}
		out = append(out, res)
	}
	return out
}
