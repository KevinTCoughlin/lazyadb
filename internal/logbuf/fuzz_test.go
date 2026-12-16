package logbuf

import (
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/fleet"
)

func FuzzParseQuery(f *testing.F) {
	for _, seed := range []string{
		"",
		"  crash  ",
		"pid:1234 timeout",
		"PID:12 pid:abc pkg: pkg:com.Example.App* hello   world",
		"pid:-1 pid:0 pid:99999999999999999999",
		"pkg:İstanbul",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, query string) {
		filter := ParseQuery(query)
		for _, pid := range filter.PIDs {
			if pid <= 0 {
				t.Fatalf("pid %d from %q", pid, query)
			}
		}
		for _, pkg := range filter.Pkgs {
			if pkg == "" || strings.ContainsFunc(pkg, func(r rune) bool { return r == ' ' || r == '\t' }) {
				t.Fatalf("pkg %q from %q", pkg, query)
			}
		}
		if len(filter.PIDs) == 0 && len(filter.Pkgs) == 0 {
			if filter.Text != strings.TrimSpace(query) {
				t.Fatalf("text %q for plain query %q", filter.Text, query)
			}
			return
		}
		// Every word is accounted for exactly once: a selector or text.
		words := len(strings.Fields(filter.Text))
		if got, want := len(filter.PIDs)+len(filter.Pkgs)+words, len(strings.Fields(query)); got != want {
			t.Fatalf("%q split into %d parts, want %d", query, got, want)
		}
	})
}

// FuzzBufferAppend drives the buffer with an arbitrary sequence of lines,
// mutes and clears, and checks the invariants the UI relies on after each
// step: the ring never exceeds its bound, a muted device never gains an
// entry, and an unfiltered view is the whole buffer.
func FuzzBufferAppend(f *testing.F) {
	f.Add(uint8(3), []byte("aE\x00x\x00a.\x00\tat Foo\x00bI\x00y\x00"))
	f.Add(uint8(1), []byte("aW\x00T\x00 at a\x00aW\x00T\x00Caused by: x\x00"))
	f.Fuzz(func(t *testing.T, max uint8, script []byte) {
		b := New(int(max%8) + 1)
		serials := []string{"a", "b", "c"}
		fields := strings.Split(string(script), "\x00")
		for i := 0; i+2 < len(fields); i += 3 {
			op := fields[i]
			if op == "" {
				continue
			}
			serial := serials[int(op[0])%len(serials)]
			switch {
			case op[0]%11 == 0:
				b.SetMuted(serial, !b.Muted(serial))
				continue
			case op[0]%13 == 0:
				b.Clear()
				continue
			}
			var level byte
			if len(op) > 1 {
				level = "VDIWEF?"[int(op[1])%7]
				if level == '?' {
					level = 0
				}
			}
			before := b.Len()
			muted := b.Muted(serial)
			b.Append(fleet.Line{Serial: serial, Level: level, Tag: fields[i+1], Text: fields[i+2]})

			if b.Len() > b.max {
				t.Fatalf("len %d over max %d", b.Len(), b.max)
			}
			if muted && b.Len() != before {
				t.Fatalf("muted %s changed len %d -> %d", serial, before, b.Len())
			}
			if got := len(b.View(Filter{})); got != b.Len() {
				t.Fatalf("unfiltered view has %d of %d entries", got, b.Len())
			}
			for _, e := range b.entries {
				if len(e.Frames) > maxFrames {
					t.Fatalf("an entry holds %d frames, over %d", len(e.Frames), maxFrames)
				}
			}
			for s, e := range b.last {
				found := false
				for _, held := range b.entries {
					found = found || held == e
				}
				if !found {
					t.Fatalf("last[%s] points at an evicted entry", s)
				}
			}
		}
	})
}
