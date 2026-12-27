package pipeline

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

type loadingTTS struct {
	fakeTTS
	since time.Time
	over  chan struct{}
	err   error
}

func (l *loadingTTS) Loading() (time.Time, <-chan struct{}) { return l.since, l.over }
func (l *loadingTTS) YieldsToChatModel() bool               { return true }
func (l *loadingTTS) LoadError() error {
	if l.Available() {
		return nil
	}
	return l.err
}

func (l *loadingTTS) Available() bool {
	select {
	case <-l.over:
		return l.err == nil
	default:
		return false
	}
}

type warmedBrain struct {
	bargeCancelBrain
	warmed atomic.Bool
}

func (b *warmedBrain) WarmupTurn(context.Context, brain.StreamOptions) { b.warmed.Store(true) }

func TestAVoiceThatLoadsBehindTheConversation(t *testing.T) {
	for name, failure := range map[string]error{"arrives": nil, "fails": errors.New("no memory")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bus, ready, failed := events.NewBus(), 0, 0
				events.SubscribeDetachable(bus, func(events.VoiceReady) { ready++ })
				events.SubscribeDetachable(bus, func(events.Error) { failed++ })
				model := &warmedBrain{}
				p := &Pipeline{Events: bus, Brain: model}
				voice := &loadingTTS{since: time.Now(), over: make(chan struct{}), err: failure}
				p.ReplaceTTS(voice, nil)
				p.EnableBackchannel(t.Context())
				p.StartWarmup(t.Context())
				synctest.Wait()
				if _, ok := p.VoiceLoading(); !ok || p.ttsReady() || model.warmed.Load() || ready+failed != 0 {
					t.Fatalf("during the load: loading %v, ready %v, model warmed %v", ok, p.ttsReady(), model.warmed.Load())
				}
				close(voice.over)
				time.Sleep(time.Minute)
				synctest.Wait()
				_, loading := p.VoiceLoading()
				_, missed := p.VoiceLoadFailure()
				voice.mu.Lock()
				clips := len(voice.texts)
				voice.mu.Unlock()
				if loading || !model.warmed.Load() {
					t.Errorf("after the load: loading %v, model warmed %v", loading, model.warmed.Load())
				}
				if ok := failure == nil; (ready == 1) != ok || (failed == 0) != ok || missed == ok || (clips > 0) != ok {
					t.Errorf("ready %d, failed %d, failure kept %v, clips %d", ready, failed, missed, clips)
				}
			})
		})
	}
}

func TestAVoiceReplacedWhileLoadingSaysNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus, said := events.NewBus(), 0
		bus.SubscribeAll(func(events.Event) { said++ })
		p := &Pipeline{Events: bus}
		voice := &loadingTTS{over: make(chan struct{})}
		p.ReplaceTTS(voice, nil)
		p.ReplaceTTS(&fakeTTS{}, nil)
		close(voice.over)
		synctest.Wait()
		if said != 0 {
			t.Errorf("%d events for a voice nobody uses", said)
		}
	})
}
