package desktop

import (
	"context"
	"errors"
	"image"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/render"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/airplay"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/stage"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

const (
	airPlayVideoWidth  = airplay.VideoWidth
	airPlayVideoHeight = airplay.VideoHeight
	airPlayVideoFPS    = airplay.VideoFPS
)

type airplaySceneSnapshot struct {
	Playback            model.PlaybackSnapshot
	PlaybackPositionMS  uint64
	CurrentSong         *model.Song
	ActiveView          appstate.ViewID
	CdgFrame            *model.CdgFrame
	Lyrics              *model.LyricsDocument
	LyricsLoading       bool
	LyricsRomanization  bool
	LyricsBlur          bool
	LyricsFontSize      float32
	LyricsOffsetMS      int64
	LyricsAlign         config.LyricsAlignment
	LyricsStyle         config.LyricsStyle
	AudienceLyricsStyle config.LyricsStyle
	PlainTextPage       model.PlainTextPageState
	DarkMode            bool
	Locale              string
	GuestURL            string
	GuestCode           string
	Queue               []model.QueueItem
}

func snapshotAirPlayScene(store *appstate.Store) airplaySceneSnapshot {
	snapshot := airplaySceneSnapshot{
		Playback:            store.Playback.Get(),
		PlaybackPositionMS:  store.PlaybackPositionMS.Get(),
		CurrentSong:         store.CurrentSong.Get(),
		ActiveView:          store.ActiveView.Get(),
		CdgFrame:            store.CdgFrame.Get(),
		Lyrics:              store.Lyrics.Get(),
		LyricsLoading:       store.LyricsLoading.Get(),
		LyricsRomanization:  store.LyricsRomanization.Get(),
		LyricsBlur:          store.LyricsBlur.Get(),
		LyricsFontSize:      store.LyricsFontSize.Get(),
		LyricsOffsetMS:      store.LyricsOffsetMs.Get(),
		LyricsAlign:         store.LyricsAlign.Get(),
		LyricsStyle:         store.LyricsStyle.Get(),
		AudienceLyricsStyle: store.AudienceLyricsStyle.Get(),
		PlainTextPage:       store.PlainTextPage.Get(),
		DarkMode:            store.DarkMode.Get(),
		Locale:              store.Locale.Get(),
		GuestURL:            store.PhoneRemote.Get().GuestURL,
		GuestCode:           store.PhoneRemote.Get().GuestCode,
		Queue:               store.Queue.Get(),
	}
	if frame := snapshot.CdgFrame; frame != nil {
		copied := *frame
		copied.RGBA = append([]byte(nil), frame.RGBA...)
		snapshot.CdgFrame = &copied
	}
	return snapshot
}

func applyAirPlayScene(store *appstate.Store, snapshot airplaySceneSnapshot) {
	store.Playback.Set(snapshot.Playback)
	store.PlaybackPositionMS.Set(snapshot.PlaybackPositionMS)
	store.CurrentSong.Set(snapshot.CurrentSong)
	store.ActiveView.Set(snapshot.ActiveView)
	store.CdgFrame.Set(snapshot.CdgFrame)
	store.Lyrics.Set(snapshot.Lyrics)
	store.LyricsLoading.Set(snapshot.LyricsLoading)
	store.LyricsRomanization.Set(snapshot.LyricsRomanization)
	store.LyricsBlur.Set(snapshot.LyricsBlur)
	store.LyricsFontSize.Set(snapshot.LyricsFontSize)
	store.LyricsOffsetMs.Set(snapshot.LyricsOffsetMS)
	store.LyricsAlign.Set(snapshot.LyricsAlign)
	store.LyricsStyle.Set(snapshot.LyricsStyle)
	store.AudienceLyricsStyle.Set(snapshot.AudienceLyricsStyle)
	store.PlainTextPage.Set(snapshot.PlainTextPage)
	store.DarkMode.Set(snapshot.DarkMode)
	store.Locale.Set(snapshot.Locale)
	store.PhoneRemote.Set(model.PhoneRemoteStatus{GuestURL: snapshot.GuestURL, GuestCode: snapshot.GuestCode})
	store.Queue.Set(snapshot.Queue)
}

// airplayRenderer draws the shared audience stage offscreen while AirPlay is
// active. It owns no playback state of its own: every frame starts by applying
// a complete snapshot of the main store to a passive mirror store.
type airplayRenderer struct {
	store   *appstate.Store
	service *airplay.Service
	mirror  *appstate.Store

	mu      sync.Mutex
	scene   airplaySceneSnapshot
	wanted  bool
	running bool
	cancel  context.CancelFunc
}

func newAirPlayRenderer(store *appstate.Store, service *airplay.Service) *airplayRenderer {
	mirror := appstate.NewMirrorStore()
	if store.Services != nil {
		mirror.Services = &app.Services{I18n: store.Services.I18n}
	}
	renderer := &airplayRenderer{store: store, service: service, mirror: mirror}
	ui.WatchFunc(func() airplaySceneSnapshot { return snapshotAirPlayScene(store) }, func(snapshot, _ airplaySceneSnapshot) {
		renderer.setScene(snapshot)
	}, nil)
	ui.Watch(store.AirPlayState.Get, func(state, _ model.AirPlayState) { renderer.setWanted(state.StreamGeneration != 0) })
	return renderer
}

func (r *airplayRenderer) setScene(snapshot airplaySceneSnapshot) {
	r.mu.Lock()
	r.scene = snapshot
	r.mu.Unlock()
}

func (r *airplayRenderer) sceneSnapshot() airplaySceneSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scene
}

func (r *airplayRenderer) setWanted(wanted bool) {
	r.mu.Lock()
	r.wanted = wanted
	if wanted && !r.running {
		r.startLocked()
	} else if !wanted && r.running && r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
}

func (r *airplayRenderer) startLocked() {
	if r.service == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.running = true
	go func() {
		err := r.render(ctx)
		r.mu.Lock()
		r.running = false
		r.cancel = nil
		restart := r.wanted && errors.Is(err, context.Canceled)
		r.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) && r.store != nil {
			r.store.Dispatch(func() { r.store.ReportError("Render AirPlay audience", err) })
		}
		if restart {
			r.mu.Lock()
			if r.wanted && !r.running {
				r.startLocked()
			}
			r.mu.Unlock()
		}
	}()
}

func airPlayComposition(mirror *appstate.Store, scene func() airplaySceneSnapshot) render.Composition {
	return render.Composition{
		Width: airPlayVideoWidth, Height: airPlayVideoHeight, FPS: airPlayVideoFPS, Frames: math.MaxInt32,
		Scale: 1, Dark: true,
		View: func(frame render.Frame) {
			ui.Watch(func() int { return frame.Index() }, func(_, _ int) {
				applyAirPlayScene(mirror, scene())
			})
			stage.AudiencePlaybackStage(mirror, nil)
		},
	}
}

func (r *airplayRenderer) render(ctx context.Context) error {
	composition := airPlayComposition(r.mirror, r.sceneSnapshot)
	started := time.Now()
	frameDuration := time.Second / airPlayVideoFPS
	return render.Frames(ctx, composition, render.Options{Workers: 1}, func(index int, img *image.RGBA) error {
		target := started.Add(time.Duration(index) * frameDuration)
		if wait := time.Until(target); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		return r.service.WriteTick(img)
	})
}

func (r *airplayRenderer) Close() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.wanted = false
	r.mu.Unlock()
}
