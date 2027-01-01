package state

import (
	"context"
	"github.com/thedavidweng/openkara/internal/align"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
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
	// Prior is populated only while connecting a library that requires a choice.
	Prior *model.LibraryRegistrySnapshot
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
	InterfaceZoom                             *ui.Signal[float32]
	LetterShortcuts                           *ui.Signal[bool]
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
	// WordTiming is the song whose words are being timed.
	WordTiming  *ui.Signal[align.Status]
	LyricsAlign *ui.Signal[config.LyricsAlignment]
	LyricsStyle *ui.Signal[config.LyricsStyle]
	// AudienceLyricsStyle is empty while the audience display follows LyricsStyle.
	AudienceLyricsStyle   *ui.Signal[config.LyricsStyle]
	LyricsToolbarPosition *ui.Signal[config.LyricsToolbarPosition]
	PlainTextPage         *ui.Signal[model.PlainTextPageState]

	SeparationProgress *ui.Signal[map[string]model.SeparationStatus]
	BatchSeparation    *ui.Signal[model.BatchSeparationStatus]
	ModelBootstrap     *ui.Signal[model.ModelBootstrapStatus]
	RuntimeStatus      *ui.Signal[model.RuntimeStatus]

	StreamingSources                                                 *ui.Signal[[]model.StreamingSource]
	SourceReplacementNotice                                          *ui.Signal[[]model.RetiredSource]
	StreamingSessions                                                *ui.Signal[map[string]model.StreamingSession]
	StreamingImport                                                  *ui.Signal[*StreamingImportState]
	OfflineSongs                                                     *ui.Signal[map[string]model.OfflineStatus]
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
	// AutomaticUpdates is nil where the app cannot update itself.
	AutomaticUpdates *ui.Signal[bool]

	post     atomic.Value // stores MainThreadPoster
	toastSeq atomic.Uint64

	toastTimersMu sync.Mutex
	toastTimers   map[string]*time.Timer

	streamingSessionSeq atomic.Uint64
	sourceToggleMu      sync.Mutex
	sourceToggleSeq     map[string]uint64

	muteReturnVolumeBits atomic.Uint64
	// volumeWanted is the volume being set, nil when none is.
	volumeWanted atomic.Pointer[float32]

	romanMu        sync.Mutex
	romanSeq       uint64
	languageScans  atomic.Int64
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
		InterfaceZoom: ui.NewSignal(cfg.EffectiveInterfaceZoom()), LetterShortcuts: ui.NewSignal(cfg.EffectiveLetterShortcuts()),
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
		LyricsFontSize: ui.NewSignal(float32(32 + 4*cfg.EffectiveLyricsFontStep())), LyricsOffsetMs: ui.NewSignal(int64(0)), WordTiming: ui.NewSignal(align.Status{}),
		LyricsAlign: ui.NewSignal(lyricsAlignment), LyricsStyle: ui.NewSignal(cfg.EffectiveLyricsStyle()), AudienceLyricsStyle: ui.NewSignal(cfg.AudienceLyricsStyleOverride()), LyricsRomanization: ui.NewSignal(cfg.EffectiveLyricsRomanizationEnabled()),
		LyricsBlur: ui.NewSignal(cfg.EffectiveLyricsBlurInactive()), LyricsToolbarPosition: ui.NewSignal(cfg.EffectiveLyricsToolbarPosition()), PlainTextPage: dataSignal(model.PlainTextPageState{ActiveLineIndex: -1}),

		SeparationProgress: dataSignal(map[string]model.SeparationStatus{}), BatchSeparation: dataSignal(model.BatchSeparationStatus{}),
		ModelBootstrap: dataSignal(model.ModelBootstrapStatus{State: model.ModelBootstrapPending}),
		RuntimeStatus:  dataSignal(model.RuntimeStatus{State: model.RuntimeMissing}),

		StreamingSources: dataSignal[[]model.StreamingSource](nil), SourceReplacementNotice: dataSignal[[]model.RetiredSource](nil),
		StreamingSessions: dataSignal(map[string]model.StreamingSession{}),
		OfflineSongs:      dataSignal(map[string]model.OfflineStatus{}),
		StreamingImport:   dataSignal[*StreamingImportState](nil), ActiveSignInChallenge: dataSignal[*model.SignInChallenge](nil),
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

// nativeTheme is MyGo's theme with OpenKara's quieter control edges:
// hairline borders and 8 px corners, as in modern desktop design systems.
// The desktop's accent color moves toward black or white until the text on
// it, and links in it, reach the contrast of WCAG 2.2 AA.
func nativeTheme(dark bool, prefs ui.Preferences) *ui.Theme {
	t := *ui.LightTheme()
	t.Surface, t.SurfaceHover, t.SurfacePressed = style.Hex("#ffffff"), style.Hex("#f4f4f5"), style.Hex("#e9e9ec")
	t.Border = style.Hex("#e4e4e7")
	if dark {
		t = *ui.DarkTheme()
		t.Border = style.Hex("#323236")
	}
	t.Radius = 8
	kit := uikit.ThemeForMode(dark)
	t.Danger = kit.Danger
	t.BorderStrong = style.LightDark(style.Hex("#85858c"), style.Hex("#7e7e87"))
	themed := t.WithPreferences(prefs)
	ink, text, ground := style.Hex("#000000"), style.Hex("#ffffff"), kit.Background
	if dark {
		ink, text, ground = text, style.Hex("#151618"), themed.Surface
	}
	themed = themed.WithAccent(uikit.Readable(themed.Accent, ink, ground))
	themed.AccentText, themed.Focus = text, kit.FocusRing
	return themed
}

// InstallInterfaceSize keeps the current window at the interface size set in Settings.
func InstallInterfaceSize(s *Store) {
	c := ui.Current()
	ui.Effect(func() { c.SetZoom(s.InterfaceZoom.Get()) })
}

// InstallDarkTheme keeps the current window dark whatever the appearance, as
// the audience display is always black.
func InstallDarkTheme() {
	c := ui.Current()
	ui.Effect(func() { c.SetTheme(nativeTheme(true, c.Preferences())) })
}

// InstallNativeTheme applies the saved appearance and interface size to the current window and
// keeps system mode synchronized with the desktop appearance.
func InstallNativeTheme(s *Store) {
	c := ui.Current()
	InstallInterfaceSize(s)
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
