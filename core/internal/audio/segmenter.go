package audio

import "github.com/Tao31415/ainterview/core/internal/config"

// Segmenter accumulates uplink speech and detects the end of an utterance. It
// combines VAD speech onset (which drives barge-in) with a fixed silence-
// duration endpoint (ADR 0016): speech frames are buffered until enough
// silence has followed, then the buffered utterance is returned for
// transcription.
type Segmenter struct {
	vad              *VAD
	silenceThreshold int
	silenceCount     int
	buf              []byte
	inSpeech         bool
}

// NewSegmenter creates a segmenter from VAD configuration.
func NewSegmenter(cfg config.VADConfig) *Segmenter {
	return &Segmenter{
		vad:              NewVAD(cfg.Threshold),
		silenceThreshold: cfg.SilenceMS * cfg.SampleRate / 1000,
	}
}

// Append feeds one 16-bit PCM chunk. It returns onset (true when speech just
// started, used for barge-in) and utterance (non-empty when the utterance just
// ended, holding its PCM samples).
func (s *Segmenter) Append(chunk []byte) (onset bool, utterance []byte) {
	speech, onset := s.vad.Process(chunk)
	if speech {
		s.buf = append(s.buf, chunk...)
		s.inSpeech = true
		s.silenceCount = 0
		return onset, nil
	}
	if s.inSpeech {
		s.silenceCount += len(chunk) / 2
		if s.silenceCount >= s.silenceThreshold {
			return false, s.Flush()
		}
	}
	return false, nil
}

// Flush hands the current utterance to ASR without waiting for trailing silence.
func (s *Segmenter) Flush() []byte {
	pcm := s.buf
	s.buf = nil
	s.inSpeech = false
	s.silenceCount = 0
	s.vad.inSpeech = false
	return pcm
}
