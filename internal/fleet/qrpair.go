package fleet

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/kevintcoughlin/lazyadb/internal/adb"
)

// QR pairing inverts nothing about who runs the pairing server: the phone does,
// in both flows. The QR code only carries a service name and password from
// the host to the phone. Settings then starts its pairing server with that
// password and advertises _adb-tls-pairing._tcp under that name, and the host
// finds it in `adb mdns services` and runs `adb pair`, exactly as for a
// six-digit code. So the host needs no mDNS responder of its own.
const (
	qrNamePrefix  = "lazyadb-"
	qrNameLen     = 10
	qrPasswordLen = 12

	// The name is lower-case so it survives mDNS case folding, and neither
	// value may contain whitespace (parseMDNSServices splits on it) or ':'
	// (the adb server splits "host:pair:<password>:<host>" at the first
	// colon). Alphanumerics also need no escaping in a WIFI: payload.
	qrNameAlphabet     = "abcdefghijklmnopqrstuvwxyz0123456789"
	qrPasswordAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

// qrPollInterval is how often we re-query mDNS while waiting for the phone to
// scan the code and start advertising. A variable so tests can shorten it.
var qrPollInterval = time.Second

// QRPairing is one "pair with QR code" attempt: the service name the phone
// must advertise and the password it will accept.
type QRPairing struct {
	Name     string
	Password string
}

// NewQRPairing generates a fresh name and password from crypto/rand.
func NewQRPairing() (QRPairing, error) {
	suffix, err := randomString(qrNameAlphabet, qrNameLen)
	if err != nil {
		return QRPairing{}, err
	}
	password, err := randomString(qrPasswordAlphabet, qrPasswordLen)
	if err != nil {
		return QRPairing{}, err
	}
	return QRPairing{Name: qrNamePrefix + suffix, Password: password}, nil
}

// Payload is the string the QR code encodes, in the format Android's
// Settings QR scanner expects for wireless debugging.
func (p QRPairing) Payload() string {
	return "WIFI:T:ADB;S:" + p.Name + ";P:" + p.Password + ";;"
}

func randomString(alphabet string, n int) (string, error) {
	limit := big.NewInt(int64(len(alphabet)))
	var b strings.Builder
	b.Grow(n)
	for range n {
		i, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("generate pairing secret: %w", err)
		}
		b.WriteByte(alphabet[i.Int64()])
	}
	return b.String(), nil
}

// mdnsHint is appended to errors that most likely mean mDNS multicast is not
// reaching adb, which on a desktop is usually the host firewall.
const mdnsHint = "the host must receive mDNS (UDP 5353) from the phone's Wi-Fi; " +
	"on Fedora: sudo firewall-cmd --permanent --add-service=mdns && sudo firewall-cmd --reload"

// CheckMDNS verifies adb's mDNS backend is running before we ask the user to
// scan anything: without it the phone's advertisement can never be seen.
func (f *Fleet) CheckMDNS(ctx context.Context) error {
	if _, err := f.client.MDNSCheck(ctx); err != nil {
		return fmt.Errorf("%w; adb's mDNS discovery is not running, so QR pairing cannot see the phone", err)
	}
	return nil
}

// WaitForQRDevice polls mDNS until the phone that scanned p's code advertises
// its pairing service under p.Name, and returns that advertisement. It gives
// up after timeout or when ctx is cancelled.
//
// The timeout error distinguishes "adb sees nothing at all", which points at
// the firewall or network, from "adb sees other devices but not this one",
// which points at the phone not having scanned the code yet.
func (f *Fleet) WaitForQRDevice(ctx context.Context, p QRPairing, timeout time.Duration) (adb.MDNSService, error) {
	deadline := time.Now().Add(timeout)
	var sawAny bool
	var lastErr error
	for {
		services, err := f.client.MDNSServices(ctx)
		if err != nil {
			lastErr = err
		} else {
			if len(services) > 0 {
				sawAny = true
			}
			if svc, ok := matchQRService(services, p.Name); ok {
				return svc, nil
			}
		}

		if !time.Now().Before(deadline) {
			switch {
			case lastErr != nil && !sawAny:
				return adb.MDNSService{}, fmt.Errorf("no phone advertised %s within %s: %w", p.Name, timeout, lastErr)
			case !sawAny:
				return adb.MDNSService{}, fmt.Errorf("no phone advertised %s within %s, and adb saw no mDNS services at all: %s", p.Name, timeout, mdnsHint)
			}
			return adb.MDNSService{}, fmt.Errorf("no phone advertised %s within %s: scan the code from Wireless debugging → Pair device with QR code (Android 11+)", p.Name, timeout)
		}
		select {
		case <-ctx.Done():
			return adb.MDNSService{}, ctx.Err()
		case <-time.After(qrPollInterval):
		}
	}
}

// matchQRService finds the pairing advertisement for name. Only the pairing
// service counts: a stale connect service could never share our random name,
// but matching on type as well keeps that an invariant rather than luck.
func matchQRService(services []adb.MDNSService, name string) (adb.MDNSService, bool) {
	for _, s := range services {
		if s.Pairable() && s.Name == name {
			return s, true
		}
	}
	return adb.MDNSService{}, false
}

// PairQR runs a whole QR pairing: wait for the phone to advertise p.Name,
// then pair with p.Password and attach through the same path as code pairing,
// so the connect-port lookup and the device ID a caller remembers are the
// same either way.
func (f *Fleet) PairQR(ctx context.Context, p QRPairing, waitForScan, waitForConnect time.Duration) (PairResult, error) {
	if err := f.CheckMDNS(ctx); err != nil {
		return PairResult{}, err
	}
	svc, err := f.WaitForQRDevice(ctx, p, waitForScan)
	if err != nil {
		return PairResult{}, err
	}
	// The phone advertises under our random name, not its adb-<serial>-...
	// identity, so the device-ID match in resolveConnectAddr misses and its
	// same-host fallback is what finds the connect service. That fallback
	// returns the connect service's own device ID, which is the durable one.
	return f.PairAndConnect(ctx, svc.Addr, p.Password, waitForConnect)
}
