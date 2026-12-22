package audio

import "math"

// defaultVADThreshold is the RMS energy above which a chunk is considered speech.
const defaultVADThreshold = 500.0

// VAD (voice activity detection) decides whether a PCM chunk contains speech
// using an energy (RMS) threshold. It is stateful: it reports speech onset
// (the silence -> speech transition), which drives barge-in.
//
// It is a dependency-free, pure-Go implementation; a model-based VAD (e.g.
// silero-vad) can replace it later without changing the pipeline contract.
type VAD struct {
	threshold float64
	inSpeech  bool
}

// NewVAD creates a VAD with the given RMS threshold.
func NewVAD(threshold float64) *VAD {
	return &VAD{threshold: threshold}
}

// Process analyzes one 16-bit PCM chunk and returns whether speech is present
// and whether this chunk marks a speech onset (transition into speech).
func (v *VAD) Process(chunk []byte) (speech bool, onset bool) {
	speech = v.rms(chunk) > v.threshold
	onset = speech && !v.inSpeech
	v.inSpeech = speech
	return speech, onset
}

// rms computes the root-mean-square amplitude of a 16-bit PCM chunk.
func (v *VAD) rms(chunk []byte) float64 {
	if len(chunk) < 2 {
		return 0
	}
	samples := len(chunk) / 2
	var sum float64
	for i := 0; i < len(chunk); i += 2 {
		sample := int16(chunk[i]) | int16(chunk[i+1])<<8
		sum += float64(sample) * float64(sample)
	}
	return math.Sqrt(sum / float64(samples))
}
