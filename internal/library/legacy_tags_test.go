package library

import "testing"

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
