package adb

import (
	"strings"
	"unicode/utf8"
)

// Everything adb prints comes from somewhere lazyadb does not control: log
// lines from any app on the device, process and model names, install errors,
// and mDNS service names from anything on the local network. The UI draws
// that text straight into the terminal, so a control character in it would
// be obeyed there: an escape sequence can move the cursor, retitle the
// window or, through OSC 52, write the clipboard. These two functions make
// such text safe to draw before it leaves this package.

// cleanLine makes one line of adb output safe to draw. Control characters
// become their visible Unicode control pictures (ESC is shown as ␛), carriage
// returns are dropped, and bytes that are not valid UTF-8 become U+FFFD.
// Tabs are kept: logcat indents stack frames with them, and adb separates
// columns with them.
func cleanLine(s string) string { return clean(s, false) }

// CleanLine is cleanLine for device text that reached lazyadb without going
// through this package, such as a known-devices file written by a build that
// did not clean it yet.
func CleanLine(s string) string { return cleanLine(s) }

// cleanOutput does the same for a whole block of output. It keeps the line
// breaks and turns each carriage return into one.
func cleanOutput(s string) string { return clean(s, true) }

func clean(s string, keepNewlines bool) string {
	// Almost every line is plain ASCII with nothing to replace. Return it
	// as it is, without copying.
	plain := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= utf8.RuneSelf || c == 0x7f || (c < 0x20 && !keptControl(c, keepNewlines)) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case r == '\r':
			// A carriage return would let text overwrite the start of its
			// row. In a block it ends the line, which also splits progress
			// output into lines; in a single line it is dropped, which
			// covers Windows line endings.
			if keepNewlines {
				b.WriteByte('\n')
			}
		case r < 0x20 && keptControl(byte(r), keepNewlines):
			b.WriteRune(r)
		case r < 0x20:
			b.WriteRune(0x2400 + r) // control pictures: ␀ … ␟
		case r == 0x7f:
			b.WriteRune(0x2421) // ␡
		case r >= 0x80 && r <= 0x9f:
			// C1 controls. U+009B is CSI and U+009D is OSC on terminals
			// that honour 8-bit controls.
			b.WriteRune(utf8.RuneError)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func keptControl(c byte, keepNewlines bool) bool {
	return c == '\t' || (keepNewlines && c == '\n')
}
