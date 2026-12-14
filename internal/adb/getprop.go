package adb

import (
	"context"
	"fmt"
	"strings"
)

// Getprop returns every system property on serial, from `adb shell getprop`.
//
// `adb shell` rather than `adb exec-out`, because exec-out needs Android 5.0.
// The cost is that a device without the shell protocol (before Android 7.0)
// runs the command on a pty and ends every line with CRLF, which the parser
// takes care of.
//
// A listing with no properties in it is an error, never an answer. Every
// device has hundreds, so an empty one means adb printed something else (old
// adb exits 0 after "error: device offline").
func (c *Client) Getprop(ctx context.Context, serial string) (map[string]string, error) {
	out, err := c.rawOutput(ctx, "-s", serial, "shell", "getprop")
	if err != nil {
		return nil, fmt.Errorf("adb -s %s shell getprop: %w", serial, err)
	}
	raw := parseGetprop(out)
	if len(raw) == 0 {
		if msg := strings.TrimSpace(cleanOutput(out)); msg != "" {
			return nil, fmt.Errorf("adb -s %s shell getprop: no properties listed: %s", serial, lastLine(msg))
		}
		return nil, fmt.Errorf("adb -s %s shell getprop: no properties listed", serial)
	}
	// Keys are already safe: parseGetprop only accepts legal property
	// names. Values are whatever anything on the device chose to set.
	props := make(map[string]string, len(raw))
	for key, value := range raw {
		props[key] = cleanOutput(value)
	}
	return props, nil
}

// parseGetprop reads getprop's listing, one "[name]: [value]" per property.
//
// The value is printed as it is, with nothing escaped, so it can hold
// brackets ("[vendor.gnss.psds]: [[42F3,Mon Dec 14 13:30:17 2026]]") and
// line breaks ("persist.sys.boot.reason.history" keeps one reboot per line).
// A value therefore runs from the "[" after the name to the "]" that ends a
// line, which may be a later one.
//
// That leaves one ambiguity: a continuation line that itself looks like
// "[name]: [...". It is read as a new property. The value it interrupted is
// dropped, as is one the output ends in the middle of: a property that is
// missing is reported as missing, but one cut short would be reported as a
// value the device does not have.
//
// Trailing carriage returns are stripped from every line, which covers CRLF
// from a pty (and the CRCRLF some older devices produce). Lines that are not
// part of a property, such as a linker warning, are skipped. When a name
// appears twice the last value wins.
func parseGetprop(out string) map[string]string {
	props := make(map[string]string)
	var (
		key   string
		value strings.Builder
		open  bool
	)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if name, rest, ok := propertyStart(line); ok {
			if v, closed := strings.CutSuffix(rest, "]"); closed {
				props[name] = v
				open = false
				continue
			}
			key, open = name, true
			value.Reset()
			value.WriteString(rest)
			continue
		}
		if !open {
			continue
		}
		value.WriteByte('\n')
		if v, closed := strings.CutSuffix(line, "]"); closed {
			value.WriteString(v)
			props[key] = value.String()
			open = false
			continue
		}
		value.WriteString(line)
	}
	return props
}

// propertyStart splits a line that opens a property, "[name]: [rest", into
// the name and everything after the value's opening bracket.
func propertyStart(line string) (name, rest string, ok bool) {
	if !strings.HasPrefix(line, "[") {
		return "", "", false
	}
	end := strings.Index(line, "]: [")
	if end < 0 {
		return "", "", false
	}
	name = line[1:end]
	if !LegalPropertyName(name) {
		return "", "", false
	}
	return name, line[end+len("]: ["):], true
}

// LegalPropertyName reports whether name could be an Android system property:
// non-empty and made only of letters, digits, and "_-.@:". This is the
// character set init enforces when a property is set.
func LegalPropertyName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_', c == '-', c == '.', c == '@', c == ':':
		default:
			return false
		}
	}
	return true
}
