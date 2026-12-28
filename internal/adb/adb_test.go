package adb

import "testing"

func TestParseDevices(t *testing.T) {
	out := `List of devices attached
* daemon started successfully
R5CT30XXXXX            device product:b0q usb:1 model:SM_S908B device:b0q transport_id:3
192.168.1.40:5555      device product:redfin model:Pixel_5 device:redfin transport_id:7
emulator-5554          offline
ZY22XXXXXX             unauthorized
`

	devices := parseDevices(out)
	if len(devices) != 4 {
		t.Fatalf("got %d devices, want 4: %+v", len(devices), devices)
	}

	first := devices[0]
	if first.Serial != "R5CT30XXXXX" || first.State != "device" {
		t.Errorf("first device = %+v", first)
	}
	if first.Model != "SM_S908B" || first.TransportID != "3" {
		t.Errorf("first device metadata = %+v", first)
	}
	if got, want := first.Label(), "SM S908B"; got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}

	wireless := devices[1]
	if wireless.Serial != "192.168.1.40:5555" {
		t.Errorf("wireless serial = %q", wireless.Serial)
	}
	if !wireless.Online() {
		t.Error("wireless device should be online")
	}

	if devices[2].Online() || devices[3].Online() {
		t.Error("offline and unauthorized devices must not report Online")
	}
	if got, want := devices[3].Label(), "ZY22XXXXXX"; got != want {
		t.Errorf("Label() with no model = %q, want %q", got, want)
	}
}

func TestParseDevicesEmpty(t *testing.T) {
	if devices := parseDevices("List of devices attached\n\n"); len(devices) != 0 {
		t.Errorf("got %+v, want no devices", devices)
	}
}

// On Linux without udev rules adb reports a multi-word state followed by a
// help text, all before the usual key:value fields.
func TestParseDevicesNoPermissions(t *testing.T) {
	out := "List of devices attached\n" +
		"0123456789ABCDEF       no permissions (missing udev rules? user is in the plugdev group); see [http://developer.android.com/tools/device.html] usb:3-1 transport_id:2\n" +
		"R5CT30XXXXX            device usb:1 model:SM_S908B transport_id:3\n"

	devices := parseDevices(out)
	if len(devices) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(devices), devices)
	}
	d := devices[0]
	if d.Serial != "0123456789ABCDEF" || d.State != "no permissions" {
		t.Errorf("device = %+v, want state %q", d, "no permissions")
	}
	if d.TransportID != "2" {
		t.Errorf("transport_id = %q, want 2", d.TransportID)
	}
	if d.Online() {
		t.Error("a device without permissions must not report Online")
	}
	if devices[1].Model != "SM_S908B" {
		t.Errorf("next device = %+v", devices[1])
	}
}

// When a phone's mDNS name is already taken on the network (often by its own
// stale record) the responder renames it "NAME (2)", and adb uses that name,
// space included, as the serial.
func TestParseDevicesRenamedMDNSSerial(t *testing.T) {
	devices := parseDevices("List of devices attached\n" +
		"adb-39121FDJG004TC-vWgJpq (2)._adb-tls-connect._tcp device product:husky model:Pixel_8_Pro device:husky transport_id:4\n" +
		"adb-R5CT30ABCDE-ZxQ1mn (13)._adb-tls-connect._tcp offline transport_id:5\n")
	if len(devices) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(devices), devices)
	}
	d := devices[0]
	if want := "adb-39121FDJG004TC-vWgJpq (2)._adb-tls-connect._tcp"; d.Serial != want {
		t.Errorf("Serial = %q, want %q", d.Serial, want)
	}
	if !d.Online() || d.Model != "Pixel_8_Pro" || d.TransportID != "4" {
		t.Errorf("device = %+v, want it online with its model and transport", d)
	}
	if d := devices[1]; d.Serial != "adb-R5CT30ABCDE-ZxQ1mn (13)._adb-tls-connect._tcp" || d.State != "offline" {
		t.Errorf("device = %+v, want it offline under its full serial", d)
	}
}
