package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestStreamMissingCloudMedia(t *testing.T) {
	present := filepath.Join(t.TempDir(), "song.mp3")
	if err := os.WriteFile(present, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "gone.mp3")
	empty := filepath.Join(t.TempDir(), "empty.mp3")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	local := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &present}
	streamMissingCloudMedia(&local)
	cloud := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &missing}
	streamMissingCloudMedia(&cloud)
	emptyCloud := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &empty}
	streamMissingCloudMedia(&emptyCloud)
	dirCloud := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &dir}
	streamMissingCloudMedia(&dirCloud)
	if local.IsRemote() || !cloud.IsRemote() || !emptyCloud.IsRemote() || !dirCloud.IsRemote() {
		t.Fatalf("local remote=%v, missing=%v empty=%v dir=%v", local.IsRemote(), cloud.IsRemote(), emptyCloud.IsRemote(), dirCloud.IsRemote())
	}
}

type testRemoteCDGObject struct {
	data []byte
	size uint64
}

func (r *testRemoteCDGObject) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
func (r *testRemoteCDGObject) Size() uint64 {
	if r.size != 0 {
		return r.size
	}
	return uint64(len(r.data))
}
func (r *testRemoteCDGObject) Revision() string { return "rev1" }
func (r *testRemoteCDGObject) Close() error     { return nil }

func TestResolveCDGPathMaterializesRemoteZipGraphics(t *testing.T) {
	var zipBytes bytes.Buffer
	zw := zip.NewWriter(&zipBytes)
	member, err := zw.Create("song.cdg")
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, cdg.PacketSize)
	raw[0], raw[1] = cdg.CommandCDG, 1
	if _, err := member.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	mediaPath := filepath.Join(root, "media", "song.zip")
	container := model.MediaGZip
	song := model.Song{FilePath: &mediaPath, MediaGContainer: &container}
	opened := ""
	path, err := resolveCDGPath(context.Background(), song, root, true, func(_ context.Context, objectPath string) (remoteCDGObject, error) {
		opened = objectPath
		return &testRemoteCDGObject{data: zipBytes.Bytes()}, nil
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if opened != "media/song.zip" {
		t.Fatalf("remote object %q", opened)
	}
	packets, err := cdg.ParseFileOrZip(context.Background(), path)
	if err != nil || len(packets) != 1 || !packets[0].IsCDG() {
		t.Fatalf("materialized packets len=%d err=%v", len(packets), err)
	}
}

func TestResolveCDGPathMaterializesRemotePairedGraphics(t *testing.T) {
	raw := make([]byte, cdg.PacketSize)
	raw[0], raw[1] = cdg.CommandCDG, 1
	root := t.TempDir()
	cdgPath := filepath.Join(root, "media-g", "song.cdg")
	song := model.Song{CdgPath: &cdgPath}
	opened := ""
	path, err := resolveCDGPath(context.Background(), song, root, true, func(_ context.Context, objectPath string) (remoteCDGObject, error) {
		opened = objectPath
		return &testRemoteCDGObject{data: raw}, nil
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if opened != "media-g/song.cdg" {
		t.Fatalf("remote object %q", opened)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("materialized cdg len=%d err=%v", len(got), err)
	}
}

func TestResolveCDGPathRejectsOversizedRemoteGraphics(t *testing.T) {
	root := t.TempDir()
	cdgPath := filepath.Join(root, "media-g", "song.cdg")
	song := model.Song{CdgPath: &cdgPath}
	cacheDir := t.TempDir()
	_, err := resolveCDGPath(context.Background(), song, root, true, func(context.Context, string) (remoteCDGObject, error) {
		return &testRemoteCDGObject{data: []byte{1}, size: uint64(cdg.MaxGraphicsBytes + 1)}, nil
	}, cacheDir)
	if !errors.Is(err, cdg.ErrGraphicsTooLarge) {
		t.Fatalf("oversized remote graphics error %v", err)
	}
	entries, readErr := os.ReadDir(cacheDir)
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("cache entries=%d err=%v", len(entries), readErr)
	}
}
