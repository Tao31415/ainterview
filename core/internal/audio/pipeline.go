package audio

import "context"

// Pipeline processes uplink audio chunks and produces downlink audio.
//
// Slice 3 uses a loopback: each uplink chunk is echoed back as downlink,
// which verifies the full capture -> uplink -> Core -> downlink -> playback
// path with real audio before real VAD/ASR/TTS are wired in later slices.
type Pipeline struct{}

// NewPipeline creates an audio pipeline.
func NewPipeline() *Pipeline {
	return &Pipeline{}
}

// Process handles one uplink audio chunk and returns the downlink audio to
// send back to the UI. Slice 3 echoes the chunk unchanged (loopback).
func (p *Pipeline) Process(_ context.Context, chunk []byte) []byte {
	return chunk
}
