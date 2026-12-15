package known

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// A store written before lazyadb cleaned adb's output holds device text
// exactly as adb printed it. The pairing panel draws every field, so Load
// cleans them as the adb package cleans fresh output.
func TestLoadCleansDeviceTextFromOlderBuilds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	raw := `[{"device_id":"ID\u001b[2J","addr":"10.0.0.9:5555\u0007","label":"Evil\u001b]52;c;cGF3bmVk\u0007 \u009b31m tablet"}]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := store.List()
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	d := got[0]
	if d.DeviceID != "ID␛[2J" || d.Addr != "10.0.0.9:5555␇" || d.Label != "Evil␛]52;c;cGF3bmVk␇ �31m tablet" {
		t.Errorf("loaded %+q", d)
	}

	// Clean text is left exactly as it was.
	clean := Device{DeviceID: "DEV1", Addr: "10.0.0.5:42137", Label: "Pixel 9 测试 📱"}
	if err := store.Remember(clean); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range reloaded.List() {
		if d.DeviceID == "DEV1" && (d.Addr != clean.Addr || d.Label != clean.Label) {
			t.Errorf("clean device changed on reload: %+q", d)
		}
	}
}

func FuzzLoadIsDrawable(f *testing.F) {
	f.Add([]byte(`[{"device_id":"A","addr":"10.0.0.1:1","label":"Pixel"}]`))
	f.Add([]byte(`[{"device_id":"\u001b]0;x\u0007","label":"\u009b2J"},{"device_id":""}]`))
	f.Add([]byte("[{\"device_id\":\"\xff\xfe\",\"addr\":\"\\r\\n\"}]"))
	f.Add([]byte(`{"not":"a list"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		path := filepath.Join(t.TempDir(), "known.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		store, _ := Load(path)
		for _, d := range store.List() {
			if d.DeviceID == "" {
				t.Errorf("device without an id loaded: %+q", d)
			}
			for _, s := range []string{d.DeviceID, d.Addr, d.Label} {
				if !utf8.ValidString(s) {
					t.Fatalf("invalid UTF-8 loaded: %q", s)
				}
				for _, r := range s {
					if r == '\t' {
						continue
					}
					if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
						t.Fatalf("control %U loaded from %q", r, raw)
					}
				}
			}
		}
		// Whatever loaded must survive a save and a reload unchanged.
		if err := store.save(); err != nil {
			t.Fatal(err)
		}
		again, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := json.Marshal(store.List())
		b, _ := json.Marshal(again.List())
		if string(a) != string(b) {
			t.Errorf("reload changed the store:\n%s\n%s", a, b)
		}
	})
}
