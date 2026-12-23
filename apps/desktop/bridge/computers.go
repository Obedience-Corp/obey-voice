package main

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	engine "github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	hosts "github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// The other computers this one can use. internal/connect does all of it.

// computerView is one of them as the screen lists it.
type computerView struct {
	connect.Computer
	// State is "looking" until it has answered, "ready" when it lets this
	// device in, and otherwise a connect.Kind, with Message for the person.
	State   string      `json:"state"`
	Message string      `json:"message,omitempty"`
	Open    []openView  `json:"open"`
	Saved   []savedView `json:"saved"`
}

type openView struct {
	hosts.Conversation
	Started int64 `json:"started"`
}

type savedView struct {
	hosts.Saved
	Updated int64 `json:"updated"`
}

type computersView struct {
	DeviceName string         `json:"device_name"`
	Computers  []computerView `json:"computers"`
	// EchoRemoval is this computer's setting that interrupting by voice needs.
	EchoRemoval bool   `json:"echo_removal"`
	Error       string `json:"error,omitempty"`
}

// endings are conversations that ended here a moment ago. Their computer lists
// each until it has saved it, or goes on answering until it has turned off.
type endings struct {
	mu  sync.Mutex
	all map[string]ending
}

type ending struct {
	computer string
	at       time.Time
}

func (e *endings) add(computer, conversation string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.all == nil {
		e.all = map[string]ending{}
	}
	e.all[conversation] = ending{computer, time.Now()}
}

func (e *endings) has(conversation string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.all[conversation].at.IsZero()
}

// pace is how often a computer is asked, and how long it may take to answer
// before it is no longer said to be there.
func (e *endings) pace(computer string) (every, slow time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, one := range e.all {
		// Not for long: a computer takes 30 requests in ten seconds from one
		// address, and each look is two.
		if one.computer == computer && time.Since(one.at) < 1500*time.Millisecond {
			return 400 * time.Millisecond, 300 * time.Millisecond
		}
	}
	return lookEvery, lookSlow
}

func viewComputer(c connect.Computer, there connect.There, err error) computerView {
	v := computerView{Computer: c, State: "ready", Open: []openView{}, Saved: []savedView{}}
	if err != nil {
		v.State, v.Message = string(connect.Unreachable), err.Error()
		if why, ok := errors.AsType[*connect.Error](err); ok {
			v.State = string(why.Kind)
		}
		return v
	}
	for _, c := range there.Open {
		v.Open = append(v.Open, openView{c, c.Started.Unix()})
	}
	for _, s := range there.Saved {
		v.Saved = append(v.Saved, savedView{s, s.Updated.Unix()})
	}
	return v
}

const (
	// listEvery is how soon a computer that the terminal app paired with, or
	// forgot, is noticed, and lookEvery how often each is asked what it has.
	listEvery = time.Second
	lookEvery = 2 * time.Second
	// lookSlow is when a computer that was there is no longer said to be: the
	// search for one that has gone takes longer.
	lookSlow = 1500 * time.Millisecond
)

// watchComputers tells what there is now and each time it changes, until ctx
// ends. Each computer is asked by itself: one that is off holds up no other.
func watchComputers(ctx context.Context, computers *connect.Computers, ended *endings, tell func(computersView)) {
	type looked struct {
		id    string
		there connect.There
		err   error
		slow  bool
	}
	answers := make(chan looked)
	looking := map[string]context.CancelFunc{}
	views := map[string]computerView{}
	var asking sync.WaitGroup
	defer asking.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ask := func(ctx context.Context, id string) {
		for {
			seen := make(chan looked, 1)
			asking.Go(func() {
				there, err := computers.Look(ctx, id)
				there.Open = slices.DeleteFunc(there.Open, func(c hosts.Conversation) bool { return ended.has(c.ID) })
				seen <- looked{id: id, there: there, err: err}
			})
			_, slow := ended.pace(id)
			var a looked
			select {
			case a = <-seen:
			case <-time.After(slow):
				select {
				case answers <- looked{id: id, slow: true}:
				case <-ctx.Done():
					return
				}
				a = <-seen
			}
			select {
			case answers <- a:
			case <-ctx.Done():
				return
			}
			every, _ := ended.pace(id)
			select {
			case <-time.After(every):
			case <-ctx.Done():
				return
			}
		}
	}
	var told *computersView
	for {
		known, err := computers.List()
		now := computersView{DeviceName: computers.DeviceName(), Computers: []computerView{}}
		if err != nil {
			now.Error = err.Error()
		}
		if cfg, err := config.LoadWithoutHooks(); err == nil {
			now.EchoRemoval = config.VoiceFrontendOf(cfg) != config.VoiceFrontendOff
		}
		here := map[string]bool{}
		for _, c := range known {
			here[c.ID] = true
			if looking[c.ID] == nil {
				each, stop := context.WithCancel(ctx)
				looking[c.ID] = stop
				views[c.ID] = computerView{State: "looking", Open: []openView{}, Saved: []savedView{}}
				asking.Go(func() { ask(each, c.ID) })
			}
			view := views[c.ID]
			view.Computer = c
			now.Computers = append(now.Computers, view)
		}
		if err == nil {
			for id, stop := range looking {
				if !here[id] {
					stop()
					delete(looking, id)
					delete(views, id)
				}
			}
		}
		if told == nil || !reflect.DeepEqual(*told, now) {
			tell(now)
			told = &now
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(listEvery):
		case a := <-answers:
			switch {
			case looking[a.id] == nil:
			case !a.slow:
				views[a.id] = viewComputer(connect.Computer{}, a.there, a.err)
			case views[a.id].State == "ready":
				views[a.id] = computerView{State: "looking", Open: []openView{}, Saved: []savedView{}}
			}
		}
	}
}

// elsewhere answers the computer_ requests. handled is false for any other.
func (h *host) elsewhere(ctx context.Context, r request, o *output) (handled bool) {
	if h.computers == nil {
		h.computers = engine.OtherComputers()
	}
	computers := h.computers
	switch r.Method {
	case "computers_watch":
		h.computersWatch.stop()
		if r.Enabled {
			h.computersWatch.start(ctx, func(ctx context.Context) {
				watchComputers(ctx, computers, &h.endings, func(v computersView) { o.event("computers", v) })
			})
		}
		o.reply(r, nil, nil)
	case "nearby_watch":
		h.nearbyWatch.stop()
		if r.Enabled {
			h.nearbyWatch.start(ctx, func(ctx context.Context) {
				for search := range computers.Nearby(ctx) {
					o.event("nearby", search)
				}
			})
		}
		o.reply(r, nil, nil)
	case "computer_ask":
		h.jobs.run(ctx, o, r, func(ctx context.Context) (any, error) {
			name := strings.TrimSpace(r.Text)
			if name == "" {
				name = computers.DeviceName()
			}
			var to connect.Computer
			asked, err := computers.Ask(ctx, r.ComputerID, name)
			if err == nil {
				o.event("asked", map[string]any{"request": r.ID, "name": asked.Name, "digits": asked.Digits})
				to, err = asked.Wait(ctx)
			}
			if why, ok := errors.AsType[*connect.Error](err); ok && ctx.Err() == nil {
				// Not a failure to dismiss: the screen says it where it asked.
				return map[string]any{"refused": why}, nil
			}
			return to, err
		})
	case "computer_pair":
		h.jobs.run(ctx, o, r, func(ctx context.Context) (any, error) {
			address, code := connect.ParsePairing(r.Address + " " + r.Code)
			if code == "" {
				code = strings.TrimSpace(r.Code)
			}
			switch {
			case address == "":
				return nil, errors.New("Enter the address the other computer shows")
			case code == "":
				return nil, errors.New("Enter the code the other computer shows")
			}
			name := strings.TrimSpace(r.Text)
			if name == "" {
				name = computers.DeviceName()
			}
			return computers.Pair(ctx, address, code, name)
		})
	case "computer_forget":
		o.reply(r, nil, computers.Forget(r.ComputerID))
	default:
		return false
	}
	return true
}
