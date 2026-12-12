package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

// A tab in a log message must not push the row past the width it was given.
func TestRenderLineKeepsTabbedTextInsideTheWidth(t *testing.T) {
	m := modelWithLines(t, 0)
	const width = 40
	line := fleet.Line{Serial: "a", Level: 'I', Tag: "T", Text: "col1\tcol2\tcol3\t" + strings.Repeat("x", 60)}

	row := m.renderLine(line, width)
	if strings.Contains(row, "\t") {
		t.Errorf("row still holds a tab: %q", row)
	}
	if got := lipgloss.Width(row); got > width {
		t.Errorf("row is %d columns wide, want at most %d", got, width)
	}
}
