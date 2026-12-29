package adb

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// mDNS service types adb advertises. A device in "pair with code" mode
// advertises the pairing service; once paired and reachable it advertises the
// connect service. The two live on different ports, which is the whole
// awkwardness of wireless debugging by hand: you pair against one and then
// have to go find the other.
const (
	ServicePairing = "_adb-tls-pairing._tcp"
	ServiceConnect = "_adb-tls-connect._tcp"
	ServiceLegacy  = "_adb._tcp"
)

// MDNSService is one row of `adb mdns services`.
type MDNSService struct {
	Name string // e.g. adb-39121FDJG004TC-vWgJpq
	Type string
	Addr string // host:port
}

// Pairable reports whether this service is a device waiting for a pairing code.
func (s MDNSService) Pairable() bool { return s.Type == ServicePairing }

// Connectable reports whether this service is a paired device ready to connect.
func (s MDNSService) Connectable() bool {
	return s.Type == ServiceConnect || s.Type == ServiceLegacy
}

// DeviceID is the stable middle part of an adb mDNS name — the same device
// advertises its pairing and connect services under the same ID, which is how
// we match one to the other after a successful pair.
func (s MDNSService) DeviceID() string {
	parts := strings.Split(s.Name, "-")
	if len(parts) >= 3 && parts[0] == "adb" {
		return strings.Join(parts[1:len(parts)-1], "-")
	}
	if len(parts) >= 2 {
		return parts[1]
	}
	return s.Name
}

// MDNSServices lists devices adb has discovered on the local network.
func (c *Client) MDNSServices(ctx context.Context) ([]MDNSService, error) {
	out, err := c.output(ctx, "mdns", "services")
	if err != nil {
		return nil, fmt.Errorf("adb mdns services: %w", err)
	}
	return parseMDNSServices(out), nil
}

// MDNSCheck asks the adb server whether its mDNS discovery backend is
// running, returning the version line it reports. Every wireless flow depends
// on it, and a disabled backend otherwise looks exactly like "no devices".
func (c *Client) MDNSCheck(ctx context.Context) (string, error) {
	out, err := c.output(ctx, "mdns", "check")
	if err != nil {
		return "", fmt.Errorf("adb mdns check: %w", err)
	}
	return parseMDNSCheck(out)
}

// parseMDNSCheck accepts "mdns daemon version [...]" and treats anything that
// reads as a failure as one, since some adb builds report an unavailable
// backend on stdout with a zero exit status.
func parseMDNSCheck(out string) (string, error) {
	out = strings.TrimSpace(out)
	lower := strings.ToLower(out)
	if out == "" || strings.Contains(lower, "unavailable") || strings.Contains(lower, "error") || strings.Contains(lower, "disabled") {
		if out == "" {
			out = "no output"
		}
		return "", fmt.Errorf("adb mdns check: %s", lastLine(out))
	}
	return lastLine(out), nil
}

// renamedInstance is what mDNS adds, after a space, to an instance name that
// is already taken on the network: "adb-SERIAL-xyz (2)". A phone that
// rejoins before its old record has expired clashes with itself.
var renamedInstance = regexp.MustCompile(`^\(\d+\)$`)

func parseMDNSServices(out string) []MDNSService {
	var services []MDNSService
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of discovered") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if name := fields[0] + " " + fields[1]; len(fields) > 3 && renamedInstance.MatchString(fields[1]) && strings.HasPrefix(line, name) {
			fields = append([]string{name}, fields[2:]...)
		}
		// Some adb releases print the type as a full DNS name, with the dot
		// that ends one: "_adb-tls-connect._tcp.".
		svc := MDNSService{Name: fields[0], Type: fields[1], Addr: fields[2]}
		if kind := strings.TrimSuffix(svc.Type, "."); kind != "" {
			svc.Type = kind
		}
		if svc.Addr == "" || !strings.Contains(svc.Addr, ":") {
			continue
		}
		services = append(services, svc)
	}
	return services
}

// Pair completes the pairing handshake with a device in pairing mode. addr is
// the host:port shown on the device (or discovered via mDNS) and code is the
// six-digit pairing code it displays.
func (c *Client) Pair(ctx context.Context, addr, code string) (string, error) {
	out, err := c.reasonOutput(ctx, "pair", addr, code)
	output := strings.TrimSpace(out)
	if err != nil {
		if reason := nonDaemonFailedLine(output); reason != "" {
			return output, fmt.Errorf("%s", reason)
		}
		return output, err
	}
	// adb pair exits 0 even when the code is wrong, so the output is the only
	// signal that actually distinguishes success from failure.
	if !paired(output) {
		reason := nonDaemonFailedLine(output)
		if reason == "" {
			reason = "pairing failed"
		}
		return output, fmt.Errorf("%s", reason)
	}
	return output, nil
}

// paired reports whether adb pair's output says the device was paired: a
// line that starts "Successfully paired", and none that starts "Failed:".
// Looking for the words anywhere took adb's own "Failed: Successfully paired
// but server returned unknown response=..." for a success.
func paired(output string) bool {
	ok := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Failed:") {
			return false
		}
		if strings.HasPrefix(line, "Successfully paired") {
			ok = true
		}
	}
	return ok
}

// failedLine is the line of output that gives adb's reason: the first that
// starts "Failed:" or "failed to", else the last non-daemon-startup line, or
// else the last line.
func failedLine(output string) string {
	if reason := nonDaemonFailedLine(output); reason != "" {
		return reason
	}
	return lastLine(output)
}

// nonDaemonFailedLine finds the failure reason in output, ignoring adb's
// benign daemon startup lines so Pair and Connect fall back to stderr (or a
// generic failure) instead of reporting "* daemon started successfully".
func nonDaemonFailedLine(output string) string {
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Failed:") || strings.HasPrefix(line, "failed to") {
			return line
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !isDaemonStartLine(line) {
			return line
		}
	}
	return ""
}

func isDaemonStartLine(line string) bool {
	return strings.HasPrefix(line, "* daemon not running") || strings.HasPrefix(line, "* daemon started successfully")
}

// Connect attaches to a paired device at host:port.
func (c *Client) Connect(ctx context.Context, addr string) (string, error) {
	out, err := c.reasonOutput(ctx, "connect", addr)
	output := strings.TrimSpace(out)
	if err != nil {
		if reason := nonDaemonFailedLine(output); reason != "" {
			return output, fmt.Errorf("%s", reason)
		}
		return output, err
	}
	// Same story as pair: `adb connect` exits 0 whatever happened, and says
	// what did on stdout.
	if !connected(output) {
		reason := nonDaemonFailedLine(output)
		if reason == "" {
			if output == "" {
				reason = "adb connect printed nothing"
			} else {
				reason = "adb connect failed"
			}
		}
		return output, fmt.Errorf("%s", reason)
	}
	return output, nil
}

// connected reports whether adb connect's output says the device is
// attached: "connected to ADDR" or "already connected to ADDR", the only two
// things adb prints for one that is. Everything else is a reason it is not,
// and adb has several: "failed to connect to ...", "cannot connect to ...",
// "failed to authenticate to ADDR" from a device that has not accepted this
// computer's key, "empty address", "bad port number ...". Looking for the
// failures by name let the ones not on the list through as connected.
func connected(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "connected to ") || strings.HasPrefix(line, "already connected to ") {
			return true
		}
	}
	return false
}

// Disconnect detaches a wireless device.
func (c *Client) Disconnect(ctx context.Context, addr string) error {
	_, err := c.output(ctx, "disconnect", addr)
	return err
}
