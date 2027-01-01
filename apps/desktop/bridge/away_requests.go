package main

import (
	"context"
	"errors"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
	hosts "github.com/Obedience-Corp/obey-voice/internal/host"
)

// awaySlot is the one conversation on another computer there can be, from
// being asked for until it has let go of its links and sound.
type awaySlot struct {
	cancel context.CancelFunc
	// opened is closed once there is a conversation or there will be none,
	// and conversation set before that.
	opened       chan struct{}
	conversation *away
	id           string // of the conversation, on its computer
	// closing is closed before the screen is told that it is over, and done
	// right after. Nothing waits long between the two.
	closing chan struct{}
	done    chan struct{}
}

func (s *awaySlot) open() bool {
	if s == nil {
		return false
	}
	select {
	case <-s.closing:
		<-s.done
		return false
	default:
		return true
	}
}

// ready is the conversation, or nil while it is being opened and afterwards.
func (s *awaySlot) ready() *away {
	if !s.open() {
		return nil
	}
	select {
	case <-s.opened:
		return s.conversation
	default:
		return nil
	}
}

// leaveAway closes the window on a conversation elsewhere, which waits there
// to be gone back to, and returns once its links and sound are let go.
func (h *host) leaveAway() {
	if h.away != nil {
		h.away.cancel()
		<-h.away.done
		h.away = nil
	}
}

// awayRequest answers what is about a conversation on another computer,
// which while there is one is every action of the chat screen.
func (h *host) awayRequest(ctx context.Context, r request, o *output) (handled bool) {
	if r.Method == "away_start" {
		h.stopPreview()
		if h.occupied() {
			o.reply(r, nil, errOccupied)
			return true
		}
		h.away = h.openAway(ctx, r, o)
		return true
	}
	if !h.away.open() {
		return false
	}
	to := h.away.ready()
	switch r.Method {
	case "away_end":
		if to == nil {
			o.reply(r, nil, errors.New("The conversation is not open yet"))
			break
		}
		o.reply(r, nil, to.end())
	case "away_sound":
		if to != nil {
			to.retake()
		}
		o.reply(r, nil, nil)
	case "away_personas":
		if to == nil {
			o.reply(r, nil, errors.New("The conversation is not open yet"))
			break
		}
		h.jobs.run(ctx, o, r, func(ctx context.Context) (any, error) { return personasThere(ctx, to.dial) })
	case "text", "mic", "audio", "talk_down", "talk_up", "interrupt", "persona", "participation", "members", "manager", "return",
		"attachment_add", "attachment_paste", "attachment_remove", "recording_replay", "recording_transcribe",
		"audio_reset", "audio_capture_start", "audio_capture_stop", "settings_refresh", "clear", "quit",
		"enroll", "enroll_cancel", "enroll_remove", "preview", "preview_stop", "worker_reload",
		"timer_cancel", "worker_stop", "workers_stop", "workers_enabled":
		if to == nil {
			o.reply(r, nil, errors.New("The conversation is not open yet"))
			break
		}
		o.reply(r, nil, to.act(r))
	default:
		// This computer's own: its saved conversations, settings and setup.
		return false
	}
	return true
}

func personasThere(ctx context.Context, dial func(context.Context) (*agentlink.Conn, error)) ([]agentlink.Persona, error) {
	conn, err := dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	return conn.Personas()
}

// openAway asks the other computer for a conversation and shows it. The
// request is answered when there is one, or why there is not.
func (h *host) openAway(ctx context.Context, r request, o *output) *awaySlot {
	ctx, cancel := context.WithCancel(ctx)
	slot := &awaySlot{cancel: cancel, opened: make(chan struct{}), closing: make(chan struct{}), done: make(chan struct{})}
	computers := h.computers
	h.jobs.start(ctx, r.ID, func(waiting context.Context) {
		// Cancelling the request before it is answered gives the slot up.
		stop := context.AfterFunc(waiting, cancel)
		first, err := startAway(ctx, r, computers, slot, o)
		stop()
		close(slot.opened)
		if err != nil {
			cancel()
			close(slot.closing)
			close(slot.done)
			if waiting.Err() != nil {
				err = errCancelled
			}
			o.reply(r, nil, err)
			return
		}
		to := slot.conversation
		o.reply(r, map[string]any{"computer": to.computer, "sound": to.sound != nil}, nil)
		go func() {
			closed := to.run(ctx, first)
			cancel()
			if closed.How != "left" && closed.How != "disconnected" {
				h.endings.add(to.computer.ID, slot.id)
			}
			close(slot.closing)
			o.event("away_closed", closed)
			close(slot.done)
		}()
	})
	return slot
}

func startAway(ctx context.Context, r request, computers *connect.Computers, slot *awaySlot, o *output) (*agentlink.Conn, error) {
	var to *connect.Conversation
	var err error
	if r.Conversation != "" {
		to, err = computers.Return(ctx, r.ComputerID, r.Conversation)
	} else {
		to, err = computers.Start(ctx, r.ComputerID, hosts.StartRequest{Resume: r.Resume, Text: r.TextOnly})
	}
	if err != nil {
		return nil, err
	}
	slot.id = to.ID
	dial := window.Dial(to)
	first, err := dial(ctx)
	if err != nil {
		return nil, err
	}
	var sound window.Sound
	if !r.TextOnly {
		if sound, err = connectSound(); err != nil {
			_ = first.Close()
			return nil, err
		}
	}
	slot.conversation = newAway(to.Computer, dial, sound, o)
	return first, nil
}

func newAway(computer connect.Computer, dial func(context.Context) (*agentlink.Conn, error), sound window.Sound, o *output) *away {
	a := &away{computer: computer, dial: dial, sound: sound, o: o, again: make(chan struct{})}
	a.pictures = newPictures(dial, a.showAgain)
	return a
}
