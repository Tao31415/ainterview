package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func sinePCM(samples int, sampleRate int, freq float64) []byte {
	out := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		v := int16(12000 * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func TestOpusEncoderDecoderRoundtrip(t *testing.T) {
	enc, err := NewOpusEncoder()
	if err != nil {
		t.Fatalf("NewOpusEncoder: %v", err)
	}
	frame := sinePCM(OpusFrameSamples, OpusSampleRate, 440)
	packets, err := enc.Encode(frame)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(packets) != 1 || len(packets[0]) == 0 {
		t.Fatalf("expected 1 non-empty packet, got %d", len(packets))
	}

	dec, err := NewOpusDecoder(16000)
	if err != nil {
		t.Fatalf("NewOpusDecoder: %v", err)
	}
	pcm, err := dec.Decode(packets[0])
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(pcm) != 320*2 {
		t.Fatalf("expected 640 bytes (20ms at 16kHz), got %d", len(pcm))
	}
	var energy float64
	for i := 0; i+1 < len(pcm); i += 2 {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		energy += s * s
	}
	if energy == 0 {
		t.Fatalf("expected non-zero decoded audio energy")
	}
}

func TestOpusEncoderPadsPartialFrame(t *testing.T) {
	enc, err := NewOpusEncoder()
	if err != nil {
		t.Fatalf("NewOpusEncoder: %v", err)
	}
	// 10ms of audio should be padded into one 20ms Opus frame.
	packets, err := enc.Encode(sinePCM(480, OpusSampleRate, 440))
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(packets) != 1 || len(packets[0]) == 0 {
		t.Fatalf("expected 1 non-empty packet, got %d", len(packets))
	}
}

func TestOpusEncoderRejectsOddPCM(t *testing.T) {
	enc, err := NewOpusEncoder()
	if err != nil {
		t.Fatalf("NewOpusEncoder: %v", err)
	}
	if _, err := enc.Encode([]byte{1, 2, 3}); err == nil {
		t.Fatalf("expected error for odd PCM length")
	}
}

func TestOpusStreamEncoderEmitsFramesIncrementally(t *testing.T) {
	enc, err := NewOpusStreamEncoder()
	if err != nil {
		t.Fatalf("NewOpusStreamEncoder: %v", err)
	}
	frame := sinePCM(OpusFrameSamples, OpusSampleRate, 440)

	packets, err := enc.Feed(frame[:960])
	if err != nil {
		t.Fatalf("Feed half: %v", err)
	}
	if len(packets) != 0 {
		t.Fatalf("expected no packet for half frame, got %d", len(packets))
	}
	packets, err = enc.Feed(frame[960:])
	if err != nil {
		t.Fatalf("Feed rest: %v", err)
	}
	if len(packets) != 1 || len(packets[0]) == 0 {
		t.Fatalf("expected one Opus packet, got %d", len(packets))
	}
	if _, err := enc.Feed(frame[:480]); err != nil {
		t.Fatalf("Feed partial: %v", err)
	}
	packets, err = enc.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(packets) != 1 {
		t.Fatalf("expected one flushed packet, got %d", len(packets))
	}
}
