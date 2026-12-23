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
