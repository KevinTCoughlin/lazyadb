package fleet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// fastQRPoll shortens the mDNS poll for the duration of a test.
func fastQRPoll(t *testing.T) {
	t.Helper()
	old := qrPollInterval
	qrPollInterval = 20 * time.Millisecond
	t.Cleanup(func() { qrPollInterval = old })
}

func TestNewQRPairingFormat(t *testing.T) {
	name := regexp.MustCompile(`^lazyadb-[a-z0-9]{10}$`)
	password := regexp.MustCompile(`^[A-Za-z0-9]{12}$`)
	seen := map[string]bool{}
	for range 200 {
		p, err := NewQRPairing()
		if err != nil {
			t.Fatal(err)
		}
		if !name.MatchString(p.Name) {
			t.Errorf("Name = %q, want lazyadb- and 10 of [a-z0-9]", p.Name)
		}
		// No ':' (adb splits host:pair:<password>:<host> at the first one)
		// and no whitespace (parseMDNSServices splits on it).
		if !password.MatchString(p.Password) {
			t.Errorf("Password = %q, want 12 of [A-Za-z0-9]", p.Password)
		}
		if seen[p.Name] || seen[p.Password] {
			t.Errorf("repeated secret %+v", p)
		}
		seen[p.Name], seen[p.Password] = true, true
	}
}

func TestQRPairingPayload(t *testing.T) {
	p := QRPairing{Name: "lazyadb-abc123def4", Password: "Xy7Qp2Lm9Rt4"}
	if got, want := p.Payload(), "WIFI:T:ADB;S:lazyadb-abc123def4;P:Xy7Qp2Lm9Rt4;;"; got != want {
		t.Errorf("Payload() = %q, want %q", got, want)
	}
}

// qrScript plays a phone that scans the code on the third mDNS poll. Before
// that, another device is already sitting in pairing mode, which must not be
// mistaken for ours. After the pair, the phone advertises its connect service
// under its real adb-<serial> identity, not the name we gave it.
const qrScript = `
case "$1 $2" in
  "mdns check") echo "mdns daemon version [adb discovery 0.0.0]" ;;
  "mdns services")
    n=$(cat "$STATE.n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$STATE.n"
    echo "List of discovered mdns services"
    echo "adb-OTHER-zzz	_adb-tls-pairing._tcp	192.168.1.77:40001"
    if [ -f "$STATE" ]; then
      echo "adb-DEV123-aaa	_adb-tls-connect._tcp	192.168.1.40:42137"
    elif [ $n -ge 3 ]; then
      echo "lazyadb-abc123def4	_adb-tls-pairing._tcp	192.168.1.40:37113"
    fi
    ;;
  pair*)
    echo "$2 $3" > "$STATE.pairargs"
    if [ "$2" = "192.168.1.40:37113" ] && [ "$3" = "Xy7Qp2Lm9Rt4" ]; then
      touch "$STATE"
      echo "Successfully paired to 192.168.1.40:37113 [guid=adb-DEV123]"
    else
      echo "Failed: wrong password"
    fi
    ;;
  connect*) echo "connected to $2" ;;
esac
`

var testQR = QRPairing{Name: "lazyadb-abc123def4", Password: "Xy7Qp2Lm9Rt4"}

func TestPairQRWaitsForTheScannedName(t *testing.T) {
	fastQRPoll(t)
	bin := fakePairADB(t, qrScript)
	f := New(adb.New(bin), 8)

	result, err := f.PairQR(context.Background(), testQR, 3*time.Second, 3*time.Second)
	if err != nil {
		t.Fatalf("PairQR() error = %v (output %q)", err, result.Output)
	}
	if !result.Connected {
		t.Error("Connected = false")
	}
	if got, want := result.PairAddr, "192.168.1.40:37113"; got != want {
		t.Errorf("PairAddr = %q, want %q (paired with the wrong device?)", got, want)
	}
	if got, want := result.ConnectAddr, "192.168.1.40:42137"; got != want {
		t.Errorf("ConnectAddr = %q, want %q", got, want)
	}
	// The ID remembered for reconnects is the phone's own, not the random
	// suffix it advertised for pairing, which dies with this attempt.
	if got, want := result.DeviceID, "DEV123"; got != want {
		t.Errorf("DeviceID = %q, want %q", got, want)
	}
	args, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "paired.pairargs"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(args)), "192.168.1.40:37113 Xy7Qp2Lm9Rt4"; got != want {
		t.Errorf("adb pair args = %q, want %q", got, want)
	}
}

func TestMatchQRServiceNeedsNameAndPairingType(t *testing.T) {
	services := []adb.MDNSService{
		{Name: "adb-OTHER-zzz", Type: adb.ServicePairing, Addr: "10.0.0.2:1"},
		{Name: "lazyadb-abc123def4", Type: adb.ServiceConnect, Addr: "10.0.0.3:1"},
	}
	if svc, ok := matchQRService(services, testQR.Name); ok {
		t.Errorf("matched %+v, want no match", svc)
	}
	services = append(services, adb.MDNSService{Name: "lazyadb-abc123def4", Type: adb.ServicePairing, Addr: "10.0.0.4:1"})
	if svc, ok := matchQRService(services, testQR.Name); !ok || svc.Addr != "10.0.0.4:1" {
		t.Errorf("matchQRService() = %+v, %v; want the pairing row", svc, ok)
	}
}

func TestWaitForQRDeviceTimeoutExplainsEmptyMDNS(t *testing.T) {
	fastQRPoll(t)
	script := `
case "$1 $2" in
  "mdns services") echo "List of discovered mdns services" ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	_, err := f.WaitForQRDevice(context.Background(), testQR, 100*time.Millisecond)
	if err == nil {
		t.Fatal("expected a timeout")
	}
	for _, want := range []string{testQR.Name, "no mDNS services at all", "firewall-cmd"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestWaitForQRDeviceTimeoutWithOtherDevices(t *testing.T) {
	fastQRPoll(t)
	script := `
case "$1 $2" in
  "mdns services")
    echo "List of discovered mdns services"
    echo "adb-OTHER-zzz	_adb-tls-connect._tcp	192.168.1.77:40001"
    ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	_, err := f.WaitForQRDevice(context.Background(), testQR, 100*time.Millisecond)
	if err == nil {
		t.Fatal("expected a timeout")
	}
	// mDNS demonstrably works here, so blaming the firewall would mislead.
	if strings.Contains(err.Error(), "firewall") {
		t.Errorf("error %q blames the firewall although mDNS works", err)
	}
	if !strings.Contains(err.Error(), "Pair device with QR code") {
		t.Errorf("error %q should say how to scan", err)
	}
}

func TestPairQRStopsWhenMDNSIsUnavailable(t *testing.T) {
	script := `
case "$1 $2" in
  "mdns check") echo "ERROR: mdns daemon unavailable"; exit 1 ;;
  pair*) touch "$STATE" ;;
esac
`
	bin := fakePairADB(t, script)
	f := New(adb.New(bin), 8)

	_, err := f.PairQR(context.Background(), testQR, time.Minute, time.Second)
	if err == nil {
		t.Fatal("expected an error when adb's mDNS backend is down")
	}
	if !strings.Contains(err.Error(), "mdns") {
		t.Errorf("error %q should name the mDNS check", err)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(bin), "paired")); statErr == nil {
		t.Error("adb pair ran although discovery is down")
	}
}

func TestWaitForQRDeviceCancel(t *testing.T) {
	fastQRPoll(t)
	script := `
case "$1 $2" in
  "mdns services") echo "List of discovered mdns services" ;;
esac
`
	f := New(adb.New(fakePairADB(t, script)), 8)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := f.WaitForQRDevice(ctx, testQR, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("cancel took %s", elapsed)
	}
}
