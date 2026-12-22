package audio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

const defaultMediaStallTimeout = 30 * time.Second

var errMediaStalled = errors.New("audio: media download stalled")

// doWithStallTimeout sends request and fails it with errMediaStalled once the
// server sends nothing for timeout. The total transfer time is not bounded.
func doWithStallTimeout(client *http.Client, request *http.Request, timeout time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(request.Context())
	timer := time.AfterFunc(timeout, func() { cancel(errMediaStalled) })
	response, err := client.Do(request.WithContext(ctx))
	if err != nil {
		timer.Stop()
		if context.Cause(ctx) == errMediaStalled {
			err = errMediaStalled
		}
		cancel(nil)
		return nil, err
	}
	response.Body = &stallGuardedBody{ReadCloser: response.Body, ctx: ctx, cancel: cancel, timer: timer, timeout: timeout}
	return response, nil
}

type stallGuardedBody struct {
	io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	timeout time.Duration
}

func (b *stallGuardedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.timer.Reset(b.timeout)
	}
	if err != nil && err != io.EOF && context.Cause(b.ctx) == errMediaStalled {
		err = errMediaStalled
	}
	return n, err
}

func (b *stallGuardedBody) Close() error {
	b.timer.Stop()
	b.cancel(nil)
	return b.ReadCloser.Close()
}
