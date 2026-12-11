package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type nowPlayingSource struct {
	snapshot model.PlaybackSnapshot
	song     *model.Song
}

type nowPlayingTrackKey struct {
	songID     string
	generation uint64
	title      string
	artist     string
	album      string
	artwork    string
	duration   time.Duration
	rate       float64
}

type nowPlayingPublisher struct {
	store    *appstate.Store
	track    nowPlayingTrackKey
	showing  bool
	cleared  bool
	state    mygo.PlaybackState
	position time.Duration
}

func newNowPlayingPublisher(store *appstate.Store) *nowPlayingPublisher {
	return &nowPlayingPublisher{store: store, cleared: true}
}

func trimValue(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func nowPlayingState(snapshot model.PlaybackSnapshot) mygo.PlaybackState {
	if snapshot.IsPlaying {
		return mygo.PlaybackPlaying
	}
	if snapshot.DurationMS != nil && snapshot.PositionMS >= *snapshot.DurationMS {
		return mygo.PlaybackStopped
	}
	if snapshot.PositionMS == 0 {
		return mygo.PlaybackStopped
	}
	return mygo.PlaybackPaused
}

func (p *nowPlayingPublisher) infoFor(source nowPlayingSource) (mygo.NowPlayingInfo, nowPlayingTrackKey) {
	snapshot := source.snapshot
	song := source.song
	title := trimValue(snapshot.Title)
	artist := trimValue(snapshot.Artist)
	album := ""
	var artwork []byte
	durationMS := uint64(0)
	if snapshot.DurationMS != nil {
		durationMS = *snapshot.DurationMS
	}
	if song != nil {
		if title == "" {
			title = trimValue(song.Title)
		}
		if artist == "" {
			artist = trimValue(song.Artist)
		}
		album = trimValue(song.Album)
		if durationMS == 0 && song.DurationMS > 0 {
			durationMS = uint64(song.DurationMS)
		}
		artwork = song.CoverArt
		if len(artwork) == 0 {
			artwork = appstate.CoverBytesFromSong(p.store, song, model.CoverArtPreview)
		}
	}
	if title == "" && song != nil && song.FilePath != nil {
		title = filepath.Base(strings.TrimSpace(*song.FilePath))
	}
	artworkKey := ""
	if len(artwork) != 0 {
		sum := sha256.Sum256(artwork)
		artworkKey = hex.EncodeToString(sum[:8])
	}
	rate := float64(snapshot.TempoRate)
	info := mygo.NowPlayingInfo{
		Title:    title,
		Artist:   artist,
		Album:    album,
		Artwork:  artwork,
		Duration: time.Duration(durationMS) * time.Millisecond,
		Position: time.Duration(snapshot.PositionMS) * time.Millisecond,
		Rate:     rate,
		State:    nowPlayingState(snapshot),
		Commands: mygo.MediaPlay | mygo.MediaPause | mygo.MediaStop | mygo.MediaNext | mygo.MediaPrevious | mygo.MediaSeek,
	}
	key := nowPlayingTrackKey{
		songID:     trimValue(snapshot.SongID),
		generation: snapshot.TransportGeneration,
		title:      title,
		artist:     artist,
		album:      album,
		artwork:    artworkKey,
		duration:   info.Duration,
		rate:       rate,
	}
	return info, key
}

func (p *nowPlayingPublisher) Publish(source nowPlayingSource) {
	snapshot := source.snapshot
	if snapshot.SongID == nil || strings.TrimSpace(*snapshot.SongID) == "" || snapshot.State == model.PlaybackIdle {
		if p.showing || !p.cleared {
			mygo.NowPlaying.Clear()
		}
		p.track, p.showing, p.cleared, p.state, p.position = nowPlayingTrackKey{}, false, true, mygo.PlaybackStopped, 0
		return
	}
	info, key := p.infoFor(source)
	switch {
	case !p.showing || key != p.track:
		mygo.NowPlaying.Set(info)
	case info.State != p.state || info.Position != p.position:
		mygo.NowPlaying.SetPlayback(info.State, info.Position)
	}
	p.track, p.showing, p.cleared, p.state, p.position = key, true, false, info.State, info.Position
}

func samePlaybackForNowPlaying(a, b model.PlaybackSnapshot) bool {
	return a.TransportGeneration == b.TransportGeneration && a.State == b.State && a.IsPlaying == b.IsPlaying &&
		a.PositionMS == b.PositionMS && a.TempoRate == b.TempoRate &&
		sameOptionalValue(a.SongID, b.SongID) && sameOptionalValue(a.Title, b.Title) &&
		sameOptionalValue(a.Artist, b.Artist) && sameOptionalValue(a.DurationMS, b.DurationMS)
}

func sameSongForNowPlaying(a, b *model.Song) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	return a.Hash == b.Hash && a.DurationMS == b.DurationMS && a.HasCoverArt == b.HasCoverArt &&
		len(a.CoverArt) == len(b.CoverArt) && a.ArtworkPreviewPath == b.ArtworkPreviewPath &&
		sameOptionalValue(a.Title, b.Title) && sameOptionalValue(a.Artist, b.Artist) &&
		sameOptionalValue(a.Album, b.Album) && sameOptionalValue(a.FilePath, b.FilePath) &&
		sameOptionalValue(a.ArtworkThumbPath, b.ArtworkThumbPath)
}

func sameNowPlayingSource(a, b nowPlayingSource) bool {
	return samePlaybackForNowPlaying(a.snapshot, b.snapshot) && sameSongForNowPlaying(a.song, b.song)
}

func wireNowPlaying(store *appstate.Store) func() {
	publisher := newNowPlayingPublisher(store)
	ui.WatchFunc(func() nowPlayingSource {
		return nowPlayingSource{snapshot: store.Playback.Get(), song: store.CurrentSong.Get()}
	}, func(source, _ nowPlayingSource) { publisher.Publish(source) }, sameNowPlayingSource)
	return mygo.NowPlaying.OnCommand(func(cmd mygo.MediaCommand, position time.Duration) {
		handleNowPlayingCommand(store, cmd, position)
	})
}

func handleNowPlayingCommand(store *appstate.Store, cmd mygo.MediaCommand, position time.Duration) {
	if store == nil || store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	switch cmd {
	case mygo.MediaPlay:
		store.RunPlayback("Play", engine.Play)
	case mygo.MediaPause:
		store.RunPlayback("Pause", engine.Pause)
	case mygo.MediaStop:
		store.RunPlayback("Stop playback", engine.Stop)
	case mygo.MediaNext:
		store.ChangeTrack(false)
	case mygo.MediaPrevious:
		store.ChangeTrack(true)
	case mygo.MediaSeek:
		if position < 0 {
			position = 0
		}
		store.Seek(uint64(position / time.Millisecond))
	}
}
