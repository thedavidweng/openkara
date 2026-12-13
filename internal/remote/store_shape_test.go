package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDropboxConditionalUpdateShape(t *testing.T) {
	var mode map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2/files/create_folder_v2" {
			_, _ = io.WriteString(w, `{"metadata":{".tag":"folder","name":"x"}}`)
			return
		}
		arg := r.Header.Get("Dropbox-API-Arg")
		if strings.Contains(r.URL.Path, "upload_session/start") {
			_, _ = io.WriteString(w, `{"session_id":"s1"}`)
			return
		}
		if strings.Contains(r.URL.Path, "upload_session/finish") {
			var decoded struct {
				Commit struct {
					Mode map[string]any `json:"mode"`
				} `json:"commit"`
			}
			_ = json.Unmarshal([]byte(arg), &decoded)
			mode = decoded.Commit.Mode
			_, _ = io.WriteString(w, `{".tag":"file","name":"openkara.db","rev":"newrev","size":4}`)
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", server.URL)
	t.Setenv("OPENKARA_DROPBOX_CONTENT_BASE", server.URL)
	p := NewDropboxProvider("/repo", staticTokenProvider("token"), server.Client())
	rev, err := p.Put(context.Background(), "openkara.db", strings.NewReader("data"), 4, "oldrev")
	if err != nil || rev != "newrev" {
		t.Fatalf("put rev %q err %v", rev, err)
	}
	if mode[".tag"] != "update" || mode["update"] != "oldrev" {
		t.Fatalf("mode %#v", mode)
	}
}

func TestGoogleDriveHeadRevisionConflict(t *testing.T) {
	sawUpload := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
			_, _ = io.WriteString(w, `{"files":[{"id":"file1","name":"openkara.db","size":"4","headRevisionId":"newrev"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/file1":
			_, _ = io.WriteString(w, `{"id":"file1","name":"openkara.db","size":"4","headRevisionId":"newrev"}`)
		case strings.HasPrefix(r.URL.Path, "/upload/"):
			sawUpload = true
			w.WriteHeader(500)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	p := NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client())
	if _, err := p.Put(context.Background(), "openkara.db", strings.NewReader("data"), 4, "oldrev"); err != ErrConflict {
		t.Fatalf("put err %v", err)
	}
	if sawUpload {
		t.Fatal("provider uploaded after headRevisionId changed")
	}
}

func TestWebDAVConditionalUpdateShape(t *testing.T) {
	var ifMatch string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			ifMatch = r.Header.Get("If-Match")
			w.Header().Set("ETag", `"new"`)
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(207)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:"></multistatus>`)
	}))
	defer server.Close()
	p, err := NewWebDAVProvider(server.URL+"/repo/", "u", "p", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	rev, err := p.Put(context.Background(), "openkara.db", strings.NewReader("data"), 4, "old")
	if err != nil || rev != "new" {
		t.Fatalf("put rev %q err %v", rev, err)
	}
	if ifMatch != `"old"` {
		t.Fatalf("If-Match %q", ifMatch)
	}
}

func TestFilesystemConflict(t *testing.T) {
	store := NewFileStore(t.TempDir())
	rev, err := store.Put(context.Background(), "openkara.db", strings.NewReader("one"), 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Put(context.Background(), "openkara.db", strings.NewReader("two"), 3, ""); err != ErrConflict {
		t.Fatalf("create conflict %v", err)
	}
	if _, err = store.Put(context.Background(), "openkara.db", strings.NewReader("two"), 3, "wrong"); err != ErrConflict {
		t.Fatalf("revision conflict %v", err)
	}
	if _, err = store.Put(context.Background(), "openkara.db", strings.NewReader("two"), 3, rev); err != nil {
		t.Fatalf("update %v", err)
	}
}

func TestDropboxDeleteEmptyRootShape(t *testing.T) {
	var listBody, deleteBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		data, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/2/files/list_folder":
			listBody = string(data)
			_, _ = io.WriteString(w, `{"entries":[],"cursor":"","has_more":false}`)
		case "/2/files/delete_v2":
			deleteBody = string(data)
			_, _ = io.WriteString(w, `{"metadata":{".tag":"folder","name":"repo"}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", server.URL)
	p := NewDropboxProvider("/repo", staticTokenProvider("token"), server.Client())
	if err := p.Delete(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listBody, `"path":"/repo"`) {
		t.Fatalf("list body %s", listBody)
	}
	if !strings.Contains(deleteBody, `"path":"/repo"`) {
		t.Fatalf("delete body %s", deleteBody)
	}
}

func TestDropboxDeleteRootKeepsUnknownEntries(t *testing.T) {
	deletes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		switch r.URL.Path {
		case "/2/files/list_folder":
			_, _ = io.WriteString(w, `{"entries":[{".tag":"file","name":"keep.txt"}],"cursor":"","has_more":false}`)
		case "/2/files/delete_v2":
			deletes++
			_, _ = io.WriteString(w, `{"metadata":{".tag":"folder","name":"repo"}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", server.URL)
	p := NewDropboxProvider("/repo", staticTokenProvider("token"), server.Client())
	if err := p.Delete(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if deletes != 0 {
		t.Fatal("non-empty Dropbox root was deleted")
	}
}

func TestWebDAVDeleteEmptyRootShape(t *testing.T) {
	deletedPath := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(207)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:"><response><href>/repo/</href></response></multistatus>`)
		case http.MethodDelete:
			deletedPath = r.URL.Path
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p, err := NewWebDAVProvider(server.URL+"/repo/", "u", "p", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if deletedPath != "/repo" && deletedPath != "/repo/" {
		t.Fatalf("WebDAV deleted %q", deletedPath)
	}
}

func TestWebDAVDeleteRootKeepsUnknownEntries(t *testing.T) {
	deletes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(207)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:"><response><href>/repo/</href></response><response><href>/repo/keep.txt</href></response></multistatus>`)
		case http.MethodDelete:
			deletes++
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p, err := NewWebDAVProvider(server.URL+"/repo/", "u", "p", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if deletes != 0 {
		t.Fatal("non-empty WebDAV root was deleted")
	}
}
