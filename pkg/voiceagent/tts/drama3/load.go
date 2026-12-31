package drama3

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// load is an engine starting behind a conversation.
type load struct {
	since time.Time
	over  chan struct{}
	err   error // set before over closes
}

// OpenChat is NewChat without the wait. Reading 25 GB takes a minute from an
// external drive, and the conversation can be typed in meanwhile.
func OpenChat(cfg *config.Config) (*Provider, func(), error) {
	modelsDir, voice, err := configuredVoice(cfg)
	if err != nil {
		return nil, nil, err
	}
	if missing := config.Drama3Missing(modelsDir); missing != "" {
		return nil, nil, fail(tts.ProviderErrorUnavailable, fmt.Errorf("the Drama 3 %s is not installed: run `obey-voice models ensure --drama-3`", missing))
	}
	p := &Provider{modelsDir: modelsDir, voice: voice, keep: config.Drama3Keep(cfg), live: true, yields: chatModelIsHere(cfg)}
	return p, p.loadBehind(p.connect), nil
}

// loadBehind runs connect in the background. The function it returns ends the
// provider, and the wait for a load still going.
func (p *Provider) loadBehind(connect func(context.Context) error) func() {
	ctx, cancel := context.WithCancel(context.Background())
	p.load = &load{since: time.Now(), over: make(chan struct{})}
	go func() {
		defer close(p.load.over)
		p.load.err = connect(ctx)
	}()
	return func() {
		cancel()
		<-p.load.over
		if p.load.err == nil {
			p.close()
		}
	}
}

// Loading reports when a load still going began, and a channel that closes
// when it ends.
func (p *Provider) Loading() (time.Time, <-chan struct{}) {
	if p.load == nil {
		return time.Time{}, nil
	}
	return p.load.since, p.load.over
}

// LoadError is why the load failed, once it is over.
func (p *Provider) LoadError() error {
	if p.load == nil {
		return nil
	}
	select {
	case <-p.load.over:
		return p.load.err
	default:
		return nil
	}
}

func (p *Provider) loaded() bool {
	if p.load == nil {
		return true
	}
	select {
	case <-p.load.over:
		return p.load.err == nil
	default:
		return false
	}
}

func (p *Provider) wait(ctx context.Context) error {
	if p.load == nil {
		return nil
	}
	select {
	case <-p.load.over:
		return p.load.err
	case <-ctx.Done():
		return fail(tts.ProviderErrorCanceled, errors.Join(errors.New("the voice is still loading"), ctx.Err()))
	}
}
