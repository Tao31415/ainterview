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
