package main

import (
	"context"
	"errors"

	engine "github.com/Obedience-Corp/obey-voice/cmd/obey-voice/cmd"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Letting other devices use this computer. internal/hostctl does all of it,
// for the terminal app and the command too: this passes it to the screen.

// hostStatus is hostctl.Status with its times as Unix seconds.
type hostStatus struct {
	hostctl.Status
	Code    *hostCode    `json:"code"`
	Devices []hostDevice `json:"devices"`
	// InUse is the status in a few words: see hostctl.Status.InUse.
	InUse string `json:"in_use"`
	// Keys is what a background host may lack: see hostctl.KeysNoteFor.
	Keys string `json:"keys,omitempty"`
	// Error is why the status itself could not be read.
	Error string `json:"error,omitempty"`
}

type hostCode struct {
	hostctl.Code
	Expires int64 `json:"expires"`
	// Squares is the QR code: see hostctl.Code.Squares.
	Squares []string `json:"squares"`
}

type hostDevice struct {
	hostctl.Device
	Paired   int64 `json:"paired"`
	LastSeen int64 `json:"last_seen"`
}

func viewHost(u hostctl.Update) hostStatus {
	s := hostStatus{Status: u.Status, Devices: []hostDevice{}, InUse: u.Status.InUse()}
	if u.Err != nil {
		s.Error = u.Err.Error()
	}
	if c := u.Status.Code; c != nil {
		s.Code = &hostCode{*c, c.Expires.Unix(), c.Squares()}
	}
	for _, d := range u.Status.Devices {
		s.Devices = append(s.Devices, hostDevice{d, d.Paired.Unix(), d.LastSeen.Unix()})
	}
	if s.On && s.Background {
		if cfg, err := config.LoadRaw(); err == nil {
			profiles, _ := persona.List()
			s.Keys = hostctl.KeysNoteFor(s.ShellKeys, cfg, profiles)
		}
	}
	return s
}

// hosting answers the host_ requests. handled is false for any other.
func (h *host) hosting(ctx context.Context, r request, o *output) (handled bool) {
	control := engine.HostControl
	if h.control != nil {
		control = h.control
	}
	do := func(run func(context.Context, *hostctl.Host) (any, error)) {
		h.jobs.run(ctx, o, r, func(ctx context.Context) (any, error) {
			this, err := control()
			if err != nil {
				return nil, err
			}
			return run(ctx, this)
		})
	}
	switch r.Method {
	case "host_watch":
		h.hostWatch.stop()
		if r.Enabled {
			this, err := control()
			if err != nil {
				o.reply(r, nil, err)
				return true
			}
			h.hostWatch.start(ctx, func(ctx context.Context) {
				for update := range this.Watch(ctx) {
					o.event("host", viewHost(update))
				}
			})
		}
		o.reply(r, nil, nil)
	case "host_attend":
		// For as long as the screen that shows a device asking is on view.
		h.hostAttend.stop()
		if r.Enabled {
			this, err := control()
			if err != nil {
				o.reply(r, nil, err)
				return true
			}
			h.hostAttend.start(ctx, this.Attend)
		}
		o.reply(r, nil, nil)
	case "host_answer":
		// Only a click on Allow or Don't allow sends this.
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			return nil, this.Answer(ctx, r.Request, r.Enabled)
		})
	case "host_disconnect":
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			closed, err := this.Disconnect(ctx, r.DeviceID)
			return map[string]int{"closed": closed}, err
		})
	case "host_on":
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			if r.Port != 0 {
				if err := this.OnPort(r.Port); err != nil {
					return nil, err
				}
			}
			err := this.TurnOn(ctx)
			if busy, ok := errors.AsType[*hostctl.PortError](err); ok {
				// Not a failure to dismiss: the screen offers the free port.
				return map[string]any{"port_in_use": busy}, nil
			}
			return nil, err
		})
	case "host_off":
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			ended, err := this.TurnOff(ctx)
			return map[string]int{"ended": ended}, err
		})
	case "host_login":
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			return nil, this.SetAtLogin(ctx, r.Enabled)
		})
	case "host_code":
		do(func(ctx context.Context, this *hostctl.Host) (any, error) {
			// The watch shows it. A reply is no place for a code.
			_, err := this.Code(ctx, r.Enabled)
			return nil, err
		})
	case "host_allow":
		// Only a click on Allow or Stop allowing sends this.
		do(func(_ context.Context, this *hostctl.Host) (any, error) {
			if r.Enabled {
				return nil, this.Allow(r.DeviceID)
			}
			return nil, this.Disallow(r.DeviceID)
		})
	case "host_remove":
		do(func(_ context.Context, this *hostctl.Host) (any, error) { return nil, this.Remove(r.DeviceID) })
	default:
		return false
	}
	return true
}
