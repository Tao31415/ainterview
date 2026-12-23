package audio

import (
	"encoding/binary"
	"math"
)

// ResampleLinear resamples mono S16LE PCM from inRate to outRate using linear
// interpolation. It is used to bring provider PCM (e.g. 24kHz TTS) up to the
// 48kHz rate required by the Opus encoder.
func ResampleLinear(pcm []byte, inRate, outRate int) []byte {
	inSamples := len(pcm) / 2
	if inSamples == 0 {
		return []byte{}
	}
	if inRate <= 0 || outRate <= 0 || inRate == outRate {
		return append([]byte(nil), pcm[:inSamples*2]...)
	}
	outSamples := int(math.Round(float64(inSamples) * float64(outRate) / float64(inRate)))
	if outSamples <= 0 {
		return []byte{}
	}
	out := make([]byte, outSamples*2)
	for i := 0; i < outSamples; i++ {
		pos := float64(i) * float64(inRate) / float64(outRate)
		idx := int(pos)
		frac := pos - float64(idx)
		if idx >= inSamples-1 {
			binary.LittleEndian.PutUint16(out[i*2:], uint16(s16At(pcm, inSamples-1)))
			continue
		}
		s0 := float64(s16At(pcm, idx))
		s1 := float64(s16At(pcm, idx+1))
		value := s0 + (s1-s0)*frac
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(math.Round(value))))
	}
	return out
}

func s16At(pcm []byte, idx int) int16 {
	return int16(binary.LittleEndian.Uint16(pcm[idx*2:]))
}

// StreamResampler incrementally resamples mono S16LE PCM while retaining the
// interpolation state between chunks.
type StreamResampler struct {
	inRate  int
	outRate int
	step    float64
	buf     []int16
	pos     float64
}

// NewStreamResampler creates a streaming resampler from inRate to outRate.
func NewStreamResampler(inRate, outRate int) *StreamResampler {
	if inRate <= 0 {
		inRate = 24000
	}
	if outRate <= 0 {
		outRate = 48000
	}
	return &StreamResampler{
		inRate:  inRate,
		outRate: outRate,
		step:    float64(inRate) / float64(outRate),
	}
}

// Feed resamples the next PCM chunk and returns whatever output is ready.
func (r *StreamResampler) Feed(pcm []byte) []byte {
	if len(pcm) < 2 {
		return []byte{}
	}
	if r.inRate == r.outRate {
		return append([]byte(nil), pcm[:len(pcm)/2*2]...)
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		r.buf = append(r.buf, int16(binary.LittleEndian.Uint16(pcm[i:])))
	}
	var out []byte
	for {
		idx := int(math.Floor(r.pos))
		if idx+1 >= len(r.buf) {
			break
		}
		frac := r.pos - float64(idx)
		value := float64(r.buf[idx]) + (float64(r.buf[idx+1])-float64(r.buf[idx]))*frac
		out = appendS16(out, int16(math.Round(value)))
		r.pos += r.step
	}
	drop := int(math.Floor(r.pos))
	if drop > len(r.buf) {
		drop = len(r.buf)
	}
	if drop > 0 {
		r.buf = append([]int16(nil), r.buf[drop:]...)
		r.pos -= float64(drop)
	}
	return out
}

// Flush emits the remaining output using the last input sample as extension.
func (r *StreamResampler) Flush() []byte {
	defer func() {
		r.buf = nil
		r.pos = 0
	}()
	if r.inRate == r.outRate || len(r.buf) == 0 {
		return nil
	}
	var out []byte
	last := r.buf[len(r.buf)-1]
	for r.pos < float64(len(r.buf)) {
		out = appendS16(out, last)
		r.pos += r.step
	}
	return out
}

func appendS16(out []byte, value int16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], uint16(value))
	return append(out, b[:]...)
}
