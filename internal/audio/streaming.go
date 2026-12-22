package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type HTTPRangeRefresh struct {
	URL     string
	Headers http.Header
}

type HTTPRangeOptions struct {
	Client         *http.Client
	ChunkSize      int64
	MaxRetries     int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	StallTimeout   time.Duration
	Headers        http.Header
	RefreshURL     func(ctx context.Context) (HTTPRangeRefresh, error)
	OnReconnecting func(attempt, maxAttempts int, reason string)
	OnFailed       func(reason string)
}

type streamStatusError struct{ status int }

func (e streamStatusError) Error() string { return fmt.Sprintf("audio: stream status %d", e.status) }

func permanentStreamStatus(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	default:
		return false
	}
}

// HTTPRangeReader is a cancelable buffered io.ReadSeeker for progressive remote media.
type HTTPRangeReader struct {
	ctx     context.Context
	url     string
	client  *http.Client
	options HTTPRangeOptions

	mu         sync.Mutex
	position   int64
	size       int64
	cacheStart int64
	cache      []byte
	reconnects int
	refreshed  bool
	lastError  error
}

func NewHTTPRangeReader(ctx context.Context, url string, options HTTPRangeOptions) (*HTTPRangeReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if url == "" {
		return nil, errors.New("audio: empty streaming URL")
	}
	if options.ChunkSize <= 0 {
		options.ChunkSize = 256 * 1024
	}
	if options.MaxRetries <= 0 {
		options.MaxRetries = 3
	}
	if options.InitialBackoff <= 0 {
		options.InitialBackoff = 100 * time.Millisecond
	}
	if options.MaxBackoff <= 0 {
		options.MaxBackoff = 2 * time.Second
	}
	if options.StallTimeout <= 0 {
		options.StallTimeout = defaultMediaStallTimeout
	}
	if options.Client == nil {
		options.Client = http.DefaultClient
	}
	reader := &HTTPRangeReader{ctx: ctx, url: url, client: options.Client, options: options, size: -1}
	reader.probeSize()
	return reader, nil
}

func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func (r *HTTPRangeReader) probeSize() {
	request, err := http.NewRequestWithContext(r.ctx, http.MethodHead, r.url, nil)
	if err != nil {
		r.lastError = err
		return
	}
	copyHeaders(request.Header, r.options.Headers)
	response, err := doWithStallTimeout(r.client, request, r.options.StallTimeout)
	if err != nil {
		r.lastError = err
		return
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 && response.ContentLength >= 0 {
		r.size = response.ContentLength
	}
}

func (r *HTTPRangeReader) Size() int64         { r.mu.Lock(); defer r.mu.Unlock(); return r.size }
func (r *HTTPRangeReader) Position() int64     { r.mu.Lock(); defer r.mu.Unlock(); return r.position }
func (r *HTTPRangeReader) ReconnectCount() int { r.mu.Lock(); defer r.mu.Unlock(); return r.reconnects }
func (r *HTTPRangeReader) LastError() error    { r.mu.Lock(); defer r.mu.Unlock(); return r.lastError }

func (r *HTTPRangeReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	base := int64(0)
	switch whence {
	case io.SeekCurrent:
		base = r.position
	case io.SeekEnd:
		if r.size < 0 {
			return 0, errors.New("audio: cannot seek from end of unknown-length stream")
		}
		base = r.size
	case io.SeekStart:
	default:
		return 0, errors.New("audio: invalid seek whence")
	}
	next := base + offset
	if next < 0 {
		return 0, errors.New("audio: negative stream position")
	}
	r.position = next
	return next, nil
}

func (r *HTTPRangeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for total < len(p) && (r.size < 0 || r.position < r.size) {
		cacheEnd := r.cacheStart + int64(len(r.cache))
		if len(r.cache) == 0 || r.position < r.cacheStart || r.position >= cacheEnd {
			if err := r.fillLocked(int64(len(p) - total)); err != nil {
				if total > 0 && errors.Is(err, io.EOF) {
					break
				}
				return total, err
			}
			cacheEnd = r.cacheStart + int64(len(r.cache))
			if len(r.cache) == 0 {
				break
			}
		}
		n := copy(p[total:], r.cache[int(r.position-r.cacheStart):])
		r.position += int64(n)
		total += n
	}
	if total == 0 && r.size >= 0 && r.position >= r.size {
		return 0, io.EOF
	}
	return total, nil
}

func (r *HTTPRangeReader) fillLocked(minimum int64) error {
	length := max(r.options.ChunkSize, minimum)
	if r.size >= 0 {
		remaining := r.size - r.position
		if remaining <= 0 {
			return io.EOF
		}
		length = min(length, remaining)
	}
	backoff := r.options.InitialBackoff
	var lastErr error
	permanent := false
	for attempt := 0; attempt <= r.options.MaxRetries; attempt++ {
		if attempt > 0 {
			r.reconnects++
			if r.options.OnReconnecting != nil {
				r.options.OnReconnecting(attempt, r.options.MaxRetries, "transient fetch failure")
			}
			select {
			case <-r.ctx.Done():
				return r.ctx.Err()
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, r.options.MaxBackoff)
		}
		body, size, err := r.fetchRange(r.position, length)
		if err == nil {
			r.cacheStart, r.cache, r.lastError = r.position, body, nil
			if size >= 0 {
				r.size = size
			}
			return nil
		}
		lastErr, r.lastError = err, err
		var statusErr streamStatusError
		if errors.As(err, &statusErr) && permanentStreamStatus(statusErr.status) {
			permanent = true
			break
		}
	}
	if lastErr != nil && !r.refreshed && r.options.RefreshURL != nil {
		r.refreshed = true
		refresh, refreshErr := r.options.RefreshURL(r.ctx)
		if refreshErr == nil && refresh.URL != "" {
			r.url = refresh.URL
			if refresh.Headers != nil {
				r.options.Headers = refresh.Headers
			}
			if body, size, err := r.fetchRange(r.position, length); err == nil {
				r.cacheStart, r.cache, r.lastError = r.position, body, nil
				if size >= 0 {
					r.size = size
				}
				return nil
			} else {
				lastErr, r.lastError = err, err
			}
		} else if refreshErr != nil {
			lastErr, r.lastError = refreshErr, refreshErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("audio: streaming fetch failed")
	}
	if r.options.OnFailed != nil {
		reason := fmt.Sprintf("exhausted %d reconnect attempts", r.options.MaxRetries)
		if permanent {
			reason = "Permanent"
		}
		r.options.OnFailed(reason)
	}
	return lastErr
}

func (r *HTTPRangeReader) fetchRange(offset, length int64) ([]byte, int64, error) {
	request, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, -1, err
	}
	copyHeaders(request.Header, r.options.Headers)
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
	response, err := doWithStallTimeout(r.client, request, r.options.StallTimeout)
	if err != nil {
		return nil, -1, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return nil, -1, io.EOF
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, -1, streamStatusError{status: response.StatusCode}
	}
	size := int64(-1)
	if response.StatusCode == http.StatusPartialContent {
		if total, ok := parseContentRangeTotal(response.Header.Get("Content-Range")); ok {
			size = total
		}
	} else if response.ContentLength >= 0 {
		size = response.ContentLength
	}
	var reader io.Reader = response.Body
	if response.StatusCode == http.StatusOK && offset > 0 {
		if _, err := io.CopyN(io.Discard, reader, offset); err != nil {
			return nil, -1, err
		}
		if response.ContentLength >= 0 {
			reader = io.LimitReader(reader, min(length, max(response.ContentLength-offset, 0)))
		}
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, -1, err
	}
	if len(body) == 0 {
		return nil, size, io.EOF
	}
	if response.StatusCode == http.StatusOK && response.ContentLength < 0 {
		size = offset + int64(len(body))
	}
	return body, size, nil
}

func parseContentRangeTotal(value string) (int64, bool) {
	parts := strings.Split(value, "/")
	if len(parts) != 2 {
		return 0, false
	}
	total, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	return total, err == nil && total >= 0
}
