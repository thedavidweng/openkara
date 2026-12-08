package audio

import (
	"fmt"
	"sort"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type QueueCoordinator struct {
	mu       sync.Mutex
	items    []model.QueueItem
	history  []string
	rotation model.RotationState
	nextID   uint64
	onChange func(queue []model.QueueItem, history []string)
}

func NewQueueCoordinator() *QueueCoordinator {
	return &QueueCoordinator{rotation: model.RotationState{Mode: model.RotationRoundRobin}}
}

func (q *QueueCoordinator) SetOnChange(callback func([]model.QueueItem, []string)) {
	q.mu.Lock()
	q.onChange = callback
	q.mu.Unlock()
}

func (q *QueueCoordinator) snapshotLocked() ([]model.QueueItem, []string) {
	return append([]model.QueueItem(nil), q.items...), append([]string(nil), q.history...)
}

func (q *QueueCoordinator) publishLocked() {
	if q.onChange != nil {
		items, history := q.snapshotLocked()
		callback := q.onChange
		go callback(items, history)
	}
}

func (q *QueueCoordinator) prepareItemLocked(item model.QueueItem, useRotation bool) model.QueueItem {
	q.nextID++
	if item.ID == "" {
		item.ID = fmt.Sprintf("queue-%d", q.nextID)
	}
	if useRotation && item.Singer == nil && q.rotation.Active && len(q.rotation.SingerNames) > 0 {
		singer := q.rotation.SingerNames[min(max(q.rotation.CurrentIndex, 0), len(q.rotation.SingerNames)-1)]
		item.Singer = &singer
		if q.rotation.Mode == model.RotationRoundRobin {
			q.rotation.CurrentIndex = (q.rotation.CurrentIndex + 1) % len(q.rotation.SingerNames)
		}
	}
	return item
}

func (q *QueueCoordinator) removeSongLocked(songID string) {
	for i := 0; i < len(q.items); i++ {
		if q.items[i].SongID == songID {
			q.items = append(q.items[:i], q.items[i+1:]...)
			i--
		}
	}
}

func (q *QueueCoordinator) Add(item model.QueueItem) model.QueueItem {
	q.mu.Lock()
	for _, existing := range q.items {
		if existing.SongID == item.SongID {
			q.mu.Unlock()
			return existing
		}
	}
	item = q.prepareItemLocked(item, true)
	q.items = append(q.items, item)
	q.publishLocked()
	q.mu.Unlock()
	return item
}

func (q *QueueCoordinator) PlayNext(item model.QueueItem) model.QueueItem {
	q.mu.Lock()
	q.removeSongLocked(item.SongID)
	item = q.prepareItemLocked(item, true)
	q.items = append([]model.QueueItem{item}, q.items...)
	q.publishLocked()
	q.mu.Unlock()
	return item
}

// pushFront reinserts an interrupted song without consuming a rotation turn.
func (q *QueueCoordinator) pushFront(item model.QueueItem) model.QueueItem {
	q.mu.Lock()
	q.removeSongLocked(item.SongID)
	item = q.prepareItemLocked(item, false)
	q.items = append([]model.QueueItem{item}, q.items...)
	q.publishLocked()
	q.mu.Unlock()
	return item
}

func (q *QueueCoordinator) Remove(entryID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, item := range q.items {
		if item.ID == entryID {
			q.items = append(q.items[:i], q.items[i+1:]...)
			q.publishLocked()
			return true
		}
	}
	return false
}

func (q *QueueCoordinator) Reorder(entryID string, newIndex int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if newIndex < 0 || newIndex >= len(q.items) {
		return false
	}
	oldIndex := -1
	for i, item := range q.items {
		if item.ID == entryID {
			oldIndex = i
			break
		}
	}
	if oldIndex < 0 {
		return false
	}
	item := q.items[oldIndex]
	q.items = append(q.items[:oldIndex], q.items[oldIndex+1:]...)
	if newIndex > len(q.items) {
		newIndex = len(q.items)
	}
	q.items = append(q.items[:newIndex], append([]model.QueueItem{item}, q.items[newIndex:]...)...)
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) SetOrder(entryIDs []string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(entryIDs) != len(q.items) {
		return false
	}
	rank := make(map[string]int, len(entryIDs))
	for index, id := range entryIDs {
		if id == "" {
			return false
		}
		if _, duplicate := rank[id]; duplicate {
			return false
		}
		rank[id] = index
	}
	for _, item := range q.items {
		if _, ok := rank[item.ID]; !ok {
			return false
		}
	}
	ordered := append([]model.QueueItem(nil), q.items...)
	sort.SliceStable(ordered, func(i, j int) bool { return rank[ordered[i].ID] < rank[ordered[j].ID] })
	q.items = ordered
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) Clear() {
	q.mu.Lock()
	q.items = nil
	q.publishLocked()
	q.mu.Unlock()
}

func (q *QueueCoordinator) Snapshot() ([]model.QueueItem, []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snapshotLocked()
}

func (q *QueueCoordinator) Peek() *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	item := q.items[0]
	return &item
}

func (q *QueueCoordinator) Pop() *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	item := q.items[0]
	q.items = q.items[1:]
	q.publishLocked()
	return &item
}

func (q *QueueCoordinator) PopIfEntry(entryID string) *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 || q.items[0].ID != entryID {
		return nil
	}
	item := q.items[0]
	q.items = q.items[1:]
	q.publishLocked()
	return &item
}

func (q *QueueCoordinator) PushHistory(songID string) {
	q.mu.Lock()
	q.history = append(q.history, songID)
	q.publishLocked()
	q.mu.Unlock()
}

func (q *QueueCoordinator) PeekHistory() *string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.history) == 0 {
		return nil
	}
	last := q.history[len(q.history)-1]
	return &last
}

func (q *QueueCoordinator) PopHistory() *string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.history) == 0 {
		return nil
	}
	last := q.history[len(q.history)-1]
	q.history = q.history[:len(q.history)-1]
	q.publishLocked()
	return &last
}

func (q *QueueCoordinator) AssignSinger(entryID string, singer *string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.items {
		if q.items[i].ID == entryID {
			q.items[i].Singer = singer
			q.publishLocked()
			return true
		}
	}
	return false
}

func (q *QueueCoordinator) Rotation() model.RotationState {
	q.mu.Lock()
	defer q.mu.Unlock()
	state := q.rotation
	state.SingerNames = append([]string(nil), state.SingerNames...)
	return state
}

func (q *QueueCoordinator) SetRotationSingers(singers []string) {
	q.mu.Lock()
	q.rotation.SingerNames = append([]string(nil), singers...)
	if len(singers) == 0 {
		q.rotation.CurrentIndex = 0
	} else {
		q.rotation.CurrentIndex %= len(singers)
	}
	q.mu.Unlock()
}

func (q *QueueCoordinator) SetRotationMode(mode model.RotationMode) {
	q.mu.Lock()
	q.rotation.Mode = mode
	q.mu.Unlock()
}

func (q *QueueCoordinator) SetRotationActive(active bool) {
	q.mu.Lock()
	q.rotation.Active = active
	q.mu.Unlock()
}

func (q *QueueCoordinator) AdvanceRotation() {
	q.mu.Lock()
	if len(q.rotation.SingerNames) > 0 {
		q.rotation.CurrentIndex = (q.rotation.CurrentIndex + 1) % len(q.rotation.SingerNames)
	}
	q.mu.Unlock()
}
