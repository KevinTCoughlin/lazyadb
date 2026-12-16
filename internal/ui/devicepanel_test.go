package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// The device panel fits the terminal however many devices are attached and
// however short the terminal is, and the selected device is always drawn.
// Each device takes two rows; the panel counted one, so a dozen phones on a
// laptop screen pushed the top of the view off, and j walked the selection
// off the bottom of the list.
func FuzzDevicePanel(f *testing.F) {
	f.Add(uint8(12), uint8(10), []byte("jjjjjjjjjjk"))
	f.Add(uint8(40), uint8(3), []byte("jjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjj"))
	f.Add(uint8(3), uint8(7), []byte("jjkk"))
	f.Add(uint8(30), uint8(30), []byte("jjjjjjjjjjjjjjjjjjjjjjjjjjjjjjwwwwW"))
	f.Fuzz(func(t *testing.T, n, h uint8, keys []byte) {
		count := int(n % 64)
		height := 3 + int(h%80)
		var model tea.Model = New(t.Context(), fleet.New(nil, 1), time.Second, adb.InstallOptions{}, 0, nil)
		model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: height})
		var ds []adb.Device
		for i := range count {
			state := "device"
			if i%5 == 4 {
				state = "unauthorized"
			}
			ds = append(ds, adb.Device{Serial: fmt.Sprintf("serial-%02d", i), State: state, Model: fmt.Sprintf("Phone_%02d", i)})
		}
		m := update(model.(Model), devicesMsg{devices: ds})

		if len(keys) > 128 {
			keys = keys[:128]
		}
		for i, k := range keys {
			switch k % 6 {
			case 0, 1:
				m = press(m, "j")
			case 2:
				m = press(m, "k")
			case 3:
				m = wheel(m, tea.MouseButtonWheelDown, 1)
			case 4:
				m = wheel(m, tea.MouseButtonWheelUp, 1)
			case 5:
				height = 3 + int(k)%80
				next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: height})
				m = next.(Model)
			}

			view := m.View()
			if rows := strings.Count(view, "\n") + 1; rows != max(height, 6) {
				t.Fatalf("key %d: %d rows on a %d-row terminal with %d devices", i, rows, height, count)
			}
			_, bodyHeight := m.logDimensions()
			panel := ansi.Strip(m.devicePanel(bodyHeight))
			if rows := strings.Count(panel, "\n") + 1; rows > bodyHeight {
				t.Fatalf("key %d: panel is %d rows in %d", i, rows, bodyHeight)
			}
			// Two rows under the title are room for one device: then
			// the selected one is on screen.
			if count > 0 && bodyHeight >= 3 {
				want := "▸ Phone " + fmt.Sprintf("%02d", m.selected)
				if !strings.Contains(panel, want) {
					t.Fatalf("key %d: selected %d not drawn in %d rows:\n%s", i, m.selected, bodyHeight, panel)
				}
			}
		}
	})
}
