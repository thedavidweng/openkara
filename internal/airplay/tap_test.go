package airplay

import "testing"

func TestAudioTapPadsSilence(t *testing.T) {
	tap := NewAudioTap(2)
	got := tap.Drain44100(3)
	if len(got) != 6 {
		t.Fatalf("len=%d, want 6", len(got))
	}
	for i, sample := range got {
		if sample != 0 {
			t.Fatalf("sample %d=%v, want silence", i, sample)
		}
	}
}

func TestAudioTapPassesStereoAndKeepsRemainder(t *testing.T) {
	tap := NewAudioTap(2)
	tap.PushInterleaved(44100, 2, []float32{1, 2, 3, 4, 5, 6})
	first := tap.Drain44100(2)
	if len(first) != 4 || first[0] != 1 || first[1] != 2 || first[2] != 3 || first[3] != 4 {
		t.Fatalf("first=%v", first)
	}
	second := tap.Drain44100(2)
	if second[0] != 5 || second[1] != 6 || second[2] != 0 || second[3] != 0 {
		t.Fatalf("second=%v", second)
	}
}

func TestAudioTapResamplesTo44100(t *testing.T) {
	tap := NewAudioTap(2)
	samples := make([]float32, 480*2)
	for i := range samples {
		samples[i] = 0.5
	}
	tap.PushInterleaved(48000, 2, samples)
	got := tap.Drain44100(441)
	if len(got) != 882 {
		t.Fatalf("len=%d, want 882", len(got))
	}
	if got[0] != 0.5 || got[880] != 0.5 {
		t.Fatalf("resampled endpoints=%v,%v", got[0], got[880])
	}
}

func TestAudioTapResetDropsQueuedAudio(t *testing.T) {
	tap := NewAudioTap(2)
	tap.PushInterleaved(44100, 2, []float32{1, 1})
	tap.Reset()
	got := tap.Drain44100(1)
	if got[0] != 0 || got[1] != 0 {
		t.Fatalf("got=%v, want silence", got)
	}
}
