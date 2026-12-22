package linksound

import (
	"encoding/binary"
	"math"
	"time"
)

// toPCM is samples as S16LE.
func toPCM(samples []float32) []byte {
	pcm := make([]byte, 2*len(samples))
	for i, s := range samples {
		v := math.Round(float64(max(-1, min(1, s))) * math.MaxInt16)
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(v)))
	}
	return pcm
}

func fromPCM(pcm []byte) []float32 {
	samples := make([]float32, len(pcm)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / math.MaxInt16
	}
	return samples
}

func pcmLength(bytes, rate int) time.Duration {
	if rate <= 0 {
		return 0
	}
	return time.Duration(bytes/2) * time.Second / time.Duration(rate)
}
