package audio

import (
	"encoding/binary"
	"testing"
)

func TestResampleLinearUpsamples(t *testing.T) {
	in := make([]byte, 4)
	binary.LittleEndian.PutUint16(in[0:], 0)
	binary.LittleEndian.PutUint16(in[2:], 16384)

	out := ResampleLinear(in, 24000, 48000)
	if len(out) != 8 {
		t.Fatalf("expected 8 bytes, got %d", len(out))
	}
	got := []int16{
		int16(binary.LittleEndian.Uint16(out[0:])),
		int16(binary.LittleEndian.Uint16(out[2:])),
		int16(binary.LittleEndian.Uint16(out[4:])),
		int16(binary.LittleEndian.Uint16(out[6:])),
	}
	want := []int16{0, 8192, 16384, 16384}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d: got %d, want %d (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestResampleLinearNoopSameRate(t *testing.T) {
	in := []byte{0x01, 0x02, 0x03, 0x04}
	out := ResampleLinear(in, 16000, 16000)
	if string(out) != string(in) {
		t.Fatalf("expected unchanged PCM, got %v", out)
	}
}

func TestStreamResamplerMatchesWhole(t *testing.T) {
	in := sinePCM(2400, 24000, 440)
	resampler := NewStreamResampler(24000, 48000)
	var got []byte
	for _, chunk := range [][]byte{in[:900], in[900:2300], in[2300:]} {
		got = append(got, resampler.Feed(chunk)...)
	}
	got = append(got, resampler.Flush()...)
	want := ResampleLinear(in, 24000, 48000)
	if len(got) != len(want) {
		t.Fatalf("expected %d bytes, got %d", len(want), len(got))
	}
	for i := 0; i+1 < len(want); i += 2 {
		g := int16(binary.LittleEndian.Uint16(got[i:]))
		w := int16(binary.LittleEndian.Uint16(want[i:]))
		diff := int(g) - int(w)
		if diff < 0 {
			diff = -diff
		}
		if diff > 2 {
			t.Fatalf("sample %d mismatch: got %d want %d", i/2, g, w)
		}
	}
}

func TestStreamResamplerSameRate(t *testing.T) {
	in := []byte{0x01, 0x02, 0x03, 0x04}
	r := NewStreamResampler(48000, 48000)
	if got := r.Feed(in); string(got) != string(in) {
		t.Fatalf("expected passthrough, got %v", got)
	}
	if got := r.Flush(); len(got) != 0 {
		t.Fatalf("expected empty flush, got %v", got)
	}
}
