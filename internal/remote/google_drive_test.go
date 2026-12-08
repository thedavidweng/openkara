package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDriveFile struct {
	ID       string
	Name     string
	MimeType string
	Parent   string
	Data     []byte
	Rev      int
}

type fakeDrive struct {
	mu       sync.Mutex
	files    map[string]*fakeDriveFile
	sessions map[string]fakeDriveSession
	nextID   int
	nextRev  int
	authSeen bool
}

type fakeDriveSession struct {
	create bool
	parent string
	name   string
	fileID string
	size   int
}

func newFakeDrive() *fakeDrive {
	return &fakeDrive{
		files: map[string]*fakeDriveFile{
			"root": {ID: "root", Name: "root", MimeType: googleFolderMimeType},
		},
		sessions: make(map[string]fakeDriveSession),
		nextID:   1,
		nextRev:  1,
	}
}

func (f *fakeDrive) fileJSON(file *fakeDriveFile) map[string]any {
	return map[string]any{
		"id":             file.ID,
		"name":           file.Name,
		"mimeType":       file.MimeType,
		"size":           strconv.Itoa(len(file.Data)),
		"modifiedTime":   time.Unix(int64(file.Rev), 0).UTC().Format(time.RFC3339),
		"headRevisionId": strconv.Itoa(file.Rev),
		"etag":           strconv.Itoa(file.Rev),
		"trashed":        false,
	}
}

func (f *fakeDrive) writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

var driveParentQueryRE = regexp.MustCompile(`'([^']+)' in parents`)

func (f *fakeDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") == "Bearer test-token" {
		f.authSeen = true
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/about":
		f.writeJSON(w, map[string]any{"user": map[string]any{"emailAddress": "test@example.com"}})
	case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
		match := driveParentQueryRE.FindStringSubmatch(r.URL.Query().Get("q"))
		if len(match) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		files := make([]map[string]any, 0)
		for _, file := range f.files {
			if file.Parent == match[1] {
				files = append(files, f.fileJSON(file))
			}
		}
		f.writeJSON(w, map[string]any{"files": files})
	case r.Method == http.MethodPost && r.URL.Path == "/drive/v3/files":
		var metadata struct {
			Name     string   `json:"name"`
			MimeType string   `json:"mimeType"`
			Parents  []string `json:"parents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id := fmt.Sprintf("file-%d", f.nextID)
		f.nextID++
		parent := "root"
		if len(metadata.Parents) != 0 {
			parent = metadata.Parents[0]
		}
		file := &fakeDriveFile{ID: id, Name: metadata.Name, MimeType: metadata.MimeType, Parent: parent, Rev: f.nextRev}
		f.nextRev++
		f.files[id] = file
		f.writeJSON(w, f.fileJSON(file))
	case (r.Method == http.MethodPost || r.Method == http.MethodPatch) && strings.HasPrefix(r.URL.Path, "/upload/drive/v3/files"):
		var metadata struct {
			Name    string   `json:"name"`
			Parents []string `json:"parents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sessionID := fmt.Sprintf("session-%d", f.nextID)
		f.nextID++
		session := fakeDriveSession{size: 0}
		if r.Method == http.MethodPost {
			session.create = true
			session.name = metadata.Name
			session.parent = "root"
			if len(metadata.Parents) != 0 {
				session.parent = metadata.Parents[0]
			}
		} else {
			session.fileID = strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/files/")
		}
		if length := r.Header.Get("X-Upload-Content-Length"); length != "" {
			session.size, _ = strconv.Atoi(length)
		}
		f.sessions[sessionID] = session
		w.Header().Set("Location", "/upload-session/"+sessionID)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/upload-session/"):
		sessionID := strings.TrimPrefix(r.URL.Path, "/upload-session/")
		session, ok := f.sessions[sessionID]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, _ := io.ReadAll(r.Body)
		if len(data) != session.size {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var file *fakeDriveFile
		if session.create {
			id := fmt.Sprintf("file-%d", f.nextID)
			f.nextID++
			file = &fakeDriveFile{ID: id, Name: session.name, MimeType: "application/octet-stream", Parent: session.parent}
			f.files[id] = file
		} else {
			file = f.files[session.fileID]
			if file == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		file.Data = append([]byte(nil), data...)
		file.Rev = f.nextRev
		f.nextRev++
		delete(f.sessions, sessionID)
		f.writeJSON(w, f.fileJSON(file))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
		id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
		file := f.files[id]
		if file == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data := file.Data
		status := http.StatusOK
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			var start, end int
			if strings.HasSuffix(rangeHeader, "-") {
				if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-", &start); err == nil {
					end = len(data) - 1
				}
			} else {
				_, _ = fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end)
			}
			if end >= len(data) {
				end = len(data) - 1
			}
			if start < 0 || start > end || len(data) == 0 {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			data = data[start : end+1]
			status = http.StatusPartialContent
		}
		w.WriteHeader(status)
		_, _ = w.Write(data)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
		delete(f.files, strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestGoogleDriveProviderAgainstMockServer(t *testing.T) {
	fake := newFakeDrive()
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("OPENKARA_GOOGLE_API_BASE", server.URL)
	provider := NewGoogleDriveProvider("root", staticTokenProvider("test-token"), server.Client())
	ctx := context.Background()

	meta, err := provider.PutImmutable(ctx, "media/a file.bin", []byte("0123456789"))
	if err != nil {
		t.Fatalf("put immutable: %v", err)
	}
	if meta.Revision == "" || meta.Size != 10 {
		t.Fatalf("put meta = %+v", meta)
	}
	if _, err := provider.PutImmutable(ctx, "media/a file.bin", []byte("again")); !errorsIsConflictForTest(err) {
		t.Fatalf("immutable overwrite error = %v", err)
	}
	data, gotMeta, err := provider.GetRange(ctx, "media/a file.bin", 2, 4)
	if err != nil {
		t.Fatalf("range get: %v", err)
	}
	if string(data) != "2345" || gotMeta.Size != 10 {
		t.Fatalf("range data=%q meta=%+v", data, gotMeta)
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
		t.Fatalf("stale revision error = %v", err)
	}
	cas2, err := provider.PutCAS(ctx, ".openkara-repository.json", []byte("two"), &cas1.Revision)
	if err != nil {
		t.Fatalf("current revision CAS: %v", err)
	}
	if cas2.Revision == cas1.Revision {
		t.Fatal("successful content replacement did not change revision")
	}
	if err := provider.Delete(ctx, "media/a file.bin"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := provider.TestConnection(ctx); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if !fake.authSeen {
		t.Fatal("mock Drive did not receive bearer auth")
	}
}
