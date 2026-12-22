package audio

import "testing"

func TestVADDetectsSpeechAndOnset(t *testing.T) {
	v := NewVAD(500)

	speech, onset := v.Process(int16Samples([]int16{10000, -10000, 10000, -10000}))
	if !speech || !onset {
		t.Fatalf("expected speech onset, got speech=%v onset=%v", speech, onset)
	}

	speech, onset = v.Process(int16Samples([]int16{10000, -10000, 10000, -10000}))
	if !speech || onset {
		t.Fatalf("expected continued speech without onset, got speech=%v onset=%v", speech, onset)
	}

	speech, onset = v.Process(int16Samples([]int16{0, 0, 0, 0}))
	if speech || onset {
		t.Fatalf("expected silence, got speech=%v onset=%v", speech, onset)
	}

	speech, onset = v.Process(int16Samples([]int16{10000, -10000, 10000, -10000}))
	if !speech || !onset {
		t.Fatalf("expected speech onset after silence, got speech=%v onset=%v", speech, onset)
	}
}
