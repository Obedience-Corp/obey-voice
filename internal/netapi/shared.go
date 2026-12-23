package netapi

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What obey-voice host takes from serve: how it listens, and who it lets in.
// It has credentials of its own, in a directory of its own.

// TLSConfig is the server's side of every connection.
func (c *Credentials) TLSConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{c.Certificate}, MinVersion: tls.VersionTLS12}
}

// Listen opens every address, or none. Addresses that are not private are
// refused unless allowPublic is set.
func Listen(binds []string, allowPublic bool) ([]net.Listener, error) {
	if len(binds) == 0 {
		return nil, errors.New("no address to listen on")
	}
	if err := validateBinds(binds, allowPublic); err != nil {
		return nil, err
	}
	return listenAll(binds)
}

func validateBinds(binds []string, allowPublic bool) error {
	for _, bind := range binds {
		if err := validateBind(bind, allowPublic); err != nil {
			return err
		}
	}
	return nil
}

func listenAll(binds []string) ([]net.Listener, error) {
	lns := make([]net.Listener, 0, len(binds))
	for _, bind := range binds {
		ln, err := net.Listen("tcp", bind)
		if err != nil {
			for _, open := range lns {
				_ = open.Close()
			}
			return nil, fmt.Errorf("listen on %s: %w", bind, err)
		}
		lns = append(lns, ln)
	}
	return lns, nil
}

// RateLimiter caps the requests in a window of time for each address.
type RateLimiter struct{ limiter *rateLimiter }

// NewRateLimiter allows each address limit requests in every window.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{newRateLimiter(limit, window)}
}

// Allow counts one request from remoteAddr, an IP address with or without a
// port, and says whether it is within the limit.
func (l *RateLimiter) Allow(remoteAddr string) bool { return l.limiter.allow(remoteAddr, time.Now()) }

// PairedDevice is a paired device and whether it was granted PermitFull.
type PairedDevice struct {
	DeviceInfo
	Full bool `json:"full"`
}

// PairedDevices reads the devices paired with the host whose credentials are
// in dir, whether or not it is running.
func PairedDevices(dir string) ([]PairedDevice, error) {
	devices, err := pairedDevices(dir)
	if err != nil {
		return nil, err
	}
	out := make([]PairedDevice, 0, len(devices))
	for _, d := range devices {
		full, err := PermitFull.Allowed(dir, d.ID)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(tokenPath(dir, d.ID)); err == nil && info.ModTime().After(d.LastSeen) {
			d.LastSeen = info.ModTime()
		}
		out = append(out, PairedDevice{DeviceInfo: d, Full: full})
	}
	return out, nil
}

// RemoveDevice forgets a paired device and what it was granted. A host that is
// running stops accepting it at once (Credentials.Paired).
func RemoveDevice(dir, id string) error {
	if err := PermitFull.Set(dir, id, false); err != nil {
		return err
	}
	if err := os.Remove(tokenPath(dir, id)); err != nil {
		return fmt.Errorf("remove device token: %w", err)
	}
	return nil
}

func tokenPath(dir, id string) string { return filepath.Join(dir, tokensSubdir, id+".json") }

// RequestDevice is the paired device a request comes from. The primary token
// is not one: it names nobody, so nothing could be granted to it or taken
// away.
func (c *Credentials) RequestDevice(r *http.Request) (DeviceInfo, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" || c.devices == nil {
		return DeviceInfo{}, false
	}
	c.devices.mu.RLock()
	rec := c.devices.byToken[token]
	c.devices.mu.RUnlock()
	if rec == nil || !c.Paired(rec.ID) {
		return DeviceInfo{}, false
	}
	// Not touch, which writes the file: another process may remove the device
	// between the check above and the write, and that would bring it back.
	now := time.Now()
	_ = os.Chtimes(tokenPath(c.Dir, rec.ID), now, now)
	return DeviceInfo{ID: rec.ID, DeviceName: rec.DeviceName, CreatedAt: rec.CreatedAt, LastSeen: now}, true
}

// Paired says whether a device is still paired, on disk, where another
// process may have removed it.
func (c *Credentials) Paired(id string) bool {
	if !validDeviceID(id) || !c.tokenActive() {
		return false
	}
	_, err := os.Stat(tokenPath(c.Dir, id))
	return err == nil
}

// SortDevices puts the devices paired first first.
func SortDevices(devices []PairedDevice) {
	slices.SortFunc(devices, func(a, b PairedDevice) int { return a.CreatedAt.Compare(b.CreatedAt) })
}
