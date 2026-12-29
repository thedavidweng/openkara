package nativemedia

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
)

const (
	// unknownLengthSentinel lets decoders such as mygo/audio/mp4 initialize
	// via Seek(0, io.SeekEnd) before an unknown-length progressive transfer finishes.
	unknownLengthSentinel = int64(1 << 40)
	maxMemoryScratchBytes = 64 << 20
)

type ProgressiveOptions struct {
	Meta       Meta
	MemoryOnly bool
	MaxBytes   int64
	// OnComplete runs only when the producer finishes cleanly without error or close.
	OnComplete func(r io.ReaderAt, size int64) error
}

// ProgressiveReader is a cancelable progressive random-access Object.
// Readers block for bytes not yet produced, hit cache immediately for backward
// seeks, and unblock cleanly on Close or context cancellation.
type ProgressiveReader struct {
	ctx    context.Context
	cancel context.CancelFunc
	opts   ProgressiveOptions
	doneCh chan struct{}

	mu      sync.Mutex
	cond    *sync.Cond
	meta    Meta
	file    *os.File
	cleanup func()
	mem     []byte
	written int64
	total   int64
	pos     int64
	eof     bool
	err     error
	closed  bool
}

func NewProgressiveReader(ctx context.Context, opts ProgressiveOptions, produce func(ctx context.Context, write func([]byte) error) error) (*ProgressiveReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if produce == nil {
		return nil, errors.New("nativemedia: producer is required")
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 512 << 20
	}
	if opts.Meta.SizeBytes == 0 {
		opts.Meta.SizeBytes = -1
	}
	runCtx, cancel := context.WithCancel(ctx)
	r := &ProgressiveReader{
		ctx:    runCtx,
		cancel: cancel,
		opts:   opts,
		meta:   opts.Meta,
		total:  opts.Meta.SizeBytes,
		doneCh: make(chan struct{}),
	}
	if !opts.MemoryOnly {
		if file, cleanup, err := createScratchFile(); err == nil {
			r.file = file
			r.cleanup = cleanup
		}
	}
	r.cond = sync.NewCond(&r.mu)

	stopCancel := context.AfterFunc(runCtx, func() {
		r.mu.Lock()
		if r.err == nil && !r.eof {
			r.err = runCtx.Err()
		}
		r.cond.Broadcast()
		r.mu.Unlock()
	})

	go func() {
		defer close(r.doneCh)
		defer stopCancel()
		err := produce(runCtx, r.appendBytes)
		r.mu.Lock()
		if err != nil {
			if r.err == nil {
				r.err = err
			}
			r.cond.Broadcast()
			r.mu.Unlock()
			return
		}
		if r.closed {
			r.cond.Broadcast()
			r.mu.Unlock()
			return
		}
		r.eof = true
		r.total = r.written
		r.meta.SizeBytes = r.written
		onComplete := r.opts.OnComplete
		size := r.written
		r.cond.Broadcast()
		r.mu.Unlock()
		if onComplete != nil {
			_ = onComplete(r, size)
		}
	}()

	return r, nil
}

func (r *ProgressiveReader) appendBytes(chunk []byte) error {
	if len(chunk) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	if r.written+int64(len(chunk)) > r.opts.MaxBytes {
		return errors.New("nativemedia: stream exceeds size limit")
	}
	if r.file != nil {
		if _, err := r.file.WriteAt(chunk, r.written); err != nil {
			return err
		}
	} else {
		if r.written+int64(len(chunk)) > maxMemoryScratchBytes {
			return errors.New("nativemedia: in-memory stream exceeds buffer limit")
		}
		r.mem = append(r.mem, chunk...)
	}
	r.written += int64(len(chunk))
	r.cond.Broadcast()
	return nil
}

func (r *ProgressiveReader) Meta() Meta {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.meta
}

func (r *ProgressiveReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	pos := r.pos
	r.mu.Unlock()
	n, err := r.readAtLockedOrWait(p, pos)
	if n > 0 {
		r.mu.Lock()
		r.pos = pos + int64(n)
		r.mu.Unlock()
	}
	return n, err
}

func (r *ProgressiveReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("nativemedia: negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for total < len(p) {
		n, err := r.readAtLockedOrWait(p[total:], off+int64(total))
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (r *ProgressiveReader) readAtLockedOrWait(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for off >= r.written && !r.eof && r.err == nil && !r.closed {
		r.cond.Wait()
	}
	if r.closed {
		return 0, ErrClosed
	}
	if off < r.written {
		avail := int(min(int64(len(p)), r.written-off))
		if r.file != nil {
			n, err := r.file.ReadAt(p[:avail], off)
			if err != nil && !errors.Is(err, io.EOF) {
				return n, err
			}
			return n, nil
		}
		return copy(p[:avail], r.mem[off:off+int64(avail)]), nil
	}
	if r.eof {
		return 0, io.EOF
	}
	if r.err != nil {
		return 0, r.err
	}
	return 0, io.EOF
}

func (r *ProgressiveReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, ErrClosed
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = r.pos
	case io.SeekEnd:
		if r.total >= 0 {
			base = r.total
		} else {
			base = max(r.written, unknownLengthSentinel)
		}
	default:
		return 0, errors.New("nativemedia: invalid whence")
	}
	next := base + offset
	if next < 0 {
		return 0, errors.New("nativemedia: negative seek position")
	}
	r.pos = next
	return next, nil
}

func (r *ProgressiveReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.cond.Broadcast()
	r.mu.Unlock()

	r.cancel()
	<-r.doneCh

	r.mu.Lock()
	file, cleanup := r.file, r.cleanup
	r.file, r.cleanup, r.mem = nil, nil, nil
	r.mu.Unlock()

	var err error
	if file != nil {
		err = file.Close()
	}
	if cleanup != nil {
		cleanup()
	}
	return err
}
