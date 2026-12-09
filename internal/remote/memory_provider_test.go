package remote

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

type memoryObject struct {
	data       []byte
	revision   string
	modifiedMS int64
}

// MemoryProvider is a deterministic in-memory StorageProvider used by unit
// tests and conflict simulations. Hooks are synchronous test seams.
type MemoryProvider struct {
	mu           sync.RWMutex
	objects      map[string]*memoryObject
	nextRev      uint64
	now          func() time.Time
	BeforePutCAS func(path string)
	FailError    error
}

func NewMemoryProvider() *MemoryProvider {
	return &MemoryProvider{objects: make(map[string]*memoryObject), now: time.Now}
}
func (m *MemoryProvider) fail() error { return m.FailError }
func (m *MemoryProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	if err := m.fail(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	paths := make([]string, 0, len(m.objects))
	for path := range m.objects {
		if pathUnderPrefix(path, prefix) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	out := make([]ListedObject, 0, len(paths))
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out = append(out, ListedObject{Path: path, Meta: memoryMeta(m.objects[path])})
	}
	return out, nil
}
func (m *MemoryProvider) Get(ctx context.Context, path string) ([]byte, ObjectMeta, error) {
	return m.GetRange(ctx, path, 0, ^uint64(0))
}
func (m *MemoryProvider) GetRange(ctx context.Context, path string, offset, length uint64) ([]byte, ObjectMeta, error) {
	if err := ValidateObjectPath(path); err != nil {
		return nil, ObjectMeta{}, err
	}
	if err := m.fail(); err != nil {
		return nil, ObjectMeta{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.objects[path]
	if !ok {
		return nil, ObjectMeta{}, ErrNotFound
	}
	if offset >= uint64(len(obj.data)) {
		if offset > uint64(len(obj.data)) || length != 0 {
			return nil, ObjectMeta{}, fmt.Errorf("%w: range starts beyond object end", ErrIntegrity)
		}
		return []byte{}, memoryMeta(obj), nil
	}
	end := uint64(len(obj.data))
	if length < end-offset {
		end = offset + length
	}
	if err := ctx.Err(); err != nil {
		return nil, ObjectMeta{}, err
	}
	return append([]byte(nil), obj.data[offset:end]...), memoryMeta(obj), nil
}
func memoryMeta(obj *memoryObject) ObjectMeta {
	return ObjectMeta{Size: uint64(len(obj.data)), Revision: obj.revision, ETag: obj.revision, ModifiedAtMS: obj.modifiedMS}
}
func (m *MemoryProvider) PutImmutable(ctx context.Context, path string, data []byte) (ObjectMeta, error) {
	return m.putCAS(ctx, path, data, nil, true)
}
func (m *MemoryProvider) PutCAS(ctx context.Context, path string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	return m.putCAS(ctx, path, data, expectedRevision, false)
}
func (m *MemoryProvider) putCAS(ctx context.Context, path string, data []byte, expectedRevision *string, immutable bool) (ObjectMeta, error) {
	if err := ValidateObjectPath(path); err != nil {
		return ObjectMeta{}, err
	}
	if err := m.fail(); err != nil {
		return ObjectMeta{}, err
	}
	if m.BeforePutCAS != nil && !immutable {
		m.BeforePutCAS(path)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, exists := m.objects[path]
	if (immutable && exists) || (expectedRevision == nil && !immutable && exists) || (expectedRevision != nil && (!exists || obj.revision != *expectedRevision)) {
		return ObjectMeta{}, ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return ObjectMeta{}, err
	}
	return m.putLocked(path, data), nil
}
func (m *MemoryProvider) putLocked(path string, data []byte) ObjectMeta {
	m.nextRev++
	obj := &memoryObject{data: append([]byte(nil), data...), revision: fmt.Sprintf("mem-%d", m.nextRev), modifiedMS: m.now().UnixMilli()}
	m.objects[path] = obj
	return memoryMeta(obj)
}
func (m *MemoryProvider) Delete(ctx context.Context, path string) error {
	if err := ValidateObjectPath(path); err != nil {
		return err
	}
	if err := m.fail(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, path)
	return nil
}
func (m *MemoryProvider) EnsureDir(ctx context.Context, path string) error {
	if path != "" {
		if err := validatePrefix(path); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.fail()
}
func (m *MemoryProvider) TestConnection(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.fail()
}

// Snapshot returns a deep copy of the memory store for tests.
func (m *MemoryProvider) Snapshot() map[string][]byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string][]byte, len(m.objects))
	for path, obj := range m.objects {
		out[path] = append([]byte(nil), obj.data...)
	}
	return out
}

// PutDirect mutates the store without CAS so tests can model a competing writer.
func (m *MemoryProvider) PutDirect(path string, data []byte) ObjectMeta {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.putLocked(path, data)
}
