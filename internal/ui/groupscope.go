package ui

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
	"github.com/kevintcoughlin/lazyadb/internal/selection"
)

// errGroupPending refuses an install while the scoped group's rules are
// still being matched, which would leave out devices that are about to
// turn out to be members.
var errGroupPending = errors.New("still reading device properties to match the group: try again in a moment")

// groupsMsg is the groups file, read at startup and again on r.
type groupsMsg struct {
	cfg *groups.Config
	err error
}

// groupPropsMsg is the properties of devices read to match group rules.
// gen records each serial's propsGen when the read started so results from
// before a disconnect can be ignored.
type groupPropsMsg struct {
	results []fleet.PropsResult
	gen     map[string]int
}

// WithGroups sets the groups file that a cycles the log's scope through.
// An empty path, or a path with no file, leaves a cycling between the
// fleet and the selected device, as it does without groups.
func (m Model) WithGroups(path string) Model {
	m.groupsPath = path
	return m
}

// loadGroups reads the groups file, off the UI goroutine.
func (m Model) loadGroups() tea.Cmd {
	if m.groupsPath == "" {
		return nil
	}
	path := m.groupsPath
	return func() tea.Msg {
		cfg, err := groups.Load(path)
		return groupsMsg{cfg: cfg, err: err}
	}
}

// applyGroups takes a newly read groups file. A file that no longer parses
// keeps the groups that last did, so a typo mid-edit does not throw the log
// out of its scope; the error is shown until esc. A scoped group that is no
// longer in the file gives way to the whole fleet.
func (m Model) applyGroups(msg groupsMsg) Model {
	m.groupsErr = msg.err
	if msg.err != nil {
		return m
	}
	m.groupCfg = msg.cfg
	if m.group != "" {
		if _, ok := m.groupDef(); !ok {
			m.group = ""
			m.allDevices = true
		}
		// The rules may have changed, so only the devices they pick now
		// keep their lines.
		m.groupSeen = make(map[string]bool)
	}
	return m
}

// groupNames is the groups a cycles through, in name order.
func (m Model) groupNames() []string {
	if m.groupCfg == nil {
		return nil
	}
	return m.groupCfg.Names()
}

// groupDef is the scoped group's definition.
func (m Model) groupDef() (groups.Group, bool) {
	if m.group == "" || m.groupCfg == nil {
		return {}, false
	}
	g, ok := m.groupCfg.Groups[m.group]
	return g, ok
}

// nextScope is what a does: the whole fleet, then the selected device, then
// each group in name order, then the fleet again. Without groups it is the
// fleet/device toggle it always was.
func (m Model) nextScope() Model {
	names := m.groupNames()
	switch {
	case m.allDevices:
		m.allDevices = false
	case m.group == "" && len(names) > 0:
		m.group = names[0]
	case m.group != "":
		if i := slices.Index(names, m.group); i >= 0 && i+1 < len(names) {
			m.group = names[i+1]
		} else {
			m.group = ""
			m.allDevices = true
		}
	default:
		m.allDevices = true
	}
	m.groupSeen = make(map[string]bool)
	return m
}

// groupScope is the scoped group resolved against the devices attached now.
type groupScope struct {
	res groups.Resolution
	// members are the serials whose lines the log shows: the members now,
	// and every device that has been one since the group was scoped, so a
	// member that reboots or drops off wifi keeps the lines that led up to
	// it.
	members map[string]bool
	// current are the members now, which the device panel marks and an
	// install targets (those of them that are online).
	current map[string]bool
	// pending are online devices whose properties the group needs and that
	// have not been read yet; unread are those whose read failed, which
	// match no property rule until r retries them.
	pending, unread int
}

// groupScope resolves the scoped group; ok is false when the log is not
// scoped to one.
func (m Model) groupScope() (s groupScope, ok bool) {
	g, ok := m.groupDef()
	if !ok {
		return {}, false
	}
	gs := []groups.Group{g}
	s.res = groups.Resolve(gs, m.devices, m.props)[0]
	s.members = maps.Clone(m.groupSeen)
	s.current = make(map[string]bool, len(s.res.Members))
	for _, mem := range s.res.Members {
		s.members[mem.Device.Serial] = true
		s.current[mem.Device.Serial] = true
	}
	if groups.NeedsProps(gs, m.devices) {
		// Property reads are tracked per serial, not per device row.
		seen := make(map[string]bool)
		for _, d := range m.devices {
			if _, read := m.props[d.Serial]; !d.Online() || read || seen[d.Serial] {
				continue
			}
			seen[d.Serial] = true
			if m.propsErr[d.Serial] != nil {
				s.unread++
			} else {
				s.pending++
			}
		}
	}
	return s, true
}

// trackGroup adds the scoped group's members now to the devices whose lines
// it keeps. It runs after every change to the scope, the devices, or their
// properties (see refilter), never from View.
func (m Model) trackGroup() Model {
	s, ok := m.groupScope()
	if !ok {
		return m
	}
	for _, mem := range s.res.Members {
		m.groupSeen[mem.Device.Serial] = true
	}
	return m
}

// readGroupProps reads the properties the scoped group needs from the online
// devices that have not been read, are not being read, and have not failed.
// Each device is read once while it stays online: a USB device's properties
// do not change while it is attached, and a device that leaves is read
// again when it comes back.
func (m Model) readGroupProps() tea.Cmd {
	s, ok := m.groupScope()
	if !ok || s.pending == 0 || m.fleet == nil {
		return nil
	}
	var todo []adb.Device
	gen := make(map[string]int)
	for _, d := range m.devices {
		if _, read := m.props[d.Serial]; !d.Online() || read || m.propsErr[d.Serial] != nil || m.propsReading[d.Serial] {
			continue
		}
		m.propsReading[d.Serial] = true
		gen[d.Serial] = m.propsGen[d.Serial]
		todo = append(todo, d)
	}
	if len(todo) == 0 {
		return nil
	}
	f, ctx := m.fleet, m.ctx
	return func() tea.Msg {
		return groupPropsMsg{results: f.Props(ctx, todo, selection.PropsTimeout, 0), gen: gen}
	}
}

// applyGroupProps stores what a read found, for devices still online in the
// same connection generation.
func (m Model) applyGroupProps(msg groupPropsMsg) Model {
	online := make(map[string]bool, len(m.devices))
	for _, d := range m.devices {
		if d.Online() {
			online[d.Serial] = true
		}
	}
	for _, r := range msg.results {
		serial := r.Device.Serial
		if msg.gen[serial] != m.propsGen[serial] {
			continue
		}
		delete(m.propsReading, serial)
		if !online[serial] {
			continue
		}
		if r.Err != nil {
			m.propsErr[serial] = r.Err
		} else {
			m.props[serial] = r.Props
		}
	}
	return m
}

// forgetProps drops the properties of devices that are no longer online, so
// a device that reboots, or a wifi address that comes back as another
// device, is read afresh. Any in-flight read for a disconnected device is
// invalidated so its late result cannot overwrite a new read.
func (m Model) forgetProps() Model {
	online := make(map[string]bool, len(m.devices))
	for _, d := range m.devices {
		if d.Online() {
			online[d.Serial] = true
		}
	}
	for serial := range m.props {
		if !online[serial] {
			delete(m.props, serial)
		}
	}
	for serial := range m.propsErr {
		if !online[serial] {
			delete(m.propsErr, serial)
		}
	}
	for serial := range m.propsReading {
		if !online[serial] {
			delete(m.propsReading, serial)
			if m.propsGen != nil {
				m.propsGen[serial]++
			}
		}
	}
	return m
}

// header is the log header's scope for a group: its name, how many of
// its devices are attached, and whether some are still being matched.
func (s groupScope) header() string {
	attached := len(s.res.Members)
	text := "group " + strings.ReplaceAll(adb.CleanLine(s.res.Group.Name), "\t", " ")
	switch missing := len(s.res.Missing); {
	case missing > 0:
		text += fmt.Sprintf(" · %d of %d attached", attached, attached+missing)
	case attached == 1:
		text += " · 1 device"
	default:
		text += fmt.Sprintf(" · %d devices", attached)
	}
	if s.pending > 0 {
		text += " · matching…"
	}
	if s.unread > 0 {
		text += fmt.Sprintf(" · %d not read", s.unread)
	}
	return text
}

// groupsErrText is a groups file error for the one-line status bar. The
// file is named by its base name: the full path of a config directory
// would push the line and its reason off the end of the bar.
func groupsErrText(err error) string {
	var ge *groups.Error
	if errors.As(err, &ge) {
		short := *ge
		short.Path = filepath.Base(ge.Path)
		return short.Error()
	}
	return err.Error()
}
