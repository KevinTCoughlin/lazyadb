package fleet

import (
	"context"
	"strings"
	"testing"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
	"github.com/kevintcoughlin/lazyadb/internal/known"
)

// reconnectScript models a device whose connect port has moved since it was
// last saved — the normal case after a reboot or a network change.
const reconnectScript = `
case "$1" in
  devices)
    echo "List of devices attached"
    ;;
  mdns)
    echo "List of discovered mdns services"
    echo "adb-DEV1-aaa	_adb-tls-connect._tcp	10.0.0.5:51999"
    ;;
  connect)
    case "$2" in
      10.0.0.5:51999) echo "connected to $2" ;;
      *) echo "failed to connect to $2" ;;
    esac
    ;;
esac
`

// The saved address is a hint, not an identity. Reconnecting must follow the
// device ID to its current port rather than retrying the stale one.
func TestReconnectFollowsDeviceIDToItsNewPort(t *testing.T) {
	f := New(adb.New(fakePairADB(t, reconnectScript)), 8)

	results := f.Reconnect(context.Background(), []known.Device{
		{DeviceID: "DEV1", Addr: "10.0.0.5:42137", Label: "Pixel 5"},
	})

	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	r := results[0]
	if !r.Connected {
		t.Fatalf("Connected = false, err = %v", r.Err)
	}
	if r.Addr != "10.0.0.5:51999" {
		t.Errorf("Addr = %q, want the rediscovered port", r.Addr)
	}
	if !r.Rediscovered {
		t.Error("Rediscovered = false; the stored address was stale and should be flagged")
	}
}

// With no mDNS (corporate wifi, another VLAN) the stored address is all we
// have, and it must still be tried.
func TestReconnectFallsBackToStoredAddress(t *testing.T) {
	script := `
case "$1" in
  devices) echo "List of devices attached" ;;
  mdns) echo "List of discovered mdns services" ;;
  connect) echo "connected to $2" ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	results := f.Reconnect(context.Background(), []known.Device{
		{DeviceID: "DEV1", Addr: "10.0.0.5:42137"},
	})
	if !results[0].Connected {
		t.Fatalf("Connected = false, err = %v", results[0].Err)
	}
	if results[0].Addr != "10.0.0.5:42137" {
		t.Errorf("Addr = %q, want the stored address", results[0].Addr)
	}
	if results[0].Rediscovered {
		t.Error("Rediscovered = true, but mDNS returned nothing")
	}
}

// An absent phone must not hold up or fail the rest of the fleet.
func TestReconnectIsolatesFailures(t *testing.T) {
	script := `
case "$1" in
  devices) echo "List of devices attached" ;;
  mdns) echo "List of discovered mdns services" ;;
  connect)
    case "$2" in
      10.0.0.5:1) echo "connected to $2" ;;
      *) echo "failed to connect to $2"; exit 1 ;;
    esac ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	results := f.Reconnect(context.Background(), []known.Device{
		{DeviceID: "DEV1", Addr: "10.0.0.5:1"},
		{DeviceID: "DEV2", Addr: "10.0.0.9:2"},
	})
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if !results[0].Connected {
		t.Errorf("healthy device failed: %v", results[0].Err)
	}
	if results[1].Connected || results[1].Err == nil {
		t.Errorf("absent device should report an error, got %+v", results[1])
	}
	// Order must match the input so the caller can line results up.
	if results[0].Device.DeviceID != "DEV1" || results[1].Device.DeviceID != "DEV2" {
		t.Error("results are not in input order")
	}
}

// Reconnecting to something already attached should be a no-op, not a
// redundant adb call.
func TestReconnectSkipsAlreadyAttached(t *testing.T) {
	script := `
case "$1" in
  devices)
    echo "List of devices attached"
    echo "10.0.0.5:42137     device product:redfin model:Pixel_5 device:redfin transport_id:2"
    ;;
  mdns) echo "List of discovered mdns services" ;;
  connect) echo "failed to connect to $2"; exit 1 ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	results := f.Reconnect(context.Background(), []known.Device{
		{DeviceID: "DEV1", Addr: "10.0.0.5:42137"},
	})
	if !results[0].Connected {
		t.Errorf("already-attached device reported as disconnected: %v", results[0].Err)
	}
}

func TestReconnectWithNoAddressAtAll(t *testing.T) {
	script := `
case "$1" in
  devices) echo "List of devices attached" ;;
  mdns) echo "List of discovered mdns services" ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	results := f.Reconnect(context.Background(), []known.Device{{DeviceID: "DEV1"}})
	if results[0].Connected {
		t.Error("connected with no address?")
	}
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "no address") {
		t.Errorf("Err = %v, want a no-address error", results[0].Err)
	}
}

func TestReconnectEmpty(t *testing.T) {
	f := New(adb.New(fakePairADB(t, reconnectScript)), 8)
	if got := f.Reconnect(context.Background(), nil); got != nil {
		t.Errorf("Reconnect(nil) = %+v, want nil", got)
	}
}

// ConnectStored is for a device the caller knows isn't advertising, so it
// must use the saved address as-is and never follow mDNS elsewhere.
func TestConnectStoredUsesSavedAddress(t *testing.T) {
	f := New(adb.New(fakePairADB(t, reconnectScript)), 8)

	// reconnectScript advertises DEV1 on :51999 and refuses anything else,
	// so connecting to the saved :42137 must fail rather than silently
	// following mDNS.
	r := f.ConnectStored(context.Background(), {DeviceID: "DEV1", Addr: "10.0.0.5:42137"})
	if r.Connected || r.Err == nil {
		t.Fatalf("expected the stale saved address to fail, got %+v", r)
	}
	if r.Addr != "10.0.0.5:42137" || r.Rediscovered {
		t.Errorf("Addr = %q, Rediscovered = %v; want the saved address, not rediscovered", r.Addr, r.Rediscovered)
	}

	r = f.ConnectStored(context.Background(), {DeviceID: "DEV1", Addr: "10.0.0.5:51999"})
	if !r.Connected {
		t.Fatalf("Connected = false, err = %v", r.Err)
	}
}

// adb attaches phones it has paired with by itself, under their mDNS name.
// `adb connect host:port` on top of that makes a second transport to the
// same phone, which then showed up twice, logging every line twice.
func TestReconnectSkipsDeviceAttachedUnderItsMDNSName(t *testing.T) {
	script := `
case "$1" in
  devices)
    echo "List of devices attached"
    echo "adb-DEV1-aaa._adb-tls-connect._tcp device model:Pixel_5"
    echo "adb-DEV2-bbb._adb-tls-connect._tcp offline"
    ;;
  mdns)
    echo "List of discovered mdns services"
    echo "adb-DEV1-aaa	_adb-tls-connect._tcp	10.0.0.5:51999"
    ;;
  connect)
    case "$2" in
      10.0.0.5:*) echo "failed to connect to $2: a second transport" ;;
      *) echo "connected to $2" ;;
    esac ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)
	results := f.Reconnect(context.Background(), []known.Device{
		{DeviceID: "DEV1", Addr: "10.0.0.5:42137"},
		{DeviceID: "DEV2", Addr: "10.0.0.6:42137"},
	})
	if r := results[0]; !r.Connected || r.Addr != "10.0.0.5:51999" {
		t.Errorf("attached device = %+v, want it left as it is, at its current address", r)
	}
	// One adb lists as offline still needs the connect.
	if r := results[1]; !r.Connected {
		t.Errorf("offline device was not reconnected: %v", r.Err)
	}
	// The pairing panel's connect to a saved address is the same path.
	if r := f.ConnectStored(context.Background(), known.Device{DeviceID: "DEV1", Addr: "10.0.0.5:42137"}); !r.Connected {
		t.Errorf("ConnectStored connected again: %v", r.Err)
	}
}
