package catalog

import (
	"context"
	"encoding/json"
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

// youtubePlayability is the part of a watch page that says whether it plays.
type youtubePlayability struct {
	Status string `json:"status"`
	// AgeGate is set only when signing in is needed to confirm an age. The
	// reason text beside it depends on the page's language.
	AgeGate int `json:"desktopLegacyAgeGateReason"`
}

// playabilityFromHTML reads the page's own status object. The rest of the page
// mentions words such as "private" for every video. A page without the object,
// such as a consent page, has an empty status.
func playabilityFromHTML(page string) (youtubePlayability, error) {
	var playability youtubePlayability
	_, object, found := strings.Cut(page, `"playabilityStatus":`)
	if !found {
		return playability, nil
	}
	err := json.NewDecoder(strings.NewReader(object)).Decode(&playability)
	return playability, err
}

func youtubeVideoItem(videoID, title, channel string) model.VideoQueueItem {
	thumbnail := "https://i.ytimg.com/vi/" + videoID + "/hqdefault.jpg"
	return model.VideoQueueItem{ID: youtubeQueueID(videoID), Title: title, Channel: channel, ThumbnailURL: &thumbnail, WatchURL: youtubeWatchURL(videoID)}
}

func youtubeWatchURL(videoID string) string { return "https://www.youtube.com/watch?v=" + videoID }

// resolveYouTubeVideo returns the video, or why it cannot be played.
func (s *Service) resolveYouTubeVideo(ctx context.Context, videoID string) (item model.VideoQueueItem, unavailable model.VideoUnavailableReason, err error) {
	page, err := s.fetchYouTube(ctx, youtubeWatchURL(videoID))
	if err != nil {
		return item, "", err
	}
	playability, err := playabilityFromHTML(page)
	if err != nil {
		return item, "", fmt.Errorf("read YouTube video status: %w", err)
	}
	switch {
	case playability.Status == "ERROR" || playability.Status == "UNPLAYABLE":
		return item, model.VideoUnavailable, nil
	case playability.AgeGate != 0:
		return item, model.VideoAgeRestricted, nil
	case playability.Status == "LOGIN_REQUIRED" || playability.Status == "":
		return s.describeYouTubeVideo(ctx, videoID)
	}
	title := html.UnescapeString(extractBetween(page, "<title>", " - YouTube</title>"))
	return youtubeVideoItem(videoID, title, extractBetween(page, `"ownerChannelName":"`, `"`)), "", nil
}

// describeYouTubeVideo asks YouTube's oEmbed endpoint about a video whose page
// wants a sign-in. That is a private video, or a public one that YouTube asked
// this client to prove it is not a bot for, which the watch page can still play.
func (s *Service) describeYouTubeVideo(ctx context.Context, videoID string) (item model.VideoQueueItem, unavailable model.VideoUnavailableReason, err error) {
	body, err := s.fetchYouTube(ctx, "https://www.youtube.com/oembed?format=json&url="+url.QueryEscape(youtubeWatchURL(videoID)))
	var status youtubeStatusError
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusForbidden:
			return item, model.VideoPrivate, nil
		case http.StatusBadRequest, http.StatusNotFound:
			return item, model.VideoUnavailable, nil
		}
	}
	if err != nil {
		return item, "", err
	}
	var video struct {
		Title  string `json:"title"`
		Author string `json:"author_name"`
	}
	if err := json.Unmarshal([]byte(body), &video); err != nil {
		return item, "", fmt.Errorf("read YouTube video details: %w", err)
	}
	return youtubeVideoItem(videoID, video.Title, video.Author), "", nil
}

type youtubeStatusError int

func (e youtubeStatusError) Error() string {
	return fmt.Sprintf("YouTube returned %d %s", int(e), http.StatusText(int(e)))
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
		items = append(items, youtubeVideoItem(videoID, videoID, ""))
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
		return "", youtubeStatusError(res.StatusCode)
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
		item, unavailable, err := s.resolveYouTubeVideo(ctx, target.VideoID)
		if err != nil {
			return model.YoutubeResolution{}, err
		}
		if unavailable != "" {
			return youtubeUnavailableResolution(rawurl, unavailable), nil
		}
		return model.YoutubeResolution{SourceID: "youtube", URL: rawurl, Items: []model.VideoQueueItem{item}}, nil
	}
	html, err := s.fetchYouTube(ctx, "https://www.youtube.com/playlist?list="+target.PlaylistID)
	if err != nil {
		return model.YoutubeResolution{}, err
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
