package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

// Older Chinese taggers wrote GBK into ID3 text fields declared ISO-8859-1.
func TestReadMetadataDecodesGBKTags(t *testing.T) {
	frame := func(id, gbk string) string {
		return id + string([]byte{0, 0, 0, byte(len(gbk) + 1), 0, 0, 0}) + gbk
	}
	frames := frame("TIT2", "\xc7\xe7\xcc\xec") + frame("TPE1", "\xd6\xdc\xbd\xdc\xc2\xd7") + frame("TALB", "\xd2\xb6\xbb\xdd\xc3\xc0")
	file := "ID3\x03\x00\x00\x00\x00\x00" + string([]byte{byte(len(frames))}) + frames
	metadata, err := readMetadataBytes([]byte(file), "mp3")
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []struct {
		got  *string
		want string
	}{{metadata.Title, "晴天"}, {metadata.Artist, "周杰伦"}, {metadata.Album, "叶惠美"}} {
		if field.got == nil || *field.got != field.want {
			t.Errorf("got %v, want %q", field.got, field.want)
		}
	}
}

func TestImportDecodesGBKLyricsFiles(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	audio := filepath.Join(t.TempDir(), "song.wav")
	writeWAV(t, audio, 8000)
	lrc := filepath.Join(filepath.Dir(audio), "song.lrc")
	write := func(gbk string) {
		if err := os.WriteFile(lrc, []byte(gbk), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stored := func(id, want string) {
		t.Helper()
		_, db, err := s.active()
		if err != nil {
			t.Fatal(err)
		}
		entry, err := db.GetLyrics(ctx, id)
		if err != nil || entry == nil || entry.LRC != want {
			t.Fatalf("stored lyrics %#v %v, want %q", entry, err, want)
		}
	}

	write("[00:01.00]\xc7\xe7\xcc\xec") // Beside the song as it is imported.
	res, err := s.ImportSongs(ctx, []string{audio}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatalf("import: %v %#v", err, res)
	}
	id := res.Imported[0].Hash
	stored(id, "[00:01.00]晴天")

	write("[00:01.00]\xd6\xdc\xbd\xdc\xc2\xd7") // Imported on its own later.
	if _, err := s.ImportLyricsFiles(ctx, []string{lrc}); err != nil {
		t.Fatal(err)
	}
	stored(id, "[00:01.00]周杰伦")
}
