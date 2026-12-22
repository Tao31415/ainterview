package audio

import (
	"context"
	"bytes"
	"testing"
)

func TestPipelineLoopbackEchoesChunk(t *testing.T) {
	p := NewPipeline()
	chunk := []byte{0x01, 0x02, 0x03, 0x04}

	got := p.Process(context.Background(), chunk)
	if !bytes.Equal(got, chunk) {
		t.Fatalf("expected loopback to echo chunk, got %v", got)
	}
}
