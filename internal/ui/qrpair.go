package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"rsc.io/qr"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// qrScanWait bounds how long we wait for the phone to scan the code and start
// advertising. Long enough to find the setting and point a camera; short
// enough that a firewall problem doesn't look like a hang.
const qrScanWait = 2 * time.Minute

// qrQuietZone is the light border around the code, in modules. The spec asks
// for four; scanners need some, and terminal rows are scarce.
const qrQuietZone = 2

// qrStyle pins the code to black on white. Scanners expect dark modules on a
// light background, and the terminal's own colors could be either way round.
var qrStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#FFFFFF"))

// qrState is one "pair with QR code" attempt shown in the pairing panel.
type qrState struct {
	id      int
	pairing fleet.QRPairing
	code    []string // rendered rows, unstyled
	started time.Time
	cancel  context.CancelFunc
	// err is set when the attempt ended without pairing; the panel keeps
	// showing it until the user retries or leaves.
	err error
}

// qrDoneMsg ends a QR attempt. id ties it to the attempt that started it, so
// the result of a cancelled attempt can't land on a newer one.
type qrDoneMsg struct {
	id     int
	result fleet.PairResult
	err    error
}

// renderQR encodes payload and draws it with half blocks, two modules per
// terminal row, so a ~33-module code fits in ~19 rows. The rows assume dark
// foreground on light background (see qrStyle): █ is two dark modules, ▀ and
// ▄ one, and a space none.
func renderQR(payload string) ([]string, error) {
	code, err := qr.Encode(payload, qr.M)
	if err != nil {
		return nil, fmt.Errorf("encode QR code: %w", err)
	}
	side := code.Size + 2*qrQuietZone
	dark := func(x, y int) bool {
		x, y = x-qrQuietZone, y-qrQuietZone
		if x < 0 || y < 0 || x >= code.Size || y >= code.Size {
			return false
		}
		return code.Black(x, y)
	}

	rows := make([]string, 0, (side+1)/2)
	for y := 0; y < side; y += 2 {
		var b strings.Builder
		for x := range side {
			top, bottom := dark(x, y), dark(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		rows = append(rows, b.String())
	}
	return rows, nil
}

// startQR generates a fresh name and password, shows the code, and starts
// waiting for the phone in the background.
func (m Model) startQR() (Model, tea.Cmd) {
	m.cancelQR()
	m.pairErr = nil
	m.pairResult = nil

	pairing, err := fleet.NewQRPairing()
	if err != nil {
		m.pairErr = err
		return m, nil
	}
	code, err := renderQR(pairing.Payload())
	if err != nil {
		m.pairErr = err
		return m, nil
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.qrSeq++
	id := m.qrSeq
	m.qr = &qrState{id: id, pairing: pairing, code: code, started: time.Now(), cancel: cancel}

	f := m.fleet
	return m, func() tea.Msg {
		defer cancel()
		result, err := f.PairQR(ctx, pairing, qrScanWait, connectWait)
		return qrDoneMsg{id: id, result: result, err: err}
	}
}

// cancelQR stops a running QR attempt. Its qrDoneMsg still arrives, and is
// dropped because no attempt with its id is showing any more.
func (m *Model) cancelQR() {
	if m.qr != nil && m.qr.cancel != nil {
		m.qr.cancel()
	}
	m.qr = nil
}

// handleQRDone applies a finished attempt: success goes through the same path
// as code pairing, so the device is remembered for reconnects; failure stays
// on the QR view with the reason.
func (m Model) handleQRDone(msg qrDoneMsg) (tea.Model, tea.Cmd) {
	if m.qr == nil || m.qr.id != msg.id {
		return m, nil
	}
	if msg.err != nil {
		qr := *m.qr
		qr.err = msg.err
		qr.cancel = nil
		m.qr = &qr
		return m, m.discover()
	}
	m.qr = nil
	return m.Update(pairDoneMsg{result: msg.result})
}

// handleQRKey drives the panel while a QR attempt is showing.
func (m Model) handleQRKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.cancelQR()
		m.quitting = true
		return m, tea.Quit
	case "esc", "w":
		m.cancelQR()
		return m, nil
	case "p":
		// A new code, e.g. after a timeout or a failed scan.
		return m.startQR()
	}
	return m, nil
}

func (m Model) qrView(width, height int) string {
	q := m.qr
	var b strings.Builder
	b.WriteString(titleStyle.Render("WIRELESS PAIRING · QR CODE"))
	b.WriteString("\n")

	if q.err != nil {
		b.WriteString(errorStyle.Width(max(20, width-2)).Render("! " + q.err.Error()))
		b.WriteString("\n\n")
		b.WriteString(dimStyle.Render("p: new code  esc: back to the device list"))
		return b.String()
	}

	b.WriteString(dimStyle.Render("On the phone (Android 11+): Developer options → Wireless debugging → Pair device with QR code"))
	b.WriteString("\n\n")

	codeWidth := 0
	if len(q.code) > 0 {
		codeWidth = lipgloss.Width(q.code[0])
	}
	// Title, instructions, raw payload and wait line take about seven rows.
	if len(q.code)+7 > height || codeWidth > width {
		b.WriteString(errorStyle.Render(fmt.Sprintf(
			"terminal too small for the QR code: it needs %d×%d, enlarge the window", codeWidth, len(q.code)+7)))
		b.WriteString("\n")
	} else {
		for _, row := range q.code {
			b.WriteString(qrStyle.Render(row))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")
	b.WriteString(dimStyle.Render("Can't scan? Make a QR code from: "))
	b.WriteString(q.pairing.Payload())
	b.WriteString("\n")
	elapsed := time.Since(q.started).Truncate(time.Second)
	b.WriteString(dimStyle.Render(fmt.Sprintf("waiting for %s over mDNS… %s / %s", q.pairing.Name, elapsed, qrScanWait)))
	return b.String()
}
