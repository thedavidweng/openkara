package app

import (
	"os"
	"path/filepath"
	"testing"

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
