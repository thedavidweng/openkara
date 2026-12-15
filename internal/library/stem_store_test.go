package library

import (
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
)

func TestCloudStemRecordKeepsPortablePathsForRemoteOnlyFiles(t *testing.T) {
	root, err := CreateRoot(filepath.Join(t.TempDir(), "lib"))
	if err != nil {
		t.Fatal(err)
	}
	entry := cache.StemCacheEntry{SongHash: "h", VocalsPath: "stems/h/vocals.ogg", AccompPath: "stems/h/accompaniment.ogg"}
	if _, err := cachedStemRecord(root, entry, false); err == nil {
		t.Fatal("a local library must not count stems whose files are missing")
	}
	record, err := cachedStemRecord(root, entry, true)
	if err != nil || record == nil || *record.Paths.Vocals != entry.VocalsPath || *record.Paths.Accomp != entry.AccompPath {
		t.Fatalf("cloud record: %v %#v", err, record)
	}
}
