package host

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Known is a host this device is paired with.
type Known struct {
	// Name is what the host calls itself, and Address where it was reached.
	// Either finds it again.
	Name    string `json:"name"`
	Address string `json:"address"`
	// Certificate is the host's own, as PEM. Nothing is sent to a server that
	// does not hold it.
	Certificate string `json:"certificate"`
	Token       string `json:"token"`
	DeviceID    string `json:"device_id"`
}

func (k Known) certificate() (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(k.Certificate))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("the certificate remembered for that computer cannot be read. Pair with it again")
	}
	return x509.ParseCertificate(block.Bytes)
}

// Fingerprint is the SHA-256 of the host's certificate, in hex.
func (k Known) Fingerprint() string {
	cert, err := k.certificate()
	if err != nil {
		return ""
	}
	return fingerprint(cert)
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// KnownHosts remembers hosts in a directory, one file for each address. The
// files hold the tokens, and are this user's alone.
type KnownHosts struct{ Dir string }

// ErrUnknownHost is a host this device has not paired with.
var ErrUnknownHost = errors.New("this device is not paired with that computer")

// ErrAddressForm is text that is no address.
var ErrAddressForm = errors.New("is not a computer's name or address")

// WithPort is an address with the host's own port where it names none.
func WithPort(address string) (string, error) {
	address = strings.TrimSpace(address)
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = strings.Trim(address, "[]"), strconv.Itoa(DefaultPort)
	}
	if host == "" || strings.ContainsAny(host, "/@?# \t") {
		return "", fmt.Errorf("%q %w", address, ErrAddressForm)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%q, with port %q, %w", host, port, ErrAddressForm)
	}
	return net.JoinHostPort(host, port), nil
}

func (k KnownHosts) path(address string) string {
	return filepath.Join(k.Dir, url.QueryEscape(strings.ToLower(address))+".json")
}

// Save remembers a host, in place of what was known at its address.
func (k KnownHosts) Save(host Known) error {
	if err := os.MkdirAll(k.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(host, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600 from the start.
	f, err := os.CreateTemp(k.Dir, ".saving-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), k.path(host.Address))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("remember %s: %w", host.Name, err)
	}
	return nil
}

// List is every host remembered, by name.
func (k KnownHosts) List() ([]Known, error) {
	files, err := filepath.Glob(filepath.Join(k.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var hosts []Known
	for _, file := range files {
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if host, err := parseKnown(data); err == nil {
			hosts = append(hosts, host)
		}
	}
	slices.SortFunc(hosts, func(a, b Known) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Address, b.Address))
	})
	return hosts, nil
}

// Forget drops the host remembered at an address.
func (k KnownHosts) Forget(address string) error {
	err := os.Remove(k.path(address))
	if errors.Is(err, os.ErrNotExist) {
		return ErrUnknownHost
	}
	return err
}

// Move changes the address a host is remembered at.
func (k KnownHosts) Move(host Known, address string) (Known, error) {
	old := host.Address
	host.Address = address
	if err := k.Save(host); err != nil {
		return host, err
	}
	return host, os.Remove(k.path(old))
}

// Find is the host with this address or this name.
func (k KnownHosts) Find(who string) (Known, error) {
	if address, err := WithPort(who); err == nil {
		data, err := os.ReadFile(k.path(address))
		if err == nil {
			return parseKnown(data)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return Known{}, err
		}
	}
	hosts, err := k.List()
	if err != nil {
		return Known{}, err
	}
	var found []Known
	for _, host := range hosts {
		if strings.EqualFold(host.Name, strings.TrimSpace(who)) {
			found = append(found, host)
		}
	}
	switch len(found) {
	case 0:
		return Known{}, ErrUnknownHost
	case 1:
		return found[0], nil
	}
	return Known{}, fmt.Errorf("%d computers are called %s. Use the address: %s or %s", len(found), who, found[0].Address, found[1].Address)
}

func parseKnown(data []byte) (host Known, err error) {
	if err := json.Unmarshal(data, &host); err != nil {
		return host, fmt.Errorf("read a remembered computer: %w", err)
	}
	if host.Address == "" || host.Token == "" || host.Fingerprint() == "" {
		return host, errors.New("a remembered computer is missing its address, token or certificate. Pair with it again")
	}
	return host, nil
}

// ErrOtherComputer is a server that does not hold the certificate expected of
// it. Nothing was sent to it.
var ErrOtherComputer = errors.New("a different computer answered at that address, so nothing was sent to it")

// ErrClock is a host whose certificate is right and not valid now.
var ErrClock = errors.New("this is the right computer, but its certificate is not valid now. Check the clock of both")

// certificateAt is the certificate of the server at an address. It is asked
// for with nothing trusted, so the handshake always ends there: the server
// has shown its certificate, and has been sent nothing.
func certificateAt(ctx context.Context, address string) (*x509.Certificate, error) {
	name, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: dialWait},
		Config:    &tls.Config{MinVersion: tls.VersionTLS12, ServerName: name, RootCAs: x509.NewCertPool()},
	}
	ctx, cancel := context.WithTimeout(ctx, 2*dialWait)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err == nil {
		_ = conn.Close()
		return nil, errors.New("a server was trusted with nothing to trust it by")
	}
	if unknown, ok := errors.AsType[*tls.CertificateVerificationError](err); ok && len(unknown.UnverifiedCertificates) > 0 {
		return unknown.UnverifiedCertificates[0], nil
	}
	return nil, err
}

const dialWait = 10 * time.Second

// clientFor is for the one server that holds this certificate, wherever it
// is: the certificate is the only one trusted, and the name asked for is one
// of its own rather than the address, which may change.
func clientFor(cert *x509.Certificate) (*http.Client, error) {
	name := ownName(cert)
	if name == "" {
		return nil, errors.New("the host's certificate names no computer")
	}
	only := x509.NewCertPool()
	only.AddCert(cert)
	return &http.Client{
		Transport: &http.Transport{
			// No proxy: this is a computer of the user's own.
			DialContext:         (&net.Dialer{Timeout: dialWait}).DialContext,
			TLSHandshakeTimeout: dialWait,
			// A kept connection may be one the network has dropped since.
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				ServerName: name,
				RootCAs:    only,
				VerifyConnection: func(state tls.ConnectionState) error {
					if len(state.PeerCertificates) == 0 || !state.PeerCertificates[0].Equal(cert) {
						return ErrOtherComputer
					}
					return nil
				},
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func ownName(cert *x509.Certificate) string {
	names := slices.Clone(cert.DNSNames)
	for _, ip := range cert.IPAddresses {
		names = append(names, ip.String())
	}
	for _, name := range names {
		if cert.VerifyHostname(name) == nil {
			return name
		}
	}
	return ""
}

// Pair exchanges the code a host printed for a token of this device's own.
// The code is only sent to the server whose certificate the code itself
// describes.
func Pair(ctx context.Context, address, code, device string) (Known, error) {
	address, err := WithPort(address)
	if err != nil {
		return Known{}, err
	}
	digits, matches, err := splitCode(code)
	if err != nil {
		return Known{}, err
	}
	cert, err := certificateAt(ctx, address)
	if err != nil {
		return Known{}, err
	}
	if !matches(sha256.Sum256(cert.Raw)) {
		return Known{}, ErrOtherComputer
	}
	server, err := clientFor(cert)
	if err != nil {
		return Known{}, err
	}
	known := Known{
		Address:     address,
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})),
	}
	var answer paired
	if err := call(ctx, server, known, http.MethodPost, "/v1/pair", pairRequest{Code: digits, DeviceName: device}, &answer); err != nil {
		return Known{}, err
	}
	if answer.Token == "" || answer.ID == "" {
		return Known{}, errors.New("the host did not answer as one")
	}
	return known.as(answer), nil
}

// Client talks to a host this device is paired with.
type Client struct {
	host   Known
	server *http.Client
}

// NewClient does not connect yet.
func NewClient(host Known) (*Client, error) {
	cert, err := host.certificate()
	if err != nil {
		return nil, err
	}
	server, err := clientFor(cert)
	if err != nil {
		return nil, err
	}
	return &Client{host: host, server: server}, nil
}

// Conversations are the ones running on the host.
func (c *Client) Conversations(ctx context.Context) ([]Conversation, error) {
	var answer conversationList
	err := call(ctx, c.server, c.host, http.MethodGet, "/v1/conversations", nil, &answer)
	return answer.Conversations, err
}

// Saved are the conversations saved on the host, the newest first.
func (c *Client) Saved(ctx context.Context) ([]Saved, error) {
	var answer savedList
	err := call(ctx, c.server, c.host, http.MethodGet, "/v1/saved", nil, &answer)
	return answer.Saved, err
}

// Start has the host start a conversation, or find the one that has the
// session asked for open already, and returns its ID.
func (c *Client) Start(ctx context.Context, want StartRequest) (string, error) {
	var answer started
	err := call(ctx, c.server, c.host, http.MethodPost, "/v1/conversations", want, &answer)
	return answer.ID, err
}

// Return says that the person here chose to go back to a conversation, which a
// window that reconnects by itself does not. An older host needs no telling.
func (c *Client) Return(ctx context.Context, conversation string) error {
	err := call(ctx, c.server, c.host, http.MethodPost, "/v1/conversations/"+url.PathEscape(conversation)+"/return", nil, &struct{}{})
	if refusal, ok := errors.AsType[*Refusal](err); ok && refusal.Status == http.StatusNotFound && refusal.Code == "" {
		return nil
	}
	return err
}

// callWait covers a conversation's process starting.
const callWait = startWait + 10*time.Second

func call(ctx context.Context, server *http.Client, host Known, method, path string, body, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	var sent io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(data)
	}
	r, err := http.NewRequestWithContext(ctx, method, "https://"+host.Address+path, sent)
	if err != nil {
		return err
	}
	if host.Token != "" {
		r.Header.Set("Authorization", "Bearer "+host.Token)
	}
	response, err := server.Do(r)
	if err != nil {
		return unanswered(err, host)
	}
	defer response.Body.Close()
	return answered(response, answer)
}

// unanswered says why there was no answer. The request itself is left out of
// it: the person knows which computer they asked for.
func unanswered(err error, host Known) error {
	if errors.Is(err, ErrOtherComputer) {
		return ErrOtherComputer
	}
	if refused, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		if len(refused.UnverifiedCertificates) > 0 && fingerprint(refused.UnverifiedCertificates[0]) == host.Fingerprint() {
			return fmt.Errorf("%w: %w", ErrClock, refused.Err)
		}
		return ErrOtherComputer
	}
	if wrapped, ok := errors.AsType[*url.Error](err); ok {
		return wrapped.Err
	}
	return err
}

func answered(response *http.Response, answer any) error {
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		refusal := &Refusal{}
		if json.Unmarshal(data, refusal) != nil || refusal.Message == "" {
			refusal.Message = "the host answered " + response.Status
		}
		refusal.Status = response.StatusCode
		return refusal
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return fmt.Errorf("the host's answer: %w", err)
	}
	return nil
}

// Link opens a connection to one of this device's conversations. It carries
// agentlink lines, one Write for each, and there can be several to the same
// conversation. It fails by itself when the network stops answering.
func (c *Client) Link(ctx context.Context, conversation string) (net.Conn, error) {
	dialing, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ws, response, err := websocket.Dial(dialing, "wss://"+c.host.Address+"/v1/conversations/"+url.PathEscape(conversation)+"/link", &websocket.DialOptions{
		HTTPClient: c.server,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.host.Token}},
	})
	if err != nil {
		if response != nil && response.StatusCode != http.StatusSwitchingProtocols {
			return nil, answered(response, nil)
		}
		return nil, unanswered(err, c.host)
	}
	alive, stop := context.WithCancel(context.Background())
	l := &link{Conn: websocket.NetConn(alive, ws, websocket.MessageText), ws: ws, stop: stop}
	go func() {
		if keepAlive(alive, ws) != nil {
			_ = l.Close()
		}
	}()
	return l, nil
}

type link struct {
	net.Conn
	ws   *websocket.Conn
	stop context.CancelFunc
}

// Close does not wait for the other end: closing is often because it has
// stopped answering.
func (l *link) Close() error {
	l.stop()
	return l.ws.CloseNow()
}
