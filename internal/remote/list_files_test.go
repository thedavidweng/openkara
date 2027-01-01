package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func collectListedFiles(t *testing.T, store Store, folder string, pageSize int) ([]ListedFile, [][]ListedFile) {
	t.Helper()
	var files []ListedFile
	var pages [][]ListedFile
	err := store.ListFiles(context.Background(), folder, pageSize, func(page []ListedFile) error {
		pages = append(pages, append([]ListedFile(nil), page...))
		files = append(files, page...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, pages
}

func listedPaths(files []ListedFile) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		out = append(out, file.Path)
	}
	sort.Strings(out)
	return out
}

func TestFilesystemListFilesRecursiveAndPaged(t *testing.T) {
	root := t.TempDir()
	for rel, data := range map[string]string{
		"openkara.db":        "db",
		"media/a.mp3":        "audio",
		"media/nested/b.wav": "wav",
		"stems/a/vocals.ogg": "stem",
		".DS_Store":          "junk",
		"media/.DS_Store":    "junk",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, pages := collectListedFiles(t, NewFileStore(root), "", 2)
	got := strings.Join(listedPaths(files), ",")
	want := "media/a.mp3,media/nested/b.wav,openkara.db,stems/a/vocals.ogg"
	if got != want {
		t.Fatalf("paths %q, want %q", got, want)
	}
	if len(pages) != 2 {
		t.Fatalf("pages %d, want 2: %#v", len(pages), pages)
	}
	for _, file := range files {
		if file.Size == 0 || file.Revision == "" {
			t.Fatalf("file lacks size/revision: %+v", file)
		}
	}
}

func TestDropboxListFilesRecursiveAndPaged(t *testing.T) {
	type dropboxEntry struct {
		tag, path, rev string
		size           int64
	}
	pages := map[string][]dropboxEntry{
		"first": {
			{tag: "folder", path: "/repo/media"},
			{tag: "file", path: "/repo/media/a.mp3", rev: "rev-a", size: 10},
			{tag: "file", path: "/repo/openkara.db", rev: "rev-db", size: 20},
		},
		"cursor-1": {
			{tag: "file", path: "/repo/media/nested/b.wav", rev: "rev-b", size: 30},
		},
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Errorf("bad json: %v", err)
		}
		calls++
		key := "first"
		if r.URL.Path == "/2/files/list_folder/continue" {
			key = fmt.Sprint(payload["cursor"])
		} else if r.URL.Path == "/2/files/list_folder" {
			if payload["recursive"] != true || payload["limit"] != float64(2) {
				t.Errorf("list payload %#v", payload)
			}
		} else {
			w.WriteHeader(404)
			return
		}
		entries := []map[string]any{}
		for _, entry := range pages[key] {
			entries = append(entries, map[string]any{".tag": entry.tag, "name": entry.path[strings.LastIndex(entry.path, "/")+1:], "path_display": entry.path, "path_lower": strings.ToLower(entry.path), "rev": entry.rev, "size": entry.size})
		}
		hasMore := key == "first"
		cursor := ""
		if hasMore {
			cursor = "cursor-1"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"entries": entries, "has_more": hasMore, "cursor": cursor})
	}))
	defer server.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", server.URL)
	provider := NewDropboxProvider("/repo", staticTokenProvider("token"), server.Client())
	files, gotPages := collectListedFiles(t, provider, "", 2)
	got := strings.Join(listedPaths(files), ",")
	want := "media/a.mp3,media/nested/b.wav,openkara.db"
	if got != want {
		t.Fatalf("paths %q, want %q", got, want)
	}
	if calls != 2 || len(gotPages) != 2 {
		t.Fatalf("calls %d pages %d, want 2/2", calls, len(gotPages))
	}
	byPath := map[string]ListedFile{}
	for _, file := range files {
		byPath[file.Path] = file
	}
	if byPath["media/a.mp3"].Size != 10 || byPath["media/a.mp3"].Revision != "rev-a" {
		t.Fatalf("bad metadata: %+v", byPath["media/a.mp3"])
	}
}

func webdavResponseXML(href string, collection bool, size int, etag string) string {
	resource := ""
	if collection {
		resource = "<collection/>"
	}
	return fmt.Sprintf(`<response><href>%s</href><propstat><prop><displayname>x</displayname><getcontentlength>%d</getcontentlength><getetag>%s</getetag><getlastmodified>Wed, 01 Jan 2025 00:00:00 GMT</getlastmodified><resourcetype>%s</resourcetype></prop></propstat></response>`, href, size, etag, resource)
}

func TestWebDAVListFilesRecursiveAndPaged(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" || r.Header.Get("Depth") != "1" {
			w.WriteHeader(405)
			return
		}
		w.WriteHeader(207)
		var responses []string
		switch r.URL.Path {
		case "/repo/", "/repo":
			responses = append(responses,
				webdavResponseXML("/repo/", true, 0, ""),
				webdavResponseXML("/repo/openkara.db", false, 20, "rev-db"),
				webdavResponseXML("/repo/media/", true, 0, ""),
			)
		case "/repo/media/", "/repo/media":
			responses = append(responses,
				webdavResponseXML("/repo/media/", true, 0, ""),
				webdavResponseXML("/repo/media/a.mp3", false, 10, "rev-a"),
				webdavResponseXML("/repo/media/nested/", true, 0, ""),
			)
		case "/repo/media/nested/", "/repo/media/nested":
			responses = append(responses,
				webdavResponseXML("/repo/media/nested/", true, 0, ""),
				webdavResponseXML("/repo/media/nested/b.wav", false, 30, ""),
			)
		default:
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, `<?xml version="1.0"?><multistatus xmlns="DAV:">`+strings.Join(responses, "")+`</multistatus>`)
	}))
	defer server.Close()
	provider, err := NewWebDAVProvider(server.URL+"/repo/", "u", "p", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	files, pages := collectListedFiles(t, provider, "", 2)
	got := strings.Join(listedPaths(files), ",")
	want := "media/a.mp3,media/nested/b.wav,openkara.db"
	if got != want {
		t.Fatalf("paths %q, want %q", got, want)
	}
	if len(pages) != 2 {
		t.Fatalf("pages %d, want 2: %#v", len(pages), pages)
	}
	for _, file := range files {
		if file.Size == 0 || file.Revision == "" {
			t.Fatalf("file lacks size/revision: %+v", file)
		}
	}
}

func TestListFilesReportsMissingRoots(t *testing.T) {
	if err := NewFileStore(filepath.Join(t.TempDir(), "missing")).ListFiles(context.Background(), "", 10, func([]ListedFile) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("filesystem missing root error %v", err)
	}

	dropboxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `not_found`)
	}))
	defer dropboxServer.Close()
	t.Setenv("OPENKARA_DROPBOX_API_BASE", dropboxServer.URL)
	dropbox := NewDropboxProvider("/repo", staticTokenProvider("token"), dropboxServer.Client())
	if err := dropbox.ListFiles(context.Background(), "", 10, func([]ListedFile) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dropbox missing root error %v", err)
	}

	webdavServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer webdavServer.Close()
	webdav, err := NewWebDAVProvider(webdavServer.URL+"/repo/", "u", "p", webdavServer.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := webdav.ListFiles(context.Background(), "", 10, func([]ListedFile) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("webdav missing root error %v", err)
	}
}

type fakeDriveListingObject struct {
	id, name, parent, mime, rev string
	size                        int64
}

func TestGoogleDriveListFilesRecursiveDuplicatesAndPages(t *testing.T) {
	objects := []fakeDriveListingObject{
		{id: "root-file", name: "root.txt", parent: "root", mime: "text/plain", rev: "rev-root", size: 4},
		{id: "ds", name: ".DS_Store", parent: "root", mime: "application/octet-stream", rev: "rev-ds", size: 18},
		{id: "media", name: "media", parent: "root", mime: "application/vnd.google-apps.folder"},
		{id: "media-ds", name: ".DS_Store", parent: "media", mime: "application/octet-stream", rev: "rev-mds", size: 18},
		{id: "x2", name: "x.mp3", parent: "media", mime: "audio/mpeg", rev: "rev-x2", size: 12},
		{id: "sub", name: "sub", parent: "media", mime: "application/vnd.google-apps.folder"},
		{id: "x1", name: "x.mp3", parent: "media", mime: "audio/mpeg", rev: "rev-x1", size: 11},
		{id: "deep", name: "deep.flac", parent: "sub", mime: "audio/flac", rev: "rev-deep", size: 30},
		{id: "dup1", name: "dup", parent: "root", mime: "application/vnd.google-apps.folder"},
		{id: "dup2", name: "dup", parent: "root", mime: "application/vnd.google-apps.folder"},
		{id: "dup-file-1", name: "a.txt", parent: "dup1", mime: "text/plain", rev: "rev-d1", size: 41},
		{id: "dup-file-2", name: "a.txt", parent: "dup2", mime: "text/plain", rev: "rev-d2", size: 42},
	}
	parentPattern := regexp.MustCompile(`'([^']+)' in parents`)
	namePattern := regexp.MustCompile(`name = '([^']+)'`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/drive/v3/files" {
			w.WriteHeader(404)
			return
		}
		query := r.URL.Query()
		parent := ""
		if match := parentPattern.FindStringSubmatch(query.Get("q")); len(match) == 2 {
			parent = match[1]
		}
		name := ""
		if match := namePattern.FindStringSubmatch(query.Get("q")); len(match) == 2 {
			name = match[1]
		}
		foldersOnly := strings.Contains(query.Get("q"), "mimeType = 'application/vnd.google-apps.folder'")
		matched := []fakeDriveListingObject{}
		for _, object := range objects {
			if object.parent != parent || (name != "" && object.name != name) || (foldersOnly && object.mime != "application/vnd.google-apps.folder") {
				continue
			}
			matched = append(matched, object)
		}
		pageSize, _ := strconv.Atoi(query.Get("pageSize"))
		if pageSize <= 0 {
			pageSize = 100
		}
		start, _ := strconv.Atoi(query.Get("pageToken"))
		end := min(start+pageSize, len(matched))
		next := ""
		if end < len(matched) {
			next = strconv.Itoa(end)
		}
		files := []map[string]any{}
		for _, object := range matched[start:end] {
			files = append(files, map[string]any{"id": object.id, "name": object.name, "mimeType": object.mime, "size": strconv.FormatInt(object.size, 10), "headRevisionId": object.rev})
		}
		response := map[string]any{"files": files}
		if next != "" {
			response["nextPageToken"] = next
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	provider := NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client())
	files, pages := collectListedFiles(t, provider, "", 2)
	counts := map[string]int{}
	revisions := map[string][]string{}
	for _, file := range files {
		counts[file.Path]++
		revisions[file.Path] = append(revisions[file.Path], file.Revision)
	}
	for _, file := range files {
		if strings.Contains(file.Path, ".DS_Store") {
			t.Fatalf("ignored OS metadata listed: %#v", file)
		}
	}
	for path, count := range map[string]int{"root.txt": 1, "media/x.mp3": 1, "media/sub/deep.flac": 1, "dup/a.txt": 1} {
		if counts[path] != count {
			t.Fatalf("%s count %d, want %d; all %#v", path, counts[path], count, files)
		}
	}
	// Duplicate Drive objects collapse to one selected object so reconciliation,
	// Stat and playback all see the same copy.
	if revisions["media/x.mp3"][0] != "rev-x2" || revisions["dup/a.txt"][0] == "" {
		t.Fatalf("selected duplicate revisions %#v", revisions)
	}
	if statRev, _, err := provider.Stat(context.Background(), "media/x.mp3"); err != nil || statRev != revisions["media/x.mp3"][0] {
		t.Fatalf("stat revision %q err %v, listed %#v", statRev, err, revisions["media/x.mp3"])
	}
	for _, page := range pages {
		if len(page) > 2 {
			t.Fatalf("page too large: %#v", page)
		}
	}

	mediaFiles, _ := collectListedFiles(t, provider, "media", 2)
	mediaCounts := map[string]int{}
	for _, file := range mediaFiles {
		mediaCounts[file.Path]++
	}
	if mediaCounts["media/x.mp3"] != 1 || mediaCounts["media/sub/deep.flac"] != 1 || len(mediaFiles) != 2 {
		t.Fatalf("media listing %#v", mediaFiles)
	}
}

func TestListedFilesRejectInvalidFolder(t *testing.T) {
	for _, store := range []Store{NewFileStore(t.TempDir())} {
		if err := store.ListFiles(context.Background(), "../outside", 10, func([]ListedFile) error { return nil }); err == nil {
			t.Fatal("invalid folder accepted")
		}
	}
}
