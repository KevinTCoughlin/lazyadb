package groups

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// A Rule picks devices by what they are rather than by serial. It is a list
// of terms, all of which must hold:
//
//	manufacturer=samsung transport=usb
//	model='Pixel 8*'
//	ro.build.type=userdebug
//
// A term is KEY=VALUE. KEY is transport (usb, wifi, or emulator, read from
// the serial), one of the aliases model, manufacturer, and serialno (for
// ro.product.model, ro.product.manufacturer, and ro.serialno), or any
// property name with a dot in it. VALUE compares without regard to case; a
// trailing * matches any rest, so * alone means "set". A value with spaces
// is quoted with ' or ", and there are no escapes inside the quotes.
type Rule struct {
	Terms []Term
}

// Term is one KEY=VALUE condition of a Rule.
type Term struct {
	// Key is "transport" or a property name, with aliases already expanded.
	Key string
	// Value is what to compare with, without the trailing * of a prefix.
	Value string
	// Prefix is set when the value ended in *.
	Prefix bool
}

// Transport values a rule can ask for.
const (
	TransportUSB      = "usb"
	TransportWiFi     = "wifi"
	TransportEmulator = "emulator"
)

const keyTransport = "transport"

// aliases are the rule keys that stand for a property.
var aliases = map[string]string{
	"model":        "ro.product.model",
	"manufacturer": "ro.product.manufacturer",
	"serialno":     "ro.serialno",
}

// aliasOf is the reverse of aliases, so a rule prints the way it was
// probably written.
var aliasOf = map[string]string{
	"ro.product.model":        "model",
	"ro.product.manufacturer": "manufacturer",
	"ro.serialno":             "serialno",
}

// ParseRule reads one rule. See Rule for the syntax.
func ParseRule(s string) (Rule, error) {
	var rule Rule
	seen := map[string]bool{}
	rest := s
	for {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			break
		}
		term, after, err := parseTerm(rest)
		if err != nil {
			return {}, err
		}
		if seen[term.Key] {
			return {}, fmt.Errorf("%s appears twice; a rule's terms must all hold, so list the alternatives as separate rules", displayKey(term.Key))
		}
		seen[term.Key] = true
		rule.Terms = append(rule.Terms, term)
		rest = after
	}
	if len(rule.Terms) == 0 {
		return {}, errors.New("empty rule")
	}
	return rule, nil
}

// parseTerm reads the KEY=VALUE at the start of s and returns what follows.
func parseTerm(s string) (Term, string, error) {
	end := strings.IndexAny(s, " \t")
	if end < 0 {
		end = len(s)
	}
	eq := strings.IndexByte(s[:end], '=')
	if q := strings.IndexAny(s[:end], `'"`); q >= 0 && (eq < 0 || q < eq) {
		// A quote before any = is a quoted key, or a value with no key.
		eq = -1
	}
	if eq < 0 {
		return {}, "", fmt.Errorf("%q is not KEY=VALUE", firstWord(s))
	}
	key := s[:eq]
	var term Term
	switch {
	case key == keyTransport:
		term.Key = key
	case aliases[key] != "":
		term.Key = aliases[key]
	case strings.Contains(key, ".") && adb.LegalPropertyName(key):
		term.Key = key
	default:
		return {}, "", fmt.Errorf("unknown key %q: use transport, model, manufacturer, serialno, or a property name such as ro.build.type", key)
	}

	value, rest, err := parseValue(s[eq+1:])
	if err != nil {
		return {}, "", fmt.Errorf("%s: %w", key, err)
	}
	if strings.HasSuffix(value, "*") {
		term.Prefix = true
		value = strings.TrimSuffix(value, "*")
	}
	term.Value = value
	if term.Key == keyTransport {
		if term.Prefix {
			return {}, "", errors.New("transport takes usb, wifi, or emulator, not a pattern")
		}
		switch strings.ToLower(value) {
		case TransportUSB, TransportWiFi, TransportEmulator:
			term.Value = strings.ToLower(value)
		default:
			return {}, "", fmt.Errorf("transport %q: want usb, wifi, or emulator", value)
		}
	}
	return term, rest, nil
}

// parseValue reads a bare or quoted value at the start of s.
func parseValue(s string) (value, rest string, err error) {
	if s == "" || s[0] == ' ' || s[0] == '\t' {
		return "", "", errors.New("missing value (quote it if it has spaces)")
	}
	if q := s[0]; q == '\'' || q == '"' {
		end := strings.IndexByte(s[1:], q)
		if end < 0 {
			return "", "", fmt.Errorf("unterminated %c", q)
		}
		value, rest = s[1:1+end], s[2+end:]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			return "", "", fmt.Errorf("text straight after the closing %c", q)
		}
		if value == "" {
			return "", "", errors.New("empty value")
		}
	} else {
		end := strings.IndexAny(s, " \t")
		if end < 0 {
			end = len(s)
		}
		value, rest = s[:end], s[end:]
		if strings.ContainsAny(value, `'"`) {
			return "", "", errors.New("a quote inside a value: quote the whole value instead")
		}
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", "", errors.New("control character in value")
		}
	}
	return value, rest, nil
}

func firstWord(s string) string {
	if end := strings.IndexAny(s, " \t"); end >= 0 {
		return s[:end]
	}
	return s
}

func displayKey(key string) string {
	if alias, ok := aliasOf[key]; ok {
		return alias
	}
	return key
}

// String writes the rule back in the syntax ParseRule reads.
func (r Rule) String() string {
	parts := make([]string, len(r.Terms))
	for i, t := range r.Terms {
		parts[i] = t.String()
	}
	return strings.Join(parts, " ")
}

// String writes the term back in the syntax ParseRule reads.
func (t Term) String() string {
	value := t.Value
	if t.Prefix {
		value += "*"
	}
	if value == "" || strings.ContainsAny(value, " \t'\"") {
		// ParseRule never yields a value with both kinds of quote.
		if strings.Contains(value, `"`) {
			value = "'" + value + "'"
		} else {
			value = `"` + value + `"`
		}
	}
	return displayKey(t.Key) + "=" + value
}

// NeedsProps reports whether matching the rule reads device properties.
func (r Rule) NeedsProps() bool {
	for _, t := range r.Terms {
		if t.Key != keyTransport {
			return true
		}
	}
	return false
}

// Match reports whether d, with properties props (nil when they could not
// be read), satisfies every term. A property term never matches a device
// whose properties are unknown.
func (r Rule) Match(d adb.Device, props map[string]string) bool {
	for _, t := range r.Terms {
		var got string
		if t.Key == keyTransport {
			got = Transport(d.Serial)
		} else {
			value, ok := props[t.Key]
			if !ok {
				return false
			}
			got = value
		}
		if !t.matches(got) {
			return false
		}
	}
	return true
}

func (t Term) matches(got string) bool {
	if !t.Prefix {
		return strings.EqualFold(got, t.Value)
	}
	// Case-equivalent runes can take different numbers of bytes, so
	// compare a prefix of the same rune count, not the same byte length.
	end := 0
	for range t.Value {
		if end == len(got) {
			return false
		}
		_, size := utf8.DecodeRuneInString(got[end:])
		end += size
	}
	return strings.EqualFold(got[:end], t.Value)
}

// Transport is how a device is attached, read from its adb serial:
// emulator-NNNN is an emulator, host:port or an mDNS service name is wifi,
// and anything else is usb. An emulator attached with adb connect counts as
// wifi.
func Transport(serial string) string {
	switch {
	case strings.HasPrefix(serial, "emulator-"):
		return TransportEmulator
	case Wireless(serial):
		return TransportWiFi
	default:
		return TransportUSB
	}
}

// Wireless reports whether serial is a network address (host:port) or an
// adb mDNS service name, the kinds of serial that change when the device
// reconnects.
func Wireless(serial string) bool {
	return strings.Contains(serial, ":") || strings.Contains(serial, "._adb")
}
