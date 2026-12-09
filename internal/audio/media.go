package audio

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"math"
	"path"
	"strings"
)

const CrossfadeMinMS uint32 = 500

// EqualPowerGains returns outgoing/incoming gains for a zero-based overlap frame.
func EqualPowerGains(overlapIndex, totalOverlapFrames uint64) (float32, float32) {
	if totalOverlapFrames <= 1 {
		return 0, 1
	}
	angle := float64(overlapIndex) / float64(totalOverlapFrames-1) * math.Pi / 2
	return float32(math.Cos(angle)), float32(math.Sin(angle))
}

// EffectiveOverlapFrames applies crossfade duration, track-half and 500ms floor bounds.
func EffectiveOverlapFrames(configuredDurationMS uint32, sampleRate uint32, outgoingTotalFrames, incomingTotalFrames, outgoingRemainingFrames uint64) (uint64, bool) {
	if sampleRate == 0 {
		return 0, false
	}
	configured := (uint64(configuredDurationMS)*uint64(sampleRate) + 500) / 1000
	effective := min(configured, outgoingTotalFrames/2, incomingTotalFrames/2, outgoingRemainingFrames)
	minimum := (uint64(CrossfadeMinMS)*uint64(sampleRate) + 500) / 1000
	return effective, effective >= minimum
}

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

// extractMediaGZipAudio returns the audio member of the one matching audio/.cdg pair.
// shortcut: Media+G playback buffers the zip once; upgrade for sparse remote zip members.
func extractMediaGZipAudio(reader io.ReadSeeker) (io.ReadSeeker, error) {
	archiveBytes, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read Media+G zip: %w", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, fmt.Errorf("open Media+G zip: %w", err)
	}
	var audioEntries, cdgEntries []int
	stems := map[int]string{}
	names := map[int]string{}
	for index, member := range archive.File {
		if member.FileInfo().IsDir() {
			continue
		}
		base := path.Base(member.Name)
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(base), "."))
		switch mediaGEntryKind(ext) {
		case "audio":
			audioEntries = append(audioEntries, index)
		case "cdg":
			cdgEntries = append(cdgEntries, index)
		default:
			continue
		}
		stems[index] = strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
		names[index] = base
	}
	if len(audioEntries) != 1 || len(cdgEntries) != 1 {
		return nil, fmt.Errorf("media+G zip must contain exactly one audio/.cdg pair")
	}
	audioIndex := audioEntries[0]
	if stems[audioIndex] == "" || stems[audioIndex] != stems[cdgEntries[0]] {
		return nil, fmt.Errorf("media+G zip audio and CDG stems do not match")
	}
	memberReader, err := archive.File[audioIndex].Open()
	if err != nil {
		return nil, fmt.Errorf("open %s in Media+G zip: %w", names[audioIndex], err)
	}
	audioBytes, readErr := io.ReadAll(memberReader)
	closeErr := memberReader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read %s in Media+G zip: %w", names[audioIndex], readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close %s in Media+G zip: %w", names[audioIndex], closeErr)
	}
	if len(audioBytes) == 0 {
		return nil, fmt.Errorf("media+G zip audio member %s is empty", names[audioIndex])
	}
	return bytes.NewReader(audioBytes), nil
}
