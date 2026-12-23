package host

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// ErrOlderHost is a host that does not know GET /v1/ask, and needs a code.
var ErrOlderHost = errors.New("that computer has an older version of Obey Voice")

// ErrTampered is a host that did not keep to the number it had committed to.
var ErrTampered = errors.New("that computer changed what it had said")

// Asked is a request to be added that waits for a person at the host.
type Asked struct {
	// Digits are the ones the host shows too, unless someone is in between.
	Digits  string
	Expires time.Time

	known Known
	ws    *websocket.Conn
}

// Ask asks the host at an address to add this device. hint is the start of its
// certificate's fingerprint, as it was announced: it only chooses between
// computers, and the digits are what proves which one it is. ctx ending gives
// the request up, before and after Ask returns.
func Ask(ctx context.Context, address, hint, device string) (*Asked, error) {
	address, err := WithPort(address)
	if err != nil {
		return nil, err
	}
	cert, err := certificateAt(ctx, address)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(fingerprint(cert), hint) {
		return nil, ErrOtherComputer
	}
	server, err := clientFor(cert)
	if err != nil {
		return nil, err
	}
	a := &Asked{known: Known{Address: address, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))}}
	dialing, cancel := context.WithTimeout(ctx, 2*dialWait)
	defer cancel()
	ws, response, err := websocket.Dial(dialing, "wss://"+address+"/v1/ask", &websocket.DialOptions{HTTPClient: server})
	if err != nil {
		if response == nil || response.StatusCode == http.StatusSwitchingProtocols {
			return nil, unanswered(err, a.known)
		}
		err = answered(response, nil)
		if refusal, ok := errors.AsType[*Refusal](err); ok && refusal.Status == http.StatusNotFound {
			return nil, ErrOlderHost
		}
		return nil, err
	}
	a.ws = ws
	ws.SetReadLimit(64 << 10)
	context.AfterFunc(ctx, func() { _ = ws.CloseNow() })
	if a.Digits, err = compareWith(ctx, ws, cert.Raw, device); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	a.Expires = time.Now().Add(askTime)
	return a, nil
}

func compareWith(ctx context.Context, ws *websocket.Conn, certificate []byte, device string) (string, error) {
	offer, err := hearHost(ctx, ws, 2*askStep)
	if err != nil {
		return "", err
	}
	mine := newNumber()
	if err := tell(ctx, ws, askMessage{Number: mine, DeviceName: device}); err != nil {
		return "", err
	}
	theirs, err := hearHost(ctx, ws, 2*askStep)
	if err != nil {
		return "", err
	}
	if !opens(offer.Commitment, theirs.Number) {
		return "", ErrTampered
	}
	return digitsFor(certificate, theirs.Number, mine, device), nil
}

func hearHost(ctx context.Context, ws *websocket.Conn, wait time.Duration) (askMessage, error) {
	message, err := hear(ctx, ws, wait)
	if err == nil && message.Refusal != nil {
		err = message.Refusal
	}
	return message, err
}

// Wait returns the host once a person there has allowed this device, or why
// they did not: a *Refusal. The request is over when it returns.
func (a *Asked) Wait(ctx context.Context) (Known, error) {
	defer func() { _ = a.ws.CloseNow() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if keepAlive(ctx, a.ws) != nil {
			cancel()
		}
	}()
	// The host says when it is too late.
	message, err := hearHost(ctx, a.ws, time.Until(a.Expires)+2*askStep)
	if err != nil {
		return Known{}, err
	}
	if message.Paired == nil || message.Paired.Token == "" || message.Paired.ID == "" {
		return Known{}, errors.New("the host did not answer as one")
	}
	if err := tell(ctx, a.ws, askMessage{Received: true}); err != nil {
		return Known{}, err
	}
	return a.known.as(*message.Paired), nil
}

// as is the host with what it gave this device.
func (k Known) as(answer paired) Known {
	k.Name, k.Token, k.DeviceID = PlainName(answer.Host), answer.Token, answer.ID
	if k.Name == "" {
		k.Name = k.Address
	}
	return k
}
