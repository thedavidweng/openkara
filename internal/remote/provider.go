package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound           = errors.New("remote object not found")
	ErrConflict           = errors.New("remote object conflict")
	ErrProviderCapability = errors.New("remote provider capability unavailable")
	ErrAuthRequired       = errors.New("remote authorization required")
	ErrIntegrity          = errors.New("remote integrity check failed")
	ErrRemoteContention   = errors.New("remote repository contention")
	ErrUnmergeable        = errors.New("remote snapshot cannot be merged")
)

// ObjectMeta is the provider-visible identity of one immutable remote object.
// Revision is opaque and provider-specific; it is only ever compared for
// equality and passed back to PutCAS.
type ObjectMeta struct {
	Size         uint64
	Revision     string
	ETag         string
	ModifiedAtMS int64
}

// ListedObject is one object below a remote repository prefix.
type ListedObject struct {
	Path string
	Meta ObjectMeta
}

// StorageProvider is the byte-level repository storage boundary. Paths are
// repository-relative, use '/', and are validated before they reach a network
// provider. PutImmutable never replaces an existing object. PutCAS replaces an
// object only when its current revision equals expectedRevision; a nil
// expected revision means the object must be absent (create-if-absent).
type StorageProvider interface {
	List(ctx context.Context, prefix string) ([]ListedObject, error)
	Get(ctx context.Context, path string) ([]byte, ObjectMeta, error)
	GetRange(ctx context.Context, path string, offset, length uint64) ([]byte, ObjectMeta, error)
	PutImmutable(ctx context.Context, path string, data []byte) (ObjectMeta, error)
	PutCAS(ctx context.Context, path string, data []byte, expectedRevision *string) (ObjectMeta, error)
	Delete(ctx context.Context, path string) error
	EnsureDir(ctx context.Context, path string) error
	TestConnection(ctx context.Context) error
}

// ValidateObjectPath rejects paths that can escape the repository namespace.
func ValidateObjectPath(path string) error {
	if path == "" || strings.ContainsAny(path, "\\\x00") {
		return fmt.Errorf("%w: invalid repository object path %q", ErrIntegrity, path)
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: invalid repository object path %q", ErrIntegrity, path)
		}
	}
	return nil
}

func validatePrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	return ValidateObjectPath(strings.TrimSuffix(prefix, "/"))
}

func pathUnderPrefix(path, prefix string) bool {
	if prefix == "" {
		return true
	}
	prefix = strings.TrimSuffix(prefix, "/")
	return strings.HasPrefix(path, prefix+"/")
}

type memoryObject struct {
	data       []byte
	revision   string
	modifiedMS int64
}

// MemoryProvider is a deterministic in-memory StorageProvider used by unit
// tests and conflict simulations. It implements exact immutable-write and CAS
// semantics and can optionally be wrapped/instrumented by tests.
type MemoryProvider struct {
	mu      sync.RWMutex
	objects map[string]*memoryObject
	nextRev uint64
	now     func() time.Time
	// Hooks are deliberately tiny and synchronous; tests use them to force CAS
	// failures or to mutate the store between a publish probe and its commit.
	BeforePutCAS func(path string)
	FailError    error
}

func NewMemoryProvider() *MemoryProvider {
	return &MemoryProvider{
		objects: make(map[string]*memoryObject),
		now:     time.Now,
	}
}

func (m *MemoryProvider) fail() error {
	if m.FailError != nil {
		return m.FailError
	}
	return nil
}

func (m *MemoryProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	if err := m.fail(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	paths := make([]string, 0)
	for path := range m.objects {
		if pathUnderPrefix(path, prefix) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	out := make([]ListedObject, 0, len(paths))
	for _, path := range paths {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		obj := m.objects[path]
		out = append(out, ListedObject{Path: path, Meta: ObjectMeta{
			Size: uint64(len(obj.data)), Revision: obj.revision, ETag: obj.revision, ModifiedAtMS: obj.modifiedMS,
		}})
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
		return []byte{}, objectMetaForMemory(path, obj), nil
	}
	end := uint64(len(obj.data))
	if length < end-offset {
		end = offset + length
	}
	data := append([]byte(nil), obj.data[offset:end]...)
	select {
	case <-ctx.Done():
		return nil, ObjectMeta{}, ctx.Err()
	default:
	}
	return data, objectMetaForMemory(path, obj), nil
}

func objectMetaForMemory(_ string, obj *memoryObject) ObjectMeta {
	return ObjectMeta{Size: uint64(len(obj.data)), Revision: obj.revision, ETag: obj.revision, ModifiedAtMS: obj.modifiedMS}
}

func (m *MemoryProvider) PutImmutable(ctx context.Context, path string, data []byte) (ObjectMeta, error) {
	if err := ValidateObjectPath(path); err != nil {
		return ObjectMeta{}, err
	}
	if err := m.fail(); err != nil {
		return ObjectMeta{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.objects[path]; exists {
		return ObjectMeta{}, ErrConflict
	}
	meta := m.putLocked(path, data)
	select {
	case <-ctx.Done():
		return ObjectMeta{}, ctx.Err()
	default:
	}
	return meta, nil
}

func (m *MemoryProvider) PutCAS(ctx context.Context, path string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	if err := ValidateObjectPath(path); err != nil {
		return ObjectMeta{}, err
	}
	if err := m.fail(); err != nil {
		return ObjectMeta{}, err
	}
	if m.BeforePutCAS != nil {
		m.BeforePutCAS(path)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	obj, exists := m.objects[path]
	if expectedRevision == nil {
		if exists {
			return ObjectMeta{}, ErrConflict
		}
	} else if !exists || obj.revision != *expectedRevision {
		return ObjectMeta{}, ErrConflict
	}
	meta := m.putLocked(path, data)
	select {
	case <-ctx.Done():
		return ObjectMeta{}, ctx.Err()
	default:
	}
	return meta, nil
}

func (m *MemoryProvider) putLocked(path string, data []byte) ObjectMeta {
	m.nextRev++
	rev := fmt.Sprintf("mem-%d", m.nextRev)
	obj := &memoryObject{
		data:       append([]byte(nil), data...),
		revision:   rev,
		modifiedMS: m.now().UnixMilli(),
	}
	m.objects[path] = obj
	return objectMetaForMemory(path, obj)
}

func (m *MemoryProvider) Delete(ctx context.Context, path string) error {
	if err := ValidateObjectPath(path); err != nil {
		return err
	}
	if err := m.fail(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, path)
	return nil
}

func (m *MemoryProvider) EnsureDir(ctx context.Context, path string) error {
	if path == "" {
		return nil
	}
	if err := validatePrefix(path); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return m.fail()
}

func (m *MemoryProvider) TestConnection(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return m.fail()
}

// Snapshot returns a deep copy of the memory store. Tests use it to inspect
// committed objects without mutating provider state.
func (m *MemoryProvider) Snapshot() map[string][]byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string][]byte, len(m.objects))
	for path, obj := range m.objects {
		out[path] = append([]byte(nil), obj.data...)
	}
	return out
}

// PutDirect mutates the store without CAS. It exists only so tests can model
// a competing writer.
func (m *MemoryProvider) PutDirect(path string, data []byte) ObjectMeta {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.putLocked(path, data)
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func copyAll(dst io.Writer, src io.Reader) (int64, error) {
	return io.Copy(dst, src)
}
