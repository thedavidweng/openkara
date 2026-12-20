package remote

import (
	"encoding/json"
	"maps"
	"os"
	"time"
)

func loadState(path string) libraryState {
	var state libraryState
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &state)
	}
	return state
}

func saveState(path string, state libraryState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

type stateDurability uint8

const (
	critical stateDurability = iota
	progress
	final
)

const progressStateJournalDelay = 50 * time.Millisecond

// writeStateJournalLocked is the single state-durability boundary for runtime
// mutations. Critical and final transitions reach disk synchronously; progress
// mutations stay memory-current and are coalesced into a delayed write or the
// next critical/final write, so crash recovery may lose percentages but never
// committed state.
func (s *Service) writeStateJournalLocked(rt *libraryRuntime, durability stateDurability) error {
	if durability == progress {
		rt.stateJournalDirty = true
		if rt.stateJournalTimer == nil {
			rt.stateJournalTimer = time.AfterFunc(progressStateJournalDelay, func() { s.flushStateJournal(rt) })
		}
		return nil
	}
	if rt.stateJournalTimer != nil {
		rt.stateJournalTimer.Stop()
		rt.stateJournalTimer = nil
	}
	rt.stateJournalDirty = false
	return saveState(s.statePath(rt.library.ID), rt.state)
}

func (s *Service) flushStateJournal(rt *libraryRuntime) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.stateJournalTimer != nil {
		rt.stateJournalTimer.Stop()
		rt.stateJournalTimer = nil
	}
	if !rt.stateJournalDirty || rt.retired {
		return
	}
	rt.stateJournalDirty = false
	_ = saveState(s.statePath(rt.library.ID), rt.state)
}

// journalStoreObjectIDs synchronously persists provider object ownership as
// soon as an upload finishes. Unlike upload progress, these ids are deletion
// safety state: losing them can make a later cleanup treat an OpenKara object
// as foreign. MediaUploaded and upload statuses still commit in publish order.
func (s *Service) journalStoreObjectIDs(rt *libraryRuntime) error {
	if _, ok := rt.store.(rememberedObjectIDsStore); !ok {
		if _, ok := rt.store.(ownedObjectIDsStore); !ok {
			return nil
		}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	beforeObjectIDs := rt.state.ObjectIDs
	beforeOwnedIDs := rt.state.OwnedObjectIDs
	captureObjectIDs(rt.store, &rt.state)
	if maps.Equal(beforeObjectIDs, rt.state.ObjectIDs) && maps.Equal(beforeOwnedIDs, rt.state.OwnedObjectIDs) {
		return nil
	}
	return s.writeStateJournalLocked(rt, critical)
}

func (s *Service) mutateStateJournal(rt *libraryRuntime, durability stateDurability, mutate func(*libraryState)) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	mutate(&rt.state)
	return s.writeStateJournalLocked(rt, durability)
}
