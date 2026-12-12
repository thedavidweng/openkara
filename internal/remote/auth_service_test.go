package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestAddRemoteLibraryCreatesWebDAVRoot(t *testing.T) {
	type webdavFile struct {
		data []byte
		etag string
	}
	dirs := map[string]bool{"/": true}
	files := map[string]webdavFile{}
	putContentLength := int64(-2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch r.Method {
		case "PROPFIND":
			if !dirs[path] {
				if _, ok := files[path]; !ok {
					http.NotFound(w, r)
					return
				}
			}
			writeProp := func(href, name string, file webdavFile, collection bool) string {
				resourceType := ""
				length := ""
				etag := ""
				if collection {
					resourceType = "<D:resourcetype><D:collection/></D:resourcetype>"
				} else {
					resourceType = "<D:resourcetype/>"
					length = "<D:getcontentlength>" + strconv.Itoa(len(file.data)) + "</D:getcontentlength>"
					etag = "<D:getetag>\"" + file.etag + "\"</D:getetag>"
				}
				return "<D:response><D:href>" + href + "</D:href><D:propstat><D:prop><D:displayname>" + name + "</D:displayname>" + length + etag + resourceType + "</D:prop></D:propstat></D:response>"
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">`)
			if file, ok := files[path]; ok {
				_, _ = io.WriteString(w, writeProp(path, filepath.Base(path), file, false))
			} else {
				_, _ = io.WriteString(w, writeProp(path, filepath.Base(path), webdavFile{}, true))
				if r.Header.Get("Depth") == "1" {
					for child := range dirs {
						if filepath.Dir(child) == path && child != path {
							_, _ = io.WriteString(w, writeProp(child, filepath.Base(child), webdavFile{}, true))
						}
					}
					for child, file := range files {
						if filepath.Dir(child) == path {
							_, _ = io.WriteString(w, writeProp(child, filepath.Base(child), file, false))
						}
					}
				}
			}
			_, _ = io.WriteString(w, `</D:multistatus>`)
		case "MKCOL":
			if dirs[path] {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if parent := filepath.Dir(path); !dirs[parent] {
				w.WriteHeader(http.StatusConflict)
				return
			}
			dirs[path] = true
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			if parent := filepath.Dir(path); !dirs[parent] {
				w.WriteHeader(http.StatusConflict)
				return
			}
			putContentLength = r.ContentLength
			data, _ := io.ReadAll(r.Body)
			files[path] = webdavFile{data: data, etag: "rev-1"}
			w.Header().Set("ETag", `"rev-1"`)
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			file, ok := files[path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(file.data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc := testService(t, t.TempDir())
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderWebDAV, ServerURL: server.URL, CredentialKey: "user", WebDAVPassword: "pass"}
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderWebDAV, RemoteRootLocator: "new-root", DisplayName: "WebDAV Library"}
	if _, err := svc.AddRemoteLibrary(context.Background(), candidate, connection); err != nil {
		t.Fatal(err)
	}
	if !dirs["/new-root"] {
		t.Fatalf("WebDAV root was not created: %#v", dirs)
	}
	file, ok := files["/new-root/openkara.db"]
	if !ok {
		t.Fatalf("snapshot was not published into the root: %#v", files)
	}
	if putContentLength != int64(len(file.data)) || putContentLength <= 0 {
		t.Fatalf("PUT Content-Length = %d for %d bytes", putContentLength, len(file.data))
	}
}
