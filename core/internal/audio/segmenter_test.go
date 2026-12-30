package audio

import (
	"bytes"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestSegmenterDetectsUtteranceEnd(t *testing.T) {
	// 10ms at 1000Hz = 10 samples of silence ends an utterance.
	s := NewSegmenter(config.VADConfig{Threshold: 500, SilenceMS: 10, SampleRate: 1000})

	speech := int16Samples([]int16{10000, -10000, 10000, -10000})
	onset, utterance := s.Append(speech, 0)
	if !onset {
		t.Fatalf("expected onset on first speech chunk")
	}
	if len(utterance.PCM) != 0 {
		t.Fatalf("expected no utterance yet, got %v", utterance)
	}

	silence := int16Samples([]int16{0, 0, 0, 0})
	onset, utterance = s.Append(silence, 4)
	if onset || len(utterance.PCM) != 0 {
		t.Fatalf("expected utterance still open, got onset=%v utterance=%v", onset, utterance)
	}

	moreSilence := int16Samples([]int16{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	onset, utterance = s.Append(moreSilence, 8)
	if onset {
		t.Fatalf("expected no onset on silence")
	}
	if !bytes.Equal(utterance.PCM, speech) {
		t.Fatalf("expected buffered speech %v, got %v", speech, utterance)
	}
}

func TestSegmenterIgnoresSilenceWithoutSpeech(t *testing.T) {
	s := NewSegmenter(config.VADConfig{Threshold: 500, SilenceMS: 10, SampleRate: 1000})
	silence := int16Samples([]int16{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	onset, utterance := s.Append(silence, 4)
	if onset || len(utterance.PCM) != 0 {
		t.Fatalf("expected nothing on leading silence, got onset=%v utterance=%v", onset, utterance)
	}
}

func TestSegmenterRecordingGap(t *testing.T) {
	s := NewSegmenter(config.VADConfig{Threshold: 500, SilenceMS: 60, SampleRate: 16000})
	voice := int16Samples([]int16{1600, 1600})
	pause := make([]byte, 4)
	s.Append(voice, 10)
	s.Append(pause, -1)
	s.Append(voice, 12)
	first := s.Flush()
	if !bytes.Equal(first.PCM, bytes.Repeat(voice, 2)) || first.Recording.End != -1 {
		t.Fatal("a failed write within speech must invalidate playback and preserve recognition")
	}
	s.Append(voice, 14)
	s.Append(pause, -1)
	second := s.Flush()
	if second.Recording.Start != 14 || second.Recording.End != 16 || second.Recording.SampleRate != 16000 {
		t.Fatal("a failed write after speech invalidated a complete clip")
	}
}
