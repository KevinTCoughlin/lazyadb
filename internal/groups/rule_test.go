package groups

import (
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

func TestParseRule(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"manufacturer=samsung", "manufacturer=samsung"},
		{"  transport=USB   model=SM-A166U1 ", "transport=usb model=SM-A166U1"},
		{"model='Pixel 8*'", `model="Pixel 8*"`},
		{`model="Pixel 8 Pro"`, `model="Pixel 8 Pro"`},
		{`ro.product.name='a"b'`, `ro.product.name='a"b'`},
		{"ro.build.type=userdebug serialno=R5CT*", "ro.build.type=userdebug serialno=R5CT*"},
		{"ro.debuggable=*", "ro.debuggable=*"},
		{"ro.x=a=b", "ro.x=a=b"},
		{"transport=emulator", "transport=emulator"},
	} {
		rule, err := ParseRule(tc.in)
		if err != nil {
			t.Errorf("ParseRule(%q): %v", tc.in, err)
			continue
		}
		if got := rule.String(); got != tc.want {
			t.Errorf("ParseRule(%q).String() = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseRuleErrors(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", "empty rule"},
		{"   ", "empty rule"},
		{"samsung", `"samsung" is not KEY=VALUE`},
		{"modle=x", `unknown key "modle"`},
		{"sdk=35", `unknown key "sdk"`},
		{"model=", "missing value"},
		{"model= x", "missing value"},
		{"model=''", "empty value"},
		{"model='Pixel 8", "unterminated '"},
		{"model='a'b", "text straight after"},
		{`model=a"b`, "a quote inside a value"},
		{"transport=bluetooth", `transport "bluetooth": want usb, wifi, or emulator`},
		{"transport=us*", "not a pattern"},
		{"model=a model=b", "model appears twice"},
		{"model=a ro.product.model=b", "model appears twice"},
		{"'model'=x", "is not KEY=VALUE"},
		{"model='a\x01'", "control character"},
		{"model='a\u009b2J'", "control character"},
		{"model=a\u009d52;c;YQ==", "control character"},
		{"ro.bad/name=x", "unknown key"},
	} {
		_, err := ParseRule(tc.in)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseRule(%q) = %v, want an error containing %q", tc.in, err, tc.want)
		}
	}
}

func TestRuleMatch(t *testing.T) {
	samsung := map[string]string{
		"ro.product.manufacturer": "samsung",
		"ro.product.model":        "SM-A166U1",
		"ro.serialno":             "R5CT30XXXXX",
		"ro.build.type":           "user",
	}
	pixel := map[string]string{
		"ro.product.manufacturer": "Google",
		"ro.product.model":        "Pixel 8 Pro",
		"ro.serialno":             "3A2B1C",
		"ro.build.type":           "userdebug",
	}
	usb := adb.Device{Serial: "R5CT30XXXXX", State: "device"}
	wifi := adb.Device{Serial: "192.168.1.40:37155", State: "device"}
	mdns := adb.Device{Serial: "adb-3A2B1C-xYz._adb-tls-connect._tcp", State: "device"}
	emu := adb.Device{Serial: "emulator-5554", State: "device"}

	for _, tc := range []struct {
		rule  string
		d     adb.Device
		props map[string]string
		want  bool
	}{
		{"manufacturer=samsung", usb, samsung, true},
		{"manufacturer=SAMSUNG", usb, samsung, true},
		{"manufacturer=google", usb, samsung, false},
		{"model='Pixel 8*'", wifi, pixel, true},
		{"model='pixel 8*'", wifi, pixel, true},
		{"model=Pixel", wifi, pixel, false},
		{"transport=wifi", wifi, nil, true},
		{"transport=wifi", mdns, nil, true},
		{"transport=usb", usb, nil, true},
		{"transport=usb", wifi, nil, false},
		{"transport=emulator", emu, nil, true},
		{"transport=usb", emu, nil, false},
		{"transport=usb manufacturer=samsung", usb, samsung, true},
		{"transport=wifi manufacturer=samsung", usb, samsung, false},
		// Unknown properties never match.
		{"manufacturer=samsung", usb, nil, false},
		{"ro.missing=*", usb, samsung, false},
		{"ro.build.type=*", usb, samsung, true},
		{"serialno=3A2B1C", mdns, pixel, true},
	} {
		rule, err := ParseRule(tc.rule)
		if err != nil {
			t.Fatal(err)
		}
		if got := rule.Match(tc.d, tc.props); got != tc.want {
			t.Errorf("%q on %s = %v, want %v", tc.rule, tc.d.Serial, got, tc.want)
		}
	}
}

func TestRuleMatchUnicodeCase(t *testing.T) {
	for _, tc := range []struct {
		rule, model string
		want        bool
	}{
		{"model=ΟΣ", "ος", true},
		{"model=ΟΣ", "ος Pro", false},
		{"model=ΟΣ*", "ος Pro", true},
		{"model=ΟΣ*", "ο", false},
		{"model=K*", "K10", true},
	} {
		t.Run(tc.rule+"/"+tc.model, func(t *testing.T) {
			rule, err := ParseRule(tc.rule)
			if err != nil {
				t.Fatal(err)
			}
			props := map[string]string{"ro.product.model": tc.model}
			if got := rule.Match(adb.Device{}, props); got != tc.want {
				t.Errorf("%q on model %q = %v, want %v", tc.rule, tc.model, got, tc.want)
			}
		})
	}
}

func TestNeedsProps(t *testing.T) {
	for rule, want := range map[string]bool{
		"transport=usb":              false,
		"transport=usb model=x":      true,
		"ro.build.type=userdebug":    true,
		"transport=wifi serialno=ab": true,
	} {
		r, err := ParseRule(rule)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.NeedsProps(); got != want {
			t.Errorf("%q.NeedsProps() = %v, want %v", rule, got, want)
		}
	}
}
