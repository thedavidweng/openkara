package nativemedia

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type fixtureBackend struct {
	name string
	open func(ctx context.Context, req OpenRequest) (Object, error)
}

func (b fixtureBackend) Name() string { return b.name }
func (b fixtureBackend) Open(ctx context.Context, req OpenRequest) (Object, error) {
	return b.open(ctx, req)
}

func TestValidateRefRejectsUnsafeInputs(t *testing.T) {
	valid := []string{
		"local:track-123",
		`{"kind":"cloud","id":"i.abc123"}`,
		strings.Repeat("a", MaxRefBytes),
	}
	for _, ref := range valid {
		if err := ValidateRef(ref); err != nil {
			t.Fatalf("expected ref %q to be valid, got %v", ref[:min(len(ref), 32)], err)
		}
	}
	invalid := []string{
		"",
		strings.Repeat("a", MaxRefBytes+1),
		"line1\nline2",
		"bad\x00byte",
		"https://example.com/song.m4a",
		"openkara-stream://apple/123",
		"127.0.0.1:8080/track",
		"localhost/track",
		"media-user-token=secret",
		"X-Amz-Signature=deadbeef",
		"cookie=abc",
	}
	for _, ref := range invalid {
		if err := ValidateRef(ref); err == nil {
			t.Fatalf("expected ref %q to be rejected", ref[:min(len(ref), 32)])
		}
	}
}

func TestValidateCodecFailsClosed(t *testing.T) {
	for _, ok := range []string{"", "aac", "aac-lc", "ALAC", "mp3", "flac", "wav"} {
		if err := ValidateCodec(ok); err != nil {
			t.Fatalf("expected codec %q supported, got %v", ok, err)
		}
	}
	for _, bad := range []string{"he-aac", "he-aac-v2", "ec-3", "atmos", "video", "unknown-codec"} {
		err := ValidateCodec(bad)
		var refusal *RefusalError
		if !errors.As(err, &refusal) || refusal.Reason != model.ImportRefusalUnsupportedCodec {
			t.Fatalf("expected unsupported_codec refusal for %q, got %v", bad, err)
		}
	}
}

func TestRegistryRejectsUnknownBackendAndUnsupportedCodec(t *testing.T) {
	reg := NewRegistry()
	if _, err := reg.Open(context.Background(), OpenRequest{Backend: "missing", Ref: "ok"}); !errors.Is(err, ErrUnknownBackend) {
		t.Fatalf("expected ErrUnknownBackend, got %v", err)
	}
	if err := reg.Register(fixtureBackend{
		name: "fixture",
		open: func(ctx context.Context, req OpenRequest) (Object, error) {
			return NewProgressiveReader(ctx, ProgressiveOptions{
				MemoryOnly: true,
				Meta:       Meta{Codec: "ec-3", SizeBytes: 4},
			}, func(_ context.Context, write func([]byte) error) error {
				return write([]byte("data"))
			})
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := reg.Open(context.Background(), OpenRequest{Backend: "fixture", Ref: "track:1"})
	var refusal *RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != model.ImportRefusalUnsupportedCodec {
		t.Fatalf("expected unsupported_codec refusal, got %v", err)
	}
}

func TestProgressiveReaderStreamingSeeksAndCompleteCommit(t *testing.T) {
	releaseSecond := make(chan struct{})
	var committed atomic.Int64
	payload := append(bytes.Repeat([]byte("A"), 4096), bytes.Repeat([]byte("B"), 4096)...)

	r, err := NewProgressiveReader(context.Background(), ProgressiveOptions{
		Meta: Meta{ContentType: "audio/mp4", FileExtension: "m4a", Codec: "aac", SizeBytes: -1},
		OnComplete: func(_ io.ReaderAt, size int64) error {
			committed.Store(size)
			return nil
		},
	}, func(ctx context.Context, write func([]byte) error) error {
		if err := write(payload[:4096]); err != nil {
			return err
		}
		select {
		case <-releaseSecond:
		case <-ctx.Done():
			return ctx.Err()
		}
		return write(payload[4096:])
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	// Unknown length SeekEnd returns sentinel so decoders can initialize.
	endPos, err := r.Seek(0, io.SeekEnd)
	if err != nil || endPos < unknownLengthSentinel {
		t.Fatalf("SeekEnd unknown length = (%d, %v)", endPos, err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	// Read first chunk while second chunk is still blocked.
	first := make([]byte, 4096)
	if _, err := io.ReadFull(r, first); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, payload[:4096]) {
		t.Fatal("first chunk mismatch")
	}

	// Backward seek hits cache immediately without waiting for second chunk.
	if _, err := r.Seek(100, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, 32)
	if _, err := io.ReadFull(r, back); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back, payload[100:132]) {
		t.Fatal("backward seek mismatch")
	}

	// Forward seek blocks until second chunk arrives.
	if _, err := r.Seek(4096, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan error, 1)
	second := make([]byte, 4096)
	go func() {
		_, err := io.ReadFull(r, second)
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("forward read returned before producer wrote second chunk: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseSecond)
	if err := <-secondDone; err != nil {
		t.Fatalf("forward read failed: %v", err)
	}
	if !bytes.Equal(second, payload[4096:]) {
		t.Fatal("second chunk mismatch")
	}

	// Wait briefly for OnComplete to fire on EOF.
	deadline := time.Now().Add(2 * time.Second)
	for committed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if committed.Load() != int64(len(payload)) {
		t.Fatalf("committed = %d, want %d", committed.Load(), len(payload))
	}
}

func TestProgressiveReaderCloseUnblocksBlockedReadAndSkipsCommit(t *testing.T) {
	var committed atomic.Bool
	r, err := NewProgressiveReader(context.Background(), ProgressiveOptions{
		MemoryOnly: true,
		OnComplete: func(io.ReaderAt, int64) error {
			committed.Store(true)
			return nil
		},
	}, func(ctx context.Context, _ func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}

	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := r.Read(buf)
		readErr <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("expected ErrClosed, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked Read did not unblock on Close")
	}
	if committed.Load() {
		t.Fatal("incomplete transfer must not commit")
	}
}
