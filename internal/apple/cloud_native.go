//go:build !js

package apple

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SyngUp/amcore-hiro-go/account"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

const (
	cloudLibraryCacheTTL          = 5 * time.Minute
	defaultMusicLibraryRedownload = "https://downloaddispatch.itunes.apple.com/r/musicLibrary"
	cloudProbeBytes               = 64 * 1024
)

type cloudLibraryCacheEntry struct {
	tracks []CloudTrack
	loaded time.Time
}

// CloudLibraryTracks lists songs from an account's iTunes / iCloud Music
// Library via MZDaap. Unlike MediaUserToken, this works even when the Apple ID
// has iTunes Match or iCloud purchases without an active Apple Music subscription.
func (p *Provider) CloudLibraryTracks(ctx context.Context, selector string, forceRefresh bool) ([]CloudTrack, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	if selector == "" {
		selector = p.defaultAccountID()
	}
	if selector == "" {
		if list := p.Accounts(); len(list) > 0 {
			selector = list[0].ID
		}
	}
	cli, info, err := p.client.Manager().Account(selector)
	if err != nil {
		return nil, err
	}
	cacheKey := info.ID

	if !forceRefresh {
		p.mu.Lock()
		entry, ok := p.cloudCache[cacheKey]
		p.mu.Unlock()
		if ok && time.Since(entry.loaded) < cloudLibraryCacheTTL {
			out := make([]CloudTrack, len(entry.tracks))
			copy(out, entry.tracks)
			return out, nil
		}
	}

	cl, err := cli.CloudLibrary()
	if err != nil {
		return nil, err
	}
	items, _, err := cl.ListTracks(ctx)
	if err != nil {
		return nil, err
	}

	tracks := make([]CloudTrack, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Title) == "" || it.CloudID == 0 {
			continue
		}
		tracks = append(tracks, CloudTrack{
			AccountID:   info.ID,
			AccountName: info.Name,
			Region:      strings.ToLower(info.Region),
			CloudID:     it.CloudID,
			UniversalID: it.UniversalID,
			Title:       strings.TrimSpace(it.Title),
			Artist:      strings.TrimSpace(it.Artist),
			Album:       strings.TrimSpace(it.Album),
			Year:        it.Year,
			DurationMS:  it.DurationMS,
			FileSize:    it.FileSize,
			Format:      strings.ToLower(strings.TrimSpace(it.Format)),
			BitRateKbps: it.BitRateKbps,
			MatchStatus: it.MatchStatus,
			Available:   it.Available,
		})
	}

	p.mu.Lock()
	if p.cloudCache == nil {
		p.cloudCache = map[string]cloudLibraryCacheEntry{}
	}
	p.cloudCache[cacheKey] = cloudLibraryCacheEntry{tracks: tracks, loaded: time.Now()}
	p.mu.Unlock()

	out := make([]CloudTrack, len(tracks))
	copy(out, tracks)
	return out, nil
}

type musicLibraryDownload struct {
	URL             string
	FileExtension   string
	FailureType     string
	CustomerMessage string
}

// parseMusicLibraryPlist extracts the first songList item's URL/fileExtension
// or top-level failureType/customerMessage from Apple's XML plist response.
func parseMusicLibraryPlist(raw []byte) (musicLibraryDownload, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var res musicLibraryDownload
	var inSongList bool
	var songDepth int
	var depth int
	var lastKey string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "key":
				var k string
				if err := dec.DecodeElement(&k, &t); err != nil {
					return res, err
				}
				depth--
				lastKey = k
			case "array":
				if lastKey == "songList" && !inSongList {
					inSongList = true
					songDepth = depth
				}
				lastKey = ""
			case "string":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					return res, err
				}
				depth--
				switch lastKey {
				case "URL":
					if inSongList && res.URL == "" {
						res.URL = strings.TrimSpace(v)
					}
				case "fileExtension":
					if inSongList && res.FileExtension == "" {
						res.FileExtension = strings.ToLower(strings.TrimSpace(v))
					}
				case "failureType":
					if !inSongList && res.FailureType == "" {
						res.FailureType = strings.TrimSpace(v)
					}
				case "customerMessage":
					if !inSongList && res.CustomerMessage == "" {
						res.CustomerMessage = strings.TrimSpace(v)
					}
				}
				lastKey = ""
			default:
				if t.Name.Local != "dict" {
					lastKey = ""
				}
			}
		case xml.EndElement:
			if inSongList && t.Name.Local == "array" && depth == songDepth {
				inSongList = false
			}
			depth--
		}
	}
	return res, nil
}

func looksEncryptedFairPlay(head []byte) bool {
	return bytes.Contains(head, []byte("sinf")) && bytes.Contains(head, []byte("enca"))
}

func looksNonAudioMarkup(head []byte) bool {
	trimmed := bytes.TrimSpace(head)
	if len(trimmed) == 0 {
		return true
	}
	lower := bytes.ToLower(trimmed[:min(len(trimmed), 64)])
	return bytes.HasPrefix(lower, []byte("<!doctype")) ||
		bytes.HasPrefix(lower, []byte("<html")) ||
		bytes.HasPrefix(lower, []byte("<?xml")) ||
		bytes.HasPrefix(lower, []byte("<plist"))
}

// OpenCloudTrack resolves an unencrypted iTunes / iCloud Music Library track
// (purchased, matched, or uploaded) via Apple's paidRedownloadProduct dispatch
// and streams it from Apple's CDN into a progressive random-access object.
func (p *Provider) OpenCloudTrack(ctx context.Context, accountID string, cloudID uint32, format string) (nativemedia.Object, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	if cloudID == 0 {
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "Invalid iTunes cloud track identifier.")
	}
	ext := strings.ToLower(strings.TrimSpace(format))
	if ext == "m4p" || ext == "m4v" || ext == "mov" || ext == "mp4v" {
		return nil, nativemedia.Refuse(model.ImportRefusalUnsupportedCodec, "Protected or video iTunes items cannot play through the unencrypted iTunes Library path.")
	}

	cli, _, err := p.client.Manager().Account(accountID)
	if err != nil {
		return nil, refuseResolution(err)
	}
	store := cli.StoreClient()
	if store == nil {
		return nil, errors.New("apple: store client unavailable")
	}
	_, _ = store.EnsureSAP(ctx)

	endpoint := defaultMusicLibraryRedownload
	if bag, bagErr := store.LoadBag(ctx); bagErr == nil {
		if u, ok := bag["paidRedownloadProduct"].(string); ok && strings.HasPrefix(u, "https://") {
			endpoint = u
		}
	}

	reqPlist := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>guid</key><string>%s</string><key>sagaId</key><integer>%d</integer></dict></plist>`,
		cli.EffectiveGUID(), cloudID,
	)
	status, _, plistBody, err := store.RequestWithOptions(
		ctx,
		cli.Session(),
		http.MethodPost,
		endpoint,
		map[string]string{"Content-Type": "application/x-apple-plist"},
		[]byte(reqPlist),
		account.RequestOptions{NoSign: false},
	)
	if err != nil {
		return nil, fmt.Errorf("apple: iTunes cloud download dispatch: %w", err)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, nativemedia.Refuse(model.ImportRefusalSignInRequired, "This Apple account needs to sign in again.")
	}
	if status < 200 || status >= 300 || len(plistBody) == 0 {
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, fmt.Sprintf("iTunes cloud dispatch returned HTTP %d.", status))
	}

	dl, err := parseMusicLibraryPlist(plistBody)
	if err != nil {
		return nil, fmt.Errorf("apple: parse iTunes cloud dispatch plist: %w", err)
	}
	if dl.URL == "" {
		msg := dl.CustomerMessage
		if msg == "" {
			msg = "This iTunes cloud track is not downloadable on this account."
		}
		if dl.FailureType != "" {
			return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, msg)
		}
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, msg)
	}
	if dl.FileExtension != "" {
		ext = dl.FileExtension
	}
	if ext == "m4p" || ext == "m4v" {
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "Protected FairPlay audio cannot play through the unencrypted iTunes Library path.")
	}

	// Open the CDN audio stream without Store account cookies or tokens.
	streamCtx, cancelStream := context.WithCancel(context.Background())
	go func() {
		select {
		case <-ctx.Done():
			cancelStream()
		case <-streamCtx.Done():
		}
	}()
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, dl.URL, nil)
	if err != nil {
		cancelStream()
		return nil, err
	}
	for k, v := range cli.CDNHeaders() {
		httpReq.Header.Set(k, v)
	}
	mediaClient := &http.Client{Transport: cli.HTTPClient().Transport}
	resp, err := mediaClient.Do(httpReq)
	if err != nil {
		cancelStream()
		return nil, fmt.Errorf("apple: iTunes cloud media request: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		cancelStream()
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, fmt.Sprintf("iTunes cloud media returned HTTP %d.", resp.StatusCode))
	}

	// Eagerly inspect the leading bytes so protected FairPlay streams or
	// non-audio responses fail closed before playback begins.
	head := make([]byte, cloudProbeBytes)
	n, headErr := io.ReadFull(resp.Body, head)
	head = head[:n]
	if headErr != nil && !errors.Is(headErr, io.EOF) && !errors.Is(headErr, io.ErrUnexpectedEOF) {
		_ = resp.Body.Close()
		cancelStream()
		return nil, fmt.Errorf("apple: probe iTunes cloud media: %w", headErr)
	}
	if errors.Is(headErr, io.ErrUnexpectedEOF) && resp.ContentLength > 0 && int64(len(head)) < resp.ContentLength {
		_ = resp.Body.Close()
		cancelStream()
		return nil, fmt.Errorf("apple: probe iTunes cloud media truncated (%d/%d bytes): %w", len(head), resp.ContentLength, headErr)
	}
	if len(head) == 0 || looksNonAudioMarkup(head) {
		_ = resp.Body.Close()
		cancelStream()
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "iTunes cloud media returned an unreadable response.")
	}
	if looksEncryptedFairPlay(head) {
		_ = resp.Body.Close()
		cancelStream()
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "Protected FairPlay audio cannot play through the unencrypted iTunes Library path.")
	}

	headEOF := errors.Is(headErr, io.EOF) || errors.Is(headErr, io.ErrUnexpectedEOF)
	if headEOF {
		_ = resp.Body.Close()
		cancelStream()
	}

	contentType, fileExt, container := containerFor(ext)
	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); strings.HasPrefix(strings.ToLower(ct), "audio/") {
		contentType = ct
	}
	size := resp.ContentLength
	if headEOF {
		size = int64(len(head))
	} else if size <= 0 {
		size = -1
	}
	meta := nativemedia.Meta{
		ContentType:   contentType,
		FileExtension: fileExt,
		Container:     container,
		SizeBytes:     size,
	}

	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{Meta: meta}, func(produceCtx context.Context, write func([]byte) error) error {
		if !headEOF {
			done := make(chan struct{})
			go func() {
				select {
				case <-produceCtx.Done():
					cancelStream()
					_ = resp.Body.Close()
				case <-done:
				}
			}()
			defer func() {
				close(done)
				cancelStream()
				_ = resp.Body.Close()
			}()
		}
		if err := write(head); err != nil {
			return err
		}
		if headEOF {
			return nil
		}
		buf := make([]byte, streamCopyChunk)
		for {
			rn, rerr := resp.Body.Read(buf)
			if rn > 0 {
				if err := write(buf[:rn]); err != nil {
					return err
				}
			}
			if rerr == io.EOF {
				return nil
			}
			if rerr != nil {
				return rerr
			}
		}
	})
}
