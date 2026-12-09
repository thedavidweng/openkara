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
