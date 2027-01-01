package remote

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

type fakeDriveFile struct {
	id, name, parent, mimeType string
	data                       []byte
	created, modified          string
	headRevision               string
}

type fakeDrive struct {
	mu       sync.Mutex
	files    map[string]*fakeDriveFile
	order    []string
	next     int
	sessions map[string]fakeDriveUpload
}

func newFakeDrive() *fakeDrive {
	return &fakeDrive{files: map[string]*fakeDriveFile{"root": {id: "root", name: "My Drive", mimeType: "application/vnd.google-apps.folder"}}, next: 1}
}

func (f *fakeDrive) addFolder(parent, name, created string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("folder%d", f.next)
	f.next++
	f.files[id] = &fakeDriveFile{id: id, name: name, parent: parent, mimeType: "application/vnd.google-apps.folder", created: created, modified: created}
	f.order = append(f.order, id)
	return id
}

func (f *fakeDrive) addFile(parent, name string, data []byte, created, modified string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addFileLocked(parent, name, data, created, modified)
}

func (f *fakeDrive) addFileLocked(parent, name string, data []byte, created, modified string) string {
	id := fmt.Sprintf("file%d", f.next)
	f.next++
	f.files[id] = &fakeDriveFile{id: id, name: name, parent: parent, data: append([]byte(nil), data...), created: created, modified: modified, headRevision: "rev-" + id}
	f.order = append(f.order, id)
	return id
}

var driveNamePattern = regexp.MustCompile(`name = '((?:\\'|[^'])*)'`)
var driveParentPattern = regexp.MustCompile(`'([^']+)' in parents`)

func driveQueryName(q string) (string, bool) {
	match := driveNamePattern.FindStringSubmatch(q)
	if match == nil {
		return "", false
	}
	return strings.ReplaceAll(match[1], `\'`, `'`), true
}

func (f *fakeDrive) fileJSON(file *fakeDriveFile) map[string]any {
	return map[string]any{
		"id": file.id, "name": file.name, "size": strconv.Itoa(len(file.data)),
		"md5Checksum": md5Hex(file.data), "createdTime": file.created, "modifiedTime": file.modified,
		"headRevisionId": file.headRevision,
	}
}

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func (f *fakeDrive) list(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query().Get("q")
	name, hasName := driveQueryName(q)
	parent := ""
	if match := driveParentPattern.FindStringSubmatch(q); match != nil {
		parent = match[1]
	}
	folderMIME := "application/vnd.google-apps.folder"
	wantFolders, filterMIME := false, false
	if strings.Contains(q, "mimeType = '"+folderMIME+"'") {
		wantFolders, filterMIME = true, true
	} else if strings.Contains(q, "mimeType != '"+folderMIME+"'") {
		wantFolders, filterMIME = false, true
	}
	matches := []*fakeDriveFile{}
	for i := len(f.order) - 1; i >= 0; i-- {
		file := f.files[f.order[i]]
		if file == nil || (parent != "" && file.parent != parent) || (hasName && file.name != name) {
			continue
		}
		if filterMIME && (file.mimeType == folderMIME) != wantFolders {
			continue
		}
		matches = append(matches, file)
	}
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if pageSize <= 0 {
		pageSize = 100
	}
	start := 0
	if token := r.URL.Query().Get("pageToken"); token != "" {
		start, _ = strconv.Atoi(token)
	}
	end := min(len(matches), start+pageSize)
	out := map[string]any{"files": []map[string]any{}}
	files := out["files"].([]map[string]any)
	for _, file := range matches[start:end] {
		files = append(files, f.fileJSON(file))
	}
	out["files"] = files
	if end < len(matches) {
		out["nextPageToken"] = strconv.Itoa(end)
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeDrive) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files" {
		f.list(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/drive/v3/files/") {
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
		f.mu.Lock()
		file := f.files[id]
		f.mu.Unlock()
		if file == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("alt") == "media" {
				_, _ = w.Write(file.data)
				return
			}
			_ = json.NewEncoder(w).Encode(f.fileJSON(file))
		case http.MethodDelete:
			f.mu.Lock()
			delete(f.files, id)
			for i, ordered := range f.order {
				if ordered == id {
					f.order = append(f.order[:i], f.order[i+1:]...)
					break
				}
			}
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/drive/v3/files" {
		var metadata struct {
			Name    string   `json:"name"`
			Parents []string `json:"parents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&metadata)
		parent := "root"
		if len(metadata.Parents) != 0 {
			parent = metadata.Parents[0]
		}
		now := "2025-01-01T00:00:00.000Z"
		id := f.addFolder(parent, metadata.Name, now)
		f.mu.Lock()
		file := f.files[id]
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(f.fileJSON(file))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/upload/") {
		f.upload(w, r)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

type fakeDriveUpload struct {
	method, path, fields string
	metadata             fakeDriveMetadata
}

type fakeDriveMetadata struct {
	Name    string   `json:"name"`
	Parents []string `json:"parents"`
}

// upload serves multipart uploads and both steps of a resumable upload. Like
// Drive, a response carries only id, name and mimeType unless the request
// named its fields.
func (f *fakeDrive) upload(w http.ResponseWriter, r *http.Request) {
	if session, ok := strings.CutPrefix(r.URL.Path, "/upload/session/"); ok {
		f.mu.Lock()
		pending := f.sessions[session]
		f.mu.Unlock()
		data, _ := io.ReadAll(r.Body)
		f.storeUpload(w, pending, data)
		return
	}
	pending := fakeDriveUpload{method: r.Method, path: r.URL.Path, fields: r.URL.Query().Get("fields")}
	if r.URL.Query().Get("uploadType") == "resumable" {
		_ = json.NewDecoder(r.Body).Decode(&pending.metadata)
		f.mu.Lock()
		if f.sessions == nil {
			f.sessions = map[string]fakeDriveUpload{}
		}
		id := strconv.Itoa(len(f.sessions) + 1)
		f.sessions[id] = pending
		f.mu.Unlock()
		w.Header().Set("Location", "http://"+r.Host+"/upload/session/"+id)
		return
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	var data []byte
	for partIndex := 0; ; partIndex++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		payload, _ := io.ReadAll(part)
		if partIndex == 0 {
			_ = json.Unmarshal(payload, &pending.metadata)
		} else {
			data = payload
		}
	}
	f.storeUpload(w, pending, data)
}

func (f *fakeDrive) storeUpload(w http.ResponseWriter, pending fakeDriveUpload, data []byte) {
	f.mu.Lock()
	var file *fakeDriveFile
	if pending.method == http.MethodPost {
		parent := "root"
		if len(pending.metadata.Parents) != 0 {
			parent = pending.metadata.Parents[0]
		}
		id := f.addFileLocked(parent, pending.metadata.Name, data, "2025-01-02T00:00:00.000Z", "2025-01-02T00:00:00.000Z")
		file = f.files[id]
	} else {
		id, _ := url.PathUnescape(strings.TrimPrefix(pending.path, "/upload/drive/v3/files/"))
		file = f.files[id]
		if file != nil {
			file.data = append([]byte(nil), data...)
			file.headRevision += "-next"
			file.modified = time.Now().UTC().Format(time.RFC3339Nano)
		}
	}
	if file == nil {
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	full := f.fileJSON(file)
	f.mu.Unlock()
	fields := pending.fields
	if fields == "" {
		fields = "id,name,mimeType"
	}
	response := map[string]any{}
	for _, field := range strings.Split(fields, ",") {
		if v, ok := full[field]; ok {
			response[field] = v
		}
	}
	_ = json.NewEncoder(w).Encode(response)
}

func testDriveProvider(t *testing.T) (*fakeDrive, *GoogleDriveProvider) {
	t.Helper()
	fake := newFakeDrive()
	server := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(server.Close)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_API_BASE", server.URL)
	t.Setenv("OPENKARA_GOOGLE_DRIVE_UPLOAD_BASE", server.URL)
	return fake, NewGoogleDriveProvider("root", staticTokenProvider("token"), server.Client())
}

func TestGoogleDriveSameNameFoldersAreOneLogicalFolder(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	oldMedia := fake.addFolder("root", "media", "2024-01-01T00:00:00.000Z")
	newMedia := fake.addFolder("root", "media", "2024-02-01T00:00:00.000Z")
	fake.addFile(oldMedia, "old.mp3", []byte("old"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	fake.addFile(newMedia, "new.mp3", []byte("new"), "2024-02-02T00:00:00.000Z", "2024-02-02T00:00:00.000Z")

	if _, size, err := provider.Stat(ctx, "media/old.mp3"); err != nil || size != 3 {
		t.Fatalf("old duplicate-folder file stat size=%d err=%v", size, err)
	}
	if _, size, err := provider.Stat(ctx, "media/new.mp3"); err != nil || size != 3 {
		t.Fatalf("new duplicate-folder file stat size=%d err=%v", size, err)
	}
	if _, err := provider.Put(ctx, "media/created.mp3", strings.NewReader("created"), 7, ""); err != nil {
		t.Fatal(err)
	}
	createdParents := []string{}
	fake.mu.Lock()
	for _, file := range fake.files {
		if file.name == "created.mp3" {
			createdParents = append(createdParents, file.parent)
		}
	}
	fake.mu.Unlock()
	if len(createdParents) != 1 || createdParents[0] != oldMedia {
		t.Fatalf("created file parents %v, want oldest folder %s", createdParents, oldMedia)
	}
}

func TestGoogleDriveSnapshotDuplicatesRequireExplicitChoice(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	wrong := fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, []byte("right"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")

	if _, _, err := provider.Stat(ctx, snapshotObject); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("ambiguous snapshot stat err=%v, want ErrChoiceNeeded", err)
	}
	choices, err := provider.ObjectChoices(ctx, snapshotObject)
	if err != nil || len(choices) != 2 {
		t.Fatalf("choices %#v err=%v", choices, err)
	}
	if err := provider.ChooseObject(ctx, snapshotObject, right); err != nil {
		t.Fatal(err)
	}
	rev, size, err := provider.Stat(ctx, snapshotObject)
	if err != nil || rev != "rev-"+right || size != int64(len("right")) {
		t.Fatalf("chosen snapshot rev=%q size=%d err=%v", rev, size, err)
	}

	// Changing the set requires a fresh decision.
	newer := fake.addFile("root", snapshotObject, []byte("newer"), "2024-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	rev, _, err = provider.Stat(ctx, snapshotObject)
	if !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("remembered snapshot rev=%q err=%v, newer=%s wrong=%s", rev, err, newer, wrong)
	}
}

func TestGoogleDriveMediaChoosesNewestOrMatchingMD5(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	media := fake.addFolder("root", "media", "2024-01-01T00:00:00.000Z")
	newest := fake.addFile(media, "song.mp3", []byte("newest"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	fake.addFile(media, "song.mp3", []byte("older"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	if rev, _, err := provider.Stat(ctx, "media/song.mp3"); err != nil || rev != "rev-"+newest {
		t.Fatalf("media rev=%q err=%v, want newest duplicate", rev, err)
	}

	md5data := []byte("md5 matching content")
	md5name := md5Hex(md5data) + ".mp3"
	matching := fake.addFile(media, md5name, md5data, "2024-01-03T00:00:00.000Z", "2024-01-03T00:00:00.000Z")
	fake.addFile(media, md5name, []byte("wrong but newer"), "2024-01-04T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	if rev, _, err := provider.Stat(ctx, "media/"+md5name); err != nil || rev != "rev-"+matching {
		t.Fatalf("md5-matched media rev=%q err=%v", rev, err)
	}
}

func TestGoogleDriveMissingRememberedMediaFallsBackToDuplicate(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	media := fake.addFolder("root", "media", "2024-01-01T00:00:00.000Z")
	chosen := fake.addFile(media, "song.mp3", []byte("old"), "2024-01-01T00:00:00.000Z", "2024-01-01T00:00:00.000Z")
	remaining := fake.addFile(media, "song.mp3", []byte("new"), "2024-01-02T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	if err := provider.ChooseObject(ctx, "media/song.mp3", chosen); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	delete(fake.files, chosen)
	for i, id := range fake.order {
		if id == chosen {
			fake.order = append(fake.order[:i], fake.order[i+1:]...)
			break
		}
	}
	fake.mu.Unlock()

	rev, _, err := provider.Stat(ctx, "media/song.mp3")
	if err != nil || rev != "rev-"+remaining {
		t.Fatalf("fallback media rev=%q err=%v, want remaining duplicate %s", rev, err, remaining)
	}
}

func TestGoogleDriveChoiceIsStoredInSyncState(t *testing.T) {
	fake, provider := testDriveProvider(t)
	fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-library")

	if err := svc.CheckLibrary(context.Background(), lib.ID); err != nil {
		t.Fatal(err)
	}
	state, _ := svc.Status(lib.ID)
	if state != StateChoiceNeeded {
		t.Fatalf("state=%q, want choice_needed", state)
	}
	if err := svc.ChooseSnapshot(context.Background(), lib.ID, right); err != nil {
		t.Fatal(err)
	}
	stored := loadState(svc.statePath(lib.ID)).ObjectIDs
	if stored[snapshotObject] != right {
		t.Fatalf("remembered object IDs %#v, want %q", stored, right)
	}
	choices, err := svc.SnapshotChoices(context.Background(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(choices) != 0 {
		t.Fatalf("snapshot choices still offered after remembering one: %#v", choices)
	}
}

func TestGoogleDrivePagesAllDuplicateFiles(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	oldest := ""
	for i := 0; i < 1001; i++ {
		id := fake.addFile("root", "page-test.bin", []byte("duplicate"), "2024-01-01T00:00:00.000Z", "2024-01-01T00:00:00.000Z")
		if i == 0 {
			oldest = id
		}
	}
	matching := fake.addFile("root", "page-test.bin", []byte("newest"), "2024-01-02T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	rev, _, err := provider.Stat(ctx, "page-test.bin")
	if err != nil || rev != "rev-"+matching || rev == "rev-"+oldest {
		t.Fatalf("paged duplicate rev=%q err=%v, oldest=%s newest=%s", rev, err, oldest, matching)
	}
}

func TestGoogleDriveRememberedChoiceSurvivesRuntimeRecreation(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-library-reload")
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ChooseSnapshot(ctx, lib.ID, right); err != nil {
		t.Fatal(err)
	}

	provider2 := NewGoogleDriveProvider("root", staticTokenProvider("token"), provider.client)
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider2, nil }
	svc.mu.Lock()
	delete(svc.libs, lib.ID)
	svc.mu.Unlock()

	rt, err := svc.runtimeFor(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil || rev != "rev-"+right {
		t.Fatalf("reloaded pin: %s %v", rev, err)
	}
	newer := fake.addFile("root", snapshotObject, []byte("newer"), "2024-01-03T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	if _, _, err := rt.store.Stat(ctx, snapshotObject); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("new file %s did not invalidate choice: %v", newer, err)
	}
}

func TestGoogleDrivePutUpdatesChosenSnapshotAndNeverDuplicatesName(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	wrong := fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, []byte("right"), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	if err := provider.ChooseObject(ctx, snapshotObject, right); err != nil {
		t.Fatal(err)
	}
	rev, _, err := provider.Stat(ctx, snapshotObject)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Put(ctx, snapshotObject, strings.NewReader("updated"), int64(len("updated")), rev); err != nil {
		t.Fatal(err)
	}

	fake.mu.Lock()
	if string(fake.files[right].data) != "updated" || string(fake.files[wrong].data) != "wrong" {
		fake.mu.Unlock()
		t.Fatalf("wrong snapshot updated: right=%q wrong=%q", fake.files[right].data, fake.files[wrong].data)
	}
	count := 0
	for _, file := range fake.files {
		if file.name == snapshotObject {
			count++
		}
	}
	fake.mu.Unlock()
	if count != 2 {
		t.Fatalf("snapshot object count after update = %d, want original two", count)
	}
	if _, err := provider.Put(ctx, snapshotObject, strings.NewReader("third"), int64(len("third")), ""); err != ErrConflict {
		t.Fatalf("create over existing snapshot err=%v, want conflict", err)
	}
	fake.mu.Lock()
	count = 0
	for _, file := range fake.files {
		if file.name == snapshotObject {
			count++
		}
	}
	fake.mu.Unlock()
	if count != 2 {
		t.Fatalf("snapshot object count after conflicting create = %d, want two", count)
	}
}

func TestGoogleDriveIDsStaySortedDeterministically(t *testing.T) {
	files := []driveFile{{ID: "b", CreatedTime: "2024-01-02T00:00:00Z"}, {ID: "a", CreatedTime: "2024-01-01T00:00:00Z"}}
	sort.SliceStable(files, func(i, j int) bool { return driveCreatedLess(files[i], files[j]) })
	if files[0].ID != "a" {
		t.Fatalf("oldest ordering %#v", files)
	}
}

func TestAddRemoteLibraryWithDuplicateSnapshotsEntersChoiceState(t *testing.T) {
	fake, provider := testDriveProvider(t)
	fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	candidate := model.RemoteLibraryCandidate{Provider: model.RemoteProviderGoogleDrive, RemoteRootLocator: "root", RemotePathDisplay: "My Drive", DisplayName: "Drive"}
	connection := model.RemoteConnectionConfig{Type: model.RemoteProviderGoogleDrive, OAuthClientID: "client"}
	snap, err := svc.AddRemoteLibrary(context.Background(), candidate, connection)
	if err != nil {
		t.Fatalf("duplicate snapshots should not reject the connection: %v", err)
	}
	if snap.ActiveLibraryID == nil {
		t.Fatal("duplicate snapshot library was not activated")
	}
	state, _ := svc.Status(*snap.ActiveLibraryID)
	if state != StateChoiceNeeded {
		t.Fatalf("state=%q, want choice_needed", state)
	}
	media := fake.addFolder("root", "media", "2024-01-03T00:00:00.000Z")
	fake.addFile(media, "song.mp3", []byte("audio"), "2024-01-03T00:00:00.000Z", "2024-01-03T00:00:00.000Z")
	if err := svc.CheckLibrary(context.Background(), *snap.ActiveLibraryID); err != nil {
		t.Fatal(err)
	}
	if progress, _ := svc.ReconcileStatus(*snap.ActiveLibraryID); progress.Total != 0 || progress.AddedSongs != 0 {
		t.Fatalf("refresh scanned files against an unchosen snapshot: %#v", progress)
	}
	choices, err := svc.SnapshotChoices(context.Background(), *snap.ActiveLibraryID)
	if err != nil || len(choices) != 2 {
		t.Fatalf("snapshot choices %#v err=%v", choices, err)
	}
	adopted := ""
	svc.SetHooks(Hooks{Adopted: func(id string) { adopted = id }})
	if err := svc.ChooseSnapshot(context.Background(), *snap.ActiveLibraryID, right); err != nil {
		t.Fatal(err)
	}
	if adopted != *snap.ActiveLibraryID {
		t.Fatalf("choosing a snapshot did not announce the adopted library: %q", adopted)
	}
	state, _ = svc.Status(*snap.ActiveLibraryID)
	if state != StateUpToDate {
		t.Fatalf("state after choice=%q, want up_to_date", state)
	}
}

func validSnapshotBytes(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), snapshotObject)
	db, err := cache.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoogleDriveRootFolderDuplicatesStayOpenToLaterMatches(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	ctx := context.Background()
	firstRoot := fake.addFolder("root", "OpenKara", "2024-01-01T00:00:00.000Z")
	if _, err := provider.Put(ctx, "media/first.mp3", strings.NewReader("first"), 5, ""); err != nil {
		t.Fatal(err)
	}
	secondRoot := fake.addFolder("root", "OpenKara", "2024-02-01T00:00:00.000Z")
	secondMedia := fake.addFolder(secondRoot, "media", "2024-02-02T00:00:00.000Z")
	fake.addFile(secondMedia, "second.mp3", []byte("second"), "2024-02-03T00:00:00.000Z", "2024-02-03T00:00:00.000Z")

	if _, _, err := provider.Stat(ctx, "media/second.mp3"); err != nil {
		t.Fatalf("duplicate root child was not searched: %v", err)
	}
	fake.mu.Lock()
	createdParent, mediaInFirst := "", ""
	for _, file := range fake.files {
		if file.name == "first.mp3" {
			createdParent = file.parent
		}
		if file.name == "media" && file.parent == firstRoot {
			mediaInFirst = file.id
		}
	}
	fake.mu.Unlock()
	if createdParent == "" || createdParent != mediaInFirst {
		t.Fatalf("new file parent %q, want media folder %q in the oldest duplicate root", createdParent, mediaInFirst)
	}
}

func TestGoogleDriveLargePutReturnsTheStoredRevision(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	large := strings.Repeat("x", 5<<20)
	rev, err := provider.Put(ctx, "openkara.db", strings.NewReader(large), int64(len(large)), "")
	if err != nil {
		t.Fatal(err)
	}
	if stat, _, err := provider.Stat(ctx, "openkara.db"); err != nil || stat != rev {
		t.Fatalf("created revision %q, stat %q %v", rev, stat, err)
	}
	rev, err = provider.Put(ctx, "openkara.db", strings.NewReader(large), int64(len(large)), rev)
	if err != nil {
		t.Fatal(err)
	}
	if stat, _, err := provider.Stat(ctx, "openkara.db"); err != nil || stat != rev {
		t.Fatalf("updated revision %q, stat %q %v", rev, stat, err)
	}
	if len(fake.sessions) != 2 {
		t.Fatalf("large puts should use resumable uploads, got %d sessions", len(fake.sessions))
	}
}

func TestGoogleDriveRefreshReportsMissingSongsWhenNamedRootIsGone(t *testing.T) {
	fake, rootProvider := testDriveProvider(t)
	provider := NewGoogleDriveProvider("OpenKara", staticTokenProvider("token"), rootProvider.client)
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-refresh-missing-root")
	setDriveRegistration(t, svc, lib.ID, "OpenKara")
	addSong(t, svc.liveRoot(lib.ID), svc.liveRoot(lib.ID), "song", "Song")
	if err := publish(t, svc, lib, false); err != nil {
		t.Fatal(err)
	}
	db := openRuntimeDBForTest(t, svc, lib)
	if err := db.UpsertStems(context.Background(), cache.StemCacheEntry{SongHash: "song", VocalsPath: "stems/song/vocals.wav", AccompPath: "stems/song/accompaniment.wav", SeparatedAt: 2, ModelVariant: string(model.ModelVariantHtdemucs)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	rootID := driveFileIDByNameParent(fake, "OpenKara", "root")
	if rootID == "" {
		t.Fatal("library root missing")
	}
	fake.mu.Lock()
	fake.files[rootID].name = "Archive"
	fake.mu.Unlock()

	if err := svc.CheckLibrary(context.Background(), lib.ID); err != nil {
		t.Fatal(err)
	}
	_, report := svc.ReconcileStatus(lib.ID)
	if report == nil || len(report.MissingPrimaryMedia) != 1 || report.MissingPrimaryMedia[0].Path != "media/song.mp3" {
		t.Fatalf("missing-song report %#v", report)
	}
	if got := driveFileIDByNameParent(fake, "OpenKara", "root"); got != "" {
		t.Fatal("refresh recreated the missing library root")
	}
	db = openRuntimeDBForTest(t, svc, lib)
	defer db.Close()
	stems, err := db.GetStems(context.Background(), "song")
	if err != nil || stems == nil {
		t.Fatalf("missing-root refresh deleted cloud stem record %#v: %v", stems, err)
	}
}

func TestGoogleDriveChoiceWithDirtyLibraryKeepsPinForConflictResolution(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-choice-dirty")
	if err := saveState(svc.statePath(lib.ID), libraryState{PublishedRev: "old-revision", Dirty: true, MutationSeq: 1}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}

	if err := svc.ChooseSnapshot(ctx, lib.ID, right); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("dirty choice must request conflict resolution, got %v", err)
	}
	if provider.RememberedObjectIDs()[snapshotObject] != right {
		t.Fatal("conflict choice pin was rolled back")
	}
	state := loadState(svc.statePath(lib.ID))
	if state.ObjectIDs[snapshotObject] != right || !state.ChoiceNeeded || !state.Dirty {
		t.Fatalf("wrong conflict state %#v", state)
	}
}

func TestGoogleDriveFailedChoiceRestoresSnapshotAlternatives(t *testing.T) {
	fake, provider := testDriveProvider(t)
	ctx := context.Background()
	fake.addFile("root", snapshotObject, []byte("wrong"), "2024-01-01T00:00:00.000Z", "2025-01-01T00:00:00.000Z")
	right := fake.addFile("root", snapshotObject, validSnapshotBytes(t), "2024-01-02T00:00:00.000Z", "2024-01-02T00:00:00.000Z")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return provider, nil }
	lib := registerCloud(t, svc, "drive-choice-rollback")
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	openErr := errors.New("chosen snapshot does not open")
	svc.SetLibraryHooks(LibraryHooks{CloseActive: func() {}, OpenActive: func() error { return openErr }})

	if err := svc.ChooseSnapshot(ctx, lib.ID, right); !errors.Is(err, openErr) {
		t.Fatalf("choose error %v, want open error", err)
	}
	state := loadState(svc.statePath(lib.ID))
	if !state.ChoiceNeeded {
		t.Fatal("failed choice was persisted as resolved")
	}
	if state.ObjectIDs[snapshotObject] == right {
		t.Fatalf("failed choice remains pinned in state %#v", state.ObjectIDs)
	}
	if provider.RememberedObjectIDs()[snapshotObject] == right {
		t.Fatal("failed choice remains pinned in provider")
	}
	choices, err := svc.SnapshotChoices(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(choices) != 2 {
		t.Fatalf("snapshot choices after rollback %#v", choices)
	}
}

func previewFixture(t *testing.T, title string, future bool) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), snapshotObject)
	db, err := cache.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO songs (hash,title,artist,imported_at) VALUES ('same','Shared','Artist',1),(?,?,'Artist',2)`, title, title); err != nil {
		t.Fatal(err)
	}
	if future {
		if _, err := db.Exec(`PRAGMA user_version=99999`); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoogleDrivePreviewAndReselect(t *testing.T) {
	ctx := context.Background()
	fake, p := testDriveProvider(t)
	a := fake.addFile("root", snapshotObject, previewFixture(t, "First", false), "", "")
	b := fake.addFile("root", snapshotObject, previewFixture(t, "Second", false), "", "")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return p, nil }
	lib := registerCloud(t, svc, "dupes")
	choices, err := svc.SnapshotChoices(ctx, lib.ID)
	if err != nil || len(choices) != 2 {
		t.Fatalf("choices: %#v %v", choices, err)
	}
	for _, c := range choices {
		if c.Problem != "" || c.Count != 2 || c.Partial || len(c.Unique) != 1 || c.Unique[0] != map[string]string{a: "First — Artist", b: "Second — Artist"}[c.ID] {
			t.Fatalf("bad comparison: %#v", c)
		}
	}
	fake.mu.Lock()
	fake.files[a].headRevision = "changed"
	fake.mu.Unlock()
	if err := svc.ChooseSnapshot(ctx, lib.ID, a); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("changed revision accepted: %v", err)
	}
	if _, err := svc.SnapshotChoices(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ChooseSnapshot(ctx, lib.ID, a); err != nil {
		t.Fatal(err)
	}
	choices, err = svc.ReselectSnapshotChoices(ctx, lib.ID)
	if err != nil || len(choices) != 2 {
		t.Fatalf("reselection: %#v %v", choices, err)
	}
	for _, c := range choices {
		if c.Selected != (c.ID == a) {
			t.Fatalf("wrong selection: %#v", c)
		}
	}
	if err := svc.ChooseSnapshot(ctx, lib.ID, b); err != nil {
		t.Fatal(err)
	}
	songs, problem := inspectSongs(ctx, liveDBPath(svc.dbRootFor(lib)))
	if problem != "" || len(songs) != 2 || songs[0].hash != "Second" {
		t.Fatalf("not adopted: %#v %s", songs, problem)
	}
	fake.addFile("root", snapshotObject, previewFixture(t, "Future", true), "", "")
	if err := svc.ChooseSnapshot(ctx, lib.ID, a); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("changed set accepted: %v", err)
	}
	if _, err := p.Put(ctx, snapshotObject, strings.NewReader("bad"), 3, "rev-"+b); !errors.Is(err, ErrChoiceNeeded) {
		t.Fatalf("ambiguous write: %v", err)
	}
	choices, err = svc.SnapshotChoices(ctx, lib.ID)
	if err != nil || len(choices) != 3 {
		t.Fatalf("changed choices: %#v %v", choices, err)
	}
	for _, c := range choices {
		if !c.Partial || len(c.Unique) > 0 || c.ID != a && c.ID != b && c.Problem != "version" {
			t.Fatalf("misleading partial comparison: %#v", c)
		}
	}
}

func TestGoogleDriveRemovedSelectionRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	fake, p := testDriveProvider(t)
	a := fake.addFile("root", snapshotObject, previewFixture(t, "A", false), "", "")
	b := fake.addFile("root", snapshotObject, previewFixture(t, "B", false), "", "")
	svc := testService(t, t.TempDir())
	svc.factory = func(context.Context, model.RegisteredLibrary) (Store, error) { return p, nil }
	lib := registerCloud(t, svc, "removed")
	if err := svc.ChooseSnapshot(ctx, lib.ID, a); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.files[a].name = "archived"
	fake.mu.Unlock()
	if err := svc.CheckLibrary(ctx, lib.ID); err != nil {
		t.Fatal(err)
	}
	choices, err := svc.SnapshotChoices(ctx, lib.ID)
	if err != nil || len(choices) != 1 || choices[0].ID != b || !choices[0].Changed || choices[0].Count != 2 {
		t.Fatalf("remaining: %#v %v", choices, err)
	}
	songs, _ := inspectSongs(ctx, liveDBPath(svc.dbRootFor(lib)))
	if len(songs) != 2 || songs[0].hash != "A" {
		t.Fatalf("silently replaced: %#v", songs)
	}
	if err := svc.ChooseSnapshot(ctx, lib.ID, b); err != nil {
		t.Fatal(err)
	}
	if choices, err = svc.SnapshotChoices(ctx, lib.ID); err != nil || len(choices) != 0 {
		t.Fatalf("after confirmation: %#v %v", choices, err)
	}
}
