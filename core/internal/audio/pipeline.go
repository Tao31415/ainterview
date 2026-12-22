package audio

import "context"

// Event is a signal emitted by the audio pipeline to the transport layer.
type Event struct {
	Type string
}

// EventBargeIn signals that the user started speaking, which should interrupt
// any ongoing TTS playback.
const EventBargeIn = "barge-in"

// Pipeline processes uplink audio chunks and produces downlink audio.
//
// Slice 3/5 keep a loopback: each uplink chunk is echoed back as downlink,
// which verifies the full capture -> uplink -> Core -> downlink -> playback
// path with real audio. Slice 5 adds VAD on the uplink chunk and emits a
// barge-in event on speech onset.
type Pipeline struct {
	vad *VAD
}

// NewPipeline creates an audio pipeline.
func NewPipeline() *Pipeline {
	return &Pipeline{vad: NewVAD(defaultVADThreshold)}
}

// Process handles one uplink audio chunk and returns the downlink audio to
// send back to the UI, plus any events (e.g. barge-in on speech onset).
func (p *Pipeline) Process(_ context.Context, chunk []byte) (downlink []byte, events []Event) {
	_, onset := p.vad.Process(chunk)
	downlink = chunk
	if onset {
		events = append(events, Event{Type: EventBargeIn})
	}
	return downlink, events
}
