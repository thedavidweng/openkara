package remote

import (
	"context"

	"github.com/thedavidweng/openkara/internal/model"
	"io"
	"sync"
	"testing"
	"time"
)

type blockingOwnershipStore struct {
	*benchRemoteStore
	slowPath  string
	fastPath  string
	release   chan struct{}
	fastDone  chan struct{}
	closeOnce sync.Once

	ownedMu sync.Mutex
	owned   map[string]string
}

func (s *blockingOwnershipStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if path == s.slowPath {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-s.release:
		}
	}
	rev, err := s.benchRemoteStore.Put(ctx, path, r, size, ifRev)
	if err != nil {
		return "", err
	}
	s.ownedMu.Lock()
	s.owned[path] = rev
	s.ownedMu.Unlock()
	if path == s.fastPath {
		s.closeOnce.Do(func() { close(s.fastDone) })
	}
	return rev, nil
}

func (s *blockingOwnershipStore) OwnedObjectIDs() map[string]string {
	s.ownedMu.Lock()
	defer s.ownedMu.Unlock()
	out := make(map[string]string, len(s.owned))
	for path, id := range s.owned {
		out[path] = id
	}
	return out
}

func (s *blockingOwnershipStore) SetOwnedObjectIDs(ids map[string]string) {
	s.ownedMu.Lock()
	defer s.ownedMu.Unlock()
	s.owned = make(map[string]string, len(ids))
	for path, id := range ids {
		s.owned[path] = id
	}
}

func TestPublishJournalsObjectOwnershipBeforeOrderedCommit(t *testing.T) {
	ctx := context.Background()
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return NewFileStore(t.TempDir()), nil }
	lib := registerCloud(t, svc, "ownership")
	mediaRoot := svc.liveRoot(lib.ID)
	addSong(t, mediaRoot, mediaRoot, "slow", "Slow")
	addSong(t, mediaRoot, mediaRoot, "fast", "Fast")
	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	store := &blockingOwnershipStore{
		benchRemoteStore: newBenchRemoteStore(0),
		slowPath:         "media/slow.mp3",
		fastPath:         "media/fast.mp3",
		release:          make(chan struct{}),
		fastDone:         make(chan struct{}),
		owned:            map[string]string{},
	}
	rt.store = store
	errCh := make(chan error, 1)
	go func() { errCh <- svc.publishRuntime(ctx, rt, false) }()

	var releaseOnce sync.Once
	releaseSlow := func() { releaseOnce.Do(func() { close(store.release) }) }
	defer releaseSlow()
	select {
	case <-store.fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("fast upload did not finish")
	}

	statePath := svc.statePath(lib.ID)
	deadline := time.Now().Add(2 * time.Second)
	for {
		state := loadState(statePath)
		if state.OwnedObjectIDs["media/fast.mp3"] != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ownership was not journaled before the ordered commit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	releaseSlow()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}
