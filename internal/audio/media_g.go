package audio

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
)

func mediaGEntryKind(ext string) string {
	switch strings.ToLower(ext) {
	case "mp3", "flac", "wav", "ogg", "m4a", "aac", "wma":
		return "audio"
	case "cdg":
		return "cdg"
	default:
		return ""
	}
}

// extractMediaGZipAudio reads the one matching audio/.cdg pair in a Media+G
// archive and returns the audio member bytes. Decoding needs only the member
// bytes because MyGo probes the embedded audio container by magic bytes.
func extractMediaGZipAudio(reader io.ReadSeeker) (io.ReadSeeker, error) {
	// shortcut: Media+G playback buffers the zip once; upgrade when archive
	// members can be decoded directly from sparse remote range chunks.
	archiveBytes, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read Media+G zip: %w", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, fmt.Errorf("open Media+G zip: %w", err)
	}

	type entryRef struct {
		index int
		name  string
		stem  string
		ext   string
	}
	var audioEntries, cdgEntries []entryRef
	for index, member := range archive.File {
		if member.FileInfo().IsDir() {
			continue
		}
		base := path.Base(member.Name)
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(base), "."))
		kind := mediaGEntryKind(ext)
		if kind == "" {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
		entry := entryRef{index: index, name: base, stem: stem, ext: ext}
		if kind == "audio" {
			audioEntries = append(audioEntries, entry)
		} else {
			cdgEntries = append(cdgEntries, entry)
		}
	}
	if len(audioEntries) != 1 || len(cdgEntries) != 1 {
		return nil, fmt.Errorf("media+G zip must contain exactly one audio/.cdg pair")
	}
	audioEntry := audioEntries[0]
	cdgEntry := cdgEntries[0]
	if audioEntry.stem == "" || audioEntry.stem != cdgEntry.stem {
		return nil, fmt.Errorf("media+G zip audio and CDG stems do not match")
	}

	member := archive.File[audioEntry.index]
	memberReader, err := member.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s in Media+G zip: %w", audioEntry.name, err)
	}
	audioBytes, readErr := io.ReadAll(memberReader)
	closeErr := memberReader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read %s in Media+G zip: %w", audioEntry.name, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close %s in Media+G zip: %w", audioEntry.name, closeErr)
	}
	if len(audioBytes) == 0 {
		return nil, fmt.Errorf("media+G zip audio member %s is empty", audioEntry.name)
	}
	return bytes.NewReader(audioBytes), nil
}
