//go:build !js

package apple

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/account"
	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

const (
	cloudCacheVersion             = 1
	cloudLibraryCacheTTL          = 30 * time.Minute
	cloudStaleMaxAge              = 24 * time.Hour
	cloudUnavailableTTL           = 15 * time.Minute
	daapSessionCacheTTL           = 10 * time.Minute
	cloudCacheSaveDebounce        = 150 * time.Millisecond
	defaultMusicLibraryRedownload = "https://downloaddispatch.itunes.apple.com/r/musicLibrary"
	cloudProbeBytes               = 64 * 1024
)

type cachedDAAPSession struct {
	sessionID uint32
	revision  uint32
	loaded    time.Time
}

type inFlightCall struct {
	done chan struct{}
	val  any
	err  error
}

type cloudLibraryCacheEntry struct {
	diskLoaded       bool
	tracks           []CloudTrack
	playlists        []CloudPlaylist
	plTrackIDs       map[uint32][]uint32
	loaded           time.Time
	plLoaded         time.Time
	unavailableUntil time.Time
	refreshingTracks bool
	refreshingPls    bool
}

type cloudLibraryDiskSnapshot struct {
	Version          int                 `json:"version"`
	Tracks           []CloudTrack        `json:"tracks,omitempty"`
	Playlists        []CloudPlaylist     `json:"playlists,omitempty"`
	PlaylistTrackIDs map[uint32][]uint32 `json:"playlist_track_ids,omitempty"`
	LoadedAt         time.Time           `json:"loaded_at,omitempty"`
	PlaylistsAt      time.Time           `json:"playlists_at,omitempty"`
	UnavailableUntil time.Time           `json:"unavailable_until,omitempty"`
}

func (p *Provider) cloudCacheFilePath(accountID string) string {
	if p.cacheDir == "" || accountID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(accountID))
	return filepath.Join(p.cacheDir, "cloud-library-"+hex.EncodeToString(sum[:8])+".json.gz")
}

func (p *Provider) ensureCloudCacheLoaded(accountID string) cloudLibraryCacheEntry {
	p.mu.Lock()
	entry, ok := p.cloudCache[accountID]
	if ok && entry.diskLoaded {
		p.mu.Unlock()
		return entry
	}
	p.mu.Unlock()

	var disk cloudLibraryDiskSnapshot
	var loadedFromDisk bool
	if path := p.cloudCacheFilePath(accountID); path != "" {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			if gr, gerr := gzip.NewReader(bytes.NewReader(raw)); gerr == nil {
				if derr := json.NewDecoder(gr).Decode(&disk); derr == nil && disk.Version == cloudCacheVersion {
					loadedFromDisk = true
				}
				_ = gr.Close()
			}
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cloudCache == nil {
		p.cloudCache = map[string]cloudLibraryCacheEntry{}
	}
	cur := p.cloudCache[accountID]
	if !cur.diskLoaded {
		cur.diskLoaded = true
		if loadedFromDisk {
			if cur.loaded.IsZero() && !disk.LoadedAt.IsZero() {
				cur.tracks = disk.Tracks
				cur.loaded = disk.LoadedAt
			}
			if cur.plLoaded.IsZero() && !disk.PlaylistsAt.IsZero() {
				cur.playlists = disk.Playlists
				cur.plLoaded = disk.PlaylistsAt
				if len(disk.PlaylistTrackIDs) > 0 {
					cur.plTrackIDs = disk.PlaylistTrackIDs
				}
			}
			if cur.unavailableUntil.IsZero() && time.Now().Before(disk.UnavailableUntil) {
				cur.unavailableUntil = disk.UnavailableUntil
			}
		}
		p.cloudCache[accountID] = cur
	}
	return cur
}

func (p *Provider) accountGenLocked(accountID string) uint64 {
	return p.cloudGen[accountID]
}

func (p *Provider) scheduleCloudCacheSaveLocked(accountID string) {
	if p.closed || p.cacheDir == "" || accountID == "" {
		return
	}
	if p.cloudDirty == nil {
		p.cloudDirty = map[string]bool{}
	}
	p.cloudDirty[accountID] = true
	if p.cloudSaveTimers == nil {
		p.cloudSaveTimers = map[string]*time.Timer{}
	}
	if t, ok := p.cloudSaveTimers[accountID]; ok {
		t.Reset(cloudCacheSaveDebounce)
		return
	}
	gen := p.accountGenLocked(accountID)
	p.cloudSaveTimers[accountID] = time.AfterFunc(cloudCacheSaveDebounce, func() {
		p.writeCloudCache(accountID, gen)
	})
}

func (p *Provider) writeCloudCache(accountID string, expectedGen uint64) {
	path := p.cloudCacheFilePath(accountID)
	if path == "" {
		return
	}
	p.cloudSaveWG.Add(1)
	defer p.cloudSaveWG.Done()

	p.cloudSaveMu.Lock()
	defer p.cloudSaveMu.Unlock()

	p.mu.Lock()
	if p.accountGenLocked(accountID) != expectedGen {
		p.mu.Unlock()
		return
	}
	entry, ok := p.cloudCache[accountID]
	delete(p.cloudDirty, accountID)
	if t, exists := p.cloudSaveTimers[accountID]; exists {
		t.Stop()
		delete(p.cloudSaveTimers, accountID)
	}
	if !ok {
		p.mu.Unlock()
		return
	}
	snap := cloudLibraryDiskSnapshot{
		Version:          cloudCacheVersion,
		Tracks:           append([]CloudTrack(nil), entry.tracks...),
		Playlists:        append([]CloudPlaylist(nil), entry.playlists...),
		LoadedAt:         entry.loaded,
		PlaylistsAt:      entry.plLoaded,
		UnavailableUntil: entry.unavailableUntil,
	}
	if len(entry.plTrackIDs) > 0 {
		snap.PlaylistTrackIDs = make(map[uint32][]uint32, len(entry.plTrackIDs))
		for k, ids := range entry.plTrackIDs {
			cp := make([]uint32, len(ids))
			copy(cp, ids)
			snap.PlaylistTrackIDs[k] = cp
		}
	}
	p.mu.Unlock()

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(gw).Encode(snap); err != nil {
		_ = gw.Close()
		return
	}
	if err := gw.Close(); err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "cloud-library-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	p.mu.Lock()
	stale := p.accountGenLocked(accountID) != expectedGen
	p.mu.Unlock()
	if stale {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func (p *Provider) flushCloudCaches() {
	p.mu.Lock()
	type dirtyAccount struct {
		id  string
		gen uint64
	}
	var dirty []dirtyAccount
	for id := range p.cloudDirty {
		dirty = append(dirty, dirtyAccount{id: id, gen: p.accountGenLocked(id)})
	}
	for id, t := range p.cloudSaveTimers {
		t.Stop()
		delete(p.cloudSaveTimers, id)
	}
	p.mu.Unlock()
	for _, item := range dirty {
		p.writeCloudCache(item.id, item.gen)
	}
	p.cloudSaveWG.Wait()
}

func (p *Provider) clearCloudCache(accountID string) {
	p.cloudSaveMu.Lock()
	defer p.cloudSaveMu.Unlock()

	p.mu.Lock()
	if p.cloudGen == nil {
		p.cloudGen = map[string]uint64{}
	}
	p.cloudGen[accountID]++
	delete(p.cloudCache, accountID)
	delete(p.cloudDirty, accountID)
	delete(p.daapSessions, accountID)
	if t, ok := p.cloudSaveTimers[accountID]; ok {
		t.Stop()
		delete(p.cloudSaveTimers, accountID)
	}
	p.mu.Unlock()
	if path := p.cloudCacheFilePath(accountID); path != "" {
		_ = os.Remove(path)
	}
}

func (p *Provider) singleflight(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.flights == nil {
		p.flights = map[string]*inFlightCall{}
	}
	if call, ok := p.flights[key]; ok {
		p.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inFlightCall{done: make(chan struct{})}
	p.flights[key] = call
	p.mu.Unlock()

	go func() {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		call.val, call.err = fn(flightCtx)
		p.mu.Lock()
		delete(p.flights, key)
		p.mu.Unlock()
		close(call.done)
	}()

	select {
	case <-call.done:
		return call.val, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func isCloudLibraryUnavailableErr(err error) bool {
	if err == nil {
		return false
	}
	var protoErr *cloudlibrary.ProtocolError
	if errors.As(err, &protoErr) {
		return protoErr.HTTPStatus == http.StatusForbidden || protoErr.HTTPStatus == http.StatusUnauthorized || protoErr.HTTPStatus == http.StatusNotFound
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http 403") || strings.Contains(msg, "http 401")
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
	entry := p.ensureCloudCacheLoaded(cacheKey)

	if !forceRefresh {
		if !entry.unavailableUntil.IsZero() && time.Now().Before(entry.unavailableUntil) {
			return nil, nil
		}
		if !entry.loaded.IsZero() {
			age := time.Since(entry.loaded)
			if age < cloudLibraryCacheTTL {
				out := make([]CloudTrack, len(entry.tracks))
				copy(out, entry.tracks)
				return out, nil
			}
			if age < cloudStaleMaxAge {
				p.triggerBackgroundTracksRefresh(cacheKey)
				out := make([]CloudTrack, len(entry.tracks))
				copy(out, entry.tracks)
				return out, nil
			}
		}
	}

	return p.fetchCloudLibraryTracks(ctx, cli, info, forceRefresh)
}

func (p *Provider) triggerBackgroundTracksRefresh(accountID string) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	entry := p.cloudCache[accountID]
	if entry.refreshingTracks {
		p.mu.Unlock()
		return
	}
	entry.refreshingTracks = true
	p.cloudCache[accountID] = entry
	p.mu.Unlock()

	go func() {
		defer func() {
			p.mu.Lock()
			if e, ok := p.cloudCache[accountID]; ok {
				e.refreshingTracks = false
				p.cloudCache[accountID] = e
			}
			p.mu.Unlock()
		}()
		cli, info, err := p.client.Manager().Account(accountID)
		if err != nil {
			return
		}
		bgCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = p.fetchCloudLibraryTracks(bgCtx, cli, info, false)
	}()
}

func (p *Provider) fetchCloudLibraryTracks(ctx context.Context, cli *amcore.Client, info amcore.AccountInfo, forceRefresh bool) ([]CloudTrack, error) {
	cacheKey := info.ID
	p.mu.Lock()
	gen := p.accountGenLocked(cacheKey)
	p.mu.Unlock()
	val, err := p.singleflight(ctx, fmt.Sprintf("tracks:%s:%d", cacheKey, gen), func(flightCtx context.Context) (any, error) {
		cl, err := cli.CloudLibrary()
		if err != nil {
			return nil, err
		}
		items, rev, err := cl.ListTracks(flightCtx)
		if err != nil {
			if isCloudLibraryUnavailableErr(err) {
				p.mu.Lock()
				if p.accountGenLocked(cacheKey) == gen {
					if p.cloudCache == nil {
						p.cloudCache = map[string]cloudLibraryCacheEntry{}
					}
					entry := p.cloudCache[cacheKey]
					entry.diskLoaded = true
					entry.unavailableUntil = time.Now().Add(cloudUnavailableTTL)
					p.cloudCache[cacheKey] = entry
					p.scheduleCloudCacheSaveLocked(cacheKey)
				}
				p.mu.Unlock()
			}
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
		if p.accountGenLocked(cacheKey) == gen {
			if p.cloudCache == nil {
				p.cloudCache = map[string]cloudLibraryCacheEntry{}
			}
			entry := p.cloudCache[cacheKey]
			entry.diskLoaded = true
			entry.tracks = tracks
			entry.loaded = time.Now()
			entry.unavailableUntil = time.Time{}
			if forceRefresh {
				entry.plTrackIDs = nil
				entry.plLoaded = time.Time{}
			}
			p.cloudCache[cacheKey] = entry
			if rev != 0 {
				if sess, ok := p.daapSessions[cacheKey]; ok && rev > sess.revision {
					sess.revision = rev
					p.daapSessions[cacheKey] = sess
				}
			}
			p.scheduleCloudCacheSaveLocked(cacheKey)
		}
		p.mu.Unlock()
		return tracks, nil
	})
	if err != nil {
		return nil, err
	}
	tracks, _ := val.([]CloudTrack)
	out := make([]CloudTrack, len(tracks))
	copy(out, tracks)
	return out, nil
}

func dmapNextTag(b []byte) (string, []byte, []byte, error) {
	if len(b) < 8 {
		return "", nil, nil, errors.New("truncated DMAP header")
	}
	n := binary.BigEndian.Uint32(b[4:8])
	if uint64(n) > uint64(len(b)-8) {
		return "", nil, nil, errors.New("truncated DMAP payload")
	}
	return string(b[:4]), b[8 : 8+int(n)], b[8+int(n):], nil
}

func dmapFields(b []byte) (map[string][]byte, error) {
	f := map[string][]byte{}
	for len(b) > 0 {
		tag, p, rest, err := dmapNextTag(b)
		if err != nil {
			return nil, err
		}
		f[tag] = p
		b = rest
	}
	return f, nil
}

func dmapU32(b []byte) uint32 {
	if len(b) == 4 {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func dmapU8(b []byte) uint8 {
	if len(b) == 1 {
		return b[0]
	}
	return 0
}

func daapGunzip(hdr http.Header, raw []byte) ([]byte, error) {
	if strings.EqualFold(hdr.Get("Content-Encoding"), "gzip") || (len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b) {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer gr.Close()
		return io.ReadAll(gr)
	}
	return raw, nil
}

func (p *Provider) ensureDAAPSession(ctx context.Context, cli *amcore.Client, accountID string, force bool) (cachedDAAPSession, error) {
	if !force {
		p.mu.Lock()
		sess, ok := p.daapSessions[accountID]
		p.mu.Unlock()
		if ok && sess.sessionID != 0 && time.Since(sess.loaded) < daapSessionCacheTTL {
			return sess, nil
		}
	}
	val, err := p.singleflight(ctx, "daap-session:"+accountID, func(flightCtx context.Context) (any, error) {
		cl, err := cli.CloudLibrary()
		if err != nil {
			return nil, err
		}
		store := cli.StoreClient()
		if store == nil {
			return nil, errors.New("apple: store client unavailable")
		}
		if _, err := store.EnsureSAP(flightCtx); err != nil {
			return nil, err
		}
		info, err := cl.DAAPSession(flightCtx)
		if err != nil {
			return nil, err
		}
		sess := cachedDAAPSession{
			sessionID: info.SessionID,
			revision:  info.Revision,
			loaded:    time.Now(),
		}
		p.mu.Lock()
		if p.daapSessions == nil {
			p.daapSessions = map[string]cachedDAAPSession{}
		}
		p.daapSessions[accountID] = sess
		p.mu.Unlock()
		return sess, nil
	})
	if err != nil {
		return cachedDAAPSession{}, err
	}
	return val.(cachedDAAPSession), nil
}

func (p *Provider) daapPost(ctx context.Context, selector, path string, formBody string) (map[string][]byte, string, string, error) {
	if err := p.checkOpen(); err != nil {
		return nil, "", "", err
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
		return nil, "", "", err
	}
	store := cli.StoreClient()
	if store == nil {
		return nil, "", "", errors.New("apple: store client unavailable")
	}
	headers := map[string]string{
		"Client-Cloud-DAAP-Version":     cloudlibrary.DefaultDAAPCloudVersion,
		"Client-DAAP-Version":           cloudlibrary.DefaultDAAPVersion,
		"Client-iTunes-Sharing-Version": cloudlibrary.DefaultSharingVersion,
		"X-DAAP-Supported-Features":     cloudlibrary.DefaultDAAPFeatures,
		"X-Apple-itre":                  "0",
		"Accept-Encoding":               "gzip",
		"Content-Type":                  "application/x-www-form-urlencoded",
	}
	target := strings.TrimRight(cloudlibrary.DefaultDAAPBase, "/") + "/WebObjects/MZDaap.woa/daap/" + strings.TrimLeft(path, "/")

	var hdr http.Header
	var raw []byte
	for attempt := range 2 {
		sess, err := p.ensureDAAPSession(ctx, cli, info.ID, attempt > 0)
		if err != nil {
			return nil, "", "", err
		}
		body := fmt.Sprintf("session-id=%d&revision-number=%d", sess.sessionID, sess.revision)
		if formBody != "" {
			body += "&" + formBody
		}
		status, respHdr, respRaw, err := store.RequestWithOptions(ctx, cli.Session(), http.MethodPost, target, headers, []byte(body), account.RequestOptions{NoSign: false})
		if err != nil {
			return nil, "", "", err
		}
		if status == http.StatusOK {
			hdr, raw = respHdr, respRaw
			break
		}
		if attempt == 0 {
			p.mu.Lock()
			delete(p.daapSessions, info.ID)
			p.mu.Unlock()
			continue
		}
		return nil, "", "", fmt.Errorf("apple: MZDaap %s returned HTTP %d", path, status)
	}
	decoded, err := daapGunzip(hdr, raw)
	if err != nil {
		return nil, "", "", err
	}
	_, payload, _, err := dmapNextTag(decoded)
	if err != nil {
		return nil, "", "", err
	}
	fields, err := dmapFields(payload)
	if err != nil {
		return nil, "", "", err
	}
	return fields, info.ID, info.Name, nil
}

// CloudLibraryPlaylists lists user and smart playlists from an account's
// iTunes / iCloud Music Library via MZDaap containers.
func (p *Provider) CloudLibraryPlaylists(ctx context.Context, selector string, forceRefresh bool) ([]CloudPlaylist, error) {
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
	_, info, err := p.client.Manager().Account(selector)
	if err != nil {
		return nil, err
	}
	cacheKey := info.ID
	entry := p.ensureCloudCacheLoaded(cacheKey)
	if !forceRefresh {
		if !entry.unavailableUntil.IsZero() && time.Now().Before(entry.unavailableUntil) {
			return nil, nil
		}
		if !entry.plLoaded.IsZero() {
			age := time.Since(entry.plLoaded)
			if age < cloudLibraryCacheTTL {
				out := make([]CloudPlaylist, len(entry.playlists))
				copy(out, entry.playlists)
				return out, nil
			}
			if age < cloudStaleMaxAge {
				p.triggerBackgroundPlaylistsRefresh(cacheKey)
				out := make([]CloudPlaylist, len(entry.playlists))
				copy(out, entry.playlists)
				return out, nil
			}
		}
	}

	return p.fetchCloudLibraryPlaylists(ctx, cacheKey, forceRefresh)
}

func (p *Provider) triggerBackgroundPlaylistsRefresh(accountID string) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	entry := p.cloudCache[accountID]
	if entry.refreshingPls {
		p.mu.Unlock()
		return
	}
	entry.refreshingPls = true
	p.cloudCache[accountID] = entry
	p.mu.Unlock()

	go func() {
		defer func() {
			p.mu.Lock()
			if e, ok := p.cloudCache[accountID]; ok {
				e.refreshingPls = false
				p.cloudCache[accountID] = e
			}
			p.mu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = p.fetchCloudLibraryPlaylists(bgCtx, accountID, false)
	}()
}

func (p *Provider) fetchCloudLibraryPlaylists(ctx context.Context, cacheKey string, forceRefresh bool) ([]CloudPlaylist, error) {
	p.mu.Lock()
	if forceRefresh {
		delete(p.daapSessions, cacheKey)
	}
	gen := p.accountGenLocked(cacheKey)
	p.mu.Unlock()
	val, err := p.singleflight(ctx, fmt.Sprintf("playlists:%s:%d", cacheKey, gen), func(flightCtx context.Context) (any, error) {
		fields, accID, accName, err := p.daapPost(flightCtx, cacheKey, "databases/1/containers", "meta=all")
		if err != nil {
			if isCloudLibraryUnavailableErr(err) {
				p.mu.Lock()
				if p.accountGenLocked(cacheKey) == gen {
					if p.cloudCache == nil {
						p.cloudCache = map[string]cloudLibraryCacheEntry{}
					}
					entry := p.cloudCache[cacheKey]
					entry.diskLoaded = true
					entry.unavailableUntil = time.Now().Add(cloudUnavailableTTL)
					p.cloudCache[cacheKey] = entry
					p.scheduleCloudCacheSaveLocked(cacheKey)
				}
				p.mu.Unlock()
			}
			return nil, err
		}
		var playlists []CloudPlaylist
		for mlcl := fields["mlcl"]; len(mlcl) > 0; {
			tag, itemRaw, rest, err := dmapNextTag(mlcl)
			if err != nil || tag != "mlit" {
				break
			}
			mlcl = rest
			item, err := dmapFields(itemRaw)
			if err != nil {
				continue
			}
			id := dmapU32(item["miid"])
			name := strings.TrimSpace(string(item["minm"]))
			count := dmapU32(item["mimc"])
			isBase := dmapU8(item["abpl"]) != 0
			isFolder := dmapU8(item["aeFP"]) != 0 || dmapU8(item["mhcq"]) != 0 || dmapU32(item["aePP"]) != 0
			special := dmapU8(item["aePS"])
			isSmart := dmapU8(item["aeSP"]) != 0
			if id == 0 || name == "" || isBase || isFolder {
				continue
			}
			// Skip non-music system playlists (Movies, TV Shows, Podcasts, Books, etc.)
			// while keeping user playlists (0), Purchases (16), and Favourite/Loved Songs (52).
			if special != 0 && special != 16 && special != 52 && special != 6 {
				continue
			}
			playlists = append(playlists, CloudPlaylist{
				AccountID:   accID,
				AccountName: accName,
				ContainerID: id,
				Name:        name,
				TrackCount:  count,
				Smart:       isSmart,
				SpecialKind: special,
			})
		}

		p.mu.Lock()
		if p.accountGenLocked(cacheKey) == gen {
			if p.cloudCache == nil {
				p.cloudCache = map[string]cloudLibraryCacheEntry{}
			}
			entry := p.cloudCache[cacheKey]
			entry.diskLoaded = true
			entry.playlists = playlists
			entry.plLoaded = time.Now()
			entry.plTrackIDs = nil
			entry.unavailableUntil = time.Time{}
			p.cloudCache[cacheKey] = entry
			p.scheduleCloudCacheSaveLocked(cacheKey)
		}
		p.mu.Unlock()
		return playlists, nil
	})
	if err != nil {
		return nil, err
	}
	playlists, _ := val.([]CloudPlaylist)
	out := make([]CloudPlaylist, len(playlists))
	copy(out, playlists)
	return out, nil
}

// CloudPlaylistTrackIDs returns the ordered MZDaap CloudIDs belonging to one
// iCloud Music Library playlist container.
func (p *Provider) CloudPlaylistTrackIDs(ctx context.Context, accountID string, containerID uint32) ([]uint32, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	if containerID == 0 {
		return nil, nil
	}
	p.ensureCloudCacheLoaded(accountID)
	p.mu.Lock()
	if entry, ok := p.cloudCache[accountID]; ok && entry.plTrackIDs != nil {
		if ids, found := entry.plTrackIDs[containerID]; found {
			out := make([]uint32, len(ids))
			copy(out, ids)
			p.mu.Unlock()
			return out, nil
		}
	}
	p.mu.Unlock()

	p.mu.Lock()
	gen := p.accountGenLocked(accountID)
	p.mu.Unlock()
	key := fmt.Sprintf("plitems:%s:%d:%d", accountID, containerID, gen)
	val, err := p.singleflight(ctx, key, func(flightCtx context.Context) (any, error) {
		path := fmt.Sprintf("databases/1/containers/%d/items", containerID)
		fields, accID, _, err := p.daapPost(flightCtx, accountID, path, "type=music&meta=dmap.itemid,dmap.containeritemid")
		if err != nil {
			return nil, err
		}
		var ids []uint32
		for mlcl := fields["mlcl"]; len(mlcl) > 0; {
			tag, itemRaw, rest, err := dmapNextTag(mlcl)
			if err != nil || tag != "mlit" {
				break
			}
			mlcl = rest
			item, err := dmapFields(itemRaw)
			if err != nil {
				continue
			}
			if id := dmapU32(item["miid"]); id != 0 {
				ids = append(ids, id)
			}
		}

		p.mu.Lock()
		if p.accountGenLocked(accountID) == gen && p.accountGenLocked(accID) == gen {
			if p.cloudCache == nil {
				p.cloudCache = map[string]cloudLibraryCacheEntry{}
			}
			entry := p.cloudCache[accID]
			entry.diskLoaded = true
			if entry.plTrackIDs == nil {
				entry.plTrackIDs = map[uint32][]uint32{}
			}
			entry.plTrackIDs[containerID] = ids
			p.cloudCache[accID] = entry
			p.scheduleCloudCacheSaveLocked(accID)
		}
		p.mu.Unlock()
		return ids, nil
	})
	if err != nil {
		return nil, err
	}
	ids, _ := val.([]uint32)
	out := make([]uint32, len(ids))
	copy(out, ids)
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
	if !bytes.Contains(head, []byte("sinf")) {
		return false
	}
	return bytes.Contains(head, []byte("enca")) ||
		bytes.Contains(head, []byte("drms")) ||
		bytes.Contains(head, []byte("drmi"))
}

func looksProtectedContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	return ct == "audio/x-m4p" || ct == "audio/m4p" || ct == "video/x-m4v" || ct == "video/m4v"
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
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "This iCloud track is FairPlay-protected. Download it in Music to play the local file.")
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
	if looksProtectedContentType(resp.Header.Get("Content-Type")) {
		_ = resp.Body.Close()
		cancelStream()
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "This iCloud track is FairPlay-protected. Download it in Music to play the local file.")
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
		return nil, nativemedia.Refuse(model.ImportRefusalNoPlayRights, "This iCloud track is FairPlay-protected. Download it in Music to play the local file.")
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
