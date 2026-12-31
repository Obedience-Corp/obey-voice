package pipeline

import (
	"context"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// StartWarmup preloads the conversation's model in the background, so the
// first turn is not the one that pays for loading it. A brain that can be told
// the turn's routing gets the options an ordinary turn sends. The host calls
// this once the brain holds the state the first response will see.
//
// A voice still loading that shares the GPU with the model goes first, as it
// did when the conversation waited for it: it was placed by the memory that
// was free when it began.
func (p *Pipeline) StartWarmup(ctx context.Context) {
	primary, _ := p.ttsProviders()
	if _, over, ok := tts.StillLoading(primary); ok && tts.YieldsToChatModel(primary) {
		go func() {
			select {
			case <-over:
				p.warmup(ctx)
			case <-ctx.Done():
			}
		}()
		return
	}
	p.warmup(ctx)
}

func (p *Pipeline) warmup(ctx context.Context) {
	switch b := p.Brain.(type) {
	case brain.TurnWarmer:
		opts := brain.StreamOptions{
			WorkerTiers:       p.workerTierAvailability(),
			ToolsEnabled:      p.liveToolsEnabled(),
			RouterToolsPolicy: p.liveRouterToolsPolicy(),
			StrictTools:       p.liveStrictTools(),
			RouteJSON:         p.liveRouteJSON(),
			BackgroundWorker:  p.liveRouterToolsPolicy() == brain.RouterToolsDirect && p.backgroundWorkerAvailable(),
			InlineWork:        p.worksInline(),
			JobControl:        p.offersJobControl(),
			Timers:            p.keepsTimers(),
			Todos:             p.todoList(nil),
			RecordMeeting:     p.recordsMeetings(),
			AudioPlayer:       p.turnAudio(nil, true),
		}
		go b.WarmupTurn(ctx, opts)
	case brain.Warmer:
		go b.Warmup(ctx)
	}
}
