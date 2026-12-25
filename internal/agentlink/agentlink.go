// Package agentlink is the local socket between a product's assistant
// running as one long-lived agent and the things that look at it: its
// terminal chat, and anything that reads its state.
//
// Both directions are JSON lines, in the shapes the desktop app's bridge
// uses: a client sends {"method": ...}, the agent sends {"event": ...,
// "data": ...}. A terminal attaches by screen: it sends its size and key
// presses, and is sent the chat's drawn screen. Anything else asks to watch,
// is sent state, and sends the desktop app's actions.
package agentlink

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// Protocol is what both ends must agree on. An agent outlives the program
// that started it being rebuilt, so a newer chat can meet an older agent;
// they say so and stop.
const Protocol = 1

const (
	socketName = "agent.sock"
	// writeTimeout is how long a client may take to read a line before it
	// is dropped. The agent never waits on a window.
	writeTimeout = 5 * time.Second
	// LineLimit is the longest line either end reads.
	LineLimit = localsocket.LineLimit
)

var (
	// ErrUnsupported means this system has no agent socket yet.
	ErrUnsupported = localsocket.ErrUnsupported
	// ErrTaken means an agent for this product is already running.
	ErrTaken = errors.New("agentlink: an agent is already running")
	// ErrNoAgent means nothing answers on the product's socket.
	ErrNoAgent = errors.New("agentlink: no agent is running")
)

// SocketPath is per user and per product.
func SocketPath(slug string) string { return filepath.Join(localsocket.Dir(slug), socketName) }

// Methods a client sends. Any other method is a desktop action of that
// kind, with Text, Enabled, Paths and Image as the desktop bridge takes them.
const (
	MethodAttach = "attach" // W, H, Profile, Protocol, and Graphics with CellW, CellH: put a terminal on the chat
	MethodDetach = "detach" // take it away
	MethodSize   = "size"   // W, H, and CellW, CellH if the terminal draws pictures
	MethodKey    = "key"    // Key
	MethodMouse  = "mouse"  // Mouse
	MethodFocus  = "focus"
	MethodBlur   = "blur"
	MethodWatch  = "watch" // Protocol: send state from here on. Records, if the client answers EventRecord
	MethodStop   = "stop"  // end the agent; the connection closing is the answer
	MethodClear  = "clear" // forget the conversation so far
	// MethodRecorded carries Recorded: how far a meeting recorded after
	// EventRecord is.
	MethodRecorded = "recorded"
)

// Events the agent sends.
const (
	EventHello = "hello" // Hello, first on every connection
	EventFrame = "frame" // the chat's drawn screen, a string
	EventRaw   = "raw"   // bytes for the terminal as they are: pictures, to a window that asked for them
	EventState = "state" // tui.DesktopState
	EventLeft  = "left"  // the person at the window asked to leave; Ended, if the conversation is over, which a watcher is told too
	EventCopy  = "copy"  // tui.Copied: put this on the window's own clipboard
	EventBell  = "bell"  // ring the window's terminal
	EventError = "error" // a string; the request was refused
	// EventRecord is Record: the person asked for the meeting they are in
	// to be recorded. The client leaves the conversation, records, and
	// comes back with MethodRecorded.
	EventRecord = "record"
)

// Request is one line from a client.
type Request struct {
	Method   string          `json:"method"`
	Protocol int             `json:"protocol,omitempty"`
	W        int             `json:"w,omitempty"`
	H        int             `json:"h,omitempty"`
	Profile  int             `json:"profile,omitempty"`
	Graphics bool            `json:"graphics,omitempty"`
	CellW    int             `json:"cell_w,omitempty"`
	CellH    int             `json:"cell_h,omitempty"`
	Key      *tea.Key        `json:"key,omitempty"`
	Mouse    *tea.MouseEvent `json:"mouse,omitempty"`
	Text     string          `json:"text,omitempty"`
	Enabled  bool            `json:"enabled,omitempty"`
	Paths    []string        `json:"paths,omitempty"`
	Image    []byte          `json:"image,omitempty"`
	Records  bool            `json:"records,omitempty"`
	Recorded *tui.Recorded   `json:"recorded,omitempty"`

	// Sound, on the connection that carries it (MethodSound, MethodSoundMic
	// and MethodSoundPlayed). Samples are S16LE mono at 16 kHz.
	EchoRemoved bool `json:"echo_removed,omitempty"`
	// Client is the device's own name for itself, the same each time it
	// connects. Resume asks for a seat it was cut off from, and does not
	// take one another device has taken since.
	Client string `json:"client,omitempty"`
	Resume bool   `json:"resume,omitempty"`
	PCM    []byte `json:"pcm,omitempty"`
	// At is when the last of PCM was heard, in milliseconds on a clock of
	// the device's own that only goes forward.
	At int64 `json:"at,omitempty"`
	// Raw and Residual are PCM before echo removal and after its first
	// stage, sent around the device's own speech: what the start of an
	// interruption is recovered from.
	Raw      []byte `json:"raw,omitempty"`
	Residual []byte `json:"residual,omitempty"`
	// Gain is how much PCM was amplified, 1 when absent. NearEnd says the
	// person is heard through the device's own speech.
	Gain      float64 `json:"gain,omitempty"`
	NearEnd   bool    `json:"near_end,omitempty"`
	ID        uint64  `json:"id,omitempty"`
	What      string  `json:"what,omitempty"`
	Underruns int     `json:"underruns,omitempty"`
}

// Event is one line from the agent.
type Event struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Hello is who answered.
type Hello struct {
	Protocol int    `json:"protocol"`
	Name     string `json:"name"`
	PID      int    `json:"pid"`
}

// Record is a meeting to record, by the name the person gave it, if any.
type Record struct {
	Title string `json:"title,omitempty"`
}

// Ended is a conversation that is over, not only its window.
type Ended struct {
	// Why it could not go on. Empty when the person ended it.
	Why string `json:"why,omitempty"`
	// Saved is the session to resume, when there is one.
	Saved string `json:"saved,omitempty"`
}

func event(kind string, data any) []byte {
	raw, err := json.Marshal(data)
	if err != nil {
		raw = []byte("null")
	}
	line, _ := json.Marshal(Event{Event: kind, Data: raw})
	return append(line, '\n')
}
