package netapi

import (
	"context"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/grandcat/zeroconf"
)

// ServiceType is the mDNS/Bonjour type advertised by obey-voice serve.
// Clients browse for _obey-voice._tcp.local.
const ServiceType = "_obey-voice._tcp"

// HostServiceType is what obey-voice host advertises. It is not serve, and a
// client looking for one must not be shown the other.
const HostServiceType = "_obey-voice-host._tcp"

// Discovery advertises the serve endpoint on the local network via mDNS.
// It never carries the bearer token or pairing code — only the port and a
// cert fingerprint hint for TOFU comparison.
type Discovery struct {
	server *zeroconf.Server
}

// StartDiscovery registers a Bonjour service for the given TCP bind address.
// host is a human-readable instance name (defaults to hostname).
// Returns nil, nil for loopback because advertising a LAN service that is not
// reachable from the LAN would mislead clients.
func StartDiscovery(bind string, fingerprint string, instance string) (*Discovery, error) {
	return advertise(ServiceType, bind, instance, []string{"path=/v1/stream", fingerprintHint(fingerprint)})
}

// StartHostDiscovery is StartDiscovery for obey-voice host.
func StartHostDiscovery(bind string, fingerprint string, instance string) (*Discovery, error) {
	return advertise(HostServiceType, bind, instance, []string{fingerprintHint(fingerprint)})
}

// fingerprintHint is enough of the certificate's fingerprint to tell hosts
// apart. The full one is what a client pins.
func fingerprintHint(fingerprint string) string {
	return "fp=" + fingerprint[:min(len(fingerprint), 16)]
}

// FindHost looks on the local network for the obey-voice host with this
// certificate, and returns its host:port, or "" when it is not there. The
// answer is only an address to try: anyone can advertise the same hint.
func FindHost(ctx context.Context, fingerprint string, timeout time.Duration) (string, error) {
	found, err := browse(ctx, HostServiceType, timeout)
	for _, entry := range found {
		if slices.Contains(entry.Text, fingerprintHint(fingerprint)) && len(entry.AddrIPv4) > 0 {
			return net.JoinHostPort(entry.AddrIPv4[0].String(), strconv.Itoa(entry.Port)), nil
		}
	}
	return "", err
}

func advertise(service, bind, instance string, txt []string) (*Discovery, error) {
	host, portStr, err := net.SplitHostPort(bind)
	if err != nil {
		return nil, fmt.Errorf("parse bind for mDNS: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("parse bind port for mDNS: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() {
		return nil, fmt.Errorf("mDNS requires a concrete bind IP, got %q", host)
	}
	if ip.IsLoopback() {
		return nil, nil
	}
	iface, err := interfaceForIP(ip)
	if err != nil {
		return nil, err
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "obey-voice"
	}
	if instance == "" {
		instance = hostname
	}
	// RegisterProxy keeps the DNS answers aligned with the exact address the
	// HTTPS listener bound. Register would publish every address on iface.
	server, err := zeroconf.RegisterProxy(
		instance,
		service,
		"local.",
		port,
		hostname,
		[]string{ip.String()},
		txt,
		[]net.Interface{*iface},
	)
	if err != nil {
		return nil, fmt.Errorf("mdns register: %w", err)
	}
	return &Discovery{server: server}, nil
}

// Stop unregisters the mDNS service.
func (d *Discovery) Stop() {
	if d == nil || d.server == nil {
		return
	}
	d.server.Shutdown()
}

func interfaceForIP(ip net.IP) (*net.Interface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if ipNet.IP.Equal(ip) {
				return &iface, nil
			}
		}
	}
	return nil, fmt.Errorf("no interface for %s", ip)
}

// WaitDiscovery is a test helper: browse briefly for obey-voice instances.
// Production clients use platform Bonjour APIs; this is only for tests.
func WaitDiscovery(ctx context.Context, timeout time.Duration) ([]*zeroconf.ServiceEntry, error) {
	return browse(ctx, ServiceType, timeout)
}

func browse(ctx context.Context, service string, timeout time.Duration) ([]*zeroconf.ServiceEntry, error) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, err
	}
	entries := make(chan *zeroconf.ServiceEntry, 8)
	var found []*zeroconf.ServiceEntry
	browseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := resolver.Browse(browseCtx, service, "local.", entries); err != nil {
		return found, err
	}
	for {
		select {
		case entry, ok := <-entries:
			if !ok {
				return found, nil
			}
			found = append(found, entry)
		case <-browseCtx.Done():
			// Drain entries already delivered before the cancellation boundary.
			for {
				select {
				case entry, ok := <-entries:
					if !ok {
						return found, nil
					}
					found = append(found, entry)
				default:
					return found, nil
				}
			}
		}
	}
}
