package audio

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
)

// ReadWAVFloat32 reads a WAV as mono float32 samples: 16, 24 or 32-bit PCM, or
// 32-bit float.
func ReadWAVFloat32(path string) ([]float32, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, 0, fmt.Errorf("stat wav: %w", err)
	}
	fileSize := fi.Size()

	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return nil, 0, fmt.Errorf("read wav header: %w", err)
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return nil, 0, fmt.Errorf("unsupported wav header")
	}

	var sampleRate int
	var audioFormat, bitsPerSample uint16
	var channels uint16
	var data []byte

	for {
		var chunkHeader [8]byte
		if _, err := io.ReadFull(f, chunkHeader[:]); err != nil {
			if err == io.EOF {
				break
			}
			return nil, 0, fmt.Errorf("read wav chunk header: %w", err)
		}

		chunkID := string(chunkHeader[0:4])
		chunkSize := binary.LittleEndian.Uint32(chunkHeader[4:8])

		// Reject sizes beyond the file's remaining bytes before allocating.
		pos, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, 0, fmt.Errorf("seek wav: %w", err)
		}
		if remaining := fileSize - pos; int64(chunkSize) > remaining {
			return nil, 0, fmt.Errorf("wav chunk %s declares %d bytes but only %d remain", chunkID, chunkSize, remaining)
		}

		payload := make([]byte, chunkSize)
		if _, err := io.ReadFull(f, payload); err != nil {
			return nil, 0, fmt.Errorf("read wav chunk %s: %w", chunkID, err)
		}

		switch chunkID {
		case "fmt ":
			if len(payload) < 16 {
				return nil, 0, fmt.Errorf("invalid fmt chunk")
			}
			audioFormat = binary.LittleEndian.Uint16(payload[0:2])
			channels = binary.LittleEndian.Uint16(payload[2:4])
			sampleRate = int(binary.LittleEndian.Uint32(payload[4:8]))
			bitsPerSample = binary.LittleEndian.Uint16(payload[14:16])
			if audioFormat == wavFormatExtensible && len(payload) >= 26 {
				audioFormat = binary.LittleEndian.Uint16(payload[24:26])
			}
		case "data":
			data = payload
		}

		if chunkSize%2 == 1 {
			if _, err := f.Seek(1, io.SeekCurrent); err != nil {
				return nil, 0, fmt.Errorf("seek wav padding: %w", err)
			}
		}
	}

	if sampleRate == 0 || len(data) == 0 {
		return nil, 0, fmt.Errorf("missing wav fmt/data chunks")
	}
	if channels == 0 {
		return nil, 0, fmt.Errorf("invalid wav channel count 0")
	}
	decode, err := wavSampleDecoder(audioFormat, bitsPerSample)
	if err != nil {
		return nil, 0, err
	}

	sampleBytes := int(bitsPerSample) / 8
	frameBytes := int(channels) * sampleBytes
	if len(data)%frameBytes != 0 {
		return nil, 0, fmt.Errorf("wav data length %d is not a whole number of %d-channel frames", len(data), channels)
	}
	frames := len(data) / frameBytes
	samples := make([]float32, frames)
	// Downmix multi-channel captures to mono by averaging so crackle analysis
	// and fixture loaders can share one reader. Stereo device-output.wav from
	// the player is the common multi-channel case.
	for i := range samples {
		var sum float32
		base := i * frameBytes
		for ch := range int(channels) {
			sum += decode(data[base+ch*sampleBytes:])
		}
		samples[i] = sum / float32(channels)
	}
	return samples, sampleRate, nil
}

const (
	wavFormatPCM        = 1
	wavFormatFloat      = 3
	wavFormatExtensible = 0xFFFE
)

// wavSampleDecoder reads one sample of the given format. Field recorders save
// 24-bit or 32-bit float, whose samples may exceed 1.0.
func wavSampleDecoder(format, bits uint16) (func([]byte) float32, error) {
	switch {
	case format == wavFormatPCM && bits == 16:
		return func(b []byte) float32 {
			return float32(int16(binary.LittleEndian.Uint16(b))) / float32(math.MaxInt16)
		}, nil
	case format == wavFormatPCM && bits == 24:
		return func(b []byte) float32 {
			return float32(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24)) / (1 << 31)
		}, nil
	case format == wavFormatPCM && bits == 32:
		return func(b []byte) float32 { return float32(int32(binary.LittleEndian.Uint32(b))) / (1 << 31) }, nil
	case format == wavFormatFloat && bits == 32:
		return func(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }, nil
	case format != wavFormatPCM && format != wavFormatFloat:
		return nil, fmt.Errorf("unsupported wav format %d", format)
	default:
		return nil, fmt.Errorf("unsupported wav bit depth %d", bits)
	}
}

// WriteWAVFloat32 writes mono float32 PCM to a 16-bit PCM WAV file.
func WriteWAVFloat32(path string, sampleRate int, samples []float32) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	dataSize := uint32(len(samples) * 2)
	riffSize := 36 + dataSize

	write := func(value any) error {
		return binary.Write(f, binary.LittleEndian, value)
	}

	if _, err := f.Write([]byte("RIFF")); err != nil {
		return err
	}
	if err := write(riffSize); err != nil {
		return err
	}
	if _, err := f.Write([]byte("WAVE")); err != nil {
		return err
	}
	if _, err := f.Write([]byte("fmt ")); err != nil {
		return err
	}
	if err := write(uint32(16)); err != nil {
		return err
	}
	if err := write(uint16(1)); err != nil {
		return err
	}
	if err := write(uint16(1)); err != nil {
		return err
	}
	if err := write(uint32(sampleRate)); err != nil {
		return err
	}
	if err := write(uint32(sampleRate * 2)); err != nil {
		return err
	}
	if err := write(uint16(2)); err != nil {
		return err
	}
	if err := write(uint16(16)); err != nil {
		return err
	}
	if _, err := f.Write([]byte("data")); err != nil {
		return err
	}
	if err := write(dataSize); err != nil {
		return err
	}

	for _, sample := range samples {
		clamped := clampFloat(float64(sample), -1.0, 1.0)
		value := int16(clamped * float64(math.MaxInt16))
		if err := write(value); err != nil {
			return err
		}
	}

	return nil
}
