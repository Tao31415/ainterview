package audio

import (
	"context"
	"bytes"
	"testing"
)

func TestPipelineLoopbackEchoesChunk(t *testing.T) {
	p := NewPipeline()
	chunk := []byte{0x01, 0x02, 0x03, 0x04}

	got, _ := p.Process(context.Background(), chunk)
	if !bytes.Equal(got, chunk) {
		t.Fatalf("expected loopback to echo chunk, got %v", got)
	}
}

func TestPipelineEmitsBargeInOnSpeechOnset(t *testing.T) {
	p := NewPipeline()

	// Silence chunk first: no barge-in.
	silence := int16Samples([]int16{0, 0, 0, 0})
	_, events := p.Process(context.Background(), silence)
	if len(events) != 0 {
		t.Fatalf("expected no events on silence, got %v", events)
	}

	// Speech chunk: barge-in emitted on onset.
	speech := int16Samples([]int16{10000, -10000, 10000, -10000})
	_, events = p.Process(context.Background(), speech)
	if len(events) != 1 || events[0].Type != EventBargeIn {
		t.Fatalf("expected barge-in event on speech onset, got %v", events)
	}

	// Continued speech: no new onset.
	_, events = p.Process(context.Background(), speech)
	if len(events) != 0 {
		t.Fatalf("expected no new onset during continued speech, got %v", events)
	}
}

func int16Samples(samples []int16) []byte {
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		buf[i*2] = byte(s)
		buf[i*2+1] = byte(s >> 8)
	}
	return buf
}
