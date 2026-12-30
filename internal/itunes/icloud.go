package itunes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

const (
	defaultWebBase      = "https://music.apple.com"
	defaultAPIBase      = "https://api.music.apple.com"
	defaultAMPBase      = "https://amp-api.music.apple.com"
	defaultPlaybackURL  = "https://play.music.apple.com/WebObjects/MZPlay.woa/wa/webPlayback"
	appleWebUserAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	maxHLSPlaylistBytes = 4 << 20
	maxHLSDepth         = 3
)

var (
	jwtCandidatePattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,300}\.eyJ[A-Za-z0-9_-]{20,1000}\.[A-Za-z0-9_-]{20,500}`)
	scriptSrcPattern    = regexp.MustCompile(`(?i)\ssrc\s*=\s*["']([^"']+)["']`)
	scriptTagPattern    = regexp.MustCompile(`(?i)<script\b[^>]*>`)
	assetBundlePattern  = regexp.MustCompile(`^/assets/index(?:-legacy)?[~-][A-Za-z0-9_-]+\.js$`)
	flavorBitrateRe     = regexp.MustCompile(`(?i)p(\d+)$`)
	extXMapURIRe        = regexp.MustCompile(`(?:^|[,:])URI="([^"]+)"`)
)

type cloudSession struct {
	Token          string `json:"media_user_token"`
	DeveloperToken string `json:"developer_token,omitempty"`
	Storefront     string `json:"storefront"`
	Language       string `json:"language,omitempty"`
	AccountID      string `json:"account_id"`
	DisplayName    string `json:"display_name"`
}

type appleMediaObject struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes struct {
		Name             string `json:"name"`
		ArtistName       string `json:"artistName"`
		AlbumName        string `json:"albumName"`
		DurationInMillis uint64 `json:"durationInMillis"`
		ISRC             string `json:"isrc"`
		ReleaseDate      string `json:"releaseDate"`
		TrackCount       uint32 `json:"trackCount"`
		InFavorites      *bool  `json:"inFavorites"`
		Artwork          *struct {
			URL string `json:"url"`
		} `json:"artwork"`
		PlayParams *struct {
			ID        string `json:"id"`
			Kind      string `json:"kind"`
			IsLibrary bool   `json:"isLibrary"`
			CatalogID string `json:"catalogId"`
			GlobalID  string `json:"globalId"`
		} `json:"playParams"`
		Description *struct {
			Standard string `json:"standard"`
			Short    string `json:"short"`
		} `json:"description"`
	} `json:"attributes"`
	Relationships struct {
		Catalog struct {
			Data []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"data"`
		} `json:"catalog"`
	} `json:"relationships"`
}

func (s *Source) developerToken(ctx context.Context) (string, error) {
	now := time.Now().Unix()
	s.mu.Lock()
	if s.devToken != "" && s.devTokenExp > now+300 {
		tok := s.devToken
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()

	page, err := s.fetchText(ctx, s.webBase+"/", nil)
	if err != nil {
		return "", err
	}
	var scripts []string
	for _, tag := range scriptTagPattern.FindAllString(page, -1) {
		m := scriptSrcPattern.FindStringSubmatch(tag)
		if len(m) < 2 {
			continue
		}
		raw := strings.ReplaceAll(m[1], "&amp;", "&")
		if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "?#") {
			continue
		}
		var rel string
		if strings.HasPrefix(raw, "/") {
			rel = raw
		} else if strings.HasPrefix(raw, s.webBase+"/") {
			rel = strings.TrimPrefix(raw, s.webBase)
		}
		if !assetBundlePattern.MatchString(rel) {
			continue
		}
		full := s.webBase + rel
		scripts = append(scripts, full)
		if len(scripts) == 4 {
			break
		}
	}
	if len(scripts) == 0 {
		return "", errors.New("itunes: Apple Music web player did not publish a script bundle")
	}
	var fallbackTok string
	var fallbackExp int64
	for _, scriptURL := range scripts {
		bundle, err := s.fetchText(ctx, scriptURL, nil)
		if err != nil {
			continue
		}
		for _, candidate := range jwtCandidatePattern.FindAllString(bundle, -1) {
			exp, iss, ok := validateDeveloperToken(candidate, now)
			if !ok {
				continue
			}
			if fallbackTok == "" {
				fallbackTok, fallbackExp = candidate, exp
			}
			if iss == "AMPWebPlay" {
				s.mu.Lock()
				s.devToken, s.devTokenExp = candidate, exp
				s.mu.Unlock()
				return candidate, nil
			}
		}
	}
	if fallbackTok != "" {
		s.mu.Lock()
		s.devToken, s.devTokenExp = fallbackTok, fallbackExp
		s.mu.Unlock()
		return fallbackTok, nil
	}
	return "", errors.New("itunes: Apple Music web player did not publish a usable developer token")
}

func decodeJWTPart(part string) (map[string]any, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	return out, true
}

func validateDeveloperToken(token string, now int64) (exp int64, iss string, ok bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, "", false
	}
	header, ok := decodeJWTPart(parts[0])
	if !ok || strVal(header["alg"]) != "ES256" {
		return 0, "", false
	}
	payload, ok := decodeJWTPart(parts[1])
	if !ok {
		return 0, "", false
	}
	iss = strVal(payload["iss"])
	expFloat, _ := payload["exp"].(float64)
	iatFloat, _ := payload["iat"].(float64)
	if iss == "" || int64(iatFloat) <= 0 || int64(expFloat) <= now {
		return 0, "", false
	}
	if origin, ok := payload["origin"].(string); ok && strings.Contains(origin, "*") {
		return 0, "", false
	}
	roots, _ := payload["root_https_origin"].([]any)
	matchedApple := false
	for _, r := range roots {
		if strings.EqualFold(strings.TrimSpace(strVal(r)), "apple.com") {
			matchedApple = true
			break
		}
	}
	if !matchedApple {
		return 0, "", false
	}
	return int64(expFloat), iss, true
}

func (s *Source) fetchText(ctx context.Context, rawURL string, headers map[string]string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", appleWebUserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("itunes: HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return string(body), err
}

func (s *Source) appleAPI(ctx context.Context, base, apiPath string, query url.Values, cred *cloudSession, lyrics bool, out any) error {
	var devTok string
	var err error
	if cred != nil && strings.TrimSpace(cred.DeveloperToken) != "" {
		devTok = strings.TrimSpace(cred.DeveloperToken)
	} else {
		devTok, err = s.developerToken(ctx)
		if err != nil {
			return err
		}
	}
	fullURL := strings.TrimSuffix(base, "/") + "/v1/" + strings.TrimPrefix(apiPath, "/")
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+devTok)
	req.Header.Set("Origin", s.webBase)
	req.Header.Set("Referer", s.webBase+"/")
	req.Header.Set("User-Agent", appleWebUserAgent)
	if cred != nil && cred.Token != "" {
		if lyrics && cred.DeveloperToken == "" {
			req.Header.Set("Cookie", "media-user-token="+cred.Token)
		} else if cred.DeveloperToken != "" {
			req.Header.Set("Music-User-Token", cred.Token)
		} else {
			req.Header.Set("Media-User-Token", cred.Token)
		}
	}
	res, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nativemedia.Refuse(model.ImportRefusalSignInRequired, "Apple Music session expired. Sign in again.")
	}
	if res.StatusCode == http.StatusNotFound && lyrics {
		return nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("itunes: Apple API returned HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(body)) == 0 || out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

func (s *Source) verifyAppleToken(ctx context.Context, rawToken string) (*cloudSession, error) {
	token := strings.Trim(strings.TrimSpace(rawToken), `"`)
	if unescaped, err := url.PathUnescape(token); err == nil {
		token = unescaped
	}
	if len(token) < 16 || len(token) > 4096 || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("itunes: invalid media-user-token")
	}
	probe := &cloudSession{Token: token}
	var sfResp struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				DefaultLanguageTag string `json:"defaultLanguageTag"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := s.appleAPI(ctx, s.apiBase, "me/storefront", nil, probe, false, &sfResp); err != nil {
		return nil, err
	}
	if len(sfResp.Data) == 0 || len(sfResp.Data[0].ID) != 2 {
		return nil, errors.New("itunes: could not determine storefront")
	}
	storefront := strings.ToLower(sfResp.Data[0].ID)
	lang := sfResp.Data[0].Attributes.DefaultLanguageTag
	sum := sha256.Sum256([]byte(token))
	accountID := "apple-" + hex.EncodeToString(sum[:16])
	displayName := "iCloud Music Library · " + strings.ToUpper(storefront)

	var socialResp struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Name string `json:"name"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := s.appleAPI(ctx, s.apiBase, "me/social-profile", nil, probe, false, &socialResp); err == nil && len(socialResp.Data) > 0 {
		if id := strings.TrimSpace(socialResp.Data[0].ID); id != "" {
			accountID = id
		}
		if name := strings.TrimSpace(socialResp.Data[0].Attributes.Name); name != "" {
			displayName = name
		}
	}
	return &cloudSession{
		Token:       token,
		Storefront:  storefront,
		Language:    lang,
		AccountID:   accountID,
		DisplayName: displayName,
	}, nil
}

func allowedAppleMediaHost(rawURL string, allowLoopback bool) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if allowLoopback && u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return true
	}
	if u.Scheme != "https" {
		return false
	}
	for _, suffix := range []string{".blobstore.apple.com", ".itunes.apple.com", ".mzstatic.com"} {
		if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
			return true
		}
	}
	return false
}

func resolveRelativeURL(baseRaw, ref string) (string, bool) {
	base, err := url.Parse(baseRaw)
	if err != nil {
		return "", false
	}
	rel, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", false
	}
	resolved := base.ResolveReference(rel)
	return resolved.String(), resolved.Scheme == "https" || resolved.Scheme == "http"
}

type unencryptedHLSPlan struct {
	InitURL     string
	SegmentURLs []string
	Encrypted   bool
}

func (s *Source) inspectUnencryptedHLS(ctx context.Context, rawURL string, depth int) (unencryptedHLSPlan, error) {
	if depth > maxHLSDepth || !allowedAppleMediaHost(rawURL, s.allowLoopback) {
		return unencryptedHLSPlan{}, errors.New("itunes: disallowed HLS host or depth")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return unencryptedHLSPlan{}, err
	}
	req.Header.Set("User-Agent", appleWebUserAgent)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return unencryptedHLSPlan{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return unencryptedHLSPlan{}, fmt.Errorf("itunes: HLS playlist HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxHLSPlaylistBytes))
	if err != nil {
		return unencryptedHLSPlan{}, err
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")

	// Master playlist: pick first non-encrypted audio/stream variant.
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF") {
			for j := i + 1; j < len(lines); j++ {
				next := strings.TrimSpace(lines[j])
				if next == "" {
					continue
				}
				if strings.HasPrefix(next, "#") {
					break
				}
				variantURL, ok := resolveRelativeURL(rawURL, next)
				if !ok {
					return unencryptedHLSPlan{}, errors.New("itunes: invalid variant URL")
				}
				return s.inspectUnencryptedHLS(ctx, variantURL, depth+1)
			}
		}
	}

	var plan unencryptedHLSPlan
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-KEY") {
			upper := strings.ToUpper(line)
			if !strings.Contains(upper, "METHOD=NONE") {
				return unencryptedHLSPlan{Encrypted: true}, nil
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP") {
			if m := extXMapURIRe.FindStringSubmatch(line); len(m) == 2 {
				initURL, ok := resolveRelativeURL(rawURL, m[1])
				if !ok || !allowedAppleMediaHost(initURL, s.allowLoopback) {
					return unencryptedHLSPlan{}, errors.New("itunes: disallowed HLS init map URL")
				}
				plan.InitURL = initURL
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		segURL, ok := resolveRelativeURL(rawURL, line)
		if !ok || !allowedAppleMediaHost(segURL, s.allowLoopback) {
			return unencryptedHLSPlan{}, errors.New("itunes: disallowed HLS segment URL")
		}
		plan.SegmentURLs = append(plan.SegmentURLs, segURL)
	}
	return plan, nil
}

func flavorBitrate(flavor string) int {
	m := flavorBitrateRe.FindStringSubmatch(flavor)
	if len(m) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n * 1000
}

func extensionFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(path.Ext(u.Path), "."))
}

// openUnencryptedCloudAsset resolves an iCloud library or catalog ID through
// Apple's webPlayback endpoint and opens ONLY unencrypted assets (direct HTTPS
// file or unencrypted HLS). DRM-protected streams fail closed with a refusal.
func (s *Source) openUnencryptedCloudAsset(ctx context.Context, trackID string, isLibrary bool, quality string) (nativemedia.Object, error) {
	cred := s.currentCloudSession(ctx)
	if cred == nil || cred.Token == "" {
		return nil, nativemedia.Refuse(model.ImportRefusalSignInRequired, "Sign in to iCloud Music Library to access cloud tracks.")
	}
	devTok, err := s.developerToken(ctx)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{}
	if isLibrary {
		payload["universalLibraryId"] = trackID
		payload["isLibrary"] = true
	} else {
		payload["salableAdamId"] = trackID
	}
	if cred.Language != "" {
		payload["language"] = cred.Language
	}
	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.playbackURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+devTok)
	req.Header.Set("X-Apple-Music-User-Token", cred.Token)
	req.Header.Set("Origin", s.webBase)
	req.Header.Set("Referer", s.webBase+"/")
	req.Header.Set("User-Agent", appleWebUserAgent)
	req.Header.Set("Content-Type", "application/json")

	res, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, nativemedia.Refuse(model.ImportRefusalSignInRequired, "Apple Music session expired. Sign in again.")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("itunes: playback metadata HTTP %d", res.StatusCode)
	}
	var resp struct {
		FailureType     any    `json:"failureType"`
		CustomerMessage string `json:"customerMessage"`
		SongList        []struct {
			HLSPlaylistURL string `json:"hls-playlist-url"`
			Assets         []struct {
				Flavor   string `json:"flavor"`
				URL      string `json:"URL"`
				Metadata struct {
					FileExtension string `json:"fileExtension"`
					BitRate       int    `json:"bitRate"`
					Duration      uint64 `json:"duration"`
				} `json:"metadata"`
			} `json:"assets"`
		} `json:"songList"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&resp); err != nil {
		return nil, err
	}
	failure := strings.Trim(strings.TrimSpace(fmt.Sprint(resp.FailureType)), `"`)
	if failure == "2002" {
		return nil, nativemedia.Refuse(model.ImportRefusalSignInRequired, "Apple Music session expired. Sign in again.")
	}
	if failure != "" && failure != "0" && failure != "null" && failure != "<nil>" {
		msg := strings.TrimSpace(resp.CustomerMessage)
		if msg == "" {
			msg = "Apple refused playback for this track."
		}
		return nil, nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, msg)
	}
	if len(resp.SongList) == 0 {
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "No playable assets returned for this track.")
	}
	song := resp.SongList[0]
	assets := append([]struct {
		Flavor   string `json:"flavor"`
		URL      string `json:"URL"`
		Metadata struct {
			FileExtension string `json:"fileExtension"`
			BitRate       int    `json:"bitRate"`
			Duration      uint64 `json:"duration"`
		} `json:"metadata"`
	}(nil), song.Assets...)
	sort.SliceStable(assets, func(i, j int) bool {
		return flavorBitrate(assets[i].Flavor) > flavorBitrate(assets[j].Flavor)
	})

	sawEncrypted := song.HLSPlaylistURL != ""
	for _, asset := range assets {
		if asset.URL == "" {
			continue
		}
		lowerFlavor := strings.ToLower(asset.Flavor)
		declExt := strings.ToLower(strings.TrimPrefix(asset.Metadata.FileExtension, "."))
		urlExt := extensionFromURL(asset.URL)
		if strings.Contains(lowerFlavor, "cbc") || strings.Contains(lowerFlavor, "ctr") || declExt == "m4p" || declExt == "m4v" || urlExt == "m4p" || urlExt == "m4v" {
			sawEncrypted = true
			continue
		}
		if !allowedAppleMediaHost(asset.URL, s.allowLoopback) {
			continue
		}
		if urlExt == "m3u8" || urlExt == "m3u" {
			plan, err := s.inspectUnencryptedHLS(ctx, asset.URL, 0)
			if err != nil {
				continue
			}
			if plan.Encrypted {
				sawEncrypted = true
				continue
			}
			if len(plan.SegmentURLs) == 0 {
				continue
			}
			// Single-file unencrypted HLS referencing one audio file directly.
			if len(plan.SegmentURLs) == 1 && (plan.InitURL == "" || plan.InitURL == plan.SegmentURLs[0]) {
				ext := declExt
				if ext == "" {
					ext = extensionFromURL(plan.SegmentURLs[0])
				}
				if ext == "" || ext == "m4s" {
					ext = "m4a"
				}
				return s.streamURLsProgressively(ctx, []string{plan.SegmentURLs[0]}, ext, asset.Metadata.Duration, quality)
			}
			urls := make([]string, 0, len(plan.SegmentURLs)+1)
			if plan.InitURL != "" {
				urls = append(urls, plan.InitURL)
			}
			urls = append(urls, plan.SegmentURLs...)
			return s.streamURLsProgressively(ctx, urls, "m4a", asset.Metadata.Duration, quality)
		}
		ext := declExt
		if ext == "" {
			ext = urlExt
		}
		if _, ok := supportedLocalExtensions[ext]; !ok {
			continue
		}
		return s.streamURLsProgressively(ctx, []string{asset.URL}, ext, asset.Metadata.Duration, quality)
	}

	if sawEncrypted {
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "This track is DRM-protected. OpenKara's iTunes Library plays only unencrypted local, uploaded, or DRM-free purchased tracks.")
	}
	return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "No unencrypted audio stream is available for this track.")
}

func (s *Source) streamURLsProgressively(ctx context.Context, urls []string, ext string, durationMS uint64, quality string) (nativemedia.Object, error) {
	info, ok := supportedLocalExtensions[ext]
	if !ok {
		info = supportedLocalExtensions["m4a"]
		ext = "m4a"
	}
	meta := nativemedia.Meta{
		ContentType:   info.contentType,
		FileExtension: ext,
		Codec:         info.codec,
		Quality:       quality,
		DurationMS:    durationMS,
		SizeBytes:     -1,
	}
	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{
		Meta: meta,
	}, func(runCtx context.Context, write func([]byte) error) error {
		buf := make([]byte, 64*1024)
		for _, target := range urls {
			req, err := http.NewRequestWithContext(runCtx, http.MethodGet, target, nil)
			if err != nil {
				return err
			}
			req.Header.Set("User-Agent", appleWebUserAgent)
			res, err := s.httpClient.Do(req)
			if err != nil {
				return err
			}
			if res.StatusCode < 200 || res.StatusCode >= 300 {
				res.Body.Close()
				return fmt.Errorf("itunes: media segment HTTP %d", res.StatusCode)
			}
			for {
				n, readErr := res.Body.Read(buf)
				if n > 0 {
					if err := write(buf[:n]); err != nil {
						res.Body.Close()
						return err
					}
				}
				if readErr == io.EOF {
					break
				}
				if readErr != nil {
					res.Body.Close()
					return readErr
				}
			}
			res.Body.Close()
		}
		return nil
	})
}
