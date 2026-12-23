package host

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/coder/websocket"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
)

// How often each end of a link checks that the other is still there, and how
// long it waits for the answer. A network that drops a connection without
// closing it is noticed by this and nothing else.
const (
	pingEvery = 4 * time.Second
	pingWait  = 8 * time.Second
)

// pump joins a link to a conversation's socket until either ends. A message
// is one line, with its newline. Lines pass through in pieces and are never
// held whole: a picture on one link costs the others nothing.
func pump(ctx context.Context, ws *websocket.Conn, socket net.Conn) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	ws.SetReadLimit(localsocket.LineLimit)
	go func() { cancel(toSocket(ctx, ws, socket)) }()
	go func() { cancel(keepAlive(ctx, ws)) }()
	err := toLink(ctx, ws, socket)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if errors.Is(err, io.EOF) {
		// The conversation is over. Closing in turn, and only then dropping
		// the connection, is what gets its last line across.
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}
	return err
}

func toLink(ctx context.Context, ws *websocket.Conn, socket io.Reader) error {
	lines := bufio.NewReaderSize(socket, 32<<10)
	var message io.WriteCloser
	for {
		part, err := lines.ReadSlice('\n')
		if len(part) > 0 {
			if message == nil {
				var openErr error
				if message, openErr = ws.Writer(ctx, websocket.MessageText); openErr != nil {
					return openErr
				}
			}
			if _, err := message.Write(part); err != nil {
				return err
			}
		}
		switch {
		case err == nil:
			if err := message.Close(); err != nil {
				return err
			}
			message = nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return err
		}
	}
}

func toSocket(ctx context.Context, ws *websocket.Conn, socket io.Writer) error {
	buffer := make([]byte, 32<<10)
	for {
		kind, message, err := ws.Reader(ctx)
		if err != nil {
			return err
		}
		if kind != websocket.MessageText {
			return errors.New("a link carries text")
		}
		ended := &endsLine{to: socket}
		if _, err := io.CopyBuffer(ended, message, buffer); err != nil {
			return err
		}
		if !ended.done {
			if _, err := socket.Write([]byte{'\n'}); err != nil {
				return err
			}
		}
	}
}

// endsLine remembers whether what was written so far ends a line.
type endsLine struct {
	to   io.Writer
	done bool
}

func (e *endsLine) Write(p []byte) (int, error) {
	if len(p) > 0 {
		e.done = p[len(p)-1] == '\n'
	}
	return e.to.Write(p)
}

// keepAlive returns when the other end stops answering.
func keepAlive(ctx context.Context, ws *websocket.Conn) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pingEvery):
		}
		wait, cancel := context.WithTimeout(ctx, pingWait)
		err := ws.Ping(wait)
		cancel()
		if err != nil {
			return err
		}
	}
}
