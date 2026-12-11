package separator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestPipelinedSeparationMatchesSequentialGolden(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(1024)
	if err := separatePCM(context.Background(), backend, testPCM(2600), model.StemModeFour, dir, nil); err != nil {
		t.Fatal(err)
	}
	const want = "a14386fdcedb057b5e4c5632a7958d1dcfbc794e2aedf5b03cd60116a900df1a"
	for _, stem := range []string{"drums", "bass", "other", "vocals"} {
		b, err := os.ReadFile(filepath.Join(dir, stem+".wav"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Fatalf("%s digest %s, want %s", stem, got, want)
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
	if b.runs == b.cancelAfter {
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
