package playback

import (
	"sync"
	"time"
)

// virtualPeriod is how often a virtual loudspeaker asks for sound.
const virtualPeriod = 10 * time.Millisecond

// NewVirtualPlayer is a Player with no loudspeaker. Everything else is the
// real thing: the sound is asked for in real time, and sink is given what a
// loudspeaker would have been, mono S16LE, silence included. For tests and
// recorded demos. sink must return promptly and not keep pcm.
func NewVirtualPlayer(sink func(pcm []byte, rate int, at time.Time)) *Player {
	p := NewPlayerWithDevice("")
	p.testOpen = func(rate int) (nativeOutput, int, int, error) {
		out := &virtualOutput{done: make(chan struct{}), gone: make(chan struct{})}
		go out.run(p, rate, sink)
		return out, rate, 1, nil
	}
	return p
}

type virtualOutput struct {
	done, gone chan struct{}
	once       sync.Once
}

func (o *virtualOutput) Stop() error {
	o.once.Do(func() { close(o.done) })
	<-o.gone
	return nil
}

func (o *virtualOutput) Uninit() {}

func (o *virtualOutput) run(p *Player, rate int, sink func([]byte, int, time.Time)) {
	defer close(o.gone)
	tick := time.NewTicker(virtualPeriod)
	defer tick.Stop()
	start, played := time.Now(), 0
	for {
		select {
		case <-o.done:
			return
		case <-tick.C:
		}
		// By the clock and not by ticks, which are dropped on a busy machine.
		due := int(time.Since(start) * time.Duration(rate) / time.Second)
		pcm := make([]byte, 2*(due-played))
		at := start.Add(time.Duration(played) * time.Second / time.Duration(rate))
		played = due
		if len(pcm) == 0 {
			continue
		}
		p.observeCallback(time.Now())
		p.onData(pcm, nil, uint32(len(pcm)/2))
		sink(pcm, rate, at)
	}
}
