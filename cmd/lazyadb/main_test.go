package main

import (
	"strings"
	"testing"
)

func TestVersionLine(t *testing.T) {
	line := versionLine()
	if !strings.Contains(line, "lazyadb "+version) {
		t.Fatalf("version line %q does not start from version %q", line, version)
	}
	if !strings.HasPrefix(line, "lazyadb ") {
		t.Fatalf("version line %q does not name lazyadb", line)
	}
}
