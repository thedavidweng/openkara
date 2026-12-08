package remote

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeWebDAV struct {
	mu        sync.Mutex
	objects   map[string][]byte
	etags     map[string]int
	dirs      map[string]bool
	nextETag  int
	authSeen  bool
	rangeSeen bool
	ifMatch   []string
}

func newFakeWebDAV() *fakeWebDAV {
	return &fakeWebDAV{objects: make(map[string][]byte), etags: make(map[string]int), dirs: map[string]bool{"/root": true}, nextETag: 1}
}

func (f *fakeWebDAV) objectPath(requestPath string) string {
	escaped, err := url.PathUnescape(requestPath)
	if err == nil {
		requestPath = escaped
	}
	if requestPath == "/root" || requestPath == "/root/" {
		return ""
	}
	return strings.TrimPrefix(strings.TrimPrefix(requestPath, "/root/"), "/root")
}

func (f *fakeWebDAV) propXML(responsePath string, isDir bool, size int, etag int) string {
	collection := ""
	if isDir {
		collection = "<collection/>"
	}
	etagText := ""
	length := ""
	if !isDir {
		etagText = fmt.Sprintf("<getetag>\"%d\"</getetag>", etag)
		length = fmt.Sprintf("<getcontentlength>%d</getcontentlength>", size)
	}
	return fmt.Sprintf(`<response><href>%s</href><propstat><prop><displayname>%s</displayname>%s%s<getlastmodified>Wed, 01 Jan 2025 00:00:00 GMT</getlastmodified><resourcetype>%s</resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>`,
		responsePath, xmlEscape(path.Base(strings.TrimSuffix(responsePath, "/"))), length, etagText, collection)
}

func xmlEscape(value string) string {
	var out strings.Builder
	_ = xml.EscapeText(&out, []byte(value))
	return out.String()
}

func (f *fakeWebDAV) directChildren(dir string) []string {
	prefix := "/root"
	if dir != "" {
		prefix += "/" + dir
	}
	seen := map[string]bool{}
	out := make([]string, 0)
	add := func(candidate string) {
		if candidate == prefix || !strings.HasPrefix(candidate, prefix+"/") {
			return
		}
		rest := strings.TrimPrefix(candidate, prefix+"/")
		first := strings.Split(rest, "/")[0]
		full := prefix + "/" + first
		if !seen[full] {
			seen[full] = true
			out = append(out, full)
		}
	}
	for candidate := range f.dirs {
		add(candidate)
	}
	for candidate := range f.objects {
		add(candidate)
	}
	sort.Strings(out)
	return out
}

func (f *fakeWebDAV) propfind(w http.ResponseWriter, r *http.Request, objectPath string) {
	depth := r.Header.Get("Depth")
	serverRoot := "/root"
	responses := []string{}
	isCollection := func(full string) bool {
		if _, ok := f.dirs[full]; ok {
			return true
		}
		prefix := strings.TrimSuffix(full, "/") + "/"
		for object := range f.objects {
			if strings.HasPrefix(object, prefix) {
				return true
			}
		}
		return false
	}
	writeResource := func(full string) {
		if isCollection(full) {
			if full != serverRoot && !strings.HasSuffix(full, "/") {
				full += "/"
			}
			responses = append(responses, f.propXML(full, true, 0, 0))
			return
		}
		data, ok := f.objects[full]
		if !ok {
			return
		}
		responses = append(responses, f.propXML(full, false, len(data), f.etags[full]))
	}
	full := serverRoot
	if objectPath != "" {
		full += "/" + objectPath
	}
	objectKey := full
	_, objectExists := f.objects[objectKey]
	_, dirExists := f.dirs[full]
	if !objectExists && !dirExists && objectPath != "" {
		http.NotFound(w, r)
		return
	}
	writeResource(full)
	if depth == "1" {
		for _, child := range f.directChildren(objectPath) {
			writeResource(child)
		}
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(207)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?><multistatus xmlns="DAV:">`+strings.Join(responses, "")+`</multistatus>`)
}

func (f *fakeWebDAV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user, pass, ok := r.BasicAuth(); ok && user == "user" && pass == "pass" {
		f.authSeen = true
	}
	objectPath := f.objectPath(r.URL.Path)
	key := "root"
	if objectPath != "" {
		key += "/" + objectPath
	}
	storageKey := "/" + key
	switch r.Method {
	case "PROPFIND":
		f.propfind(w, r, objectPath)
	case "MKCOL":
		dirKey := "/" + key
		parent := path.Dir(dirKey)
		if parent != "/root" && !f.dirs[parent] {
			w.WriteHeader(http.StatusConflict)
			return
		}
		if f.dirs[dirKey] {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.dirs[dirKey] = true
		w.WriteHeader(http.StatusCreated)
	case http.MethodPut:
		if match := r.Header.Get("If-None-Match"); match == "*" {
			if _, exists := f.objects[storageKey]; exists {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
		}
		if match := r.Header.Get("If-Match"); match != "" {
			f.ifMatch = append(f.ifMatch, match)
			current := fmt.Sprintf("\"%d\"", f.etags[storageKey])
			if _, exists := f.objects[storageKey]; !exists || match != current {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
		}
		data, _ := io.ReadAll(r.Body)
		f.objects[storageKey] = append([]byte(nil), data...)
		f.etags[storageKey] = f.nextETag
		f.nextETag++
		w.Header().Set("ETag", fmt.Sprintf("\"%d\"", f.etags[storageKey]))
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		data, exists := f.objects[storageKey]
		if !exists {
			http.NotFound(w, r)
			return
		}
		status := http.StatusOK
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			f.rangeSeen = true
			var start, end int
			if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if end >= len(data) {
				end = len(data) - 1
			}
			if start < 0 || start > end || start >= len(data) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			data = data[start : end+1]
			status = http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(f.objects[storageKey])))
		}
		w.Header().Set("ETag", fmt.Sprintf("\"%d\"", f.etags[storageKey]))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(status)
		_, _ = w.Write(data)
	case http.MethodDelete:
		delete(f.objects, storageKey)
		delete(f.etags, storageKey)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestWebDAVProviderAgainstMockServer(t *testing.T) {
	fake := newFakeWebDAV()
	server := httptest.NewServer(fake)
	defer server.Close()
	provider, err := NewWebDAVProvider(server.URL+"/root/", "user", "pass", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	meta, err := provider.PutImmutable(ctx, "media/a file.bin", []byte("0123456789"))
	if err != nil {
		t.Fatalf("put immutable: %v", err)
	}
	if meta.Revision == "" {
		t.Fatal("provider returned no ETag revision")
	}
	if _, err := provider.PutImmutable(ctx, "media/a file.bin", []byte("other")); !errorsIsConflictForTest(err) {
		t.Fatalf("immutable overwrite error = %v", err)
	}
	data, gotMeta, err := provider.GetRange(ctx, "media/a file.bin", 2, 4)
	if err != nil {
		t.Fatalf("range get: %v", err)
	}
	if string(data) != "2345" || gotMeta.Size != 10 {
		t.Fatalf("range data=%q meta=%+v", data, gotMeta)
	}
	if !fake.rangeSeen {
		t.Fatal("server did not receive a Range request")
	}
	if !fake.authSeen {
		t.Fatal("server did not receive Basic auth")
	}
	objects, err := provider.List(ctx, "media")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 1 || objects[0].Path != "media/a file.bin" {
		t.Fatalf("listed objects = %+v", objects)
	}
	cas1, err := provider.PutCAS(ctx, ".openkara-repository.json", []byte("one"), nil)
	if err != nil {
		t.Fatalf("initial CAS: %v", err)
	}
	if _, err := provider.PutCAS(ctx, ".openkara-repository.json", []byte("stale"), stringPointerOrNil("999")); !errorsIsConflictForTest(err) {
		t.Fatalf("stale CAS error = %v", err)
	}
	if _, err := provider.PutCAS(ctx, ".openkara-repository.json", []byte("two"), &cas1.Revision); err != nil {
		t.Fatalf("current CAS: %v", err)
	}
	if len(fake.ifMatch) == 0 {
		t.Fatal("server saw no If-Match precondition")
	}
	if err := provider.TestConnection(ctx); err != nil {
		t.Fatalf("test connection: %v", err)
	}
}

func errorsIsConflictForTest(err error) bool {
	return errors.Is(err, ErrConflict)
}
