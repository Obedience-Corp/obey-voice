package playback

import "time"

func (p *Player) onData(outputSamples, inputSamples []byte, frameCount uint32) {
	callbackAt := time.Now()
	clearBytes(outputSamples)
	p.observedPeriodFrames.Store(int32(frameCount))
	hundredths := p.volumeHundredths.Load()

	p.mu.Lock()
	channels := p.channels
	if channels <= 0 {
		channels = playbackChannels
	}
	monoNeed := int(frameCount) * 2
	if cap(p.monoScratch) < monoNeed {
		p.monoScratch = make([]byte, monoNeed)
	} else {
		p.monoScratch = p.monoScratch[:monoNeed]
	}
	monoBuf := p.monoScratch
	debug := p.debug
	ingress := p.aecIngress
	deviceRate := p.sampleRate
	p.mu.Unlock()
	clearBytes(monoBuf)

	framesRemaining := int(frameCount)
	monoOffset := 0
	writtenFrames := 0
	active := false
	defer func() {
		if p.keepAwakeOn.Load() {
			keepOutputAwake(outputSamples[writtenFrames*channels*2:], channels, &p.keepAwake)
		}
		p.recording.PublishS16(monoBuf, deviceRate, callbackAt)
		if active && debug != nil {
			debug.captureCallback(outputSamples, int(frameCount), writtenFrames)
		}
		// Callback-safe AEC handoff: copy into a pooled slot only (no alloc,
		// no Frontend mutex). Worker resamples with preserved phase and pushes.
		// The complete callback buffer is the render timeline: it includes
		// silence when idle and the zero-padded tail after a short segment. AEC
		// must advance through those intervals or its reference clock falls
		// behind the capture stream between spoken segments.
		if ingress != nil {
			ingress.TryEnqueueS16(monoBuf, deviceRate)
		}
	}()

	for framesRemaining > 0 {
		segment := p.currentSegment()
		if segment == nil {
			p.playing.Store(false)
			return
		}
		active = true

		var written int
		var finished bool
		if !segment.attempt.Write(func() {
			written, finished = segment.writeTo(monoBuf[monoOffset:], framesRemaining)
			applyVolumeS16(monoBuf[monoOffset:monoOffset+written*2], written, hundredths)
			expandMonoS16LE(monoBuf[monoOffset:monoOffset+written*2], written, channels, outputSamples[writtenFrames*channels*2:])
			if written > 0 && segment.attempt.Render != nil {
				segment.attempt.Render.Observe(time.Now())
			}
		}) {
			segment.interrupt()
			finished = true
		}
		if written == 0 {
			if finished {
				p.finishSegment(segment)
				continue
			}

			p.playing.Store(false)
			return
		}

		p.playing.Store(true)
		writtenFrames += written
		monoOffset += written * 2
		framesRemaining -= written

		if finished {
			p.finishSegment(segment)
		}
	}
}

// keepOutputAwake fills the frames no speech was written to with noise one
// step either side of zero, about 90 dB below full scale.
//
// Some DACs mute their output after a run of exactly-zero samples and take a
// few hundred milliseconds to unmute once sound returns: a FiiO BTR7 dropped
// the first word of every reply, and a one-word reply whole. The stream stays
// open between replies, so what the device saw was unbroken digital silence.
// Noise this small is not heard and is never zero for long.
//
// Only the device hears it. The echo canceller's reference and the recording
// are taken from the mono buffer, which stays silent. Channels past the first
// two stay zero, as they do during speech. state belongs to the callback: no
// lock, no allocation.
//
// It is off unless asked for (output_keep_awake): a DAC that never mutes also
// never hides its own hiss.
func keepOutputAwake(out []byte, channels int, state *uint32) {
	if channels <= 0 {
		return
	}
	x := *state
	if x == 0 {
		x = 0x9e3779b9
	}
	width := channels * 2
	for base := 0; base+width <= len(out); base += width {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		var lo, hi byte
		switch x % 3 {
		case 0:
			lo, hi = 0xff, 0xff // -1
		case 1:
			lo = 1 // +1
		}
		out[base], out[base+1] = lo, hi
		if channels > 1 {
			out[base+2], out[base+3] = lo, hi
		}
	}
	*state = x
}

// expandMonoS16LE writes mono S16LE frames into an interleaved multi-channel
// S16LE buffer. Channel 0 (and channel 1 when present) carry the mono signal;
// additional channels are left silent so multi-channel devices do not play
// garbage on rear/height buses.
func expandMonoS16LE(mono []byte, frames, channels int, out []byte) {
	if frames <= 0 || channels <= 0 {
		return
	}
	if channels == 1 {
		copy(out, mono[:frames*2])
		return
	}
	for i := 0; i < frames; i++ {
		s0 := mono[i*2]
		s1 := mono[i*2+1]
		base := i * channels * 2
		// Front L
		out[base] = s0
		out[base+1] = s1
		if channels > 1 {
			// Front R (duplicate mono)
			out[base+2] = s0
			out[base+3] = s1
		}
		// Remaining channels stay 0 from clearBytes.
	}
}

func (p *Player) currentSegment() *playbackSegment {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.current == nil && len(p.queue) > 0 {
		p.current = p.queue[0]
		p.queue = p.queue[1:]
	}

	return p.current
}

func (p *Player) finishSegment(segment *playbackSegment) {
	p.mu.Lock()
	if p.current == segment {
		p.current = nil
	}
	hasMore := p.current != nil || len(p.queue) > 0
	p.mu.Unlock()

	if !hasMore {
		p.playing.Store(false)
	}

	segment.complete()
}
