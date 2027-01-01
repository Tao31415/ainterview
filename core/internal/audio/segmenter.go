package audio

import (
	"hash/crc32"

	"github.com/Tao31415/ainterview/core/internal/config"
)

// Recording identifies a half-open interval in the session's mono S16LE file.
// CRC32 detects accidental replacements, including reuse of an old offset
// if recording resumes after the original file was removed or truncated.
type Recording struct {
	SampleRate int    `json:"sample_rate"`
	Start      int64  `json:"start_sample"`
	End        int64  `json:"end_sample"`
	CRC32      uint32 `json:"crc32"`
}

// ASR receives only voiced frames. Playback also includes any intervening
// silence. Freeze both at the same endpoint, before recognition can race.
type Utterance struct {
	PCM       []byte
	Recording Recording
}

type Segmenter struct {
	vad              *VAD
	sampleRate       int
	silenceThreshold int
	silenceCount     int
	current          Utterance
	nextSample       int64
	checksum         uint32
}

func NewSegmenter(cfg config.VADConfig) *Segmenter {
	return &Segmenter{
		vad:              NewVAD(cfg.Threshold),
		sampleRate:       cfg.SampleRate,
		silenceThreshold: cfg.SilenceMS * cfg.SampleRate / 1000,
	}
}

// Append takes the actual file position of a decoded frame, or -1 on write
// failure. Onset may fire again after a short pause within the same answer.
func (s *Segmenter) Append(chunk []byte, start int64) (onset bool, utterance Utterance) {
	speech, onset := s.vad.Process(chunk)
	if len(s.current.PCM) == 0 {
		if !speech {
			return false, Utterance{}
		}
		s.nextSample = start
		s.current.Recording = Recording{SampleRate: s.sampleRate, Start: start}
	}
	samples := len(chunk) / 2
	if start < 0 || start != s.nextSample {
		// A gap inside the utterance invalidates only its recording. A
		// failure in trailing endpoint silence cannot affect the last span.
		s.nextSample = -1
	} else {
		s.nextSample += int64(samples)
		s.checksum = crc32.Update(s.checksum, crc32.IEEETable, chunk)
	}
	if speech {
		s.current.PCM = append(s.current.PCM, chunk...)
		s.current.Recording.End = s.nextSample
		s.current.Recording.CRC32 = s.checksum
		s.silenceCount = 0
		return onset, Utterance{}
	}
	s.silenceCount += samples
	if s.silenceCount >= s.silenceThreshold {
		return false, s.Flush()
	}
	return false, Utterance{}
}

// VoicedSamples returns zero on silence, even before the endpoint. An
// unconfirmed onset must be continuous. Append keeps the first frame and
// the real recording offsets while the controller decides whether to accept.
func (s *Segmenter) VoicedSamples() int {
	if !s.vad.inSpeech {
		return 0
	}
	return len(s.current.PCM) / 2
}

// Flush also handles ending the session before the silence threshold.
func (s *Segmenter) Flush() Utterance {
	u := s.current
	s.current = Utterance{}
	s.checksum = 0
	s.silenceCount = 0
	s.vad.inSpeech = false
	return u
}
