package catalog

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type YouTubeTarget struct {
	VideoID    string
	PlaylistID string
}

func ParseYouTubeURL(rawurl string) (YouTubeTarget, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawurl))
	if err != nil {
		return YouTubeTarget{}, errors.New("invalid YouTube URL")
	}
	host := parsed.Hostname()
	isYouTube := host == "youtu.be" || host == "www.youtube.com" || host == "youtube.com" || host == "m.youtube.com" || host == "music.youtube.com"
	if !isYouTube {
		return YouTubeTarget{}, errors.New("invalid YouTube URL")
	}
	if host == "youtu.be" {
		parts := strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")
		if parts[0] == "" {
			return YouTubeTarget{}, errors.New("invalid YouTube URL")
		}
		return YouTubeTarget{VideoID: parts[0]}, nil
	}
	query := parsed.Query()
	if parsed.Path == "/playlist" && query.Get("list") != "" {
		return YouTubeTarget{PlaylistID: query.Get("list")}, nil
	}
	if parsed.Path == "/watch" && query.Get("v") != "" {
		return YouTubeTarget{VideoID: query.Get("v")}, nil
	}
	for _, prefix := range []string{"/shorts/", "/live/"} {
		if strings.HasPrefix(strings.ToLower(parsed.Path), prefix) {
			id := strings.Trim(parsed.Path[len(prefix):], "/")
			if id != "" && !strings.Contains(id, "/") {
				return YouTubeTarget{VideoID: id}, nil
			}
		}
	}
	return YouTubeTarget{}, errors.New("invalid YouTube URL")
}

func youtubeQueueID(videoID string) string { return "yt:" + videoID }

func extractBetween(haystack, start, end string) string {
	from := strings.Index(haystack, start)
	if from < 0 {
		return ""
	}
	from += len(start)
	tail := haystack[from:]
	to := strings.Index(tail, end)
	if to < 0 {
		return ""
	}
	return tail[:to]
}

func rejectUnplayable(html string) *model.VideoUnavailableReason {
	if strings.Contains(html, `"status":"LOGIN_REQUIRED"`) || strings.Contains(html, "age-restricted") || strings.Contains(html, "confirm your age") {
		reason := model.VideoAgeRestricted
		return &reason
	}
	if strings.Contains(html, `"status":"ERROR"`) && strings.Contains(html, "private") {
		reason := model.VideoPrivate
		return &reason
	}
	if strings.Contains(html, "unlisted") && strings.Contains(html, `"status":"UNPLAYABLE"`) {
		reason := model.VideoUnlisted
		return &reason
	}
	if strings.Contains(html, `"status":"UNPLAYABLE"`) {
		reason := model.VideoUnavailable
		return &reason
	}
	return nil
}

func watchItemFromHTML(page, videoID, watchURL string) model.VideoQueueItem {
	title := html.UnescapeString(extractBetween(page, "<title>", " - YouTube</title>"))
	if title == "" {
		title = extractBetween(page, `"title":"`, `"`)
	}
	if title == "" {
		title = videoID
	}
	channel := extractBetween(page, `"ownerChannelName":"`, `"`)
	thumbnail := "https://i.ytimg.com/vi/" + videoID + "/hqdefault.jpg"
	return model.VideoQueueItem{ID: youtubeQueueID(videoID), Title: title, Channel: channel, ThumbnailURL: &thumbnail, WatchURL: watchURL}
}

func playlistItemsFromHTML(html string) []model.VideoQueueItem {
	marker := `"videoId":"`
	rest := html
	seen := map[string]bool{}
	var items []model.VideoQueueItem
	for {
		index := strings.Index(rest, marker)
		if index < 0 {
			break
		}
		rest = rest[index+len(marker):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			break
		}
		videoID := rest[:end]
		if len(videoID) < 6 || seen[videoID] {
			continue
		}
		seen[videoID] = true
		thumbnail := "https://i.ytimg.com/vi/" + videoID + "/hqdefault.jpg"
		items = append(items, model.VideoQueueItem{ID: youtubeQueueID(videoID), Title: videoID, ThumbnailURL: &thumbnail, WatchURL: "https://www.youtube.com/watch?v=" + videoID})
	}
	return items
}

func (s *Service) fetchYouTube(ctx context.Context, rawurl string) (string, error) {
	if strings.Contains(rawurl, "/youtubei/v1/player") || strings.Contains(rawurl, "/player?") {
		return "", errors.New("YouTube /player stream URLs are not used")
	}
	if s.youtubeFetch != nil {
		return s.youtubeFetch(ctx, rawurl)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 OpenKara")
	res, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("YouTube returned %s", res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return string(data), err
}

func youtubeUnavailableResolution(rawurl string, reason model.VideoUnavailableReason) model.YoutubeResolution {
	return model.YoutubeResolution{SourceID: "youtube", URL: rawurl, Items: []model.VideoQueueItem{}, Unavailable: &reason}
}

func (s *Service) ResolveYouTube(ctx context.Context, rawurl string) (model.YoutubeResolution, error) {
	if s.config != nil {
		cfg := s.config.Config()
		if !cfg.EffectiveYoutubeSourceEnabled() {
			return model.YoutubeResolution{}, errors.New("YouTube source is disabled")
		}
	}
	if strings.Contains(rawurl, "/youtubei/v1/player") || strings.Contains(rawurl, "/player?") {
		return model.YoutubeResolution{}, errors.New("YouTube /player stream URLs are not used")
	}
	target, err := ParseYouTubeURL(rawurl)
	if err != nil {
		return youtubeUnavailableResolution(rawurl, model.VideoInvalidURL), nil
	}
	if target.VideoID != "" {
		watchURL := "https://www.youtube.com/watch?v=" + target.VideoID
		html, err := s.fetchYouTube(ctx, watchURL)
		if err != nil {
			return model.YoutubeResolution{}, err
		}
		if reason := rejectUnplayable(html); reason != nil {
			return youtubeUnavailableResolution(rawurl, *reason), nil
		}
		return model.YoutubeResolution{SourceID: "youtube", URL: rawurl, Items: []model.VideoQueueItem{watchItemFromHTML(html, target.VideoID, watchURL)}}, nil
	}
	playlistURL := "https://www.youtube.com/playlist?list=" + target.PlaylistID
	html, err := s.fetchYouTube(ctx, playlistURL)
	if err != nil {
		return model.YoutubeResolution{}, err
	}
	if reason := rejectUnplayable(html); reason != nil {
		return youtubeUnavailableResolution(rawurl, *reason), nil
	}
	items := playlistItemsFromHTML(html)
	if len(items) == 0 {
		return youtubeUnavailableResolution(rawurl, model.VideoUnavailable), nil
	}
	return model.YoutubeResolution{SourceID: "youtube", URL: rawurl, Items: items}, nil
}

func (s *Service) SetYouTubeEnabled(ctx context.Context, enabled bool) error {
	if s.config == nil {
		return errors.New("config manager is not configured")
	}
	return s.config.Update(func(c *config.AppConfig) {
		c.YoutubeSourceEnabled = &enabled
	})
}
