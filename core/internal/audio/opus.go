package audio

import (
	"encoding/binary"
	"fmt"

	pionopus "github.com/pion/opus"
)

// Wire Opus format: 48kHz mono, 20ms frames, 24kbps (ADR 0017).
const (
	OpusSampleRate   = 48000
	OpusFrameSamples = 960
	OpusBitrate      = 24000

	maxOpusPacketMS   = 120
	maxOpusPacketSize = 4096
)

// OpusEncoder encodes 48kHz mono S16LE PCM into 20ms Opus packets.
type OpusEncoder struct {
	enc *pionopus.Encoder
}

// NewOpusEncoder creates a pure-Go Opus encoder tuned for voice.
func NewOpusEncoder() (*OpusEncoder, error) {
	enc, err := pionopus.NewEncoder(
		pionopus.WithSampleRate(OpusSampleRate),
		pionopus.WithChannels(1),
		pionopus.WithBitrate(OpusBitrate),
		pionopus.WithApplication(pionopus.ApplicationVoIP),
	)
	if err != nil {
		return nil, fmt.Errorf("opus encoder: %w", err)
	}
	return &OpusEncoder{enc: enc}, nil
}

// Encode splits 48kHz mono S16LE PCM into 20ms Opus packets. A trailing partial
// frame is zero-padded to a full 20ms frame.
func (e *OpusEncoder) Encode(pcm []byte) ([][]byte, error) {
	if len(pcm)%2 != 0 {
		return nil, fmt.Errorf("opus encode: odd pcm length %d", len(pcm))
	}
	if len(pcm) == 0 {
		return nil, nil
	}
	frameBytes := OpusFrameSamples * 2
	out := make([]byte, maxOpusPacketSize)
	var packets [][]byte
	for off := 0; off < len(pcm); off += frameBytes {
		end := off + frameBytes
		frame := pcm[off:min(end, len(pcm))]
		if len(frame) < frameBytes {
			padded := make([]byte, frameBytes)
			copy(padded, frame)
			frame = padded
		}
		n, err := e.enc.Encode(frame, out)
		if err != nil {
			return nil, fmt.Errorf("opus encode: %w", err)
		}
		packets = append(packets, append([]byte(nil), out[:n]...))
	}
	return packets, nil
}

// OpusDecoder decodes Opus packets into mono S16LE PCM at the configured rate.
type OpusDecoder struct {
	dec *pionopus.Decoder
	out []int16
}

// NewOpusDecoder creates a pure-Go Opus decoder that outputs mono PCM at
// sampleRate (8/12/16/24/48kHz).
func NewOpusDecoder(sampleRate int) (*OpusDecoder, error) {
	dec, err := pionopus.NewDecoderWithOutput(sampleRate, 1)
	if err != nil {
		return nil, fmt.Errorf("opus decoder: %w", err)
	}
	return &OpusDecoder{
		dec: &dec,
		out: make([]int16, sampleRate*maxOpusPacketMS/1000),
	}, nil
}

// Decode decodes one Opus packet into S16LE PCM at the decoder's output rate.
func (d *OpusDecoder) Decode(packet []byte) ([]byte, error) {
	samples, err := d.dec.DecodeToInt16(packet, d.out)
	if err != nil {
		return nil, fmt.Errorf("opus decode: %w", err)
	}
	return s16leBytes(d.out[:samples]), nil
}

func s16leBytes(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	return out
}

// OpusStreamEncoder incrementally encodes 48kHz mono S16LE PCM into 20ms Opus
// packets as chunks arrive.
type OpusStreamEncoder struct {
	enc     *OpusEncoder
	pending []byte
}

// NewOpusStreamEncoder creates a streaming Opus encoder.
func NewOpusStreamEncoder() (*OpusStreamEncoder, error) {
	enc, err := NewOpusEncoder()
	if err != nil {
		return nil, err
	}
	return &OpusStreamEncoder{enc: enc}, nil
}

// Feed buffers PCM and returns every complete 20ms Opus packet now available.
func (e *OpusStreamEncoder) Feed(pcm []byte) ([][]byte, error) {
	if len(pcm)%2 != 0 {
		return nil, fmt.Errorf("opus stream encode: odd pcm length %d", len(pcm))
	}
	if len(pcm) == 0 {
		return nil, nil
	}
	e.pending = append(e.pending, pcm...)
	frameBytes := OpusFrameSamples * 2
	consumed := 0
	var packets [][]byte
	for len(e.pending)-consumed >= frameBytes {
		batch, err := e.enc.Encode(e.pending[consumed : consumed+frameBytes])
		if err != nil {
			return nil, err
		}
		packets = append(packets, batch...)
		consumed += frameBytes
	}
	if consumed > 0 {
		e.pending = append([]byte(nil), e.pending[consumed:]...)
	}
	return packets, nil
}

// Flush encodes any remaining partial frame (zero-padded to 20ms).
func (e *OpusStreamEncoder) Flush() ([][]byte, error) {
	if len(e.pending) == 0 {
		return nil, nil
	}
	pending := e.pending
	e.pending = nil
	batch, err := e.enc.Encode(pending)
	if err != nil {
		return nil, err
	}
	return batch, nil
}
