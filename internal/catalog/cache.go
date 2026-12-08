package catalog

import (
	"container/list"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type trackCache struct {
	mu       sync.Mutex
	capacity int
	items    map[string]model.StreamingTrack
	order    *list.List
	elements map[string]*list.Element
}

func newTrackCache(capacity int) *trackCache {
	return &trackCache{capacity: capacity, items: map[string]model.StreamingTrack{}, order: list.New(), elements: map[string]*list.Element{}}
}

func (c *trackCache) Insert(track model.StreamingTrack) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := key(track.SourceID, track.RemoteTrackID)
	c.items[k] = track
	if element := c.elements[k]; element != nil {
		c.order.MoveToFront(element)
	} else {
		c.elements[k] = c.order.PushFront(k)
	}
	for len(c.items) > c.capacity {
		back := c.order.Back()
		if back == nil {
			break
		}
		old := back.Value.(string)
		c.order.Remove(back)
		delete(c.elements, old)
		delete(c.items, old)
	}
}

func (c *trackCache) Get(sourceID, remoteID string) (model.StreamingTrack, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := key(sourceID, remoteID)
	track, ok := c.items[k]
	if ok {
		c.order.MoveToFront(c.elements[k])
	}
	return track, ok
}
