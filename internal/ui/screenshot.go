package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

var (
	errNoShotTargets = errors.New("no online devices to screenshot")
	errShotsBusy     = errors.New("every device in scope is still taking its screenshot: esc cancels")
	errShotRunning   = errors.New("a screenshot is still running: esc cancels it")
)

// shotMsg is one device's screenshot, saved or failed. seq is the run it
// belongs to, so the result of a run that was dismissed is dropped.
type shotMsg struct {
	seq    int
	serial string
	shot   fleet.Shot
	err    error
}

// shotStatus is one device's screenshot on screen.
type shotStatus struct {
	seq      int
	started  time.Time
	finished time.Time
	shot     fleet.Shot
	err      error
}

func (s shotStatus) running() bool { return s.finished.IsZero() }

// state maps a screenshot onto the install states, whose glyphs and colors
// the device panel already uses for a fan-out.
func (s shotStatus) state() fleet.InstallState {
	switch {
	case s.running():
		return fleet.InstallRunning
	case errors.Is(s.err, context.Canceled):
		return fleet.InstallCancelled
	case s.err != nil:
		return fleet.InstallFailed
	}
	return fleet.InstallSucceeded
}

// shotTargets splits the scope's online devices into those free to capture
// and those still capturing from an earlier s, which are skipped.
func (m Model) shotTargets() (free []string, busy int) {
	for _, serial := range m.scopeTargets() {
		if st, ok := m.shots[serial]; ok && st.running() {
			busy++
			continue
		}
		free = append(free, serial)
	}
	return free, busy
}

// shotRefused is why s cannot start a screenshot now, or nil. Only one kind
// of fan-out is on the device panel at a time, so a running install comes
// first; a finished one makes way.
func (m Model) shotRefused() error {
	if m.install != nil && !m.installComplete() {
		return errInstallRunning
	}
	if scope, ok := m.groupScope(); ok && scope.pending > 0 {
		return errGroupPending
	}
	free, busy := m.shotTargets()
	switch {
	case len(free) > 0:
		return nil
	case busy > 0:
		return errShotsBusy
	}
	return errNoShotTargets
}

// openShotPrompt asks where to save, starting from the last directory used.
func (m Model) openShotPrompt() Model {
	m.shotErr = m.shotRefused()
	if m.shotErr != nil {
		return m
	}
	m = m.openPrompt(modeShotPrompt)
	m.input.SetValue(m.shotDir)
	m.input.CursorEnd()
	return m
}

// startShots captures every free device in scope into dir at once. Each
// device reports on its own row; one failing never stops the others.
func (m Model) startShots(dir string) (Model, tea.Cmd) {
	m.shotErr = nil
	// The directory is remembered as typed, even when it is no good, so the
	// next s starts from it to fix the typo.
	m.shotDir = dir
	if m.shotErr = m.shotRefused(); m.shotErr != nil {
		return m, nil
	}
	abs, err := fleet.ScreenshotDir(expandHome(dir))
	if err != nil {
		m.shotErr = err
		return m, nil
	}
	free, _ := m.shotTargets()

	// A finished install makes way, and so do the last run's results; a
	// device still capturing from it keeps its row.
	m.install = nil
	shots := make(map[string]shotStatus, len(free))
	for serial, st := range m.shots {
		if st.running() {
			shots[serial] = st
		}
	}
	if m.shotCancel == nil {
		m.shotCtx, m.shotCancel = context.WithCancel(m.ctx)
	}
	m.shotSeq++
	m.shotAbs = abs
	now := time.Now()
	cmds := make([]tea.Cmd, 0, len(free))
	for _, serial := range free {
		shots[serial] = shotStatus{seq: m.shotSeq, started: now}
		cmds = append(cmds, m.capture(m.shotSeq, serial, m.modelOf(serial), abs, now))
	}
	m.shots = shots
	return m, tea.Batch(cmds...)
}

func (m Model) capture(seq int, serial, model, dir string, at time.Time) tea.Cmd {
	f, ctx := m.fleet, m.shotCtx
	return func() tea.Msg {
		shot, err := f.Screenshot(ctx, serial, model, dir, at)
		return shotMsg{seq: seq, serial: serial, shot: shot, err: err}
	}
}

// applyShot records a device's result, if its row is still waiting for it.
func (m Model) applyShot(msg shotMsg) Model {
	st, ok := m.shots[msg.serial]
	if !ok || st.seq != msg.seq || !st.running() {
		return m
	}
	st.finished, st.shot, st.err = time.Now(), msg.shot, msg.err
	m.shots = maps.Clone(m.shots)
	m.shots[msg.serial] = st
	if done, _, total := m.shotTally(); done == total {
		m = m.releaseShots()
	}
	return m
}

// releaseShots cancels the captures in flight, whose rows then say
// cancelled as each one returns, and lets the next run start afresh.
func (m Model) releaseShots() Model {
	if m.shotCancel != nil {
		m.shotCancel()
	}
	m.shotCtx, m.shotCancel = nil, nil
	return m
}

func (m Model) shotsRunning() bool {
	done, _, total := m.shotTally()
	return done < total
}

func (m Model) shotTally() (done, failed, total int) {
	for _, st := range m.shots {
		total++
		if !st.running() {
			done++
			if st.err != nil {
				failed++
			}
		}
	}
	return done, failed, total
}

// modelOf is serial's adb model name, for the screenshot's file name.
func (m Model) modelOf(serial string) string {
	for _, d := range m.devices {
		if d.Serial == serial {
			return d.Model
		}
	}
	return ""
}

func (m Model) renderShotStatus(st shotStatus) string {
	state := st.state()
	glyph, style := installGlyph(state)
	var label string
	switch state {
	case fleet.InstallRunning:
		label = fmt.Sprintf("capturing %ds", int(time.Since(st.started).Seconds()))
	case fleet.InstallSucceeded:
		label = "saved " + formatBytes(st.shot.Bytes)
	case fleet.InstallFailed:
		label = errTail(st.err.Error())
	default:
		label = state.String()
	}
	return style.Render(glyph+" ") + dimStyle.Render(truncate(oneLine(label), m.deviceWidth()-6))
}

// shotBar is the status bar while screenshots are on screen: the run's
// tally, then the selected device's file or its failure in full.
func (m Model) shotBar() string {
	done, failed, total := m.shotTally()
	state := fmt.Sprintf("screenshot → %s  %d/%d", tildeHome(m.shotAbs), done, total)
	if failed > 0 {
		state += fmt.Sprintf("  %d failed", failed)
	}
	hint := "esc: cancel"
	if done == total {
		hint = "esc: dismiss"
	}
	if m.selected < len(m.devices) {
		if st, ok := m.shots[m.devices[m.selected].Serial]; ok && !st.running() {
			room := m.width - lipgloss.Width(state) - 8
			if st.err != nil {
				return errorStyle.Render(state + "  │  " + truncate(oneLine(st.err.Error()), room))
			}
			detail := fmt.Sprintf("%s  %d×%d  %s", filepath.Base(st.shot.Path), st.shot.Width, st.shot.Height, formatBytes(st.shot.Bytes))
			// A long directory can leave no room for the file name;
			// then the bar leaves the detail out rather than show an
			// empty field between two separators.
			if detail = truncate(oneLine(detail), room-lipgloss.Width(hint)-5); detail != "" && detail != "…" {
				return statusStyle.Render(state + "  │  " + detail + "  │  " + hint)
			}
		}
	}
	return statusStyle.Render(state + "  │  " + hint)
}

// shotPrompt is the status bar while the s prompt is open.
func (m Model) shotPrompt() string {
	free, busy := m.shotTargets()
	scope := fmt.Sprintf("%d device(s)", len(free))
	if busy > 0 {
		scope += fmt.Sprintf(", %d busy", busy)
	}
	return statusStyle.Render("screenshot " + scope + " → dir: " + m.input.View() + "  enter: capture  esc: cancel")
}

// errTail is the part of an adb failure worth a 24-column panel row: adb
// puts the detail after the last ": ".
func errTail(msg string) string {
	if colon := strings.LastIndex(msg, ": "); colon != -1 && colon+2 < len(msg) {
		return msg[colon+2:]
	}
	return msg
}

// formatBytes is a size in the units a person reads it in.
func formatBytes(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// tildeHome shows a path under the home directory as ~/…, which is shorter
// in a status bar and is how it was most likely typed.
func tildeHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rel, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rel
	}
	return path
}
