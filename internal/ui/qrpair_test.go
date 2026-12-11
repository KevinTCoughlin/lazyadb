package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"rsc.io/qr"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

const testPayload = "WIFI:T:ADB;S:lazyadb-abc123def4;P:Xy7Qp2Lm9Rt4;;"

// The half-block rows must decode back to exactly the encoder's modules,
// with the quiet zone around them; a swapped ▀/▄ would still look like a QR
// code and never scan.
func TestRenderQRRoundTrips(t *testing.T) {
	rows, err := renderQR(testPayload)
	if err != nil {
		t.Fatal(err)
	}
	code, err := qr.Encode(testPayload, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	side := code.Size + 2*qrQuietZone
	if got, want := len(rows), (side+1)/2; got != want {
		t.Fatalf("got %d rows, want %d", got, want)
	}

	for ry, row := range rows {
		cells := []rune(row)
		if len(cells) != side {
			t.Fatalf("row %d is %d cells wide, want %d", ry, len(cells), side)
		}
		for x, c := range cells {
			var top, bottom bool
			switch c {
			case '█':
				top, bottom = true, true
			case '▀':
				top = true
			case '▄':
				bottom = true
			case ' ':
			default:
				t.Fatalf("unexpected cell %q", c)
			}
			for i, got := range []bool{top, bottom} {
				y := 2*ry + i
				mx, my := x-qrQuietZone, y-qrQuietZone
				want := mx >= 0 && my >= 0 && mx < code.Size && my < code.Size && code.Black(mx, my)
				if got != want {
					t.Fatalf("module (%d,%d) dark = %v, want %v", x, y, got, want)
				}
			}
		}
	}
}

func TestPKeyShowsQRAndEscCancels(t *testing.T) {
	m := pairModel(t, nil)

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	if cmd == nil {
		t.Fatal("p should start waiting for the phone")
	}
	m = next.(Model)
	if m.qr == nil {
		t.Fatal("p did not open the QR view")
	}
	view := m.pairPanelView(120, 40)
	for _, want := range []string{m.qr.pairing.Payload(), "Pair device with QR code", m.qr.pairing.Name, "▀"} {
		if !strings.Contains(view, want) {
			t.Errorf("QR view missing %q:\n%s", want, view)
		}
	}

	id := m.qr.id
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.qr != nil {
		t.Fatal("esc did not cancel the QR attempt")
	}
	if !m.pairPanel {
		t.Error("esc during QR should return to the device list, not close the panel")
	}

	// The cancelled attempt's result arrives late and must be dropped.
	next, _ = m.Update(qrDoneMsg{id: id, err: errors.New("context canceled")})
	if got := next.(Model); got.qr != nil || got.pairErr != nil {
		t.Errorf("stale result was applied: qr=%+v pairErr=%v", got.qr, got.pairErr)
	}
}

func TestQRViewOnShortTerminalKeepsRawPayload(t *testing.T) {
	m := pairModel(t, nil)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)

	view := m.pairPanelView(120, 12)
	if !strings.Contains(view, "too small") {
		t.Errorf("short terminal should say the code does not fit:\n%s", view)
	}
	if !strings.Contains(view, m.qr.pairing.Payload()) {
		t.Errorf("raw payload must stay visible as a fallback:\n%s", view)
	}
}

func TestQRDoneFailureStaysOnQRView(t *testing.T) {
	m := pairModel(t, nil)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)

	next, _ = m.Update(qrDoneMsg{id: m.qr.id, err: errors.New("adb saw no mDNS services at all")})
	m = next.(Model)
	if m.qr == nil || m.qr.err == nil {
		t.Fatal("failure should stay on the QR view with its reason")
	}
	if view := m.pairPanelView(120, 40); !strings.Contains(view, "no mDNS services at all") {
		t.Errorf("view does not show the failure:\n%s", view)
	}
}

func TestQRDoneSuccessRemembersDevice(t *testing.T) {
	store, err := known.Load(filepath.Join(t.TempDir(), "known.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := pairModel(t, store)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = next.(Model)

	result := fleet.PairResult{PairAddr: "10.0.0.5:37113", ConnectAddr: "10.0.0.5:42137", DeviceID: "DEV123", Connected: true}
	next, _ = m.Update(qrDoneMsg{id: m.qr.id, result: result})
	m = next.(Model)
	if m.qr != nil {
		t.Error("QR view still open after a successful pair")
	}
	if m.pairResult == nil || !m.pairResult.Connected {
		t.Errorf("pairResult = %+v, want the connected result", m.pairResult)
	}
	devices := store.List()
	if len(devices) != 1 || devices[0].DeviceID != "DEV123" || devices[0].Addr != "10.0.0.5:42137" {
		t.Errorf("store = %+v, want DEV123 at its connect address", devices)
	}
}
