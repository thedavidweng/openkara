package remote

import (
	"encoding/json"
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

func (s *Service) mutateStateJournal(rt *libraryRuntime, durability stateDurability, mutate func(*libraryState)) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	mutate(&rt.state)
	return s.writeStateJournalLocked(rt, durability)
}
