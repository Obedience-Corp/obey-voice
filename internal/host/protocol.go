// Package host lets other devices use Obey Voice on this computer as if they
// were sitting at it: each has conversations of its own, each conversation is
// a process of its own, and what reaches it over the network is the same
// agentlink lines a window on this computer would send.
//
// It is a security boundary. A device that is let in can run commands here,
// so being paired is not enough: each device has to be granted full access on
// this computer, and that is checked on every request and for as long as a
// link is open.
package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DefaultPort is where a host listens. serve has the one before it.
const DefaultPort = 7263

// StartRequest is the body of POST /v1/conversations. Resume and Continue
// open a saved conversation, which keeps its own folder and persona; without
// them it is a new one.
type StartRequest struct {
	Resume   string `json:"resume,omitempty"`
	Continue bool   `json:"continue,omitempty"`
	WorkDir  string `json:"work_dir,omitempty"`
	Persona  string `json:"persona,omitempty"`
	// Text asks for a conversation without sound: typed only.
	Text bool `json:"text,omitempty"`
}

// Conversation is one that is running.
type Conversation struct {
	ID      string    `json:"id"`
	Device  Device    `json:"device"`
	Started time.Time `json:"started"`
	// Links is how many connections its device has to it. None is a
	// conversation waiting for its device to come back.
	Links int `json:"links"`
	// Yours is a conversation of the device that asked. No other can be
	// linked to.
	Yours bool `json:"yours"`
	// Text is a conversation that is typed only.
	Text bool `json:"text,omitempty"`
}

// Device is a paired device.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Saved is a conversation that was saved on the host, and can be opened again
// with StartRequest.Resume.
type Saved struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Persona string    `json:"persona,omitempty"`
	Turns   int       `json:"turns"`
	Updated time.Time `json:"updated"`
	// OpenOn is the device that has it open now, and Yours whether that is
	// the one that asked.
	OpenOn string `json:"open_on,omitempty"`
	Yours  bool   `json:"yours,omitempty"`
}

// savedLimit is how many saved conversations a device is shown.
const savedLimit = 200

type savedList struct {
	Saved []Saved `json:"saved"`
}

type conversationList struct {
	Conversations []Conversation `json:"conversations"`
}

type started struct {
	ID string `json:"id"`
}

type pairRequest struct {
	Code       string `json:"code"`
	DeviceName string `json:"device_name"`
}

type paired struct {
	Token string `json:"token"`
	Host  string `json:"host"`
	Device
}

// Reasons a host refuses a request, for a client to act on.
const (
	// CodeUnpaired: the token is no device's.
	CodeUnpaired = "unpaired"
	// CodeNotGranted: paired, but not granted full access. Command is what
	// to run on the host.
	CodeNotGranted = "not_granted"
	// CodeNoConversation: no conversation of this device's has that ID.
	CodeNoConversation = "no_conversation"
	// CodeOpenElsewhere: that saved conversation is open in another.
	CodeOpenElsewhere = "open_elsewhere"
	// CodeBadCode: the pairing code is wrong, used or expired.
	CodeBadCode = "bad_code"
	// CodeDisconnected: a person at the host disconnected this device. The
	// conversation waits, and Return goes back to it.
	CodeDisconnected = "disconnected"
	// CodeWaitsForAccess: that computer's system has not let the program read
	// its models yet. Someone there has to allow it.
	CodeWaitsForAccess = "waits_for_access"

	// Of a request to be added. CodeNotOpen: nobody there has the screen open
	// that shows it.
	CodeNotOpen = "not_open"
	// CodeAskedAlready: another device is asking.
	CodeAskedAlready = "asked_already"
	// CodeDeclined: the person there chose not to allow it.
	CodeDeclined = "declined"
	// CodeExpired: nobody answered in time.
	CodeExpired = "expired"
	// CodeStopping: the host is being turned off.
	CodeStopping = "stopping"
)

// Refusal is a request the host answered with a no.
type Refusal struct {
	Status  int    `json:"-"`
	Code    string `json:"code,omitempty"`
	Message string `json:"error"`
	Command string `json:"command,omitempty"`
}

func (r *Refusal) Error() string { return r.Message }

// The pairing code a person copies is the host's six digits and the start of
// its certificate's fingerprint, so that the device can tell it has reached
// that host before it says the digits to anyone.
const fingerprintLetters = 16 // 80 bits

var letters = base32.StdEncoding.WithPadding(base32.NoPadding)

// JoinCode is a pairing code as it is printed: 482913-XXXX-XXXX-XXXX-XXXX.
func JoinCode(digits, fingerprint string) (string, error) {
	sum, err := hex.DecodeString(fingerprint)
	if err != nil || len(sum) != sha256.Size {
		return "", fmt.Errorf("not a certificate fingerprint: %q", fingerprint)
	}
	text := letters.EncodeToString(sum[:letters.DecodedLen(fingerprintLetters)])
	return strings.Join([]string{digits, text[0:4], text[4:8], text[8:12], text[12:16]}, "-"), nil
}

// IsCode says whether text has the form of a printed code.
func IsCode(text string) bool {
	_, _, err := splitCode(text)
	return err == nil
}

// ErrCodeForm is text that is not a printed code.
var ErrCodeForm = errors.New("a pairing code looks like 482913-XXXX-XXXX-XXXX-XXXX. Copy all of it from the host")

// splitCode is the digits of a printed code, and the check of a certificate
// against its letters.
func splitCode(code string) (digits string, matches func(sum [sha256.Size]byte) bool, err error) {
	digits, rest, _ := strings.Cut(strings.TrimSpace(code), "-")
	rest = strings.ToUpper(strings.ReplaceAll(rest, "-", ""))
	want, err := letters.DecodeString(rest)
	if err != nil || len(rest) != fingerprintLetters || len(digits) != 6 || strings.Trim(digits, "0123456789") != "" {
		return "", nil, ErrCodeForm
	}
	return digits, func(sum [sha256.Size]byte) bool { return bytes.HasPrefix(sum[:], want) }, nil
}
