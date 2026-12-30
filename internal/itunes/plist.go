package itunes

import (
	"encoding/xml"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

type LocalTrack struct {
	ID           string
	PersistentID string
	Title        string
	Artist       string
	Album        string
	DurationMS   uint64
	Year         uint32
	FilePath     string
	Extension    string
	Kind         string
	SizeBytes    uint64
	BitRate      uint32
	Lyrics       string
}

type LocalPlaylist struct {
	ID                string
	Name              string
	TrackIDs          []string
	DistinguishedKind int
}

type LocalLibrary struct {
	Tracks     []LocalTrack
	CloudItems []LocalTrack
	Playlists  []LocalPlaylist
}

var supportedLocalExtensions = map[string]struct {
	contentType string
	codec       string
}{
	"m4a":  {contentType: "audio/mp4", codec: "aac"},
	"mp3":  {contentType: "audio/mpeg", codec: "mp3"},
	"aac":  {contentType: "audio/aac", codec: "aac"},
	"flac": {contentType: "audio/flac", codec: "flac"},
	"wav":  {contentType: "audio/wav", codec: "wav"},
	"aif":  {contentType: "audio/aiff", codec: "aiff"},
	"aiff": {contentType: "audio/aiff", codec: "aiff"},
	"ogg":  {contentType: "audio/ogg", codec: "vorbis"},
	"opus": {contentType: "audio/ogg", codec: "opus"},
}

func isUnencryptedLocalAudio(kind, filePath string, protected, appleMusic bool) (string, bool) {
	if protected || appleMusic {
		return "", false
	}
	lowerKind := strings.ToLower(kind)
	if strings.Contains(lowerKind, "protected") || strings.Contains(lowerKind, "apple music") || strings.Contains(lowerKind, "video") {
		return "", false
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filePath), "."))
	if _, ok := supportedLocalExtensions[ext]; !ok {
		return "", false
	}
	return ext, true
}

func decodeFileURL(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return "", false
	}
	decoded, err := url.PathUnescape(u.Path)
	if err != nil || decoded == "" {
		return "", false
	}
	if runtime.GOOS == "windows" {
		if len(u.Host) == 2 && u.Host[1] == ':' {
			decoded = u.Host + decoded
		} else if len(decoded) >= 3 && decoded[0] == '/' && decoded[2] == ':' {
			decoded = decoded[1:]
		}
	}
	return filepath.FromSlash(decoded), true
}

func clampedUint32(v uint64) uint32 {
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

// ParseLibraryXML parses an Apple iTunes / Music.app plist XML export and
// returns all unencrypted local audio tracks and user playlists.
func ParseLibraryXML(r io.Reader) (*LocalLibrary, error) {
	root, err := parsePlistValue(xml.NewDecoder(r))
	if err != nil {
		return nil, err
	}
	dict, ok := root.(map[string]any)
	if !ok {
		return nil, errors.New("itunes: plist root is not a dict")
	}

	tracksByNumericID := map[string]LocalTrack{}
	var tracks []LocalTrack
	if rawTracks, ok := dict["Tracks"].(map[string]any); ok {
		for key, item := range rawTracks {
			td, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if trackType := strVal(td["Track Type"]); trackType != "" && trackType != "File" {
				continue
			}
			location, ok := decodeFileURL(strVal(td["Location"]))
			if !ok {
				continue
			}
			ext, ok := isUnencryptedLocalAudio(strVal(td["Kind"]), location, boolVal(td["Protected"]), boolVal(td["Apple Music"]))
			if !ok {
				continue
			}
			title := strings.TrimSpace(strVal(td["Name"]))
			if title == "" {
				title = strings.TrimSuffix(filepath.Base(location), filepath.Ext(location))
			}
			pid := strVal(td["Persistent ID"])
			numID := strVal(td["Track ID"])
			if numID == "" {
				numID = key
			}
			id := pid
			if id == "" {
				id = numID
			}
			track := LocalTrack{
				ID:           id,
				PersistentID: pid,
				Title:        title,
				Artist:       strings.TrimSpace(strVal(td["Artist"])),
				Album:        strings.TrimSpace(strVal(td["Album"])),
				DurationMS:   uint64Val(td["Total Time"]),
				Year:         clampedUint32(uint64Val(td["Year"])),
				FilePath:     location,
				Extension:    ext,
				Kind:         strVal(td["Kind"]),
				SizeBytes:    uint64Val(td["Size"]),
				BitRate:      clampedUint32(min(uint64Val(td["Bit Rate"]), math.MaxUint32/1000) * 1000),
			}
			tracks = append(tracks, track)
			tracksByNumericID[numID] = track
		}
	}

	var playlists []LocalPlaylist
	if rawPlaylists, ok := dict["Playlists"].([]any); ok {
		for _, item := range rawPlaylists {
			pd, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if boolVal(pd["Master"]) || boolVal(pd["Distinguished Kind"]) {
				continue
			}
			if _, hasVisible := pd["Visible"]; hasVisible && !boolVal(pd["Visible"]) {
				continue
			}
			if uint64Val(pd["Distinguished Kind"]) != 0 {
				continue
			}
			name := strings.TrimSpace(strVal(pd["Name"]))
			if name == "" {
				continue
			}
			var ids []string
			if items, ok := pd["Playlist Items"].([]any); ok {
				for _, entry := range items {
					ed, ok := entry.(map[string]any)
					if !ok {
						continue
					}
					if tr, exists := tracksByNumericID[strVal(ed["Track ID"])]; exists {
						ids = append(ids, tr.ID)
					}
				}
			}
			if len(ids) == 0 {
				continue
			}
			plID := strVal(pd["Playlist Persistent ID"])
			if plID == "" {
				plID = strVal(pd["Playlist ID"])
			}
			if plID == "" {
				continue
			}
			playlists = append(playlists, LocalPlaylist{ID: plID, Name: name, TrackIDs: ids})
		}
	}

	sort.Slice(tracks, func(i, j int) bool {
		if tracks[i].Title != tracks[j].Title {
			return tracks[i].Title < tracks[j].Title
		}
		return tracks[i].ID < tracks[j].ID
	})
	return &LocalLibrary{Tracks: tracks, Playlists: playlists}, nil
}

func parseLibraryFile(path string) (*LocalLibrary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseLibraryXML(f)
}

func parsePlistValue(dec *xml.Decoder) (any, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local == "plist" {
			return parsePlistValue(dec)
		}
		return parsePlistElement(dec, start)
	}
}

func parsePlistElement(dec *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		out := map[string]any{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				if t.Name.Local == "dict" {
					return out, nil
				}
			case xml.StartElement:
				if t.Name.Local != "key" {
					return nil, errors.New("itunes: expected <key> in plist dict")
				}
				keyText, err := readCharData(dec, "key")
				if err != nil {
					return nil, err
				}
				val, err := nextPlistElement(dec)
				if err != nil {
					return nil, err
				}
				out[keyText] = val
			}
		}
	case "array":
		var out []any
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				if t.Name.Local == "array" {
					return out, nil
				}
			case xml.StartElement:
				val, err := parsePlistElement(dec, t)
				if err != nil {
					return nil, err
				}
				out = append(out, val)
			}
		}
	case "string", "date", "data":
		return readCharData(dec, start.Name.Local)
	case "integer":
		text, err := readCharData(dec, "integer")
		if err != nil {
			return nil, err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil {
			return strings.TrimSpace(text), nil
		}
		return n, nil
	case "real":
		text, err := readCharData(dec, "real")
		if err != nil {
			return nil, err
		}
		f, _ := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return f, nil
	case "true":
		_, err := readCharData(dec, "true")
		return true, err
	case "false":
		_, err := readCharData(dec, "false")
		return false, err
	default:
		return nil, dec.Skip()
	}
}

func nextPlistElement(dec *xml.Decoder) (any, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if start, ok := tok.(xml.StartElement); ok {
			return parsePlistElement(dec, start)
		}
	}
}

func readCharData(dec *xml.Decoder, endName string) (string, error) {
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			sb.Write(t)
		case xml.EndElement:
			if t.Name.Local == endName {
				return sb.String(), nil
			}
		}
	}
}

func strVal(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return ""
	}
}

func uint64Val(v any) uint64 {
	switch x := v.(type) {
	case int64:
		if x > 0 {
			return uint64(x)
		}
	case string:
		n, _ := strconv.ParseUint(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}
