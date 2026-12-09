package brain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// obeySessionStopTimeout bounds stopping a dropped daemon session. Stopping
// runs in the background so a turn never waits on it.
const obeySessionStopTimeout = 15 * time.Second

// obeySessions opens long-lived daemon sessions. It is replaceable in tests.
type obeySessions interface {
	open(context.Context, obey.SessionOptions) (obeyConversation, error)
}

// obeyConversation is one daemon session that receives every turn of a voice
// conversation, so the daemon keeps tool calls and results between turns.
type obeyConversation interface {
	// files are this turn's picture paths, sent with the turn only.
	send(ctx context.Context, prompt string, files []string, event func(obey.Event) error) (*obey.Result, error)
	stop(context.Context) error
}

// obeyLive is the daemon session in use. Voice owns the conversation: the
// session is valid only while it holds exactly what voice recorded, so it is
// dropped whenever voice replaces, compacts or fails to record its history.
type obeyLive struct {
	conv obeyConversation
	key  string
	// synced is how many canonical turns the session has seen. Turns appended
	// past it without a session turn (assistant announcements) are replayed at
	// the start of the next prompt.
	synced int
	// users counts the turns sent into the session, to reseed it after voice's
	// own history bound has dropped as many exchanges as it keeps.
	users int
	// unseeded marks a session opened ahead of a turn, to keep timers
	// delivered: its first turn sends the whole history, as a new one does.
	unseeded bool
	// stopWatch ends the session's timer watcher; nil without one.
	stopWatch context.CancelFunc
}

type obeySDKSessions struct{ cfg *config.Config }

func (s obeySDKSessions) open(ctx context.Context, opts obey.SessionOptions) (obeyConversation, error) {
	client, err := obey.NewClientFromPath(obey.WithSocket(s.cfg.ObeySocket), obey.WithWorkingDirectory(config.WorkDirFrom(s.cfg)))
	if err != nil {
		return nil, fmt.Errorf("obey CLI not available; install Obey or select another brain provider: %w", err)
	}
	timers := false
	if opts.TimerOwner != "" {
		// An Obey without session timers refuses the owner, which would read
		// as no session support at all; create the session without it.
		caps, capErr := client.Capabilities(ctx)
		timers = capErr == nil && caps != nil && caps.Protocols["session_timers"].Protocol == "obey.session.timers"
		if !timers {
			opts.TimerOwner = ""
		}
		// Voice runs a timer's prompt as its own turn, so it is spoken and
		// kept in voice's history. An Obey before session_timers v2 runs it
		// as a turn of its own instead.
		opts.TimerPromptsToClient = timers && slices.Contains(caps.Protocols["session_timers"].Versions, 2)
	}
	session, err := client.CreateSession(ctx, &opts)
	if err != nil {
		if session != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), obeySessionStopTimeout)
			_ = session.Stop(stopCtx)
			cancel()
		}
		_ = client.Close()
		return nil, err
	}
	return &obeySDKConversation{client: client, session: session, timers: timers}, nil
}

type obeySDKConversation struct {
	client  *obey.Client
	session *obey.Session
	// timers is true when the session was created with a timer owner on an
	// Obey that keeps session timers.
	timers bool
}

// send attaches before sending so no event of the turn is missed, forwards
// the turn's events, and lets Turn.Wait decide completion. A callback error or
// cancellation cancels the daemon turn.
func (c *obeySDKConversation) send(ctx context.Context, prompt string, files []string, event func(obey.Event) error) (*obey.Result, error) {
	attachCtx, detach := context.WithCancel(ctx)
	defer detach()
	stream, err := c.session.Attach(attachCtx, obey.AttachOptions{NoBackfill: true})
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var options *obey.SendOptions
	if len(files) > 0 {
		options = &obey.SendOptions{Files: files}
	}
	turn, err := c.session.Send(ctx, prompt, options)
	if err != nil {
		return nil, err
	}
	id := turn.Ref().TurnID
	type waited struct {
		result *obey.Result
		err    error
	}
	waitCtx, stopWait := context.WithCancel(ctx)
	defer stopWait()
	done := make(chan waited, 1)
	go func() {
		result, err := turn.Wait(waitCtx)
		done <- waited{result, err}
		detach()
	}()
	var callbackErr error
	for stream.Next() {
		ev := stream.Event()
		// A reminder belongs to no turn; the session's timer watcher
		// announces it, so a turn never does.
		if (ev.TurnID != "" && ev.TurnID != id) || ev.Kind == obey.EventTimerFired {
			continue
		}
		if err := event(ev); err != nil {
			callbackErr = err
			break
		}
	}
	if callbackErr != nil || ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), obeySessionStopTimeout)
		_, _ = turn.Cancel(cancelCtx)
		cancel()
		stopWait()
	}
	w := <-done
	if callbackErr != nil {
		return w.result, callbackErr
	}
	return w.result, w.err
}

func (c *obeySDKConversation) stop(ctx context.Context) error {
	err := c.session.Stop(ctx)
	return errors.Join(err, c.client.Close())
}

// obeySessionKey names what a daemon session is fixed to at creation. A turn
// that needs anything else gets a new session seeded from voice's history.
func obeySessionKey(opts obey.SessionOptions, system string) string {
	return strings.Join([]string{opts.Provider, opts.Model, opts.Camp, opts.WorkingDirectory, opts.Mode, opts.AgentProfile, shortPromptHash(system)}, "\x00")
}

// obeySessionsUnsupported reports a daemon or CLI too old for session turns,
// so the turn falls back to a one-shot run.
func obeySessionsUnsupported(err error) bool {
	var typed *obey.Error
	return errors.As(err, &typed) && (typed.Code == "unsupported_protocol" || typed.Code == "unsupported_capability")
}

// dispatch sends one turn. A conversation turn goes into the live daemon
// session, creating and seeding it from voice's working history when there is
// none; a transient turn, or one without a camp, is a one-shot run as before.
// The returned live session is the one the turn used, nil for a one-shot run;
// the caller must record the turn or drop it.
func (b *ObeyBrain) dispatch(ctx context.Context, input string, opts StreamOptions, options *obey.RunOptions, handler func(obey.Event) error) (*obey.Result, *obeyLive, error) {
	oneShot := func() (*obey.Result, *obeyLive, error) {
		b.mu.Lock()
		prompt := b.buildPrompt(input, opts)
		b.mu.Unlock()
		result, err := b.client.run(ctx, prompt, options, handler)
		return result, nil, err
	}
	if opts.TransientHistory || b.sessions == nil || strings.TrimSpace(options.Camp) == "" {
		return oneShot()
	}
	b.turnMu.Lock()
	defer b.turnMu.Unlock()
	b.mu.Lock()
	b.toolsOff = options.Mode == "discussion"
	key := obeySessionKey(options.SessionOptions, b.systemPrompt)
	live := b.live
	if live != nil && (live.key != key || (b.cfg.MaxHistory > 0 && live.users >= 2*b.cfg.MaxHistory)) {
		b.dropSessionLocked()
		live = nil
	}
	var prompt string
	files := options.Files
	var newRefs []chatmedia.Ref
	// A session opened ahead of this turn has seen nothing yet: seed it as
	// a new one.
	fresh := live == nil || live.unseeded
	if fresh {
		prompt = b.buildPrompt(input, opts)
		if live != nil {
			live.unseeded = false
		}
	} else {
		unsynced := b.canonical[live.synced:]
		prompt = b.buildTurnPrompt(input, opts, unsynced, false)
		// The session already holds the pictures it was sent; send only
		// those on turns it has not seen, and none if this turn sends none.
		for _, turn := range unsynced {
			newRefs = append(newRefs, turn.Attachments...)
		}
		newRefs = append(newRefs, opts.Attachments...)
	}
	b.mu.Unlock()
	if !fresh {
		files = nil
		if len(options.Files) > 0 {
			written, cleanup, err := writeObeyImages(newRefs)
			if err != nil {
				return nil, nil, err
			}
			defer cleanup()
			files = written
		}
	}
	if live == nil {
		sessionOpts := options.SessionOptions
		sessionOpts.TimerOwner = b.timerOwner
		conv, err := b.sessions.open(ctx, sessionOpts)
		if err != nil {
			if obeySessionsUnsupported(err) {
				return oneShot()
			}
			return nil, nil, err
		}
		live = &obeyLive{conv: conv, key: key}
		b.mu.Lock()
		b.live = live
		b.mu.Unlock()
		b.startWatch(live)
	}
	result, err := live.conv.send(ctx, prompt, files, handler)
	if err != nil || ctx.Err() != nil {
		b.mu.Lock()
		b.dropLiveLocked(live)
		b.mu.Unlock()
	}
	return result, live, err
}

// recordLiveLocked marks the session in step with the canonical history after
// the turn it ran was recorded. Called with b.mu held.
func (b *ObeyBrain) recordLiveLocked(live *obeyLive) {
	if live == nil || b.live != live {
		return
	}
	live.synced = len(b.canonical)
	live.users++
}

// dropLiveLocked drops live if it is still the session in use. Called with
// b.mu held.
func (b *ObeyBrain) dropLiveLocked(live *obeyLive) {
	if live != nil && b.live == live {
		b.dropSessionLocked()
	}
}

// dropSessionLocked forgets the daemon session and stops it in the background.
// The next conversation turn creates a new one from voice's history. Called
// with b.mu held.
func (b *ObeyBrain) dropSessionLocked() {
	live := b.live
	b.live = nil
	if live == nil {
		return
	}
	if live.stopWatch != nil {
		live.stopWatch()
	}
	// Keep a session open for the daemon's timers to fire into.
	if b.timerSink != nil && !b.closed {
		go b.ensureSession()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), obeySessionStopTimeout)
		defer cancel()
		_ = live.conv.stop(ctx)
	}()
}

// Close stops the daemon session, if any, and waits for the stop: the process
// may exit right after, which would leave the session running in the daemon.
func (b *ObeyBrain) Close() error {
	b.mu.Lock()
	b.closed = true
	live := b.live
	b.live = nil
	b.mu.Unlock()
	if live == nil {
		return nil
	}
	if live.stopWatch != nil {
		live.stopWatch()
	}
	ctx, cancel := context.WithTimeout(context.Background(), obeySessionStopTimeout)
	defer cancel()
	return live.conv.stop(ctx)
}
