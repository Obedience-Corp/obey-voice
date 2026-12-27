package pipeline

import (
	"fmt"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// VoiceLoading reports since when the voice has been loading, if it still is.
// Until it is done, replies are text.
func (p *Pipeline) VoiceLoading() (since time.Time, ok bool) {
	primary, _ := p.ttsProviders()
	since, _, ok = tts.StillLoading(primary)
	return since, ok
}

// VoiceLoadFailure is the error of a voice that failed to load, which a host
// attaching to the events only then has missed.
func (p *Pipeline) VoiceLoadFailure() (events.Error, bool) {
	primary, _ := p.ttsProviders()
	if l, ok := primary.(tts.BackgroundLoader); ok && l.LoadError() != nil {
		return voiceLoadFailed(l.LoadError()), true
	}
	return events.Error{}, false
}

func voiceLoadFailed(err error) events.Error {
	return events.Error{Stage: "tts", Message: fmt.Sprintf("the voice could not be loaded, so replies are text only: %v", err)}
}

// finishVoiceLoad gives the conversation what it went without while its voice
// loaded: the acknowledgement clips, and results held for want of sound.
func (p *Pipeline) finishVoiceLoad(voice tts.Provider, over <-chan struct{}) {
	<-over
	p.ttsMu.Lock()
	if p.TTS != voice {
		p.ttsMu.Unlock()
		return
	}
	err := voice.(tts.BackgroundLoader).LoadError()
	var build func()
	if err == nil {
		build = p.prepareBackchannelLocked()
	}
	p.ttsMu.Unlock()
	if err != nil {
		p.emit(voiceLoadFailed(err))
		return
	}
	p.emit(events.VoiceReady{})
	p.RecoverCompletionOutput()
	if build != nil {
		build()
	}
}
