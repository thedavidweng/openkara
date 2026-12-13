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
	local := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &present}
	streamMissingCloudMedia(&local)
	cloud := model.Song{AudioSourceKind: model.AudioSourceOriginal, FilePath: &missing}
	streamMissingCloudMedia(&cloud)
	if local.IsRemote() || !cloud.IsRemote() {
		t.Fatalf("local remote=%v, cloud remote=%v", local.IsRemote(), cloud.IsRemote())
	}
}
