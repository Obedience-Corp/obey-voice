//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// otherDevices is what the start menu needs for the user's other computers.
// Nil for another product, which has neither command.
func otherDevices() *appTUI.Devices {
	if !config.IsObeyVoice() {
		return nil
	}
	control, err := hostControl()
	if err != nil {
		return nil
	}
	return &appTUI.Devices{Host: control, Computers: OtherComputers(), Open: openElsewhere}
}

func openElsewhere(ctx context.Context, to *connect.Conversation, talk bool) (end appTUI.WindowEnd, err error) {
	var sound window.Sound
	if talk {
		cfg, err := loadConversationSettings()
		if err == nil {
			sound, err = window.NewSound(cfg, connectSoundScript, connectSoundOut)
		}
		if err != nil {
			return end, fmt.Errorf("the sound of this computer cannot be used: %w. Turn off Talk and listen here to type only", err)
		}
	}
	closed, err := window.Run(ctx, to, sound)
	if why, ok := errors.AsType[*connect.Error](err); ok {
		return end, why
	}
	return appTUI.WindowEnd{Left: closed.How == agentlink.Left, Why: closed.Why, Saved: closed.Saved != ""}, err
}
