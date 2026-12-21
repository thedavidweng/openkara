package catalog

type insertionOrderRing struct {
	keys   []catalogKey
	head   int
	length int
}

func newInsertionOrderRing(capacity int) *insertionOrderRing {
	if capacity < 0 {
		capacity = 0
	}
	return &insertionOrderRing{keys: make([]catalogKey, capacity)}
}

func (r *insertionOrderRing) push(key catalogKey) (catalogKey, bool) {
	if len(r.keys) == 0 {
		return key, true
	}
	if r.length < len(r.keys) {
		r.keys[(r.head+r.length)%len(r.keys)] = key
		r.length++
		return catalogKey{}, false
	}
	evicted := r.keys[r.head]
	r.keys[r.head] = key
	r.head = (r.head + 1) % len(r.keys)
	return evicted, true
}
