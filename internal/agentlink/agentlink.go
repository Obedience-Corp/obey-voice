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
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Protocol is what both ends must agree on. An agent outlives the program
// that started it being rebuilt, so a newer chat can meet an older agent;
// they say so and stop.
const Protocol = 1

const (
	socketName = "agent.sock"
	// dialTimeout bounds finding out whether an agent is running. Usually
	// the answer is at once, either way.
	dialTimeout = 200 * time.Millisecond
	// writeTimeout is how long a client may take to read a line before it
	// is dropped. The agent never waits on a window.
	writeTimeout = 5 * time.Second
	// lineLimit is the longest line either end reads: a pasted picture is
	// the largest thing sent.
	lineLimit = 32 << 20
)

var (
	// ErrUnsupported means this system has no agent socket yet. Windows
	// needs a loopback port and a token where the others use a socket in a
	// private directory.
	ErrUnsupported = errors.New("agentlink: not available on this system")
	// ErrTaken means an agent for this product is already running.
	ErrTaken = errors.New("agentlink: an agent is already running")
	// ErrNoAgent means nothing answers on the product's socket.
	ErrNoAgent = errors.New("agentlink: no agent is running")
)

var supported = runtime.GOOS != "windows"

// SocketPath is per user and per product. The runtime directory is cleaned
// at logout; the shared temporary directory needs the uid in the name. The
// directory is 0700, which is the access check.
func SocketPath(slug string) string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, slug, socketName)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", slug, os.Getuid()), socketName)
}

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
	MethodWatch  = "watch" // Protocol: send state from here on
	MethodStop   = "stop"  // end the agent; the connection closing is the answer
	MethodClear  = "clear" // forget the conversation so far
)

// Events the agent sends.
const (
	EventHello = "hello" // Hello, first on every connection
	EventFrame = "frame" // the chat's drawn screen, a string
	EventRaw   = "raw"   // bytes for the terminal as they are: pictures, to a window that asked for them
	EventState = "state" // tui.DesktopState
	EventLeft  = "left"  // the person at the window asked to leave
	EventError = "error" // a string; the request was refused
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

func event(kind string, data any) []byte {
	raw, err := json.Marshal(data)
	if err != nil {
		raw = []byte("null")
	}
	line, _ := json.Marshal(Event{Event: kind, Data: raw})
	return append(line, '\n')
}
