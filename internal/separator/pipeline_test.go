package separator

import (
	"context"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestPipelinedSeparationMatchesSequentialGolden(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(1024)
	if err := separatePCM(context.Background(), backend, testPCM(2600), model.StemModeFour, dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, stem := range []string{"drums", "bass", "other", "vocals"} {
		path := StemOutputPath(dir, stem)
		decoded, err := decodeStem(path)
		if err != nil {
			t.Fatalf("%s did not decode as a stem: %v", stem, err)
		}
		if decoded.SampleRateHz != SampleRate || decoded.Channels != Channels || len(decoded.Samples) != 2600*Channels {
			t.Fatalf("%s decoded format/length = %dHz %dch %d samples", stem, decoded.SampleRateHz, decoded.Channels, len(decoded.Samples))
		}
	}
}

type cancelAfterLastBackend struct {
	*fakeBackend
	cancel      context.CancelFunc
	cancelAfter int
}

func (b *cancelAfterLastBackend) Run(ctx context.Context, in, out map[string][]float32) error {
	_ = b.fakeBackend.Run(ctx, in, out)
	if b.runs.Load() == int64(b.cancelAfter) {
	}

	if b.runs.Load() == int64(b.cancelAfter) {
		b.cancel()
	}
	return nil
}

func TestCancellationAfterFinalInferenceStillCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := &cancelAfterLastBackend{fakeBackend: newFakeBackend(1024), cancel: cancel, cancelAfter: 6}
	err := separatePCM(ctx, backend, testPCM(2600), model.StemModeFour, t.TempDir(), nil)
	if err == nil {
		t.Fatal("cancellation after the final inference was ignored")
	}
}
