// Package ui is the Bubble Tea front end: a device panel on the left, the
// merged fleet log on the right.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/groups"
	"github.com/kevintcoughlin/lazyadb/internal/known"
	"github.com/kevintcoughlin/lazyadb/internal/logbuf"
)

const (
	// devicePanelWidth is the device panel's width, padding included,
	// when the terminal has room for it beside a minLogWidth log.
	devicePanelWidth = 30
	// On a narrower terminal the device panel gives way to the log, which
	// is what you are there to read, down to minDevicePanelWidth: room
	// for "Pixel 10" and the start of its serial.
	minDevicePanelWidth = 14
	minLogWidth         = 40
	maxBufferedLines    = 5000
	// wheelStep is how many log entries one mouse-wheel notch moves.
	wheelStep = 3
	// defaultPollInterval stands in for a poll interval that is not
	// positive, which would schedule each rescan the moment the last one
	// was queued.
	defaultPollInterval = 2 * time.Second
)

var (
	errNoTargets      = errors.New("no online devices to install to")
	errInstallRunning = errors.New("an install is still running: esc cancels it")
)

type devicesMsg struct {
	devices []adb.Device
	err     error
}

// linesMsg is every line that was waiting in the fleet's channel, oldest
// first, taken at once so the log is redrawn once for all of them.
type linesMsg []fleet.Line

// lineBatchWindow is how long a wait for lines keeps gathering after the
// first, about one frame: a line is drawn at most this much later.
const lineBatchWindow = time.Second / 60

// maxLineBatch caps one linesMsg, so a fleet that never stops logging
// still lets the screen redraw.
const maxLineBatch = 4096

type tickMsg time.Time

type installMsg fleet.InstallStatus

// installClosedMsg arrives when every target has reached a terminal state.
type installClosedMsg struct{}

// mode is which input the keyboard is currently driving.
type mode int

const (
	modeNormal mode = iota
	modeFilter
	modeInstallPrompt
	modePairCode
	modePairAddr
	modeShotPrompt
)

// Model is the root Bubble Tea model.
type Model struct {
	fleet    *fleet.Fleet
	ctx      context.Context
	interval time.Duration

	devices  []adb.Device
	selected int
	// allDevices shows the whole fleet; when false the log is filtered to the
	// selected device, or to group when that is set.
	allDevices bool
	// group is the device group the log and installs are scoped to, by
	// name, or "". a cycles the fleet, the selected device, then each group.
	group      string
	groupsPath string
	// groupCfg is the groups file as last read without error; groupsErr is
	// the latest read's error, shown until esc.
	groupCfg  *groups.Config
	groupsErr error
	// groupSeen are the devices that have been members since group was
	// scoped, whose lines it keeps showing (see groupScope).
	groupSeen map[string]bool
	// props are device properties by serial, read to match group rules,
	// propsErr the devices whose read failed (retried on r), propsReading the
	// reads in flight, and propsGen the per-serial generation bumped when an
	// in-flight read is invalidated by a disconnect. All four are only ever
	// changed in Update.
	props        map[string]map[string]string
	propsErr     map[string]error
	propsReading map[string]bool
	propsGen     map[string]int

	// polls counts the device listings and mDNS sweeps still running; see
	// pollState.
	polls *pollState

	logs *logbuf.Buffer
	// vp clips and scrolls the rendered log. The entry cursor below is still
	// ours, because folding needs a selected *entry* and a viewport only
	// knows about rows.
	vp      viewport.Model
	vpReady bool
	paused  bool
	// logFocus sends the arrow/jk keys to the log instead of the device list.
	logFocus bool
	// logSel is the scroll cursor into the filtered view; negative follows
	// the tail, which is the default and what you want while watching live.
	logSel   int
	minLevel byte

	mode mode
	// input backs every prompt (filter, apk path, pairing code). bubbles
	// handles the cursor, unicode, and editing keys that are tedious and
	// easy to get subtly wrong by hand.
	input  textinput.Model
	filter string

	install     *fleet.InstallRun
	installOpts adb.InstallOptions
	installJobs int
	installErr  error

	// shots are the screenshots on the device panel by serial: capturing,
	// saved, or failed, until esc dismisses them. shotSeq numbers runs, so a
	// result from a dismissed run is dropped, and shotCtx cancels the
	// captures in flight. shotDir is the directory last typed at the s
	// prompt, which the next one starts from; shotAbs is where the run on
	// screen saves.
	shots      map[string]shotStatus
	shotSeq    int
	shotCtx    context.Context
	shotCancel context.CancelFunc
	shotDir    string
	shotAbs    string
	shotErr    error

	store       *known.Store
	reconnected []fleet.ReconnectResult
	// unreachable are the known devices startup could not reattach, for
	// the main screen's status bar. Each leaves the list when it connects
	// or is forgotten, and esc dismisses the rest.
	unreachable  []fleet.ReconnectResult
	pairPanel    bool
	pairBusy     bool
	services     []adb.MDNSService
	pairSelected int
	pairAddr     string
	pairResult   *fleet.PairResult
	pairErr      error
	// qr is the "pair with QR code" attempt on screen, if any; qrSeq numbers
	// attempts so a cancelled one's result is recognisably stale.
	qr    *qrState
	qrSeq int
	// newQRPairing makes the name and password for a QR attempt. It is
	// fleet.NewQRPairing; a test swaps it to see a failure reported.
	newQRPairing func() (fleet.QRPairing, error)
	// discoverSeq numbers openings of the pairing panel, so a timer left
	// over from an earlier opening stops instead of sweeping alongside the
	// current one.
	discoverSeq int

	width, height int
	err           error
	quitting      bool
}

// New builds a Model. ctx governs the fleet's tails and is cancelled by the
// caller on exit.
func New(ctx context.Context, f *fleet.Fleet, interval time.Duration, installOpts adb.InstallOptions, installJobs int, store *known.Store) Model {
	input := textinput.New()
	input.Prompt = ""
	input.CharLimit = 1024
	if interval <= 0 {
		interval = defaultPollInterval
	}

	return Model{
		input:        input,
		fleet:        f,
		ctx:          ctx,
		interval:     interval,
		allDevices:   true,
		installOpts:  installOpts,
		installJobs:  installJobs,
		store:        store,
		logs:         logbuf.New(maxBufferedLines),
		polls:        new(pollState),
		logSel:       -1,
		newQRPairing: fleet.NewQRPairing,
		groupSeen:    make(map[string]bool),
		props:        make(map[string]map[string]string),
		propsErr:     make(map[string]error),
		propsReading: make(map[string]bool),
		propsGen:     make(map[string]int),
	}
}

func (m Model) Init() tea.Cmd {
	// Reattaching to known wireless devices runs alongside the first device
	// scan rather than blocking it, so USB devices show up immediately.
	return tea.Batch(m.refresh(), waitForLine(m.fleet.Lines()), tick(m.interval), m.reconnectKnown(), m.loadGroups())
}

func (m Model) refresh() tea.Cmd {
	done := m.polls.start(&m.polls.listing)
	return func() tea.Msg {
		defer done()
		devices, err := m.fleet.Refresh(m.ctx)
		return devicesMsg{devices: devices, err: err}
	}
}

// pollState counts the device listings and mDNS sweeps that are still
// running. The timers that repeat them skip a round while one is: an adb
// whose server is wedged answers nothing, and each poll interval used to
// leave one more adb process waiting behind the first, for as long as the
// session ran. The fleet bounds each one with a timeout, so a skipped round
// is only ever put off, not lost.
type pollState struct {
	listing, sweeping atomic.Int32
}

// start counts one more running poll on n, and returns what ends it. A nil
// state, a Model not made by New, counts nothing.
func (p *pollState) start(n *atomic.Int32) func() {
	if p == nil {
		return func() {}
	}
	n.Add(1)
	return func() { n.Add(-1) }
}

// busy reports whether a poll counted on n is still running.
func (p *pollState) busy(n *atomic.Int32) bool { return p != nil && n.Load() > 0 }

// waitForLine waits for the next line and takes the ones queued behind it
// too. A redraw costs the same for one line as for a thousand, and taking
// them one at a time held a busy fleet to the redraw rate (about 25 lines a
// second with a full buffer), so the channel filled and lines were dropped.
//
// It also takes what arrives within lineBatchWindow of the first line. A
// steady trickle, a few devices at a few hundred lines a second each, rarely
// has more than a line or two queued, so taking only those still meant
// hundreds of redraws a second, each laying out the whole screen: most of a
// core while nobody touched a key.
func waitForLine(ch <-chan fleet.Line) tea.Cmd {
	return func() tea.Msg {
		line, ok := <-ch
		if !ok {
			return nil
		}
		batch := linesMsg{line}
		// What is queued already is taken whatever the clock says. Raced
		// against the window, a wait that was slow to be scheduled (a
		// loaded machine, the very time a backlog builds) could find the
		// window over part-way through the queue, and left the rest for
		// another redraw.
		for queued := true; queued && len(batch) < maxLineBatch; {
			select {
			case line, ok := <-ch:
				if !ok {
					return batch
				}
				batch = append(batch, line)
			default:
				queued = false
			}
		}
		window := time.NewTimer(lineBatchWindow)
		defer window.Stop()
		for len(batch) < maxLineBatch {
			select {
			case line, ok := <-ch:
				if !ok {
					return batch
				}
				batch = append(batch, line)
			case <-window.C:
				return batch
			}
		}
		return batch
	}
}

func tick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		logWidth, bodyHeight := m.logDimensions()
		if m.vpReady {
			m.vp.Width, m.vp.Height = logWidth-2, bodyHeight-2
		} else {
			m.vp = viewport.New(logWidth-2, bodyHeight-2)
			m.vpReady = true
		}
		return m.refreshLogView(), nil

	case tickMsg:
		if m.polls.busy(&m.polls.listing) {
			return m, tick(m.interval)
		}
		return m, tea.Batch(m.refresh(), tick(m.interval))

	case devicesMsg:
		m.err = msg.err
		if msg.err != nil {
			// A failed listing says nothing about what is attached, and the
			// fleet keeps tailing what it had: keep the panel, and the
			// selection on it, until a listing succeeds.
			return m, nil
		}
		// The selection is a device, not a row: keep it on the same serial
		// when others come or go above it, or the scoped log, mute, and
		// install would silently retarget a different phone.
		var selectedSerial string
		if m.selected < len(m.devices) {
			selectedSerial = m.devices[m.selected].Serial
		}
		for _, d := range msg.devices {
			if d.Online() {
				var deviceID string
				if name, _, ok := strings.Cut(d.Serial, "._adb"); ok {
					deviceID = adb.MDNSService{Name: name}.DeviceID()
				}
				m = m.reachable(deviceID, d.Serial)
			}
		}
		// The log's device column is labelled from this list, and a log
		// scoped to one device follows the selection.
		m = m.refilter(func(m Model) Model {
			m.devices = msg.devices
			if i, ok := m.deviceIndex(selectedSerial); ok {
				m.selected = i
			}
			if m.selected >= len(m.devices) {
				m.selected = max(0, len(m.devices)-1)
			}
			return m.forgetProps()
		})
		// A device that came online may be one the scoped group's rules
		// need to read.
		return m, m.readGroupProps()

	case groupsMsg:
		m = m.refilter(func(m Model) Model { return m.applyGroups(msg) })
		return m, m.readGroupProps()

	case groupPropsMsg:
		m = m.refilter(func(m Model) Model { return m.applyGroupProps(msg) })
		return m, m.readGroupProps()

	case linesMsg:
		if !m.paused {
			// Eviction can shift filtered indices. A folded frame can also
			// make an earlier entry start matching the text filter.
			var anchor *logbuf.Entry
			if m.logSel >= 0 && (m.logs.Len()+len(msg) > maxBufferedLines || logbuf.ParseQuery(m.filter).Text != "") {
				entries := m.visibleEntries()
				if sel := m.logSelection(len(entries)); sel >= 0 {
					anchor = entries[sel]
				}
			}
			for _, line := range msg {
				m.logs.Append(line)
			}
			if anchor != nil {
				entries := m.visibleEntries()
				m.logSel = -1
				if len(entries) > 0 {
					// If the selection itself expired, show the oldest remaining line.
					m.logSel = max(0, slices.Index(entries, anchor))
				}
			}
			m = m.refreshLogView()
		} else {
			for _, line := range msg {
				m.logs.Skip(line)
			}
		}
		return m, waitForLine(m.fleet.Lines())

	case installMsg:
		// The run holds the authoritative per-device state; this message only
		// tells us to re-render and keep listening.
		return m, waitForInstall(m.install)

	case installClosedMsg:
		return m, nil

	case shotMsg:
		return m.applyShot(msg), nil

	case discoverMsg:
		// Only ever set an error here, never clear one: a discovery refresh
		// follows every pair attempt, and clobbering pairErr with this
		// message's nil would silently swallow a failed pair. Explicit
		// actions (rescan, reopening the panel) clear it instead.
		if msg.err != nil {
			m.pairErr = msg.err
		}
		m.services = msg.services
		return m.clampPairSelection(), nil

	case knownConnectMsg:
		m.pairBusy = false
		r := msg.result
		if r.Connected {
			m.pairErr = nil
			m.pairResult = &fleet.PairResult{ConnectAddr: r.Addr, DeviceID: r.Device.DeviceID, Connected: true}
			m.persistReconnects([]fleet.ReconnectResult{r})
			m = m.reachable(r.Device.DeviceID, r.Addr)
		} else {
			m.pairErr = fmt.Errorf("connect %s: %w", r.Addr, r.Err)
		}
		return m, tea.Batch(m.refresh(), m.discover())

	case forgetMsg:
		m.pairErr = msg.err
		if msg.err == nil {
			m = m.reachable(msg.deviceID, "")
		}
		return m.clampPairSelection(), nil

	case discoverTickMsg:
		// Only keep sweeping while the panel is actually open, and only on
		// the timer this opening of it started.
		if !m.pairPanel || msg.seq != m.discoverSeq {
			return m, nil
		}
		if m.polls.busy(&m.polls.sweeping) {
			return m, discoverTick(msg.seq)
		}
		return m, tea.Batch(m.discover(), discoverTick(msg.seq))

	case reconnectMsg:
		m.reconnected = msg.results
		m.persistReconnects(msg.results)
		m.unreachable = nil
		for _, r := range msg.results {
			if !r.Connected {
				m.unreachable = append(m.unreachable, r)
			}
		}
		// A device that came back should appear in the fleet right away.
		return m, m.refresh()

	case pairDoneMsg:
		m.pairBusy = false
		m.pairErr = msg.err
		if msg.err == nil {
			result := msg.result
			m.pairResult = &result
			m.rememberPaired(result)
			if result.Connected {
				m = m.reachable(result.DeviceID, result.ConnectAddr)
			} else if msg.forgot {
				// Clear only by device ID, matching forgetMsg, so another
				// device that reused this address stays reported.
				m = m.reachable(result.DeviceID, "")
			}
		}
		// A newly connected device should show up in the fleet immediately,
		// and the pairing service it was advertising is now gone.
		return m, tea.Batch(m.refresh(), m.discover())

	case qrDoneMsg:
		return m.handleQRDone(msg)

	case tea.KeyMsg:
		return m.handleKey(msg)

	case tea.MouseMsg:
		return m.handleMouse(msg)
	}
	return m, nil
}

func waitForInstall(run *fleet.InstallRun) tea.Cmd {
	if run == nil {
		return nil
	}
	return func() tea.Msg {
		status, ok := <-run.Updates()
		if !ok {
			return installClosedMsg{}
		}
		return installMsg(status)
	}
}

// scopeTargets is what i and s act on: the fleet when scope is fleet-wide,
// the scoped group's members when it is a group, or just the selected device
// otherwise. Offline and unauthorized devices are never targeted, and
// duplicate online rows for the same serial are listed once. When the
// selection sits on an offline duplicate row, match by serial so the online
// row for that device is still targeted.
func (m Model) scopeTargets() []string {
	scope, grouped := m.groupScope()
	var selectedSerial string
	if !m.allDevices && !grouped {
		if m.selected < 0 || m.selected >= len(m.devices) {
			return nil
		}
		selectedSerial = m.devices[m.selected].Serial
	}
	var serials []string
	seen := make(map[string]bool, len(m.devices))
	for _, d := range m.devices {
		if !d.Online() || seen[d.Serial] {
			continue
		}
		switch {
		case grouped:
			if !scope.current[d.Serial] {
				continue
			}
		case !m.allDevices && d.Serial != selectedSerial:
			continue
		}
		seen[d.Serial] = true
		serials = append(serials, d.Serial)
	}
	return serials
}

func (m Model) installRefused() error {
	// A second run would replace the first on screen, leaving it
	// installing out of reach of esc and racing the new one.
	if m.install != nil && !m.installComplete() {
		return errInstallRunning
	}
	if m.shotsRunning() {
		return errShotRunning
	}
	if scope, ok := m.groupScope(); ok && scope.pending > 0 {
		return errGroupPending
	}
	if len(m.scopeTargets()) == 0 {
		return errNoTargets
	}
	return nil
}

func (m Model) startInstall(apk string) (Model, tea.Cmd) {
	m.installErr = m.installRefused()
	if m.installErr != nil {
		return m, nil
	}
	run, err := m.fleet.Install(m.ctx, apk, m.scopeTargets(), m.installOpts, m.installJobs)
	if err != nil {
		m.installErr = err
		return m, nil
	}
	m.install = run
	// Finished screenshots make way for the install's rows.
	m.shots = nil
	return m, waitForInstall(run)
}

func (m Model) quit() (tea.Model, tea.Cmd) {
	m.cancelQR()
	m.quitting = true
	return m, tea.Quit
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Ctrl+C quits even while a text input has focus; q is still editable.
	if msg.Type == tea.KeyCtrlC {
		return m.quit()
	}
	if m.mode != modeNormal {
		return m.handleInputKey(msg)
	}
	if m.pairPanel {
		return m.handlePairKey(msg)
	}

	switch msg.String() {
	case "q":
		return m.quit()
	case "tab":
		m.logFocus = !m.logFocus
		if !m.logFocus {
			// Leaving the log resumes following the tail, so you never come
			// back later to a view frozen somewhere in the past.
			m.logSel = -1
		}
		return m.refreshLogView(), nil
	case "j", "down":
		if m.logFocus {
			return m.scrollLog(1).refreshLogView(), nil
		}
		if m.selected < len(m.devices)-1 {
			m.selected++
		}
		// A log scoped to one device follows the selection.
		return m.refreshLogView(), nil
	case "k", "up":
		if m.logFocus {
			return m.scrollLog(-1).refreshLogView(), nil
		}
		if m.selected > 0 {
			m.selected--
		}
		return m.refreshLogView(), nil
	case "ctrl+d", "pgdown":
		if m.logFocus {
			return m.scrollLog(10).refreshLogView(), nil
		}
	case "ctrl+u", "pgup":
		if m.logFocus {
			return m.scrollLog(-10).refreshLogView(), nil
		}
	case "g":
		if m.logFocus && len(m.visibleEntries()) > 0 {
			m.logSel = 0
			return m.refreshLogView(), nil
		}
	case "G":
		if m.logFocus {
			m.logSel = -1
			return m.refreshLogView(), nil
		}
	case "enter":
		// Fold or unfold the selected stack trace.
		if m.logFocus {
			entries := m.visibleEntries()
			if sel := m.logSelection(len(entries)); sel >= 0 && entries[sel].IsTrace() {
				entries[sel].Expanded = !entries[sel].Expanded
			}
			return m.refreshLogView(), nil
		}
	case "e":
		return m.refilter(func(m Model) Model {
			m.minLevel = nextMinLevel(m.minLevel)
			return m
		}), nil
	case "a":
		m = m.refilter(Model.nextScope)
		return m, m.readGroupProps()
	case "p":
		// In the device panel p mutes the selected device; global pause is a
		// log-panel action (and space works from anywhere).
		if m.logFocus || len(m.devices) == 0 {
			m.paused = !m.paused
			return m, nil
		}
		serial := m.devices[m.selected].Serial
		m.logs.SetMuted(serial, !m.logs.Muted(serial))
	case " ":
		m.paused = !m.paused
	case "c":
		m.logs.Clear()
		m.logSel = -1
		return m.refreshLogView(), nil
	case "r":
		// Devices whose properties could not be read get another go, and
		// the groups file is read again, for edits made while running.
		clear(m.propsErr)
		return m, tea.Batch(m.refresh(), m.loadGroups())
	case "/":
		m = m.openPrompt(modeFilter)
		m.input.SetValue(m.filter)
	case "i":
		if m.installErr = m.installRefused(); m.installErr != nil {
			return m, nil
		}
		m = m.openPrompt(modeInstallPrompt)
	case "s":
		return m.openShotPrompt(), nil
	case "w":
		m.pairPanel = true
		m.pairSelected = 0
		m.pairErr = nil
		m.pairResult = nil
		m.discoverSeq++
		return m, tea.Batch(m.discover(), discoverTick(m.discoverSeq))
	case "esc":
		// Cancel an install in flight; otherwise dismiss its results.
		if m.install != nil {
			if _, _, total := m.install.Tally(); total > 0 {
				m.install.Cancel()
			}
			if m.installComplete() {
				m.install = nil
			}
		}
		// Screenshots the same way: cancel the captures in flight, or
		// dismiss the results once none are.
		if m.shotsRunning() {
			m = m.releaseShots()
		} else {
			m.shots = nil
		}
		m.installErr = nil
		m.shotErr = nil
		m.unreachable = nil
		m.groupsErr = nil
	}
	return m, nil
}

// handleMouse maps the wheel onto the same cursors the keyboard drives, so the
// wheel never scrolls the viewport out from under the entry cursor and enter
// always folds what is on screen. Mouse events only arrive with -mouse, since
// mouse reporting costs plain drag-to-select in most terminals.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeNormal || m.pairPanel || msg.Action != tea.MouseActionPress {
		return m, nil
	}
	// The bottom row is the status bar, not part of either panel.
	if msg.X < 0 || msg.X >= m.width || msg.Y < 0 || msg.Y >= m.height-1 {
		return m, nil
	}

	var delta int
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		delta = -1
	case tea.MouseButtonWheelDown:
		delta = 1
	default:
		return m, nil
	}

	// The device panel is deviceWidth wide plus its two border columns.
	if msg.X < m.deviceWidth()+2 {
		// A log scoped to one device follows the selection.
		return m.refilter(func(m Model) Model {
			m.selected = min(max(m.selected+delta, 0), max(len(m.devices)-1, 0))
			return m
		}), nil
	}

	// Wheeling over the log focuses it, as tab does, so the cursor it moves
	// is the one on screen.
	m.logFocus = true
	return m.scrollLog(delta * wheelStep).refreshLogView(), nil
}

// refilter applies change, which alters what the log shows (its device
// scope, level, or text filter), and keeps the cursor on the same line. The
// cursor is an index into the filtered log, so left alone it would land on
// whichever line now has that index: another line, often from another
// device. A line the change hides gives way to the nearest one still shown,
// logged just before it or else just after. Following the tail is not a
// selection and carries on as it was.
func (m Model) refilter(change func(Model) Model) Model {
	var anchor *logbuf.Entry
	if m.logFocus && m.logSel >= 0 {
		entries := m.visibleEntries()
		if sel := m.logSelection(len(entries)); sel >= 0 {
			anchor = entries[sel]
		}
	}
	m = change(m).trackGroup()
	if anchor != nil {
		m.logSel = m.nearestEntry(anchor)
	}
	return m.refreshLogView()
}

// nearestEntry is the index in the filtered log of anchor, or failing that
// of the last line shown before it, or of the first line shown at all. -1
// means nothing is shown, which follows the tail.
func (m Model) nearestEntry(anchor *logbuf.Entry) int {
	visible := m.visibleEntries()
	if len(visible) == 0 {
		return -1
	}
	// The filtered log is a subsequence of the whole buffer, in the same
	// order, so one walk finds where the anchor falls among the lines shown.
	nearest, next := 0, 0
	for _, e := range m.logs.View(logbuf.Filter{}) {
		shown := next < len(visible) && visible[next] == e
		if e == anchor {
			if shown {
				return next
			}
			break
		}
		if shown {
			nearest = next
			next++
		}
	}
	return nearest
}

// scrollLog moves the cursor by delta entries, clamping at the ends. Reaching
// the bottom drops back into follow-the-tail rather than pinning to the last
// entry, so live output keeps flowing.
func (m Model) scrollLog(delta int) Model {
	entries := m.visibleEntries()
	if len(entries) == 0 {
		return m
	}

	current := m.logSelection(len(entries))
	next := max(current+delta, 0)
	if next >= len(entries)-1 {
		m.logSel = -1
		return m
	}
	m.logSel = next
	return m
}

// nextMinLevel cycles all → warnings → errors → all. Those are the three
// settings anyone actually uses when watching a fleet.
func nextMinLevel(level byte) byte {
	switch level {
	case 0:
		return 'W'
	case 'W':
		return 'E'
	}
	return 0
}

func (m Model) handleInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		value, mode := strings.TrimSpace(m.input.Value()), m.mode
		m = m.closePrompt()
		switch mode {
		case modeFilter:
			return m.refilter(func(m Model) Model {
				m.filter = value
				return m
			}), nil
		case modePairAddr:
			if value == "" {
				return m, nil
			}
			// Manual entry gives us the address; the code prompt comes next.
			m.pairAddr = value
			return m.openPrompt(modePairCode), nil
		case modePairCode:
			if value == "" {
				return m, nil
			}
			m.pairBusy = true
			m.pairErr = nil
			return m, m.pair(m.pairAddr, value)
		case modeShotPrompt:
			if value == "" {
				return m, nil
			}
			return m.startShots(value)
		}
		if value == "" {
			return m, nil
		}
		return m.startInstall(expandHome(value))

	case tea.KeyEsc:
		if m.mode == modeFilter {
			m = m.refilter(func(m Model) Model {
				m.filter = ""
				return m
			})
		}
		return m.closePrompt(), nil
	}

	// Everything else — editing keys, unicode, cursor movement — is the
	// component's job.
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// openPrompt focuses the shared input for a mode, starting empty.
func (m Model) openPrompt(mode mode) Model {
	m.mode = mode
	m.input.SetValue("")
	m.input.Focus()
	return m
}

func (m Model) closePrompt() Model {
	m.mode = modeNormal
	m.input.SetValue("")
	m.input.Blur()
	return m
}

// persistReconnects writes back the address a device actually answered on.
//
// This matters precisely when mDNS is unavailable: the stored address is the
// only fallback then, so leaving a known-stale one on disk defeats the point
// of storing it at all. It also refreshes LastConnected, which orders the list
// and is shown as "last seen" for devices that are not advertising.
func (m Model) persistReconnects(results []fleet.ReconnectResult) {
	if m.store == nil {
		return
	}
	for _, r := range results {
		if !r.Connected || r.Addr == "" {
			continue
		}
		// Written even when the address is unchanged: LastConnected is what
		// the pairing panel shows as "last seen", and it must not lag.
		_ = m.fleet.RememberConnected(m.store, r.Device.DeviceID, r.Addr, r.Device.Label)
	}
}

// rememberPaired records a newly connected wireless device so a later run can
// reattach to it. Without a device ID there is nothing durable to store — the
// address alone goes stale — so that case is skipped rather than saved.
func (m Model) rememberPaired(result fleet.PairResult) {
	if m.store == nil || !result.Connected || result.DeviceID == "" {
		return
	}
	var label string
	if i, ok := m.deviceIndex(result.ConnectAddr); ok {
		label = m.devices[i].Label()
	}
	// A store write failing must not derail a successful pair; the panel
	// already shows the connection, and the cost is re-pairing next time.
	_ = m.fleet.RememberConnected(m.store, result.DeviceID, result.ConnectAddr, label)
}

// selectedFailure is the full adb failure for the highlighted device, or "".
func (m Model) selectedFailure() string {
	if m.install == nil || m.selected >= len(m.devices) {
		return ""
	}
	serial := m.devices[m.selected].Serial
	for _, s := range m.install.Statuses() {
		if s.Serial != serial || s.State != fleet.InstallFailed {
			continue
		}
		if s.Err != nil {
			return s.Err.Error()
		}
		return "install failed"
	}
	return ""
}

func (m Model) installComplete() bool {
	if m.install == nil {
		return false
	}
	done, _, total := m.install.Tally()
	return done == total
}

func expandHome(path string) string {
	// "~" alone is the home directory too. Left as it is, the screenshot
	// prompt created a directory named "~" in the working directory.
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

func (m Model) View() string {
	if m.quitting {
		return ""
	}
	if m.width == 0 {
		return "starting lazyadb…"
	}

	logWidth, bodyHeight := m.logDimensions()

	if m.pairPanel {
		// The panel spans the terminal: its Width covers the padding, and
		// the two border columns come on top of it.
		width := m.width - 4
		panel := panelStyle.Width(width + 2).Height(bodyHeight).Render(wrapLines(m.pairPanelView(width, bodyHeight), width, bodyHeight))
		return lipgloss.JoinVertical(lipgloss.Left, panel, truncateStyled(m.pairStatusBar(), m.width))
	}

	deviceWidth := m.deviceWidth()
	body := lipgloss.JoinHorizontal(
		lipgloss.Top,
		panelStyle.Width(deviceWidth).Height(bodyHeight).Render(clipLines(m.devicePanel(bodyHeight), deviceWidth-2, bodyHeight)),
		panelStyle.Width(logWidth).Height(bodyHeight).Render(m.logPanel(logWidth, bodyHeight)),
	)
	return lipgloss.JoinVertical(lipgloss.Left, body, truncateStyled(m.statusBar(), m.width))
}

// clipLines keeps a panel's content inside its box, width cells by height
// rows, by cutting each line short and dropping the rows past the bottom.
// lipgloss would wrap a long line instead, and a panel grows to fit its
// content, so one long serial would make the screen taller than the
// terminal and Bubble Tea would drop its top rows, borders and titles.
func clipLines(content string, width, height int) string {
	lines := strings.Split(content, "\n")
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	for i, line := range lines {
		lines[i] = truncateStyled(line, width)
	}
	return strings.Join(lines, "\n")
}

// wrapLines is clipLines for prose: it wraps long lines at width, as
// lipgloss would, and then drops the rows that do not fit, so the top of
// the panel and its title stay on screen.
func wrapLines(content string, width, height int) string {
	return clipLines(lipgloss.NewStyle().Width(max(width, 1)).Render(content), width, height)
}

func (m Model) devicePanel(height int) string {
	var b strings.Builder
	title := "DEVICES"
	if len(m.shots) > 0 {
		done, failed, total := m.shotTally()
		title = fmt.Sprintf("SCREENSHOT %d/%d", done, total)
		if failed > 0 {
			title += fmt.Sprintf(" (%d failed)", failed)
		}
	} else if m.install != nil {
		done, failed, total := m.install.Tally()
		title = fmt.Sprintf("INSTALL %d/%d", done, total)
		if failed > 0 {
			title += fmt.Sprintf(" (%d failed)", failed)
		}
	}
	b.WriteString(titleStyle.Render(title))
	b.WriteString("\n")

	if len(m.devices) == 0 {
		b.WriteString(dimStyle.Render("no devices attached"))
		return b.String()
	}

	statuses := m.installStatuses()
	scope, grouped := m.groupScope()

	// Each device takes two of the rows under the title. A list that does
	// not fit shows a window of it that holds the selected device, and one
	// row counting the rest.
	first, shown := deviceWindow(len(m.devices), m.selected, height-1)
	for i := first; i < first+shown; i++ {
		d := m.devices[i]
		marker := "  "
		style := lipgloss.NewStyle()
		if i == m.selected {
			marker = "▸ "
			style = selectedStyle
		}
		// Scoped to a group, its members are marked and the rest dimmed,
		// so the panel shows what the log and an install cover.
		nameWidth := m.deviceWidth() - 6
		if grouped {
			nameWidth -= ansi.StringWidth(groupMarker)
			if scope.current[d.Serial] {
				marker += groupMarker
			} else {
				marker += "  "
				if i != m.selected {
					style = dimStyle
				}
			}
		}
		label := strings.ReplaceAll(d.Label(), "\t", " ")
		if m.logs.Muted(d.Serial) {
			name := truncate(label, nameWidth-len(mutedMarker))
			b.WriteString(style.Render(marker+name) + mutedStyle.Render(mutedMarker))
		} else {
			b.WriteString(style.Render(marker + truncate(label, nameWidth)))
		}
		b.WriteString("\n")

		// The second line is the device's serial normally, and its install
		// result while a run is on screen — that's the line you actually
		// want to read during a fan-out.
		if shot, ok := m.shots[d.Serial]; ok {
			b.WriteString("  " + m.renderShotStatus(shot))
		} else if status, ok := statuses[d.Serial]; ok {
			b.WriteString("  " + m.renderInstallStatus(status))
		} else {
			b.WriteString(dimStyle.Render("  " + truncate(strings.ReplaceAll(stateLabel(d), "\t", " "), m.deviceWidth()-4)))
		}
		// A newline after the last row would be one row more than the
		// panel has.
		if i+1 < first+shown {
			b.WriteString("\n")
		}
	}
	// The count needs a row of its own; on a panel with room for just one
	// device, the selected one is worth more than the count.
	if hidden := len(m.devices) - shown; hidden > 0 && 2*shown < height-1 {
		if shown > 0 {
			b.WriteString("\n")
		}
		b.WriteString(dimStyle.Render(fmt.Sprintf("… %d more", hidden)))
	}
	return b.String()
}

// deviceWindow is which of n devices the device panel draws in rows rows,
// two rows each: every one when they fit, or else as many as fit beside the
// row that counts the rest (at least one, if two rows are left), starting
// late enough to include selected.
func deviceWindow(n, selected, rows int) (first, shown int) {
	if 2*n <= rows {
		return 0, n
	}
	shown = (rows - 1) / 2
	if shown == 0 && rows >= 2 {
		shown = 1
	}
	if shown == 0 {
		return 0, 0
	}
	return min(max(selected-shown+1, 0), n-shown), shown
}

func (m Model) installStatuses() map[string]fleet.InstallStatus {
	if m.install == nil {
		return nil
	}
	out := make(map[string]fleet.InstallStatus)
	for _, s := range m.install.Statuses() {
		out[s.Serial] = s
	}
	return out
}

func (m Model) renderInstallStatus(s fleet.InstallStatus) string {
	glyph, style := installGlyph(s.State)
	label := s.State.String()
	switch s.State {
	case fleet.InstallRunning:
		label = fmt.Sprintf("installing %ds", int(s.Elapsed().Seconds()))
	case fleet.InstallSucceeded:
		label = fmt.Sprintf("ok %.1fs", s.Elapsed().Seconds())
	case fleet.InstallFailed:
		label = shortInstallError(s.Err)
	}
	return style.Render(glyph+" ") + dimStyle.Render(truncate(oneLine(label), m.deviceWidth()-6))
}

// shortInstallError picks the part of an adb failure worth showing in a 30
// column panel. "adb: failed to install app.apk: Failure [INSTALL_FAILED_
// INSUFFICIENT_STORAGE]" truncates to nothing useful, whereas the bracketed
// reason code is the bit you act on.
func shortInstallError(err error) string {
	if err == nil {
		return "failed"
	}
	msg := err.Error()
	if open := strings.LastIndex(msg, "["); open != -1 {
		if close := strings.Index(msg[open:], "]"); close != -1 {
			code := msg[open+1 : open+close]
			code = strings.TrimPrefix(code, "INSTALL_FAILED_")
			code = strings.TrimPrefix(code, "INSTALL_PARSE_FAILED_")
			if code != "" {
				return strings.ToLower(strings.ReplaceAll(code, "_", " "))
			}
		}
	}
	// No reason code: keep the tail, which is where adb puts the detail.
	return errTail(msg)
}

func (m Model) logPanel(width, height int) string {
	scope := "fleet"
	if group, ok := m.groupScope(); ok {
		scope = group.header()
	} else if !m.allDevices && len(m.devices) > 0 {
		scope = strings.ReplaceAll(m.devices[m.selected].Label(), "\t", " ")
	}
	header := titleStyle.Render("LOGCAT") + dimStyle.Render("  "+scope)
	if m.filter != "" {
		header += dimStyle.Render("  /" + oneLine(m.filter))
	}

	if m.minLevel != 0 {
		header += dimStyle.Render("  ≥" + string(m.minLevel))
	}
	if m.logFocus {
		header += dimStyle.Render("  [scroll]")
	}

	var b strings.Builder
	// One row, like the viewport's (the panel's padding takes two
	// columns): a long device name or filter wrapped onto a second row,
	// which pushed the screen's top border off.
	b.WriteString(truncateStyled(header, width-2))
	b.WriteString("\n")
	b.WriteString(m.vp.View())
	return b.String()
}

// logDimensions is the log panel's outer width and the body height. Each
// panel's lipgloss Width covers its padding but not its border, so both
// borders (2 columns each) come out of the log panel's share. Height works
// the same way: the top and bottom borders and the status bar take three
// rows. A view taller than the terminal loses its top rows, because Bubble
// Tea keeps the bottom of it.
func (m Model) logDimensions() (logWidth, bodyHeight int) {
	logWidth = max(m.width-m.deviceWidth()-4, 4)
	bodyHeight = m.height - 3
	if bodyHeight < 3 {
		bodyHeight = 3
	}
	return logWidth, bodyHeight
}

// deviceWidth is the device panel's width, padding included. It is
// devicePanelWidth when that leaves the log minLogWidth columns; on a
// narrower terminal the device panel gives up columns first, down to
// minDevicePanelWidth, so the screen still fits the terminal rather than
// running off its right edge.
func (m Model) deviceWidth() int {
	if m.width == 0 {
		return devicePanelWidth // no size yet; View draws no panels
	}
	return min(devicePanelWidth, max(m.width-4-minLogWidth, minDevicePanelWidth))
}

// entryRows is how many display rows an entry takes: its line, and its
// frames when the trace is unfolded.
func entryRows(entry *logbuf.Entry) int {
	if entry.Expanded {
		return 1 + len(entry.Frames)
	}
	return 1
}

// renderLogRow renders row k of an entry: its line for row 0, frame k-1 of
// an unfolded trace otherwise.
func (m Model) renderLogRow(entry *logbuf.Entry, k, width int, selected bool) string {
	if k == 0 {
		return m.renderEntry(entry, width, selected)
	}
	if width <= 0 {
		return ""
	}
	// Expand tabs before measuring cells; styling would otherwise expand
	// them after truncation and push the frame past the viewport edge.
	frame := strings.ReplaceAll(clipText(entry.Frames[k-1], width), "\t", "    ")
	const indent = "             "
	room := width - len(indent)
	// Skip indentation when it would leave room for only an ellipsis.
	if room <= 1 {
		return dimStyle.Render(truncate(frame, width))
	}
	return dimStyle.Render(indent + truncate(frame, room))
}

// refreshLogView re-renders the log into the viewport. Called whenever the
// content or the selection changes, keeping View() free of mutation.
//
// Only the rows the viewport will show are rendered. The others are laid
// out, so the viewport still scrolls over every row, but left empty:
// styling and truncating each of the buffer's thousands of entries on every
// batch of lines held a busy fleet at a full core, froze the keyboard for
// seconds at a time, and dropped most of the lines it could not keep up
// with.
func (m Model) refreshLogView() Model {
	if !m.vpReady {
		return m
	}

	entries := m.visibleEntries()
	selection := m.logSelection(len(entries))
	starts := make([]int, len(entries))
	total, cursorRow := 0, -1
	for i, entry := range entries {
		starts[i] = total
		if m.logFocus && i == selection {
			cursorRow = total
		}
		total += entryRows(entry)
	}

	height := m.vp.Height
	bottom := max(total-height, 0)
	offset := m.vp.YOffset
	switch {
	case !m.logFocus || m.logSel < 0:
		// Following the tail is the default and what you want while
		// watching live output.
		offset = bottom
	case offset > total-1:
		offset = bottom
	}
	if m.logFocus && m.logSel >= 0 {
		// Scroll only as far as needed to bring the cursor into view, so
		// paging around doesn't jump the window more than it has to.
		switch {
		case cursorRow < offset:
			offset = cursorRow
		case cursorRow >= offset+height:
			offset = cursorRow - height + 1
		}
	}
	offset = min(max(offset, 0), bottom)

	rows := make([]string, total)
	width := m.vp.Width
	// The first entry with a row on screen.
	first, _ := slices.BinarySearch(starts, offset+1)
	for i := max(first-1, 0); i < len(entries) && starts[i] < offset+height; i++ {
		for k := range entryRows(entries[i]) {
			row := starts[i] + k
			if row < offset {
				continue
			}
			if row >= offset+height {
				break
			}
			rows[row] = m.renderLogRow(entries[i], k, width, m.logFocus && i == selection)
		}
	}
	m.vp.SetContent(strings.Join(rows, "\n"))
	m.vp.SetYOffset(offset)
	return m
}

// visibleEntries applies the device scope, text filter, and minimum level.
func (m Model) visibleEntries() []*logbuf.Entry {
	scope, grouped := m.groupScope()
	var serial string
	if !m.allDevices && !grouped && len(m.devices) > 0 {
		serial = m.devices[m.selected].Serial
	}
	filter := logbuf.ParseQuery(m.filter)
	filter.Serial = serial
	filter.MinLevel = m.minLevel
	entries := m.logs.View(filter)
	if grouped {
		entries = slices.DeleteFunc(entries, func(e *logbuf.Entry) bool { return !scope.members[e.Line.Serial] })
	}
	return entries
}

// logSelection resolves the scroll cursor. -1 means following the tail.
func (m Model) logSelection(count int) int {
	if count == 0 {
		return -1
	}
	if m.logSel < 0 || m.logSel >= count {
		return count - 1
	}
	return m.logSel
}

func (m Model) renderEntry(entry *logbuf.Entry, width int, selected bool) string {
	if width <= 0 {
		return ""
	}
	prefix := ""
	avail := width
	if selected {
		prefix = selectedStyle.Render("▸")
		avail--
	} else if m.logFocus {
		prefix = " "
		avail--
	}
	if avail <= 0 {
		return prefix
	}
	rendered := m.renderLine(entry.Line, avail)
	if entry.IsTrace() && !entry.Expanded {
		label := "frames"
		if len(entry.Frames) == 1 {
			label = "frame"
		}
		badgeText := fmt.Sprintf("▸ %d %s", len(entry.Frames), label)
		fullBadge := dimStyle.Render("  " + badgeText)
		if badgeWidth := lipgloss.Width(fullBadge); badgeWidth < avail {
			rendered = truncateStyled(rendered, avail-badgeWidth) + fullBadge
		} else {
			rendered = truncateStyled(dimStyle.Render(badgeText), avail)
		}
	}
	return prefix + rendered
}

func (m Model) renderLine(line fleet.Line, width int) string {
	// The device column is what makes a merged fleet log readable; each
	// device gets a stable color derived from its position in the list.
	device := truncate(strings.ReplaceAll(m.labelFor(line.Serial), "\t", " "), 10)
	col := deviceStyle(m.indexOf(line.Serial)).Render(padRight(device, 10))
	level := levelStyle(line.Level).Render(string(levelRune(line.Level)))

	// A tab has no fixed width, so lipgloss counts it as zero columns and a
	// row holding one would run past the panel edge.
	text := strings.ReplaceAll(clipText(line.Text, width), "\t", "    ")
	if line.Tag != "" {
		// The PID is shown, as logcat does, because a pid: filter is no use
		// if you can't see which number to filter on.
		tag := strings.ReplaceAll(clipText(line.Tag, width), "\t", "    ")
		if line.PID > 0 {
			tag += fmt.Sprintf("(%d)", line.PID)
		}
		text = dimStyle.Render(tag+": ") + text
	}
	rendered := col + " " + level + " " + text
	return truncateStyled(rendered, width)
}

// deviceIndex returns the index of serial in m.devices, preferring the first
// online row when duplicate serials are present, else the first matching row.
func (m Model) deviceIndex(serial string) (int, bool) {
	fallback := -1
	for i, d := range m.devices {
		if d.Serial != serial {
			continue
		}
		if d.Online() {
			return i, true
		}
		if fallback == -1 {
			fallback = i
		}
	}
	return fallback, fallback >= 0
}

func (m Model) labelFor(serial string) string {
	if i, ok := m.deviceIndex(serial); ok {
		return m.devices[i].Label()
	}
	return serial
}

func (m Model) indexOf(serial string) int {
	if i, ok := m.deviceIndex(serial); ok {
		return i
	}
	return 0
}

// promptInputView renders m.input sized to the status-bar columns remaining
// after prefix, so clipping the status row doesn't hide the cursor and the
// text being edited.
func (m Model) promptInputView(prefix string) string {
	input := m.input
	view := input.View()
	room := m.width - statusStyle.GetHorizontalPadding() - lipgloss.Width(prefix)
	if room > 1 && lipgloss.Width(view) > room {
		pos := input.Position()
		input.Width = room - 1 // leave a cell for the cursor at the end
		input.CursorEnd()
		input.SetCursor(pos)
		view = input.View()
	}
	return view
}

func (m Model) statusBar() string {
	switch m.mode {
	case modeFilter:
		const prefix = "/"
		return statusStyle.Render(prefix + m.promptInputView(prefix) + "  pkg:NAME or pid:N for a process  enter: apply  esc: clear")
	case modeInstallPrompt:
		targets := len(m.scopeTargets())
		prefix := fmt.Sprintf("install apk → %d device(s): ", targets)
		// Keep the target count, but leave room for the path and cursor.
		if m.width-statusStyle.GetHorizontalPadding()-lipgloss.Width(prefix) < 8 {
			prefix = fmt.Sprintf("install (%d): ", targets)
		}
		return statusStyle.Render(prefix + m.promptInputView(prefix) + "  enter: run  esc: cancel")
	case modeShotPrompt:
		return m.shotPrompt()
	}

	if m.installErr != nil {
		return m.errorBar(m.installErr)
	}
	if m.shotErr != nil {
		return m.errorBar(m.shotErr)
	}
	if m.err != nil {
		return m.errorBar(m.err)
	}
	if m.groupsErr != nil {
		const hint = "  │  esc: dismiss"
		return errorStyle.Render(truncate("! "+oneLine(groupsErrText(m.groupsErr)), m.width-lipgloss.Width(hint)-2) + hint)
	}
	if note := m.unreachableNote(); note != "" {
		return errorStyle.Render(note)
	}

	if len(m.shots) > 0 {
		return m.shotBar()
	}
	if m.install != nil {
		done, failed, total := m.install.Tally()
		tally := fmt.Sprintf("%d/%d", done, total)
		if failed > 0 {
			tally += fmt.Sprintf("  %d failed", failed)
		}
		state := fmt.Sprintf("install %s  %s", adb.CleanLine(oneLine(filepath.Base(m.install.APK))), tally)
		hint := "esc: cancel"
		if done == total {
			hint = "esc: dismiss"
		}
		const sep = "  │  "
		style := statusStyle
		room := m.width - style.GetHorizontalPadding() - lipgloss.Width(sep+hint)
		// The panel only has room for a reason code, so the status bar shows
		// the selected device's failure in full without crowding out Escape.
		if detail := m.selectedFailure(); detail != "" {
			style = errorStyle
			if detail = truncate(oneLine(detail), room-lipgloss.Width(state+sep)); detail != "" && detail != "…" {
				return style.Render(state + sep + detail + sep + hint)
			}
		}
		// Drop the APK name before giving up the tally or the Escape hint.
		for _, summary := range []string{state, "install " + tally, tally} {
			if lipgloss.Width(summary) <= room {
				return style.Render(summary + sep + hint)
			}
		}
		return style.Render(hint)
	}

	state := fmt.Sprintf("%d device(s)", len(m.devices))
	if m.paused {
		state += "  PAUSED"
	}
	if dropped := m.fleet.Dropped(); dropped > 0 {
		state += fmt.Sprintf("  %d dropped", dropped)
	}
	help := "tab: scroll log  j/k: device  p: mute device  a: scope  e: level  i: install  s: screenshot  /: filter  space: pause  q: quit"
	if m.logFocus {
		help = "j/k: scroll  ^u/^d: page  g/G: top/bottom  enter: fold  e: level  p: pause  tab: devices  q: quit"
	}
	return statusStyle.Render(state + "  │  " + help)
}

// reachable drops a device from the startup failures once it is attached
// after all: by its device ID, or by the address a failed attempt tried.
func (m Model) reachable(deviceID, addr string) Model {
	var still []fleet.ReconnectResult
	for _, r := range m.unreachable {
		if (deviceID != "" && r.Device.DeviceID == deviceID) || (addr != "" && r.Addr == addr) {
			continue
		}
		still = append(still, r)
	}
	m.unreachable = still
	return m
}

// unreachableNote is the status bar's one line about known devices startup
// could not reattach: the device and adb's reason for one, a count and the
// names for several.
func (m Model) unreachableNote() string {
	if len(m.unreachable) == 0 {
		return ""
	}
	const hint = "  │  w: pairing  esc: dismiss"
	var msg string
	if len(m.unreachable) == 1 {
		r := m.unreachable[0]
		msg = "! could not reattach " + knownName(r.Device)
		if r.Addr != "" {
			msg += " (" + r.Addr + ")"
		}
		if r.Err != nil {
			// adb's reason is the last part ("failed to connect to
			// 'host:port': No route to host"), and the address is already
			// shown.
			reason := oneLine(r.Err.Error())
			if colon := strings.LastIndex(reason, ": "); colon != -1 && colon+2 < len(reason) {
				reason = reason[colon+2:]
			}
			msg += ": " + reason
		}
	} else {
		names := make([]string, len(m.unreachable))
		for i, r := range m.unreachable {
			names[i] = knownName(r.Device)
		}
		msg = fmt.Sprintf("! could not reattach %d known devices: %s", len(m.unreachable), strings.Join(names, ", "))
	}
	// The style's padding takes two columns.
	return truncate(oneLine(msg), m.width-lipgloss.Width(hint)-2) + hint
}

// knownName is how a saved device is named on screen.
func knownName(d known.Device) string {
	if d.Label != "" {
		return d.Label
	}
	return d.DeviceID
}

// oneLine fits a message into the single row the status bar has. adb errors
// can span lines (stderr from a daemon that had to start first, then the
// reason), and each extra row pushed the top of the screen off. Control
// characters are sanitized so paths, errors, or pasted text cannot inject
// terminal escapes.
func oneLine(s string) string {
	var parts []string
	s = strings.ReplaceAll(s, "\r", "\n")
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			parts = append(parts, adb.CleanLine(strings.ReplaceAll(line, "\t", " ")))
		}
	}
	return strings.Join(parts, " · ")
}

func stateLabel(d adb.Device) string {
	if d.Online() {
		return d.Serial
	}
	return d.State
}

// errorBar is the status bar for err. An adb error that does not fit keeps
// its end, which is where adb puts the reason ("…: Connection reset by
// peer"), rather than the "exit status 1: * daemon not running" it starts
// with.
func (m Model) errorBar(err error) string {
	return errorStyle.Render("! " + truncateStart(oneLine(err.Error()), m.width-4))
}

// truncateStart is truncate from the other end: it fits s into width cells
// by cutting its start, which it marks with "…".
func truncateStart(s string, width int) string {
	if width <= 0 {
		return ""
	}
	over := ansi.StringWidth(s) - width
	if over <= 0 {
		return s
	}
	return "…" + ansi.TruncateLeft(s, over+1, "")
}

// truncate fits s into width terminal cells, ending it with "…" when it has
// to cut. It counts cells, not runes: a wide character such as 测 or 📱 takes
// two, so a device label or log frame never spills out of its panel.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

// padRight pads s on the right with spaces to at least width terminal cells.
// Unlike fmt.Sprintf("%-Ns", s), which counts runes, wide characters such as
// 测 or 📱 count as two cells so columns stay aligned across devices.
func padRight(s string, width int) string {
	if pad := width - ansi.StringWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

// clipText cuts unstyled text that may run far past width, a 64 KiB log
// line, down to a prefix that still fills width cells, so the styling and
// truncation that follow work on a screenful rather than on the whole line:
// they measure every byte they are given, and a row of long lines cost tens
// of milliseconds per redraw. A cell takes at most a few bytes, more only
// for long grapheme clusters, so a line of nothing but those can come out
// short of width; the cut lands on a rune boundary.
func clipText(s string, width int) string {
	limit := max(width, 1)*clipBytesPerCell + utf8.UTFMax
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// clipBytesPerCell is how many bytes of text clipText keeps per cell.
const clipBytesPerCell = 16

// truncateStyled trims a string that already carries ANSI styling, which
// lipgloss measures correctly but plain slicing would corrupt.
func truncateStyled(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	// Cutting and measuring can disagree by a cell over a lone variation
	// selector (U+FE0F after a space), so a row cut to width can still
	// measure wider, and overflow its panel. Cut again until it fits.
	out := lipgloss.NewStyle().MaxWidth(width).Render(s)
	for cut := width - 1; cut > 0 && lipgloss.Width(out) > width; cut-- {
		out = lipgloss.NewStyle().MaxWidth(cut).Render(s)
	}
	return out
}
