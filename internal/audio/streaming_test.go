package audio

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPRangeReaderSequentialSeekAndCancel(t *testing.T) {
	payload := make([]byte, 1000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	requests := make(chan string, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.Header.Get("Range")
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			return
		}
		var start, end int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if end >= len(payload) {
			end = len(payload) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	reader, err := NewHTTPRangeReader(context.Background(), server.URL, HTTPRangeOptions{ChunkSize: 100, InitialBackoff: time.Millisecond, MaxBackoff: 2 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if reader.Size() != int64(len(payload)) {
		t.Fatalf("size=%d", reader.Size())
	}
	buf := make([]byte, 150)
	n, err := reader.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if n != 150 || string(buf) != string(payload[:150]) {
		t.Fatalf("bad sequential read n=%d", n)
	}
	if _, err := reader.Seek(500, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	n, err = reader.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if n != 150 || string(buf) != string(payload[500:650]) {
		t.Fatalf("bad seek read n=%d", n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled, err := NewHTTPRangeReader(ctx, server.URL, HTTPRangeOptions{ChunkSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = cancelled.Seek(900, io.SeekStart)
	_, err = cancelled.Read(make([]byte, 10))
	if err == nil || (!strings.Contains(err.Error(), "context") && err != io.EOF) {
		t.Fatalf("expected cancel-aware error, got %v", err)
	}
}

func TestHTTPRangeReaderRetriesAndReportsReconnects(t *testing.T) {
	payload := []byte("0123456789abcdef")
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			return
		}
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	reader, err := NewHTTPRangeReader(context.Background(), server.URL, HTTPRangeOptions{ChunkSize: int64(len(payload)), MaxRetries: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(payload) {
		t.Fatalf("body=%q", body)
	}
	if reader.ReconnectCount() == 0 {
		t.Fatal("retry did not report a reconnect")
	}
	if reader.LastError() != nil {
		t.Fatalf("successful retry left last error: %v", reader.LastError())
	}
}
