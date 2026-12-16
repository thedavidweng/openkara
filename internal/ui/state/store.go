package state

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/video"
)

type ViewID string

const (
	ViewLibrary        ViewID = "library"
	ViewStreaming      ViewID = "streaming"
	ViewGlobalSearch   ViewID = "global_search"
	ViewYouTube        ViewID = "youtube"
	ViewSettings       ViewID = "settings"
	ViewOnboarding     ViewID = "onboarding"
	ViewMissingLibrary ViewID = "missing_library"
)

type SettingsTab string

const (
	SettingsTabLibrary       SettingsTab = "library"
	SettingsTabOnlineSources SettingsTab = "onlineSources"
	SettingsTabSeparation    SettingsTab = "separation"
	SettingsTabPlayback      SettingsTab = "playback"
	SettingsTabPhoneRemote   SettingsTab = "phoneRemote"
	SettingsTabGeneral       SettingsTab = "general"
)

type MainThreadPoster func(func())

const (
	SidebarMinWidth     = float32(240)
	SidebarMaxWidth     = float32(420)
	SidebarDefaultWidth = float32(260)
)

var toastAutoDismissDelay = 4 * time.Second

type LibraryStatus struct {
	Loading, Ready bool
	Registry       model.LibraryRegistrySnapshot
	Error          *model.CommandError
}

type remoteStatusSnapshot struct {
	state                 remote.State
	lastError             string
	stats                 model.RemoteCacheStats
	uploads               []model.UploadStatusSnapshot
	reauthorizationNeeded bool
	snapshotChoices       *RemoteSnapshotChoiceSet
	reconcile             model.RemoteReconcileProgress
}

// RemoteSnapshotChoiceSet is the active library's pending duplicate snapshot choice.
type RemoteSnapshotChoiceSet struct {
	LibraryID string
	Choices   []remote.ObjectChoice
}

type StreamingImportState struct {
	SourceID, JobID  string
	Active           bool
	Completed, Total uint32
	LastTrack        *model.StreamingImportEvent
	Result           *model.StreamingImportProgress
}

type RemotePlaybackStateKind string

const (
	RemotePlaybackIdle         RemotePlaybackStateKind = "idle"
	RemotePlaybackReconnecting RemotePlaybackStateKind = "reconnecting"
	RemotePlaybackResynced     RemotePlaybackStateKind = "resync"
	RemotePlaybackFailed       RemotePlaybackStateKind = "failed"
)

type RemotePlaybackState struct {
	State                RemotePlaybackStateKind
	SongID               string
	Attempt, MaxAttempts uint32
	Reason               string
	ResyncDeltaMS        *int64
}

type ToastKind string

const (
	ToastInfo     ToastKind = "info"
	ToastSuccess  ToastKind = "success"
	ToastWarning  ToastKind = "warning"
	ToastError    ToastKind = "error"
	ToastProgress ToastKind = "progress"
)

type ToastNotification struct {
	ID, Title, Message string
	Kind               ToastKind
	Progress           float64
	Indeterminate      bool
	CreatedAt          time.Time
	RetryAction        func()
	ActionLabel        string
	Action             func()
	OnDismiss          func()
	Sticky             bool
}

type Store struct {
	Services *app.Services

	systemDark func() bool

	ActiveView                                *ui.Signal[ViewID]
	ActiveStreamingSourceID, ActivePlaylistID *ui.Signal[string]
	SidebarOpen, QueueOpen                    *ui.Signal[bool]
	SettingsOpen, AudienceOpen                *ui.Signal[bool]
	SidebarWidth                              *ui.Signal[float32]
	SettingsTab                               *ui.Signal[SettingsTab]
	ActiveMonitorID, SearchQuery              *ui.Signal[string]
	AudioOutputDevice, Locale                 *ui.Signal[string]
	SortMode                                  *ui.Signal[config.LibrarySortMode]
	ThemePreference                           *ui.Signal[config.ThemePreference]
	DarkMode, CoverArtBackdrop                *ui.Signal[bool]
	HideBatchSeparate, HideUpgradeAll         *ui.Signal[bool]
	DismissedBanners                          *ui.Signal[[]string]
	IsFullscreen                              *ui.Signal[bool]

	Songs           *ui.Signal[[]model.Song]
	SelectedSongIDs *ui.Signal[[]string]
	Playlists       *ui.Signal[[]model.Playlist]
	CurrentSong     *ui.Signal[*model.Song]
	LibraryStatus   *ui.Signal[LibraryStatus]
	IntegrityReport *ui.Signal[*model.IntegrityReport]

	Playback           *ui.Signal[model.PlaybackSnapshot]
	PlaybackPositionMS *ui.Signal[uint64]
	RemotePlayback     *ui.Signal[RemotePlaybackState]
	Peaks              *ui.Signal[model.PeakLevels]
	StemLevels         *ui.Signal[model.StemLevels]
	PitchSemitones     *ui.Signal[int8]
	TempoRatio         *ui.Signal[float32]
	EqSettings         *ui.Signal[model.EqSettings]
	CrossfadeSettings  *ui.Signal[model.CrossfadeSettings]
	Queue              *ui.Signal[[]model.QueueItem]
	QueueHistory       *ui.Signal[[]string]
	Rotation           *ui.Signal[model.RotationState]
	Waveform           *ui.Signal[*model.WaveformData]
	CdgFrame           *ui.Signal[*model.CdgFrame]
	AirPlayState       *ui.Signal[model.AirPlayState]
	Monitors           *ui.Signal[[]model.MonitorInfo]
	Microphone         *ui.Signal[model.MicrophoneState]
	MicrophoneLevel    *ui.Signal[float32]
	PhoneRemote        *ui.Signal[model.PhoneRemoteStatus]

	Lyrics                                        *ui.Signal[*model.LyricsDocument]
	RomanizedLines                                *ui.Signal[*RomanizationResult]
	LyricsLoading, LyricsRomanization, LyricsBlur *ui.Signal[bool]
	LyricsFontSize                                *ui.Signal[float32]
	LyricsOffsetMs                                *ui.Signal[int64]
	LyricsAlign                                   *ui.Signal[config.LyricsAlignment]
	LyricsToolbarPosition                         *ui.Signal[config.LyricsToolbarPosition]
	PlainTextPage                                 *ui.Signal[model.PlainTextPageState]

	SeparationProgress *ui.Signal[map[string]model.SeparationStatus]
	BatchSeparation    *ui.Signal[model.BatchSeparationStatus]
	ModelBootstrap     *ui.Signal[model.ModelBootstrapStatus]
	RuntimeStatus      *ui.Signal[model.RuntimeStatus]

	StreamingSources                                                 *ui.Signal[[]model.StreamingSource]
	SourceReplacementNotice                                          *ui.Signal[[]model.RetiredSource]
	StreamingSessions                                                *ui.Signal[map[string]model.StreamingSession]
	StreamingTracks                                                  *ui.Signal[[]model.StreamingTrack]
	StreamingPlaylists                                               *ui.Signal[[]model.StreamingPlaylist]
	StreamingImport                                                  *ui.Signal[*StreamingImportState]
	ActiveSignInChallenge                                            *ui.Signal[*model.SignInChallenge]
	ActiveYoutubeURL, PendingRegistryURL, PendingInvalidRegistryLink *ui.Signal[string]

	RemoteLibraries             *ui.Signal[[]model.RegisteredLibrary]
	RemoteCacheStats            *ui.Signal[model.RemoteCacheStats]
	UploadStatuses              *ui.Signal[map[string]model.UploadStatusSnapshot]
	RemoteState                 *ui.Signal[remote.State]
	RemoteError                 *ui.Signal[string]
	RemoteReauthorizationNeeded *ui.Signal[bool]
	RemoteSnapshotChoices       *ui.Signal[*RemoteSnapshotChoiceSet]
	RemoteReconcile             *ui.Signal[model.RemoteReconcileProgress]

	YoutubeLinkOpen *ui.Signal[bool]
	Toasts          *ui.Signal[[]ToastNotification]

	CatalogUpgradeRequired *ui.Signal[bool]
	CheckUpdates           func()

	post     atomic.Value // stores MainThreadPoster
	toastSeq atomic.Uint64

	toastTimersMu sync.Mutex
	toastTimers   map[string]*time.Timer

	streamingSessionSeq atomic.Uint64
	sourceToggleMu      sync.Mutex
	sourceToggleSeq     map[string]uint64

	muteReturnVolumeBits atomic.Uint64

	romanMu        sync.Mutex
	romanSeq       uint64
	lyricsMu       sync.Mutex
	lyricsCancel   context.CancelFunc
	lyricsSequence uint64

	cdgMu                                   sync.Mutex
	cdgRunning, cdgPending, cdgFrameVisible bool
	cdgPendingKey, cdgCurrentKey            PlaybackMediaKey
	cdgPublishedSongID                      string
	cdgPublishedFrame                       uint64
	cdgStatus                               map[cdgMediaKey]bool
}

type PlaybackMediaKey struct {
	SongID                 string
	Generation, PositionMS uint64
	State                  model.PlaybackState
}

type cdgMediaKey struct {
	songID     string
	generation uint64
}

func dataSignal[T any](v T) *ui.Signal[T] { return ui.NewSignalFunc(v, nil) }

func ptr[T any](v T) *T { return &v }

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func startupView(registry model.LibraryRegistrySnapshot) ViewID {
	if registry.ActiveLibraryUnavailable != nil {
		return ViewMissingLibrary
	}
	if len(registry.Libraries) == 0 {
		return ViewOnboarding
	}
	return ViewLibrary
}

func NewStore(services *app.Services, post MainThreadPoster, systemDark ...func() bool) *Store {
	return newStore(services, post, true, systemDark...)
}

// NewMirrorStore creates a passive presentation copy for an offscreen
// renderer. It has no services and no playback/media watchers, so writes to
// its signals cannot start loads or erase the mirrored state.
func NewMirrorStore() *Store {
	return newStore(nil, func(fn func()) { fn() }, false)
}

func newStore(services *app.Services, post MainThreadPoster, watchers bool, systemDark ...func() bool) *Store {
	if post == nil {
		panic("uistate: NewStore requires a UI-thread poster")
	}
	initialView := ViewLibrary
	if services != nil && services.Library != nil {
		if registry, err := services.Library.RegistrySnapshot(context.Background()); err == nil {
			initialView = startupView(registry)
		}
	}
	cfg := config.AppConfig{}
	if services != nil && services.Config != nil {
		cfg = services.Config.Config()
		// A mirror store has no config of its own and must not reset the look.
		uikit.Tactile.Set(cfg.EffectiveUIStyle() == config.UIStyleTactile)
	}
	themePreference := cfg.EffectiveThemePreference()
	dark := themePreference != config.ThemeLight
	if cfg.ThemePreference != nil && *cfg.ThemePreference == config.ThemeSystem && len(systemDark) != 0 && systemDark[0] != nil {
		dark = systemDark[0]()
	}
	eq := model.DefaultEqSettings()
	eq.Enabled = cfg.EffectiveEqEnabled()
	for i, gain := range cfg.EffectiveEqGainsDB() {
		eq.Bands[i].GainDB = gain
	}
	locale := "en"
	if cfg.Language != nil && *cfg.Language != "" {
		locale = *cfg.Language
	}
	microphoneState := model.MicrophoneState{Gain: cfg.EffectiveMicrophoneGain(), Reverb: cfg.EffectiveMicrophoneReverb(), PopFilter: cfg.EffectiveMicrophonePopFilter(), Exclusive: cfg.EffectiveMicrophoneExclusive()}
	if services != nil && services.Microphone != nil {
		microphoneState = services.Microphone.State()
	}
	lyricsAlignment := cfg.EffectiveLyricsAlignment()
	if cfg.LyricsAlignment == nil {
		lyricsAlignment = config.LyricsAlignmentLeft
	}
	darkFn := func() bool { return dark }
	if len(systemDark) != 0 && systemDark[0] != nil {
		darkFn = systemDark[0]
	}
	s := &Store{
		Services: services, systemDark: darkFn,

		ActiveView: ui.NewSignal(initialView), ActiveStreamingSourceID: ui.NewSignal(""), ActivePlaylistID: ui.NewSignal(""),
		SidebarOpen: ui.NewSignal(true), SidebarWidth: ui.NewSignal(SidebarDefaultWidth), QueueOpen: ui.NewSignal(false),
		SettingsOpen: ui.NewSignal(false), SettingsTab: ui.NewSignal(SettingsTabLibrary), AudienceOpen: ui.NewSignal(false),
		ActiveMonitorID: ui.NewSignal(""), SearchQuery: ui.NewSignal(""), SortMode: ui.NewSignal(cfg.EffectiveLibrarySortMode()),
		DarkMode: ui.NewSignal(dark), ThemePreference: ui.NewSignal(themePreference), CoverArtBackdrop: ui.NewSignal(cfg.EffectiveCoverArtBackdrop()),
		HideBatchSeparate: ui.NewSignal(cfg.EffectiveHideBatchSeparate()), HideUpgradeAll: ui.NewSignal(cfg.EffectiveHideUpgradeAll()),
		DismissedBanners:  dataSignal(cfg.DismissedBanners),
		AudioOutputDevice: ui.NewSignal(stringValue(cfg.OutputDeviceID)), IsFullscreen: ui.NewSignal(false),
		Locale: ui.NewSignal(locale),

		Songs: dataSignal[[]model.Song](nil), SelectedSongIDs: dataSignal[[]string](nil),
		Playlists: dataSignal[[]model.Playlist](nil), CurrentSong: dataSignal[*model.Song](nil),
		LibraryStatus: dataSignal(LibraryStatus{}), IntegrityReport: dataSignal[*model.IntegrityReport](nil),

		Playback:           dataSignal(model.PlaybackSnapshot{State: model.PlaybackIdle, Volume: 1, StemVolumes: model.DefaultStemLevels(), TempoRate: 1}),
		PlaybackPositionMS: ui.NewSignal(uint64(0)), RemotePlayback: dataSignal(RemotePlaybackState{State: RemotePlaybackIdle}),
		Peaks: dataSignal(model.PeakLevels{}), StemLevels: ui.NewSignal(model.DefaultStemLevels()),
		PitchSemitones: ui.NewSignal(int8(0)), TempoRatio: ui.NewSignal(float32(1)), EqSettings: ui.NewSignal(eq),
		CrossfadeSettings: ui.NewSignal(model.CrossfadeSettings{Enabled: cfg.EffectiveCrossfadeEnabled(), DurationMS: cfg.EffectiveCrossfadeDurationMS()}),
		Queue:             dataSignal[[]model.QueueItem](nil), QueueHistory: dataSignal[[]string](nil), Rotation: dataSignal(model.RotationState{Mode: model.RotationRoundRobin}),
		Waveform: dataSignal[*model.WaveformData](nil), CdgFrame: dataSignal[*model.CdgFrame](nil), Monitors: dataSignal[[]model.MonitorInfo](nil),
		AirPlayState: ui.NewSignal(model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}),
		Microphone:   dataSignal(microphoneState), MicrophoneLevel: ui.NewSignal(float32(0)),
		PhoneRemote: dataSignal(model.PhoneRemoteStatus{}),

		Lyrics: dataSignal[*model.LyricsDocument](nil), RomanizedLines: ui.NewSignal[*RomanizationResult](nil), LyricsLoading: ui.NewSignal(false),
		LyricsFontSize: ui.NewSignal(float32(32 + 4*cfg.EffectiveLyricsFontStep())), LyricsOffsetMs: ui.NewSignal(int64(0)),
		LyricsAlign: ui.NewSignal(lyricsAlignment), LyricsRomanization: ui.NewSignal(cfg.EffectiveLyricsRomanizationEnabled()),
		LyricsBlur: ui.NewSignal(cfg.EffectiveLyricsBlurInactive()), LyricsToolbarPosition: ui.NewSignal(cfg.EffectiveLyricsToolbarPosition()), PlainTextPage: dataSignal(model.PlainTextPageState{ActiveLineIndex: -1}),

		SeparationProgress: dataSignal(map[string]model.SeparationStatus{}), BatchSeparation: dataSignal(model.BatchSeparationStatus{}),
		ModelBootstrap: dataSignal(model.ModelBootstrapStatus{State: model.ModelBootstrapPending}),
		RuntimeStatus:  dataSignal(model.RuntimeStatus{State: model.RuntimeMissing}),

		StreamingSources: dataSignal[[]model.StreamingSource](nil), SourceReplacementNotice: dataSignal[[]model.RetiredSource](nil),
		StreamingSessions: dataSignal(map[string]model.StreamingSession{}),
		StreamingTracks:   dataSignal[[]model.StreamingTrack](nil), StreamingPlaylists: dataSignal[[]model.StreamingPlaylist](nil),
		StreamingImport: dataSignal[*StreamingImportState](nil), ActiveSignInChallenge: dataSignal[*model.SignInChallenge](nil),
		ActiveYoutubeURL: ui.NewSignal(""), PendingRegistryURL: ui.NewSignal(""), PendingInvalidRegistryLink: ui.NewSignal(""),

		RemoteLibraries: dataSignal[[]model.RegisteredLibrary](nil), RemoteCacheStats: ui.NewSignal(model.RemoteCacheStats{}),
		UploadStatuses: dataSignal(map[string]model.UploadStatusSnapshot{}),
		RemoteState:    ui.NewSignal(remote.State("")), RemoteError: ui.NewSignal(""), RemoteReauthorizationNeeded: ui.NewSignal(false),
		RemoteSnapshotChoices: dataSignal[*RemoteSnapshotChoiceSet](nil),
		RemoteReconcile:       ui.NewSignal(model.RemoteReconcileProgress{}),

		YoutubeLinkOpen: dataSignal(false), Toasts: dataSignal[[]ToastNotification](nil),
		CatalogUpgradeRequired: dataSignal(false),
	}
	s.post.Store(post)
	if watchers {
		ui.Watch(func() string { return stringValue(s.Playback.Get().SongID) }, s.handlePlaybackSongChange)
		ui.Watch(s.watchedLyricsLanguage, func(_, _ string) { s.MaybeGenerateRomanization() })
		ui.Watch(func() uint64 { return s.Playback.Get().PositionMS }, func(positionMS, _ uint64) {
			s.PlaybackPositionMS.Set(positionMS)
		})
		ui.Watch(func() PlaybackMediaKey {
			playback := s.Playback.Get()
			return PlaybackMediaKeyFor(playback, playback.PositionMS)
		}, s.handlePlaybackMediaKey)
		ui.Watch(func() string {
			ids := s.SelectedSongIDs.Get()
			if len(ids) == 1 {
				return ids[0]
			}
			return ""
		}, func(songID, _ string) {
			if songID != "" && s.Services != nil && s.Services.Audio != nil {
				s.Services.Audio.PrefetchSong(songID)
			}
		})
	}
	return s
}

func (s *Store) dispatch(fn func()) { s.post.Load().(MainThreadPoster)(fn) }

// Dispatch runs fn on the UI thread. Composition-root event wiring uses it;
// view code should normally mutate signals directly.
func (s *Store) Dispatch(fn func()) { s.dispatch(fn) }

// Post runs fn on the main thread. Views use it to apply results of service
// calls made on background goroutines.
func (s *Store) SystemDark() bool {
	if s.systemDark == nil {
		return s.DarkMode.Peek()
	}
	return s.systemDark()
}

func (s *Store) Post(fn func()) { s.dispatch(fn) }

func (s *Store) services() app.Services {
	if s.Services == nil {
		return app.Services{}
	}
	return *s.Services
}

func (s *Store) SetSidebarWidth(width float32) {
	s.dispatch(func() { s.SidebarWidth.Set(max(SidebarMinWidth, min(SidebarMaxWidth, width))) })
}

func (s *Store) updateToasts(update func([]ToastNotification) []ToastNotification) {
	s.dispatch(func() {
		items := update(append([]ToastNotification(nil), s.Toasts.Peek()...))
		if len(items) > 5 {
			for _, old := range items[:len(items)-5] {
				s.cancelToastTimer(old.ID)
			}
			items = items[len(items)-5:]
		}
		s.Toasts.Set(items)
	})
}

func (s *Store) scheduleToastDismiss(id string, delay time.Duration) {
	s.toastTimersMu.Lock()
	if s.toastTimers == nil {
		s.toastTimers = map[string]*time.Timer{}
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.toastTimersMu.Lock()
		if s.toastTimers[id] == timer {
			delete(s.toastTimers, id)
		}
		s.toastTimersMu.Unlock()
		s.DismissToast(id)
	})
	s.toastTimers[id] = timer
	s.toastTimersMu.Unlock()
}

func (s *Store) cancelToastTimer(id string) {
	s.toastTimersMu.Lock()
	timer := s.toastTimers[id]
	if timer != nil {
		timer.Stop()
		delete(s.toastTimers, id)
	}
	s.toastTimersMu.Unlock()
}

func (s *Store) DismissToast(id string) {
	s.cancelToastTimer(id)
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		return slices.DeleteFunc(items, func(item ToastNotification) bool {
			if item.ID != id {
				return false
			}
			if item.OnDismiss != nil {
				item.OnDismiss()
			}
			return true
		})
	})
}

func (s *Store) Notify(kind ToastKind, title, message string) string {
	return s.notify(ToastNotification{Kind: kind, Title: title, Message: message})
}

func (s *Store) notify(entry ToastNotification) string {
	id := fmt.Sprintf("toast-%d", s.toastSeq.Add(1))
	entry.ID, entry.CreatedAt = id, time.Now()
	kind := entry.Kind
	if kind == ToastProgress {
		entry.Indeterminate = true
	}
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		return append(items, entry)
	})
	// Queued after the append, so the dismissal always finds the toast.
	if (kind == ToastInfo || kind == ToastSuccess) && !entry.Sticky && toastAutoDismissDelay > 0 {
		s.scheduleToastDismiss(id, toastAutoDismissDelay)
	}
	return id
}

// markTactileIntroSeen applies mutate and remembers the intro as seen.
func (s *Store) markTactileIntroSeen(mutate func(*config.AppConfig)) {
	seen := true
	err := s.Services.Config.Update(func(c *config.AppConfig) {
		mutate(c)
		c.TactileIntroSeen = &seen
	})
	if err != nil {
		s.ReportError(s.T("settings.uiStyle.label"), err)
	}
}

// ShowTactileIntro offers the tactile look once to users still on the classic
// style. It stays until the user tries it or closes it; either way it is
// remembered as seen.
func (s *Store) ShowTactileIntro() {
	if s.Services == nil || s.Services.Config == nil {
		return
	}
	cfg := s.Services.Config.Config()
	if cfg.EffectiveUIStyle() != config.UIStyleClassic || cfg.EffectiveTactileIntroSeen() {
		return
	}
	style := config.UIStyleTactile
	s.notify(ToastNotification{
		Kind: ToastInfo, Sticky: true,
		Title:       s.T("notifications.tactileIntro.title"),
		Message:     s.T("notifications.tactileIntro.message"),
		ActionLabel: s.T("notifications.tactileIntro.action"),
		Action: func() {
			uikit.Tactile.Set(true)
			s.markTactileIntroSeen(func(c *config.AppConfig) { c.UIStyle = &style })
		},
		OnDismiss: func() { s.markTactileIntroSeen(func(*config.AppConfig) {}) },
	})
}

func (s *Store) localizedErrorMessage(err error) (string, bool) {
	if s == nil || s.Services == nil || s.Services.I18n == nil {
		return "", false
	}
	if errors.Is(err, audio.ErrNoTrack) {
		return s.T("phone.nothingPlaying"), true
	}
	if errors.Is(err, audio.ErrQueueEmpty) {
		return s.T("queue.empty"), true
	}
	var sourceErr *sourcehost.ProtocolError
	if errors.As(err, &sourceErr) {
		key := "errors.somethingWentWrong"
		switch sourceErr.Code {
		case "session_expired":
			key = "errors.streaming_session_expired"
		case "challenge_expired":
			key = "errors.streaming_challenge_expired"
		case "source_unavailable":
			key = "errors.streaming_source_unavailable"
		case "unsupported_operation":
			key = "errors.streaming_unsupported_operation"
		case "cancelled":
			key = "errors.streaming_cancelled"
		}
		return s.T(key), true
	}
	return "", false
}

func (s *Store) ReportError(action string, err error) {
	s.ReportErrorWithRetry(action, err, nil)
}

func (s *Store) ReportErrorWithRetry(action string, err error, retry func()) {
	if err == nil {
		return
	}
	log.Printf("openkara: %s: %v", action, err)
	commandErr := commandError(err)
	message := commandErr.Message
	if localized, ok := s.localizedErrorMessage(err); ok {
		message = localized
	}
	id := s.Notify(ToastError, action, message)
	if retry == nil || !commandErr.Retryable || commandErr.Code == model.ErrRemoteContention {
		return
	}
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		for i := range items {
			if items[i].ID == id {
				items[i].RetryAction = retry
			}
		}
		return items
	})
}

func commandError(err error) *model.CommandError {
	var commandErr *model.CommandError
	if errors.As(err, &commandErr) {
		return commandErr
	}
	return &model.CommandError{Code: model.ErrInternal, Message: err.Error(), Retryable: true, Fallback: model.FallbackKeepCurrentState}
}

func (s *Store) Run(action string, fn func(context.Context) error) {
	go func() {
		if err := fn(context.Background()); err != nil {
			s.ReportError(action, err)
		}
	}()
}

func fetchValue[T any](s *Store, action string, fn func(context.Context) (T, error), apply func(T)) {
	s.Run(action, func(ctx context.Context) error {
		value, err := fn(ctx)
		if err != nil {
			return err
		}
		if apply != nil {
			s.dispatch(func() { apply(value) })
		}
		return nil
	})
}

func (s *Store) RunValue(action string, fn func(context.Context) (any, error), apply func(any)) {
	fetchValue(s, action, fn, apply)
}

func setSlice[T any](signal *ui.Signal[[]T], items []T) { signal.Set(slices.Clone(items)) }

func (s *Store) RefreshLibrary() {
	library := s.services().Library
	if library == nil {
		return
	}
	s.dispatch(func() {
		status := s.LibraryStatus.Peek()
		status.Loading, status.Error = true, nil
		s.LibraryStatus.Set(status)
	})
	s.Run("Refresh library", func(ctx context.Context) error {
		registry, err := library.RegistrySnapshot(ctx)
		if err == nil && (registry.ActiveLibraryID == nil || registry.ActiveLibraryUnavailable != nil) {
			if audioService := s.services().Audio; audioService != nil {
				audioService.SetLibraryRotationState("", model.RotationState{})
			}
			s.dispatch(func() {
				setSlice(s.Songs, nil)
				setSlice(s.Playlists, nil)
				s.Rotation.Set(model.RotationState{})
				s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
				s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
				if s.ActiveView.Peek() == ViewMissingLibrary {
					s.ActiveView.Set(startupView(registry))
				}
			})
			return nil
		}
		var songs []model.Song
		if err == nil {
			songs, err = library.ListSongs(ctx)
		}
		var playlists []model.Playlist
		if err == nil {
			playlists, err = library.ListPlaylists(ctx)
		}
		var rotation model.RotationState
		if err == nil {
			rotation, err = library.RotationState(ctx)
		}
		var separations map[string]model.SeparationStatus
		if separator := s.services().Separator; err == nil && separator != nil {
			separations, err = separator.AllStatuses(ctx)
		}
		if err == nil {
			if audioService := s.services().Audio; audioService != nil {
				audioService.SetLibraryRotationState(*registry.ActiveLibraryID, rotation)
			}
			s.dispatch(func() {
				setSlice(s.Songs, songs)
				setSlice(s.Playlists, playlists)
				if separations != nil {
					s.SeparationProgress.Set(separations)
				}
				s.Rotation.Set(rotation)
				s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
				s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
				if s.ActiveView.Peek() == ViewMissingLibrary {
					s.ActiveView.Set(startupView(registry))
				}
				if songID := s.Playback.Peek().SongID; songID != nil {
					s.setCurrentSong(*songID)
				}
			})
			return nil
		}
		commandErr := commandError(err)
		s.dispatch(func() {
			status := s.LibraryStatus.Peek()
			status.Loading, status.Error = false, commandErr
			s.LibraryStatus.Set(status)
		})
		return err
	})
}

func remoteLibraries(libraries []model.RegisteredLibrary) []model.RegisteredLibrary {
	var remote []model.RegisteredLibrary
	for _, library := range libraries {
		if library.Kind == model.LibraryKindRemote {
			remote = append(remote, library)
		}
	}
	return remote
}

func (s *Store) nextSourceToggleSeq(sourceID string) uint64 {
	s.sourceToggleMu.Lock()
	defer s.sourceToggleMu.Unlock()
	if s.sourceToggleSeq == nil {
		s.sourceToggleSeq = map[string]uint64{}
	}
	next := s.sourceToggleSeq[sourceID] + 1
	s.sourceToggleSeq[sourceID] = next
	return next
}

func (s *Store) isLatestSourceToggleSeq(sourceID string, seq uint64) bool {
	s.sourceToggleMu.Lock()
	defer s.sourceToggleMu.Unlock()
	return s.sourceToggleSeq[sourceID] == seq
}

func (s *Store) RefreshStreaming() {
	host := s.services().SourceHost
	if host == nil {
		return
	}
	seq := s.streamingSessionSeq.Add(1)
	notice := host.ReplacementNotice()
	s.dispatch(func() { s.SourceReplacementNotice.Set(notice) })
	s.Run("Refresh streaming sources", func(ctx context.Context) error {
		sources, err := host.ListSources(ctx)
		if err != nil {
			return err
		}
		// The list shows before the slower session probes finish.
		s.dispatch(func() {
			if s.streamingSessionSeq.Load() == seq {
				setSlice(s.StreamingSources, sources)
			}
		})
		// Probe enabled source sessions concurrently OFF the main UI thread so
		// plugin runtime boot / network session.restore never freezes UI frames.
		var wg sync.WaitGroup
		var mu sync.Mutex
		sessions := make(map[string]model.StreamingSession, len(sources))
		for _, source := range sources {
			if !source.Enabled {
				mu.Lock()
				sessions[source.SourceID] = model.StreamingSession{SourceID: source.SourceID}
				mu.Unlock()
				continue
			}
			sourceID := source.SourceID
			wg.Add(1)
			go func() {
				defer wg.Done()
				if session, err := host.Session(ctx, sourceID); err == nil {
					mu.Lock()
					sessions[sourceID] = session
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		s.dispatch(func() {
			if s.streamingSessionSeq.Load() == seq {
				s.StreamingSessions.Set(sessions)
			}
		})
		return nil
	})
}

// SetSourceEnabled toggles an installed streaming source with immediate
// optimistic UI feedback while persisting state and restoring its session
// asynchronously off the main thread.
func (s *Store) SetSourceEnabled(sourceID string, enabled bool) {
	host := s.services().SourceHost
	if host == nil {
		return
	}
	toggleSeq := s.nextSourceToggleSeq(sourceID)
	s.streamingSessionSeq.Add(1)
	s.dispatch(func() {
		items := append([]model.StreamingSource(nil), s.StreamingSources.Peek()...)
		for i := range items {
			if items[i].SourceID != sourceID {
				continue
			}
			items[i].Enabled = enabled
			if enabled {
				items[i].State = model.SourceReady
			} else {
				items[i].State = model.SourceDisabled
			}
			break
		}
		s.StreamingSources.Set(items)
		if !enabled {
			sessions := map[string]model.StreamingSession{}
			for id, old := range s.StreamingSessions.Peek() {
				sessions[id] = old
			}
			sessions[sourceID] = model.StreamingSession{SourceID: sourceID}
			s.StreamingSessions.Set(sessions)
		}
	})
	go func() {
		ctx := context.Background()
		if err := host.SetSourceEnabled(ctx, sourceID, enabled); err != nil {
			s.ReportError(s.T("settings.streaming.title"), err)
			if s.isLatestSourceToggleSeq(sourceID, toggleSeq) {
				s.RefreshStreaming()
			}
			return
		}
		if s.isLatestSourceToggleSeq(sourceID, toggleSeq) {
			s.RefreshStreaming()
		}
	}()
}

func (s *Store) UpsertStreamingSource(source model.StreamingSource) {
	items := append([]model.StreamingSource(nil), s.StreamingSources.Get()...)
	replaced := false
	for i := range items {
		if items[i].SourceID == source.SourceID {
			items[i] = source
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, source)
	}
	slices.SortFunc(items, func(a, b model.StreamingSource) int { return strings.Compare(a.SourceID, b.SourceID) })
	s.StreamingSources.Set(items)
}

func (s *Store) RefreshRemote() {
	service := s.services().Remote
	if service == nil {
		return
	}
	fetchValue(s, "Refresh remote sync", func(ctx context.Context) (remoteStatusSnapshot, error) {
		stats, err := service.CacheStats(ctx)
		if err != nil {
			return remoteStatusSnapshot{}, err
		}
		uploads, err := service.UploadStatuses(ctx)
		if err != nil {
			return remoteStatusSnapshot{}, err
		}
		out := remoteStatusSnapshot{stats: stats, uploads: uploads}
		if cfg := s.services().Config; cfg != nil {
			cfgValue := cfg.Config()
			if active := cfgValue.ActiveLibrary(); active != nil && (active.Kind == model.LibraryKindRemote || active.Kind == model.LibraryKindSyncedFolder) {
				out.state, out.lastError = service.Status(active.ID)
				out.reauthorizationNeeded = service.ReauthorizationNeeded(active.ID)
				if out.state == remote.StateChoiceNeeded {
					choices, choicesErr := service.SnapshotChoices(ctx, active.ID)
					if choicesErr != nil {
						out.state = remote.StateOffline
						out.lastError = choicesErr.Error()
					} else if len(choices) > 1 {
						out.snapshotChoices = &RemoteSnapshotChoiceSet{LibraryID: active.ID, Choices: choices}
					}
				}
				out.reconcile, _ = service.ReconcileStatus(active.ID)
			}
		}
		return out, nil
	}, func(status remoteStatusSnapshot) {
		s.RemoteState.Set(status.state)
		s.RemoteError.Set(status.lastError)
		s.RemoteReauthorizationNeeded.Set(status.reauthorizationNeeded)
		s.RemoteSnapshotChoices.Set(status.snapshotChoices)
		s.RemoteReconcile.Set(status.reconcile)
		s.RemoteCacheStats.Set(status.stats)
		uploads := map[string]model.UploadStatusSnapshot{}
		for _, upload := range status.uploads {
			uploads[upload.SongID] = upload
		}
		s.UploadStatuses.Set(uploads)
	})
}

func (s *Store) RefreshMonitors() {
	service := s.services().AirPlay
	if service == nil {
		return
	}
	fetchValue(s, "Refresh monitors", func(ctx context.Context) ([]model.MonitorInfo, error) {
		return service.ListMonitors(ctx)
	}, func(monitors []model.MonitorInfo) {
		setSlice(s.Monitors, monitors)
		if state, err := service.OutputState(context.Background()); err == nil {
			s.AirPlayState.Set(state)
		}
	})
}

func (s *Store) replaceLyricsCancel(cancel context.CancelFunc) uint64 {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	s.lyricsSequence++
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	s.lyricsCancel = cancel
	return s.lyricsSequence
}

func (s *Store) startLyricsLoad(songID string) {
	if songID == "" || s.Services == nil || s.Services.Lyrics == nil {
		s.replaceLyricsCancel(nil)
		if s.Lyrics.Peek() != nil || s.LyricsLoading.Peek() {
			s.dispatch(func() {
				s.Lyrics.Set(nil)
				s.LyricsLoading.Set(false)
				s.RomanizedLines.Set(nil)
			})
		}
		return
	}
	service := s.Services.Lyrics
	ctx, cancel := context.WithCancel(context.Background())
	sequence := s.replaceLyricsCancel(cancel)
	s.dispatch(func() { s.LyricsLoading.Set(true) })
	go func() {
		document, err := service.Lyrics(ctx, songID, nil)
		s.lyricsMu.Lock()
		current := s.lyricsSequence == sequence
		if current {
			s.lyricsCancel = nil
		}
		s.lyricsMu.Unlock()
		if !current || errors.Is(err, context.Canceled) {
			return
		}
		s.dispatch(func() {
			s.LyricsLoading.Set(false)
			if err == nil {
				s.Lyrics.Set(ptr(document))
				s.LyricsOffsetMs.Set(document.OffsetMS)
				s.RomanizedLines.Set(nil)
				s.MaybeGenerateRomanization()
			}
		})
	}()
}

func (s *Store) handlePlaybackSongChange(songID, previousSongID string) {
	if songID != "" || previousSongID != "" {
		s.startLyricsLoad(songID)
	}
	remoteState := s.RemotePlayback.Peek()
	if remoteState.SongID != "" && remoteState.SongID != songID {
		s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackIdle})
	}
}

func (s *Store) ApplyRemotePlaybackReconnect(event model.RemotePlaybackReconnectEvent) {
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackReconnecting, SongID: event.SongID, Attempt: event.Attempt, MaxAttempts: event.MaxAttempts, Reason: event.Reason})
}

func (s *Store) ApplyRemotePlaybackResync(event model.RemotePlaybackResyncEvent) {
	delta := int64(event.RequestedPositionMS) - int64(event.ActualPositionMS)
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackResynced, SongID: event.SongID, ResyncDeltaMS: &delta})
}

func (s *Store) ApplyRemotePlaybackFailed(event model.RemotePlaybackFailedEvent) {
	s.RemotePlayback.Set(RemotePlaybackState{State: RemotePlaybackFailed, SongID: event.SongID, Reason: event.Reason})
}

func (s *Store) HandlePlaybackMediaKey(key, previousKey PlaybackMediaKey) {
	s.handlePlaybackMediaKey(key, previousKey)
}

func (s *Store) handlePlaybackMediaKey(key, previousKey PlaybackMediaKey) {
	s.cdgMu.Lock()
	s.cdgCurrentKey = key
	media := cdgMediaKey{songID: key.SongID, generation: key.Generation}
	ready, known := s.cdgStatus[media]
	unsupported := known && !ready
	s.cdgMu.Unlock()
	if key.SongID == "" || key.State == model.PlaybackIdle || s.services().CDG == nil || unsupported || s.songKnownWithoutCDG(key.SongID) {
		if previousKey != (PlaybackMediaKey{}) || s.CdgFrame.Peek() != nil {
			s.clearCdgFrame()
		}
		return
	}
	s.requestCdgPump(key)
}

func (s *Store) songKnownWithoutCDG(songID string) bool {
	if songID == "" {
		return false
	}
	if _, _, stream := model.ParseStreamingQueueID(songID); stream {
		return true
	}
	if song := s.CurrentSong.Peek(); song != nil && song.Hash == songID {
		return song.CdgPath == nil && !song.IsMediaGZip()
	}
	return slices.ContainsFunc(s.Songs.Peek(), func(song model.Song) bool {
		return song.Hash == songID && song.CdgPath == nil && !song.IsMediaGZip()
	})
}

func (s *Store) clearCdgFrame() {
	s.cdgMu.Lock()
	s.cdgPending = false
	s.cdgPublishedSongID, s.cdgPublishedFrame, s.cdgFrameVisible = "", 0, false
	s.cdgMu.Unlock()
	if s.CdgFrame.Peek() != nil {
		s.dispatch(func() { s.CdgFrame.Set(nil) })
	}
}

func (s *Store) requestCdgPump(key PlaybackMediaKey) {
	if s.services().CDG == nil {
		return
	}
	service := s.Services.CDG
	s.cdgMu.Lock()
	s.cdgPendingKey, s.cdgPending = key, true
	if s.cdgRunning {
		s.cdgMu.Unlock()
		return
	}
	s.cdgRunning = true
	s.cdgMu.Unlock()
	go s.cdgPumpLoop(service)
}

func (s *Store) markCdgMediaLocked(key cdgMediaKey, ready bool) {
	if s.cdgStatus == nil {
		s.cdgStatus = make(map[cdgMediaKey]bool)
	}
	s.cdgStatus[key] = ready
}

func (s *Store) probeCdgStatus(service *cdg.Service, key cdgMediaKey) bool {
	s.cdgMu.Lock()
	ready := s.cdgStatus[key]
	s.cdgMu.Unlock()
	if ready {
		return true
	}
	status, err := service.Status(context.Background())
	matchesGeneration := status.TransportGeneration != nil && *status.TransportGeneration == key.generation
	matchesSong := status.SongID == nil || *status.SongID == key.songID
	if err == nil && matchesGeneration && matchesSong {
		s.cdgMu.Lock()
		defer s.cdgMu.Unlock()
		switch status.Availability {
		case cdg.CdgReady:
			s.markCdgMediaLocked(key, true)
			return true
		case cdg.CdgNone, cdg.CdgError:
			s.markCdgMediaLocked(key, false)
			return false
		}
	}
	// Loading and ambiguous fake/legacy services still get one frame probe.
	return true
}

func (s *Store) cdgPumpLoop(service *cdg.Service) {
	for {
		s.cdgMu.Lock()
		key := s.cdgPendingKey
		s.cdgPending = false
		s.cdgMu.Unlock()

		media := cdgMediaKey{songID: key.SongID, generation: key.Generation}
		var frame model.CdgFrame
		var err error
		if s.probeCdgStatus(service, media) {
			frame, err = service.Frame(context.Background())
		} else {
			err = errors.New("cdg unavailable")
		}

		s.cdgMu.Lock()
		current := s.cdgCurrentKey
		sameMedia := current.SongID == key.SongID && current.Generation == key.Generation && current.State != model.PlaybackIdle
		if err == nil && sameMedia && frame.TransportGeneration == key.Generation {
			switch {
			case frame.FrameVersion > 0 && len(frame.RGBA) > 0:
				s.markCdgMediaLocked(media, true)
				if frame.FrameVersion != s.cdgPublishedFrame || key.SongID != s.cdgPublishedSongID {
					s.cdgPublishedFrame, s.cdgPublishedSongID, s.cdgFrameVisible = frame.FrameVersion, key.SongID, true
					s.dispatch(func() { s.CdgFrame.Set(ptr(frame)) })
				}
			case s.cdgFrameVisible:
				s.cdgPublishedFrame, s.cdgPublishedSongID, s.cdgFrameVisible = 0, "", false
				s.dispatch(func() { s.CdgFrame.Set(nil) })
			}
		}
		if s.cdgPending {
			s.cdgMu.Unlock()
			continue
		}
		s.cdgRunning = false
		s.cdgMu.Unlock()
		return
	}
}

func (s *Store) ApplyPlaybackSnapshot(snapshot model.PlaybackSnapshot) {
	s.setPlaybackState(snapshot)
}

func (s *Store) setPlaybackState(snapshot model.PlaybackSnapshot) {
	s.Playback.Set(snapshot)
	s.PlaybackPositionMS.Set(snapshot.PositionMS)
	s.StemLevels.Set(snapshot.StemVolumes)
	s.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		s.TempoRatio.Set(snapshot.TempoRate)
	}
	if snapshot.SongID != nil {
		songID := *snapshot.SongID
		if model.IsYouTubeQueueID(songID) {
			duration := int64(0)
			if snapshot.DurationMS != nil {
				duration = int64(*snapshot.DurationMS)
			}
			s.CurrentSong.Set(&model.Song{Hash: songID, Title: snapshot.Title, Artist: snapshot.Artist, DurationMS: duration})
			if watchURL, err := video.WatchURLForQueueID(songID); err == nil && s.ActiveYoutubeURL.Peek() != watchURL {
				s.ActiveYoutubeURL.Set(watchURL)
			}
		} else {
			if s.ActiveYoutubeURL.Peek() != "" {
				s.ActiveYoutubeURL.Set("")
			}
			if _, _, stream := model.ParseStreamingQueueID(songID); stream {
				duration := int64(0)
				if snapshot.DurationMS != nil {
					duration = int64(*snapshot.DurationMS)
				}
				s.CurrentSong.Set(&model.Song{Hash: songID, Title: snapshot.Title, Artist: snapshot.Artist, DurationMS: duration})
			} else if current := s.CurrentSong.Peek(); current == nil || current.Hash != songID {
				s.setCurrentSong(songID)
			}
		}
	} else {
		if s.ActiveYoutubeURL.Peek() != "" {
			s.ActiveYoutubeURL.Set("")
		}
		if s.CurrentSong.Peek() != nil {
			s.CurrentSong.Set(nil)
		}
	}
}

func (s *Store) SetCurrentSong(songID string) {
	s.setCurrentSong(songID)
}

func (s *Store) setCurrentSong(songID string) {
	songs := s.Songs.Peek()
	if index := slices.IndexFunc(songs, func(song model.Song) bool { return song.Hash == songID }); index >= 0 {
		s.CurrentSong.Set(ptr(songs[index]))
	}
}

func PlaybackMediaKeyFor(snapshot model.PlaybackSnapshot, positionMS uint64) PlaybackMediaKey {
	return PlaybackMediaKey{SongID: stringValue(snapshot.SongID), Generation: snapshot.TransportGeneration, PositionMS: positionMS, State: snapshot.State}
}

// nativeTheme is MyGo's theme with OpenKara's quieter control edges:
// hairline borders and 8 px corners, as in modern desktop design systems.
func nativeTheme(dark bool, prefs ui.Preferences) *ui.Theme {
	t := *ui.LightTheme()
	t.Surface, t.SurfaceHover, t.SurfacePressed = style.Hex("#ffffff"), style.Hex("#f4f4f5"), style.Hex("#e9e9ec")
	t.Border = style.Hex("#e4e4e7")
	if dark {
		t = *ui.DarkTheme()
		t.Border = style.Hex("#323236")
	}
	t.Radius = 8
	return t.WithPreferences(prefs)
}

// InstallNativeTheme applies the saved appearance to the current window and
// keeps system mode synchronized with the desktop appearance.
func InstallNativeTheme(s *Store) {
	c := ui.Current()
	ui.Effect(func() {
		prefs := c.Preferences()
		switch s.ThemePreference.Get() {
		case config.ThemeLight, config.ThemeDark:
			c.SetTheme(nativeTheme(s.DarkMode.Get(), prefs))
		default:
			c.SetThemes(nativeTheme(false, prefs), nativeTheme(true, prefs))
		}
	})
	ui.Watch(func() bool { return ui.Current().Theme().Dark }, func(dark, _ bool) {
		if s.ThemePreference.Peek() == config.ThemeSystem && s.DarkMode.Peek() != dark {
			s.DarkMode.Set(dark)
		}
	})
}
