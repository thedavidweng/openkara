package nativemedia

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	MaxRefBytes = 4096
)

var (
	backendNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

	ErrUnknownBackend = errors.New("nativemedia: unknown backend")
	ErrInvalidRef     = errors.New("nativemedia: invalid media reference")
	ErrClosed         = errors.New("nativemedia: media object closed")
	ErrUnsupported    = errors.New("nativemedia: backend unsupported on this platform")
)

// RefusalError maps host-native media backend failures to typed protocol refusals.
type RefusalError struct {
	Reason  model.ImportRefusalReason
	Message string
	Cause   error
}

func (e *RefusalError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return string(e.Reason)
}

func (e *RefusalError) Unwrap() error { return e.Cause }

func Refuse(reason model.ImportRefusalReason, message string) error {
	return &RefusalError{Reason: reason, Message: message}
}

type Meta struct {
	ContentType   string
	FileExtension string
	Container     string
	Codec         string
	Quality       string
	DurationMS    uint64
	SizeBytes     int64 // -1 when unknown
}

// Object is a progressive random-access native media stream.
// Offsets address the container bytes ready for decoding or import.
type Object interface {
	io.ReadSeekCloser
	io.ReaderAt
	Meta() Meta
}

type OpenRequest struct {
	SourceID  string
	Backend   string
	Ref       string
	AccountID string
	Purpose   string
	Quality   string
}

type Backend interface {
	Name() string
	Open(ctx context.Context, req OpenRequest) (Object, error)
}

func ValidBackendName(name string) bool {
	return backendNamePattern.MatchString(name)
}

var forbiddenRefFragments = []string{
	"://",
	"127.0.0.1",
	"localhost",
	"[::1]",
	"media-user-token",
	"music-user-token",
	"x-apple-music-user-token",
	"x-amz-signature",
	"x-amz-credential",
	"authorization",
	"set-cookie",
	"cookie=",
	"password=",
	"drm_key",
	"license_url",
	"-----begin ",
}

// ValidateRef enforces the trust boundary on opaque backend references:
// bounded length, printable ASCII/UTF-8 without control bytes, and no URLs,
// loopback addresses, or embedded credentials.
func ValidateRef(ref string) error {
	if ref == "" || len(ref) > MaxRefBytes {
		return fmt.Errorf("%w: length must be 1..%d bytes", ErrInvalidRef, MaxRefBytes)
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] < 0x20 || ref[i] == 0x7f {
			return fmt.Errorf("%w: control character not allowed", ErrInvalidRef)
		}
	}
	lower := strings.ToLower(ref)
	for _, forbidden := range forbiddenRefFragments {
		if strings.Contains(lower, forbidden) {
			return fmt.Errorf("%w: disallowed token or URL fragment", ErrInvalidRef)
		}
	}
	return nil
}

func ValidateQuality(quality string) error {
	switch quality {
	case "", "efficient", "high", "lossless", "hires":
		return nil
	default:
		return fmt.Errorf("nativemedia: invalid quality %q", quality)
	}
}

// ValidateCodec fails closed on codecs that OpenKara's audio pipeline cannot decode.
func ValidateCodec(codec string) error {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "", "aac", "aac-lc", "alac", "mp3", "flac", "wav", "vorbis", "opus", "pcm", "aiff":
		return nil
	case "he-aac", "he-aac-v2", "he_aac", "ec-3", "ec3", "ac-3", "ac3", "atmos", "dolby-atmos", "video":
		return Refuse(model.ImportRefusalUnsupportedCodec, fmt.Sprintf("Audio codec %q is not supported.", codec))
	default:
		return Refuse(model.ImportRefusalUnsupportedCodec, fmt.Sprintf("Audio codec %q is not supported.", codec))
	}
}

type Registry struct {
	mu       sync.RWMutex
	backends map[string]Backend
}

func NewRegistry() *Registry {
	return &Registry{backends: map[string]Backend{}}
}

func (r *Registry) Register(backend Backend) error {
	if backend == nil || !ValidBackendName(backend.Name()) {
		return errors.New("nativemedia: invalid backend registration")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.backends[backend.Name()]; exists {
		return fmt.Errorf("nativemedia: backend %q already registered", backend.Name())
	}
	r.backends[backend.Name()] = backend
	return nil
}

func (r *Registry) Has(name string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.backends[name]
	return ok
}

func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.backends))
	for name := range r.backends {
		names = append(names, name)
	}
	r.mu.RUnlock()
	slices.Sort(names)
	return names
}

func (r *Registry) Open(ctx context.Context, req OpenRequest) (Object, error) {
	if r == nil {
		return nil, ErrUnknownBackend
	}
	if !ValidBackendName(req.Backend) {
		return nil, ErrUnknownBackend
	}
	if err := ValidateRef(req.Ref); err != nil {
		return nil, err
	}
	if err := ValidateQuality(req.Quality); err != nil {
		return nil, err
	}
	r.mu.RLock()
	backend, ok := r.backends[req.Backend]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownBackend, req.Backend)
	}
	obj, err := backend.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := ValidateCodec(obj.Meta().Codec); err != nil {
		_ = obj.Close()
		return nil, err
	}
	return obj, nil
}

// FileObject adapts an open local file to Object with zero copying.
type FileObject struct {
	file *os.File
	meta Meta
}

func NewFileObject(file *os.File, meta Meta) (*FileObject, error) {
	if file == nil {
		return nil, errors.New("nativemedia: nil file")
	}
	if meta.SizeBytes <= 0 {
		if info, err := file.Stat(); err == nil {
			meta.SizeBytes = info.Size()
		}
	}
	return &FileObject{file: file, meta: meta}, nil
}

func (f *FileObject) Read(p []byte) (int, error)                { return f.file.Read(p) }
func (f *FileObject) ReadAt(p []byte, off int64) (int, error)   { return f.file.ReadAt(p, off) }
func (f *FileObject) Seek(off int64, whence int) (int64, error) { return f.file.Seek(off, whence) }
func (f *FileObject) Close() error                              { return f.file.Close() }
func (f *FileObject) Meta() Meta                                { return f.meta }
