package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDropboxFile struct {
	Path string
	Data []byte
	Rev  int
}

type fakeDropbox struct {
	mu       sync.Mutex
	files    map[string]*fakeDropboxFile
	folders  map[string]bool
	sessions map[string][]byte
	nextRev  int
	nextSess int
	authSeen bool
}

func newFakeDropbox() *fakeDropbox {
	return &fakeDropbox{files: make(map[string]*fakeDropboxFile), folders: make(map[string]bool), sessions: make(map[string][]byte), nextRev: 1}
}

func dropboxJSONArg(r *http.Request) map[string]any {
	raw := r.Header.Get("Dropbox-API-Arg")
	if raw == "" {
		return map[string]any{}
	}
	var decoded map[string]any
	_ = json.Unmarshal([]byte(raw), &decoded)
	return decoded
}

func (f *fakeDropbox) metadataJSON(file *fakeDropboxFile) map[string]any {
	return map[string]any{
		".tag":            "file",
		"id":              "id:" + file.Path,
		"name":            file.Path[strings.LastIndex(file.Path, "/")+1:],
		"path_lower":      strings.ToLower(file.Path),
		"path_display":    file.Path,
		"rev":             strconv.Itoa(file.Rev),
		"size":            len(file.Data),
		"server_modified": time.Unix(int64(file.Rev), 0).UTC().Format(time.RFC3339),
	}
}

func (f *fakeDropbox) writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fakeDropbox) conflict(w http.ResponseWriter, tag string) {
	w.WriteHeader(http.StatusConflict)
	_, _ = io.WriteString(w, `{"error_summary":"`+tag+`/"}`)
}

func (f *fakeDropbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") == "Bearer test-token" {
		f.authSeen = true
	}
	decodeRPC := func() map[string]any {
		var decoded map[string]any
		_ = json.NewDecoder(r.Body).Decode(&decoded)
		if decoded == nil {
			decoded = map[string]any{}
		}
		return decoded
	}
	switch r.URL.Path {
	case "/2/users/get_current_account":
		f.writeJSON(w, map[string]any{"account_id": "dbid:test", "email": "test@example.com"})
	case "/2/files/create_folder_v2":
		arg := decodeRPC()
		pathValue, _ := arg["path"].(string)
		if f.folders[pathValue] || f.files[pathValue] != nil {
			f.conflict(w, "conflict")
			return
		}
		f.folders[pathValue] = true
		f.writeJSON(w, map[string]any{"metadata": map[string]any{".tag": "folder", "path_lower": strings.ToLower(pathValue), "path_display": pathValue}})
	case "/2/files/get_metadata":
		arg := decodeRPC()
		pathValue, _ := arg["path"].(string)
		if file := f.files[pathValue]; file != nil {
			f.writeJSON(w, f.metadataJSON(file))
			return
		}
		if f.folders[pathValue] {
			f.writeJSON(w, map[string]any{".tag": "folder", "path_lower": strings.ToLower(pathValue), "path_display": pathValue})
			return
		}
		f.conflict(w, "not_found")
	case "/2/files/list_folder":
		arg := decodeRPC()
		pathValue, _ := arg["path"].(string)
		if pathValue != "" && !f.folders[pathValue] {
			f.conflict(w, "not_found")
			return
		}
		prefix := pathValue
		entries := make([]map[string]any, 0)
		paths := make([]string, 0)
		for filePath := range f.files {
			if prefix == "" || strings.HasPrefix(filePath, prefix+"/") {
				paths = append(paths, filePath)
			}
		}
		sort.Strings(paths)
		for _, filePath := range paths {
			entries = append(entries, f.metadataJSON(f.files[filePath]))
		}
		f.writeJSON(w, map[string]any{"entries": entries, "cursor": "", "has_more": false})
	case "/2/files/upload_session/start":
		data, _ := io.ReadAll(r.Body)
		sessionID := fmt.Sprintf("session-%d", f.nextSess)
		f.nextSess++
		f.sessions[sessionID] = append([]byte(nil), data...)
		f.writeJSON(w, map[string]any{"session_id": sessionID})
	case "/2/files/upload_session/append_v2":
		arg := dropboxJSONArg(r)
		cursor, _ := arg["cursor"].(map[string]any)
		sessionID, _ := cursor["session_id"].(string)
		data, _ := io.ReadAll(r.Body)
		if _, ok := f.sessions[sessionID]; !ok {
			f.conflict(w, "not_found")
			return
		}
		f.sessions[sessionID] = append(f.sessions[sessionID], data...)
		w.WriteHeader(http.StatusOK)
	case "/2/files/upload_session/finish":
		arg := dropboxJSONArg(r)
		cursor, _ := arg["cursor"].(map[string]any)
		commit, _ := arg["commit"].(map[string]any)
		sessionID, _ := cursor["session_id"].(string)
		data, ok := f.sessions[sessionID]
		if !ok {
			f.conflict(w, "not_found")
			return
		}
		pathValue, _ := commit["path"].(string)
		mode, _ := commit["mode"].(map[string]any)
		tag, _ := mode[".tag"].(string)
		existing := f.files[pathValue]
		if tag == "add" && existing != nil {
			f.conflict(w, "conflict")
			return
		}
		if tag == "update" {
			want := fmt.Sprint(mode["update"])
			if existing == nil || strconv.Itoa(existing.Rev) != want {
				f.conflict(w, "incorrect_revision")
				return
			}
		}
		if existing == nil {
			existing = &fakeDropboxFile{Path: pathValue}
			f.files[pathValue] = existing
		}
		existing.Data = append([]byte(nil), data...)
		existing.Rev = f.nextRev
		f.nextRev++
		delete(f.sessions, sessionID)
		f.writeJSON(w, f.metadataJSON(existing))
	case "/2/files/download":
		arg := dropboxJSONArg(r)
		pathValue, _ := arg["path"].(string)
		file := f.files[pathValue]
		if file == nil {
			f.conflict(w, "not_found")
			return
		}
		data := file.Data
		status := http.StatusOK
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			var start, end int
			if strings.HasSuffix(rangeHeader, "-") {
				_, _ = fmt.Sscanf(rangeHeader, "bytes=%d-", &start)
				end = len(data) - 1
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
		metadata, _ := json.Marshal(f.metadataJSON(file))
		w.Header().Set("Dropbox-API-Result", string(metadata))
		w.WriteHeader(status)
		_, _ = w.Write(data)
	case "/2/files/delete_v2":
		arg := decodeRPC()
		pathValue, _ := arg["path"].(string)
		if f.files[pathValue] == nil && !f.folders[pathValue] {
			f.conflict(w, "not_found")
			return
		}
		delete(f.files, pathValue)
		delete(f.folders, pathValue)
		f.writeJSON(w, map[string]any{"metadata": map[string]any{".tag": "deleted"}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestDropboxProviderAgainstMockServer(t *testing.T) {
	fake := newFakeDropbox()
	server := httptest.NewServer(fake)
	defer server.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", server.URL)
	t.Setenv("OPENKARA_DROPBOX_CONTENT_BASE", server.URL)
	provider := NewDropboxProvider("/repo", staticTokenProvider("test-token"), server.Client())
	ctx := context.Background()
	if err := provider.EnsureDir(ctx, ""); err != nil {
		t.Fatalf("ensure root: %v", err)
	}

	meta, err := provider.PutImmutable(ctx, "media/a.bin", []byte("0123456789"))
	if err != nil {
		t.Fatalf("put immutable: %v", err)
	}
	if meta.Revision == "" || meta.Size != 10 {
		t.Fatalf("put meta = %+v", meta)
	}
	if _, err := provider.PutImmutable(ctx, "media/a.bin", []byte("again")); !errorsIsConflictForTest(err) {
		t.Fatalf("immutable overwrite error = %v", err)
	}
	data, gotMeta, err := provider.GetRange(ctx, "media/a.bin", 2, 4)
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
	if len(objects) != 1 || objects[0].Path != "media/a.bin" {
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
		t.Fatal("successful replacement did not change revision")
	}
	if err := provider.Delete(ctx, "media/a.bin"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := provider.TestConnection(ctx); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if !fake.authSeen {
		t.Fatal("mock Dropbox did not receive bearer auth")
	}
}
