package uistate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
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
	SettingsTabGeneral       SettingsTab = "general"
)

type MainThreadPoster func(func())

const (
	SidebarMinWidth     = float32(240)
	SidebarMaxWidth     = float32(420)
	SidebarDefaultWidth = float32(260)
)

type LibraryStatus struct {
	Loading  bool
	Ready    bool
	Registry model.LibraryRegistrySnapshot
	Error    *model.CommandError
}

type StreamingImportState struct {
	SourceID  string
	JobID     string
	Active    bool
	Completed uint32
	Total     uint32
	LastTrack *model.StreamingImportEvent
	Result    *model.StreamingImportProgress
}

type DialogKind string

const (
	DialogNone              DialogKind = ""
	DialogConfirmation      DialogKind = "confirmation"
	DialogInput             DialogKind = "input"
	DialogSongEdit          DialogKind = "song_edit"
	DialogSongProperties    DialogKind = "song_properties"
	DialogLyricsEdit        DialogKind = "lyrics_edit"
	DialogSingerPicker      DialogKind = "singer_picker"
	DialogPlayableMatch     DialogKind = "playable_match"
	DialogLibraryDecision   DialogKind = "library_decision"
	DialogCdgImportChoice   DialogKind = "cdg_import_choice"
	DialogRemoteWizard      DialogKind = "remote_wizard"
	DialogIntegrityReport   DialogKind = "integrity_report"
	DialogSourceAction      DialogKind = "source_action"
	DialogSourceMarket      DialogKind = "source_market"
	DialogYoutubeLink       DialogKind = "youtube_link_popover"
	DialogToastNotification DialogKind = "toast_notification"
)

type ConfirmationDialog struct {
	Title        string
	Message      string
	ConfirmLabel string
	CancelLabel  string
	Danger       bool
	OnConfirm    func()
}

type InputDialog struct {
	Title       string
	Message     string
	Value       string
	Placeholder string
	SubmitLabel string
	OnSubmit    func(string)
}

type SongEditDialog struct {
	Song model.Song
}

type SongPropertiesDialog struct {
	SongID string
}

type LyricsEditDialog struct {
	SongID string
	Text   string
}

type SingerPickerDialog struct {
	QueueEntryID string
	Singer       *string
}

type PlayableMatchDialog struct {
	SongID string
	Match  *model.PlayableMatch
}

type LibraryDecisionDialog struct {
	Conflict model.ImportConflictPrompt
}

type CdgImportChoiceDialog struct {
	AudioPaths []string
	CdgPaths   []string
}

type RemoteWizardDialog struct {
	Provider             model.RemoteProvider
	DisplayName          string
	ServerURL            string
	RemoteRootLocator    string
	RemotePathDisplay    string
	ReauthorizeLibraryID string
}

type IntegrityReportDialog struct {
	Report *model.IntegrityReport
}

type SourceActionDialog struct {
	SourceID     string
	Action       string
	Title        string
	Message      string
	ConfirmLabel string
	Danger       bool
}

type SourceMarketDialog struct {
	Entry *model.SourceMarketEntry
}

type YoutubeLinkDialog struct {
	URL string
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
	ID            string
	Kind          ToastKind
	Title         string
	Message       string
	Progress      float64
	Indeterminate bool
	CreatedAt     time.Time
}

type ActiveDialogState struct {
	Kind            DialogKind
	Confirmation    *ConfirmationDialog
	Input           *InputDialog
	SongEdit        *SongEditDialog
	SongProperties  *SongPropertiesDialog
	LyricsEdit      *LyricsEditDialog
	SingerPicker    *SingerPickerDialog
	PlayableMatch   *PlayableMatchDialog
	LibraryDecision *LibraryDecisionDialog
	CdgImportChoice *CdgImportChoiceDialog
	RemoteWizard    *RemoteWizardDialog
	IntegrityReport *IntegrityReportDialog
	SourceAction    *SourceActionDialog
	SourceMarket    *SourceMarketDialog
	YoutubeLink     *YoutubeLinkDialog
	Toast           *ToastNotification
}

type BannerKind string

const (
	BannerInfo     BannerKind = "info"
	BannerWarning  BannerKind = "warning"
	BannerError    BannerKind = "error"
	BannerProgress BannerKind = "progress"
)

type BannerState struct {
	Kind          BannerKind
	Title         string
	Message       string
	Progress      float64
	Indeterminate bool
	ActionLabel   string
	OnAction      func()
}

type AppStore struct {
	Services *contracts.RuntimeServices

	ActiveView              *ui.Signal[ViewID]
	ActiveStreamingSourceID *ui.Signal[string]
	ActivePlaylistID        *ui.Signal[string]
	SidebarOpen             *ui.Signal[bool]
	SidebarWidth            *ui.Signal[float32]
	QueueOpen               *ui.Signal[bool]
	SettingsOpen            *ui.Signal[bool]
	SettingsTab             *ui.Signal[SettingsTab]
	AudienceOpen            *ui.Signal[bool]
	ActiveMonitorID         *ui.Signal[string]
	SearchQuery             *ui.Signal[string]
	SortMode                *ui.Signal[config.LibrarySortMode]
	DarkMode                *ui.Signal[bool]
	ThemePreference         *ui.Signal[config.ThemePreference]
	CoverArtBackdrop        *ui.Signal[bool]
	HideBatchSeparate       *ui.Signal[bool]
	HideUpgradeAll          *ui.Signal[bool]
	AudioOutputDevice       *ui.Signal[string]
	IsFullscreen            *ui.Signal[bool]
	Locale                  *ui.Signal[string]

	Songs           *ui.Signal[[]model.Song]
	SelectedSongIDs *ui.Signal[[]string]
	Playlists       *ui.Signal[[]model.Playlist]
	CurrentSong     *ui.Signal[*model.Song]
	LibraryStatus   *ui.Signal[LibraryStatus]
	IntegrityReport *ui.Signal[*model.IntegrityReport]

	Playback          *ui.Signal[model.PlaybackSnapshot]
	Peaks             *ui.Signal[model.PeakLevels]
	StemLevels        *ui.Signal[model.StemLevels]
	PitchSemitones    *ui.Signal[int8]
	TempoRatio        *ui.Signal[float32]
	EqSettings        *ui.Signal[model.EqSettings]
	CrossfadeSettings *ui.Signal[model.CrossfadeSettings]
	Queue             *ui.Signal[[]model.QueueItem]
	QueueHistory      *ui.Signal[[]string]
	Rotation          *ui.Signal[model.RotationState]
	Waveform          *ui.Signal[*model.WaveformData]
	CdgFrame          *ui.Signal[*model.CdgFrame]
	AirPlayState      *ui.Signal[model.AirPlayState]
	Monitors          *ui.Signal[[]model.MonitorInfo]

	Lyrics             *ui.Signal[*model.LyricsDocument]
	LyricsLoading      *ui.Signal[bool]
	LyricsFontSize     *ui.Signal[float32]
	LyricsOffsetMs     *ui.Signal[int64]
	LyricsAlign        *ui.Signal[config.LyricsAlignment]
	LyricsRomanization *ui.Signal[bool]
	LyricsBlur         *ui.Signal[bool]
	PlainTextPage      *ui.Signal[model.PlainTextPageState]

	SeparationProgress *ui.Signal[map[string]model.SeparationStatus]
	BatchSeparation    *ui.Signal[model.BatchSeparationStatus]
	ModelBootstrap     *ui.Signal[model.ModelBootstrapStatus]
	RuntimeStatus      *ui.Signal[model.RuntimeStatus]
	UpdateAvailable    *ui.Signal[*events.UpdateAvailableEvent]

	StreamingSources      *ui.Signal[[]model.StreamingSource]
	StreamingSessions     *ui.Signal[map[string]model.StreamingSession]
	StreamingTracks       *ui.Signal[[]model.StreamingTrack]
	StreamingPlaylists    *ui.Signal[[]model.StreamingPlaylist]
	StreamingImport       *ui.Signal[*StreamingImportState]
	ActiveSignInChallenge *ui.Signal[*model.SignInChallenge]
	ActiveYoutubeURL      *ui.Signal[string]
	PendingRegistryURL    *ui.Signal[string]

	RemoteLibraries   *ui.Signal[[]model.RegisteredLibrary]
	RemoteSyncStatus  *ui.Signal[map[string]model.RemoteSyncStatus]
	RemoteConflicts   *ui.Signal[[]model.RemoteConflict]
	RemoteCacheStats  *ui.Signal[model.RemoteCacheStats]
	RemoteDiagnostics *ui.Signal[model.RemoteDiagnostics]

	ActiveDialog *ui.Signal[ActiveDialogState]
	Banner       *ui.Signal[*BannerState]
	Toasts       *ui.Signal[[]ToastNotification]

	postMu   sync.RWMutex
	post     MainThreadPoster
	toastSeq atomic.Uint64

	subMu       sync.Mutex
	subscribed  bool
	unsubscribe []func()

	lyricsMu           sync.Mutex
	lyricsCancel       context.CancelFunc
	lyricsSequence     uint64
	lyricsActiveSongID string

	cdgMu              sync.Mutex
	cdgRunning         bool
	cdgPending         bool
	cdgPendingKey      playbackMediaKey
	cdgCurrentKey      playbackMediaKey
	cdgPublishedSongID string
	cdgPublishedFrame  uint64
	cdgFrameVisible    bool
}

type playbackMediaKey struct {
	songID     string
	generation uint64
	positionMS uint64
	state      model.PlaybackState
}

func stateSignal[T comparable](v T) *ui.Signal[T] { return ui.NewSignal(v) }
func dataSignal[T any](v T) *ui.Signal[T]         { return ui.NewSignalFunc(v, nil) }

func NewAppStore(services *contracts.RuntimeServices, post MainThreadPoster, systemDark ...func() bool) *AppStore {
	if post == nil {
		panic("uistate: NewAppStore requires a UI-thread poster")
	}
	cfg := config.AppConfig{}
	if services != nil && services.Config != nil {
		cfg = services.Config.Config()
	}
	themePreference := cfg.EffectiveThemePreference()
	dark := themePreference != config.ThemeLight
	if cfg.ThemePreference != nil && *cfg.ThemePreference == config.ThemeSystem && len(systemDark) != 0 && systemDark[0] != nil {
		dark = systemDark[0]()
	}
	audioOutputDevice := ""
	if cfg.OutputDeviceID != nil {
		audioOutputDevice = *cfg.OutputDeviceID
	}
	isFullscreen := cfg.WindowState != nil && cfg.WindowState.FullScreen
	eq := model.DefaultEqSettings()
	eq.Enabled = cfg.EffectiveEqEnabled()
	eq.Bands[0].GainDB = cfg.EffectiveEqGainsDB()[0]
	eq.Bands[1].GainDB = cfg.EffectiveEqGainsDB()[1]
	eq.Bands[2].GainDB = cfg.EffectiveEqGainsDB()[2]
	eq.Bands[3].GainDB = cfg.EffectiveEqGainsDB()[3]
	eq.Bands[4].GainDB = cfg.EffectiveEqGainsDB()[4]
	locale := "en"
	if cfg.Language != nil && *cfg.Language != "" {
		locale = *cfg.Language
	}
	lyricsAlignment := cfg.EffectiveLyricsAlignment()
	if cfg.LyricsAlignment == nil {
		lyricsAlignment = config.LyricsAlignmentLeft
	}
	s := &AppStore{
		Services: services,

		ActiveView:              stateSignal(ViewLibrary),
		ActiveStreamingSourceID: stateSignal(""),
		ActivePlaylistID:        stateSignal(""),
		SidebarOpen:             stateSignal(true),
		SidebarWidth:            stateSignal(float32(260)),
		QueueOpen:               stateSignal(false),
		SettingsOpen:            stateSignal(false),
		SettingsTab:             stateSignal(SettingsTabLibrary),
		AudienceOpen:            stateSignal(false),
		ActiveMonitorID:         stateSignal(""),
		SearchQuery:             stateSignal(""),
		SortMode:                stateSignal(cfg.EffectiveLibrarySortMode()),
		DarkMode:                stateSignal(dark),
		ThemePreference:         stateSignal(themePreference),
		CoverArtBackdrop:        stateSignal(cfg.EffectiveCoverArtBackdrop()),
		HideBatchSeparate:       stateSignal(cfg.EffectiveHideBatchSeparate()),
		HideUpgradeAll:          stateSignal(cfg.EffectiveHideUpgradeAll()),
		AudioOutputDevice:       stateSignal(audioOutputDevice),
		IsFullscreen:            stateSignal(isFullscreen),
		Locale:                  stateSignal(locale),

		Songs:           dataSignal[[]model.Song](nil),
		SelectedSongIDs: dataSignal[[]string](nil),
		Playlists:       dataSignal[[]model.Playlist](nil),
		CurrentSong:     dataSignal[*model.Song](nil),
		LibraryStatus:   dataSignal(LibraryStatus{}),
		IntegrityReport: dataSignal[*model.IntegrityReport](nil),

		Playback:          dataSignal(model.PlaybackSnapshot{State: model.PlaybackIdle, StemVolumes: model.DefaultStemLevels(), TempoRate: 1}),
		Peaks:             dataSignal(model.PeakLevels{}),
		StemLevels:        stateSignal(model.DefaultStemLevels()),
		PitchSemitones:    stateSignal(int8(0)),
		TempoRatio:        stateSignal(float32(1)),
		EqSettings:        stateSignal(eq),
		CrossfadeSettings: stateSignal(model.CrossfadeSettings{Enabled: cfg.EffectiveCrossfadeEnabled(), DurationMS: cfg.EffectiveCrossfadeDurationMS()}),
		Queue:             dataSignal[[]model.QueueItem](nil),
		QueueHistory:      dataSignal[[]string](nil),
		Rotation:          dataSignal(model.RotationState{Mode: model.RotationRoundRobin}),
		Waveform:          dataSignal[*model.WaveformData](nil),
		CdgFrame:          dataSignal[*model.CdgFrame](nil),
		AirPlayState:      stateSignal(model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}),
		Monitors:          dataSignal[[]model.MonitorInfo](nil),

		Lyrics:             dataSignal[*model.LyricsDocument](nil),
		LyricsLoading:      stateSignal(false),
		LyricsFontSize:     stateSignal(float32(32 + 4*cfg.EffectiveLyricsFontStep())),
		LyricsOffsetMs:     stateSignal(int64(0)),
		LyricsAlign:        stateSignal(lyricsAlignment),
		LyricsRomanization: stateSignal(cfg.EffectiveLyricsRomanizationEnabled()),
		LyricsBlur:         stateSignal(cfg.EffectiveLyricsBlurInactive()),
		PlainTextPage:      dataSignal(model.PlainTextPageState{ActiveLineIndex: -1}),

		SeparationProgress: dataSignal(map[string]model.SeparationStatus{}),
		BatchSeparation:    dataSignal(model.BatchSeparationStatus{}),
		ModelBootstrap:     dataSignal(model.ModelBootstrapStatus{State: model.ModelBootstrapPending}),
		RuntimeStatus:      dataSignal(model.RuntimeStatus{State: model.RuntimeMissing}),
		UpdateAvailable:    dataSignal[*events.UpdateAvailableEvent](nil),

		StreamingSources:      dataSignal[[]model.StreamingSource](nil),
		StreamingSessions:     dataSignal(map[string]model.StreamingSession{}),
		StreamingTracks:       dataSignal[[]model.StreamingTrack](nil),
		StreamingPlaylists:    dataSignal[[]model.StreamingPlaylist](nil),
		StreamingImport:       dataSignal[*StreamingImportState](nil),
		ActiveSignInChallenge: dataSignal[*model.SignInChallenge](nil),
		ActiveYoutubeURL:      stateSignal(""),
		PendingRegistryURL:    stateSignal(""),

		RemoteLibraries:   dataSignal[[]model.RegisteredLibrary](nil),
		RemoteSyncStatus:  dataSignal(map[string]model.RemoteSyncStatus{}),
		RemoteConflicts:   dataSignal[[]model.RemoteConflict](nil),
		RemoteCacheStats:  stateSignal(model.RemoteCacheStats{}),
		RemoteDiagnostics: dataSignal(model.RemoteDiagnostics{}),

		ActiveDialog: dataSignal(ActiveDialogState{}),
		Banner:       dataSignal[*BannerState](nil),
		Toasts:       dataSignal[[]ToastNotification](nil),
		post:         post,
	}
	ui.Watch(func() string {
		if songID := s.Playback.Get().SongID; songID != nil {
			return *songID
		}
		return ""
	}, func(songID, prev string) {
		s.handlePlaybackSongChange(songID, prev)
	})
	ui.Watch(func() playbackMediaKey {
		playback := s.Playback.Get()
		songID := ""
		if playback.SongID != nil {
			songID = *playback.SongID
		}
		return playbackMediaKey{songID: songID, generation: playback.TransportGeneration, positionMS: playback.PositionMS, state: playback.State}
	}, func(key, prev playbackMediaKey) {
		s.handlePlaybackMediaKey(key, prev)
	})
	return s
}

func (s *AppStore) SetPoster(post MainThreadPoster) {
	if post == nil {
		panic("uistate: SetPoster requires a UI-thread poster")
	}
	s.postMu.Lock()
	s.post = post
	s.postMu.Unlock()
}

func (s *AppStore) dispatch(fn func()) {
	s.postMu.RLock()
	post := s.post
	s.postMu.RUnlock()
	post(fn)
}

func (s *AppStore) HydrateStartup() {
	if s.Services == nil {
		return
	}
	if library := s.Services.Library; library != nil {
		ctx := context.Background()
		registry, registryErr := library.RegistrySnapshot(ctx)
		songs, songsErr := library.ListSongs(ctx)
		playlists, playlistsErr := library.ListPlaylists(ctx)
		rotation, rotationErr := library.RotationState(ctx)
		if registryErr == nil {
			s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
		}
		if songsErr == nil {
			s.Songs.Set(songs)
		}
		if playlistsErr == nil {
			s.Playlists.Set(playlists)
		}
		if rotationErr == nil {
			s.Rotation.Set(rotation)
		}
		hydrateErr := registryErr
		if hydrateErr == nil {
			hydrateErr = songsErr
		}
		if hydrateErr == nil {
			hydrateErr = playlistsErr
		}
		if hydrateErr == nil {
			hydrateErr = rotationErr
		}
		if hydrateErr != nil {
			s.LibraryStatus.Set(LibraryStatus{Error: commandError(hydrateErr)})
		} else {
			s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
		}
	}
	if host := s.Services.SourceHost; host != nil {
		ctx := context.Background()
		if sources, err := host.ListSources(ctx); err == nil {
			sessions := make(map[string]model.StreamingSession, len(sources))
			for _, source := range sources {
				if session, sessionErr := host.Session(ctx, source.SourceID); sessionErr == nil {
					sessions[source.SourceID] = session
				}
			}
			s.StreamingSources.Set(sources)
			s.StreamingSessions.Set(sessions)
		}
	}
}

func (s *AppStore) SetSidebarWidth(width float32) {
	width = max(SidebarMinWidth, min(SidebarMaxWidth, width))
	s.dispatch(func() { s.SidebarWidth.Set(width) })
}

func (s *AppStore) ShowDialog(dialog ActiveDialogState) {
	s.dispatch(func() { s.ActiveDialog.Set(dialog) })
}

func (s *AppStore) CloseDialog() {
	s.dispatch(func() { s.ActiveDialog.Set(ActiveDialogState{}) })
}

func (s *AppStore) ShowBanner(banner *BannerState) {
	s.dispatch(func() { s.Banner.Set(banner) })
}

func (s *AppStore) Notify(kind ToastKind, title, message string) string {
	id := fmt.Sprintf("toast-%d", s.toastSeq.Add(1))
	entry := ToastNotification{ID: id, Kind: kind, Title: title, Message: message, CreatedAt: time.Now()}
	if kind == ToastProgress {
		entry.Indeterminate = true
	}
	s.dispatch(func() {
		items := append(append([]ToastNotification(nil), s.Toasts.Peek()...), entry)
		if len(items) > 5 {
			items = items[len(items)-5:]
		}
		s.Toasts.Set(items)
	})
	return id
}

func (s *AppStore) UpdateToast(id string, progress float64, message string) {
	s.dispatch(func() {
		items := append([]ToastNotification(nil), s.Toasts.Peek()...)
		for i := range items {
			if items[i].ID == id {
				items[i].Progress = progress
				items[i].Indeterminate = false
				if message != "" {
					items[i].Message = message
				}
			}
		}
		s.Toasts.Set(items)
	})
}

func (s *AppStore) DismissToast(id string) {
	s.dispatch(func() {
		items := s.Toasts.Peek()
		kept := make([]ToastNotification, 0, len(items))
		for _, item := range items {
			if item.ID != id {
				kept = append(kept, item)
			}
		}
		s.Toasts.Set(kept)
	})
}

func (s *AppStore) ReportError(action string, err error) {
	if err == nil {
		return
	}
	s.Notify(ToastError, action, commandError(err).Message)
}

func commandError(err error) *model.CommandError {
	var commandErr *model.CommandError
	if errors.As(err, &commandErr) {
		return commandErr
	}
	return &model.CommandError{Code: model.ErrInternal, Message: err.Error(), Retryable: true, Fallback: model.FallbackKeepCurrentState}
}

func (s *AppStore) Run(action string, fn func(context.Context) error) {
	go func() {
		if err := fn(context.Background()); err != nil {
			s.ReportError(action, err)
		}
	}()
}

func (s *AppStore) RunValue(action string, fn func(context.Context) (any, error), apply func(any)) {
	go func() {
		value, err := fn(context.Background())
		if err != nil {
			s.ReportError(action, err)
			return
		}
		if apply != nil {
			s.dispatch(func() { apply(value) })
		}
	}()
}

func (s *AppStore) RefreshLibrary() {
	if s.Services == nil || s.Services.Library == nil {
		return
	}
	s.dispatch(func() {
		status := s.LibraryStatus.Peek()
		status.Loading = true
		status.Error = nil
		s.LibraryStatus.Set(status)
	})
	s.Run("Refresh library", func(ctx context.Context) error {
		library := s.Services.Library
		registry, err := library.RegistrySnapshot(ctx)
		if err == nil {
			var songs []model.Song
			songs, err = library.ListSongs(ctx)
			if err == nil {
				var playlists []model.Playlist
				playlists, err = library.ListPlaylists(ctx)
				if err == nil {
					var rotation model.RotationState
					rotation, err = library.RotationState(ctx)
					if err == nil {
						s.dispatch(func() {
							s.Songs.Set(append([]model.Song(nil), songs...))
							s.Playlists.Set(append([]model.Playlist(nil), playlists...))
							s.Rotation.Set(rotation)
							s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
							s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
							if songID := s.Playback.Peek().SongID; songID != nil {
								s.setCurrentSong(*songID)
							}
						})
					}
				}
			}
		}
		if err != nil {
			commandErr := commandError(err)
			s.dispatch(func() {
				status := s.LibraryStatus.Peek()
				status.Loading = false
				status.Error = commandErr
				s.LibraryStatus.Set(status)
			})
		}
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

func (s *AppStore) RefreshPlayback() {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Refresh playback", func(ctx context.Context) error {
		snapshot, err := s.Services.Audio.Snapshot(ctx)
		if err != nil {
			return err
		}
		peaks, peaksErr := s.Services.Audio.PeakLevels(ctx)
		s.dispatch(func() {
			s.setPlaybackState(snapshot)
			if peaksErr == nil {
				s.Peaks.Set(peaks)
			}
		})
		return nil
	})
}

func (s *AppStore) RefreshStreaming() {
	if s.Services == nil || s.Services.SourceHost == nil {
		return
	}
	s.Run("Refresh streaming sources", func(ctx context.Context) error {
		sources, err := s.Services.SourceHost.ListSources(ctx)
		if err != nil {
			return err
		}
		sessions := make(map[string]model.StreamingSession, len(sources))
		for _, source := range sources {
			session, sessionErr := s.Services.SourceHost.Session(ctx, source.SourceID)
			if sessionErr == nil {
				sessions[source.SourceID] = session
			}
		}
		s.dispatch(func() {
			s.StreamingSources.Set(append([]model.StreamingSource(nil), sources...))
			s.StreamingSessions.Set(sessions)
		})
		return nil
	})
}

func (s *AppStore) BeginStreamingSignIn(sourceID string) {
	if s.Services == nil || s.Services.SourceHost == nil {
		return
	}
	s.Run("Begin sign-in", func(ctx context.Context) error {
		challenge, err := s.Services.SourceHost.BeginSignIn(ctx, sourceID)
		if err != nil {
			return err
		}
		s.dispatch(func() { s.ActiveSignInChallenge.Set(&challenge) })
		return nil
	})
}

func (s *AppStore) RefreshRemote() {
	if s.Services == nil || s.Services.Remote == nil {
		return
	}
	s.Run("Refresh remote sync", func(ctx context.Context) error {
		diagnostics, err := s.Services.Remote.Diagnostics(ctx)
		if err != nil {
			return err
		}
		stats, statsErr := s.Services.Remote.CacheStats(ctx)
		s.dispatch(func() {
			s.RemoteDiagnostics.Set(diagnostics)
			if diagnostics.Conflict != nil {
				s.upsertRemoteConflict(*diagnostics.Conflict)
			}
			if statsErr == nil {
				s.RemoteCacheStats.Set(stats)
			}
		})
		return nil
	})
}

func (s *AppStore) RefreshMonitors() {
	if s.Services == nil || s.Services.AirPlay == nil {
		return
	}
	s.Run("Refresh monitors", func(ctx context.Context) error {
		monitors, err := s.Services.AirPlay.ListMonitors(ctx)
		if err != nil {
			return err
		}
		state, stateErr := s.Services.AirPlay.OutputState(ctx)
		s.dispatch(func() {
			s.Monitors.Set(append([]model.MonitorInfo(nil), monitors...))
			if stateErr == nil {
				s.AirPlayState.Set(state)
			}
		})
		return nil
	})
}

func (s *AppStore) PlaySong(songID string) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Play song", func(ctx context.Context) error {
		snapshot, err := s.Services.Audio.Load(ctx, songID, 0, true)
		if err != nil {
			return err
		}
		s.dispatch(func() {
			s.setPlaybackState(snapshot)
			s.setCurrentSong(songID)
		})
		return nil
	})
}

func (s *AppStore) TogglePlayback() {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	playing := s.Playback.Peek().IsPlaying
	s.Run("Toggle playback", func(ctx context.Context) error {
		var snapshot model.PlaybackSnapshot
		var err error
		if playing {
			snapshot, err = s.Services.Audio.Pause(ctx)
		} else {
			snapshot, err = s.Services.Audio.Play(ctx)
		}
		if err != nil {
			return err
		}
		s.dispatch(func() { s.setPlaybackState(snapshot) })
		return nil
	})
}

func (s *AppStore) Seek(positionMS uint64) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Seek", func(ctx context.Context) error {
		snapshot, err := s.Services.Audio.Seek(ctx, positionMS)
		if err != nil {
			return err
		}
		s.dispatch(func() { s.setPlaybackState(snapshot) })
		return nil
	})
}

func (s *AppStore) SetVolume(volume float32) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Set volume", func(ctx context.Context) error {
		snapshot, err := s.Services.Audio.SetVolume(ctx, volume)
		if err != nil {
			return err
		}
		s.dispatch(func() { s.setPlaybackState(snapshot) })
		return nil
	})
}

func (s *AppStore) EnqueueSongs(songIDs []string, singer string) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Enqueue songs", func(ctx context.Context) error {
		items, err := s.Services.Audio.Enqueue(ctx, songIDs, singer)
		if err == nil {
			s.dispatch(func() { s.Queue.Set(append([]model.QueueItem(nil), items...)) })
		}
		return err
	})
}

func (s *AppStore) PlayNextSongs(songIDs []string, singer string) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Play songs next", func(ctx context.Context) error {
		items, err := s.Services.Audio.PlayNext(ctx, songIDs, singer)
		if err == nil {
			s.dispatch(func() { s.Queue.Set(append([]model.QueueItem(nil), items...)) })
		}
		return err
	})
}

func (s *AppStore) SetQueueOrder(entryIDs []string) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Reorder queue", func(ctx context.Context) error {
		if err := s.Services.Audio.SetQueueOrder(ctx, entryIDs); err != nil {
			return err
		}
		s.dispatch(func() {
			rank := make(map[string]int, len(entryIDs))
			for index, id := range entryIDs {
				rank[id] = index
			}
			items := append([]model.QueueItem(nil), s.Queue.Peek()...)
			if len(items) != len(entryIDs) {
				return
			}
			for _, item := range items {
				if _, ok := rank[item.ID]; !ok {
					return
				}
			}
			sort.SliceStable(items, func(i, j int) bool { return rank[items[i].ID] < rank[items[j].ID] })
			s.Queue.Set(items)
		})
		return nil
	})
}

func (s *AppStore) PlayStreamingPreview(preview model.StreamingPreview) {
	if s.Services == nil || s.Services.Audio == nil {
		return
	}
	s.Run("Play streaming preview", func(ctx context.Context) error {
		return s.Services.Audio.PlayStream(ctx, preview)
	})
}

func (s *AppStore) DeleteRuntime() {
	if s.Services == nil || s.Services.Separator == nil {
		return
	}
	s.Run("Delete separation runtime", func(ctx context.Context) error {
		if err := s.Services.Separator.DeleteRuntime(ctx); err != nil {
			return err
		}
		status, err := s.Services.Separator.RuntimeStatus(ctx)
		if err == nil {
			s.dispatch(func() { s.RuntimeStatus.Set(status) })
		}
		return nil
	})
}

func (s *AppStore) RememberPlayableMatch(sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) {
	if s.Services == nil || s.Services.Catalog == nil {
		return
	}
	s.Run("Remember playable match", func(ctx context.Context) error {
		return s.Services.Catalog.RememberPlayableMatch(ctx, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID)
	})
}

func (s *AppStore) PinSong(songHash string) {
	if s.Services == nil || s.Services.Remote == nil {
		return
	}
	s.Run("Pin song", func(ctx context.Context) error {
		return s.Services.Remote.PinSong(ctx, songHash)
	})
}

func (s *AppStore) UnpinSong(songHash string) {
	if s.Services == nil || s.Services.Remote == nil {
		return
	}
	s.Run("Unpin song", func(ctx context.Context) error {
		return s.Services.Remote.UnpinSong(ctx, songHash)
	})
}

func (s *AppStore) SetRemoteCacheLimit(bytes uint64) {
	if s.Services == nil || s.Services.Remote == nil {
		return
	}
	s.Run("Set remote cache limit", func(ctx context.Context) error {
		if err := s.Services.Remote.SetCacheLimit(ctx, bytes); err != nil {
			return err
		}
		s.dispatch(func() {
			stats := s.RemoteCacheStats.Peek()
			stats.LimitBytes = bytes
			s.RemoteCacheStats.Set(stats)
		})
		return nil
	})
}

func (s *AppStore) LoadLyrics(songID string) {
	s.startLyricsLoad(songID)
}

func (s *AppStore) cancelLyricsLoad() {
	s.lyricsMu.Lock()
	s.lyricsSequence++
	if s.lyricsCancel != nil {
		s.lyricsCancel()
		s.lyricsCancel = nil
	}
	s.lyricsActiveSongID = ""
	s.lyricsMu.Unlock()
}

func (s *AppStore) startLyricsLoad(songID string) {
	if songID == "" || s.Services == nil || s.Services.Lyrics == nil {
		s.cancelLyricsLoad()
		if s.Lyrics.Peek() != nil || s.LyricsLoading.Peek() {
			s.dispatch(func() {
				s.Lyrics.Set(nil)
				s.LyricsLoading.Set(false)
			})
		}
		return
	}
	service := s.Services.Lyrics
	s.lyricsMu.Lock()
	s.lyricsSequence++
	sequence := s.lyricsSequence
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.lyricsCancel = cancel
	s.lyricsActiveSongID = songID
	s.lyricsMu.Unlock()
	s.dispatch(func() { s.LyricsLoading.Set(true) })
	go func() {
		document, err := service.Lyrics(ctx, songID, nil)
		s.lyricsMu.Lock()
		current := s.lyricsSequence == sequence && s.lyricsActiveSongID == songID
		if current {
			s.lyricsCancel = nil
			s.lyricsActiveSongID = ""
		}
		s.lyricsMu.Unlock()
		if !current || errors.Is(err, context.Canceled) {
			return
		}
		s.dispatch(func() {
			s.LyricsLoading.Set(false)
			if err == nil {
				doc := document
				s.Lyrics.Set(&doc)
				s.LyricsOffsetMs.Set(document.OffsetMS)
			}
		})
	}()
}

func (s *AppStore) handlePlaybackSongChange(songID, previousSongID string) {
	if songID == "" {
		if previousSongID == "" {
			return
		}
		s.cancelLyricsLoad()
		s.dispatch(func() {
			s.Lyrics.Set(nil)
			s.LyricsLoading.Set(false)
		})
		return
	}
	s.startLyricsLoad(songID)
}

func (s *AppStore) handlePlaybackMediaKey(key, previousKey playbackMediaKey) {
	s.cdgMu.Lock()
	s.cdgCurrentKey = key
	s.cdgMu.Unlock()
	if key.songID == "" || key.state == model.PlaybackIdle || s.Services == nil || s.Services.CDG == nil {
		if previousKey != (playbackMediaKey{}) {
			s.clearCdgFrame()
		}
		return
	}
	s.requestCdgPump(key)
}

func (s *AppStore) clearCdgFrame() {
	s.cdgMu.Lock()
	s.cdgPending = false
	s.cdgPublishedSongID = ""
	s.cdgPublishedFrame = 0
	s.cdgFrameVisible = false
	s.cdgMu.Unlock()
	if s.CdgFrame.Peek() != nil {
		s.dispatch(func() { s.CdgFrame.Set(nil) })
	}
}

func (s *AppStore) requestCdgPump(key playbackMediaKey) {
	if s.Services == nil || s.Services.CDG == nil {
		return
	}
	service := s.Services.CDG
	s.cdgMu.Lock()
	s.cdgPendingKey = key
	s.cdgPending = true
	if s.cdgRunning {
		s.cdgMu.Unlock()
		return
	}
	s.cdgRunning = true
	s.cdgMu.Unlock()
	go s.cdgPumpLoop(service)
}

func (s *AppStore) cdgPumpLoop(service contracts.CdgService) {
	for {
		s.cdgMu.Lock()
		key := s.cdgPendingKey
		s.cdgPending = false
		s.cdgMu.Unlock()

		frame, err := service.Frame(context.Background())

		s.cdgMu.Lock()
		current := s.cdgCurrentKey
		sameMedia := current.songID == key.songID && current.generation == key.generation && current.state != model.PlaybackIdle
		if err == nil && sameMedia && frame.TransportGeneration == key.generation {
			if frame.FrameVersion > 0 && len(frame.RGBA) > 0 {
				if frame.FrameVersion != s.cdgPublishedFrame || key.songID != s.cdgPublishedSongID {
					s.cdgPublishedFrame = frame.FrameVersion
					s.cdgPublishedSongID = key.songID
					s.cdgFrameVisible = true
					copy := frame
					s.dispatch(func() { s.CdgFrame.Set(&copy) })
				}
			} else if s.cdgFrameVisible {
				s.cdgPublishedFrame = 0
				s.cdgPublishedSongID = ""
				s.cdgFrameVisible = false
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

func (s *AppStore) setPlaybackState(snapshot model.PlaybackSnapshot) {
	s.Playback.Set(snapshot)
	s.StemLevels.Set(snapshot.StemVolumes)
	s.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		s.TempoRatio.Set(snapshot.TempoRate)
	}
}

func (s *AppStore) setCurrentSong(songID string) {
	for _, song := range s.Songs.Peek() {
		if song.Hash == songID {
			copy := song
			s.CurrentSong.Set(&copy)
			return
		}
	}
}

func (s *AppStore) mergeSeparationStatus(status model.SeparationStatus) {
	items := make(map[string]model.SeparationStatus, len(s.SeparationProgress.Peek())+1)
	for id, item := range s.SeparationProgress.Peek() {
		items[id] = item
	}
	items[status.SongID] = status
	s.SeparationProgress.Set(items)
}

func (s *AppStore) upsertRemoteConflict(conflict model.RemoteConflict) {
	items := append([]model.RemoteConflict(nil), s.RemoteConflicts.Peek()...)
	for i := range items {
		if items[i].OperationID == conflict.OperationID {
			items[i] = conflict
			s.RemoteConflicts.Set(items)
			return
		}
	}
	s.RemoteConflicts.Set(append(items, conflict))
}

func (s *AppStore) mergeRemoteUpload(status model.RemoteSyncStatus) {
	items := make(map[string]model.RemoteSyncStatus, len(s.RemoteSyncStatus.Peek())+1)
	for id, item := range s.RemoteSyncStatus.Peek() {
		items[id] = item
	}
	items[status.SongID] = status
	s.RemoteSyncStatus.Set(items)
}

func (s *AppStore) SubscribeEvents(ctx context.Context) {
	if s.Services == nil || s.Services.Events == nil {
		return
	}
	s.subMu.Lock()
	if s.subscribed {
		s.subMu.Unlock()
		return
	}
	bus := s.Services.Events
	unsubscribe := []func(){
		events.Subscribe(bus, events.PlaybackPosition, func(ev model.PlaybackPositionEvent) {
			s.dispatch(func() { s.setPlaybackState(ev.Snapshot) })
		}),
		events.Subscribe(bus, events.PlaybackStateChanged, func(snapshot model.PlaybackSnapshot) {
			s.dispatch(func() { s.setPlaybackState(snapshot) })
		}),
		events.Subscribe(bus, events.PlaybackPeaks, func(peaks model.PeakLevels) {
			s.dispatch(func() { s.Peaks.Set(peaks) })
		}),
		events.Subscribe(bus, events.PlaybackError, func(ev model.PlaybackErrorEvent) {
			if ev.Error != nil {
				s.ReportError("Playback error", ev.Error)
			}
		}),
		events.Subscribe(bus, events.TrackTransitioned, func(ev model.TrackTransitionedEvent) {
			s.dispatch(func() { s.setCurrentSong(ev.ToSongID) })
		}),
		events.Subscribe(bus, events.QueueUpdated, func(ev events.QueueUpdatedEvent) {
			s.dispatch(func() {
				s.Queue.Set(append([]model.QueueItem(nil), ev.Queue...))
				s.QueueHistory.Set(append([]string(nil), ev.History...))
			})
		}),
		events.Subscribe(bus, events.LibraryUpdated, func(events.LibraryUpdatedEvent) {
			s.RefreshLibrary()
		}),
		events.Subscribe(bus, events.LyricsUpdated, func(ev events.LyricsUpdatedEvent) {
			s.dispatch(func() {
				currentSongID := ""
				if songID := s.Playback.Peek().SongID; songID != nil {
					currentSongID = *songID
				}
				if ev.SongID != "" && currentSongID != "" && ev.SongID != currentSongID {
					return
				}
				s.Lyrics.Set(ev.Lyrics)
				if ev.Lyrics != nil {
					s.LyricsOffsetMs.Set(ev.Lyrics.OffsetMS)
				}
			})
		}),
		events.Subscribe(bus, events.SeparationProgress, func(progress model.SeparationProgress) {
			s.dispatch(func() {
				status := s.SeparationProgress.Peek()[progress.SongID]
				status.SongID = progress.SongID
				status.State = model.SeparationRunning
				status.Percent = progress.Percent
				s.mergeSeparationStatus(status)
			})
		}),
		events.Subscribe(bus, events.SeparationComplete, func(status model.SeparationStatus) {
			s.dispatch(func() { s.mergeSeparationStatus(status) })
		}),
		events.Subscribe(bus, events.SeparationError, func(status model.SeparationStatus) {
			s.dispatch(func() { s.mergeSeparationStatus(status) })
		}),
		events.Subscribe(bus, events.SeparationCancelled, func(status model.SeparationStatus) {
			s.dispatch(func() { s.mergeSeparationStatus(status) })
		}),
		events.Subscribe(bus, events.BatchSeparationProgress, func(status model.BatchSeparationStatus) {
			s.dispatch(func() { s.BatchSeparation.Set(status) })
		}),
		events.Subscribe(bus, events.BatchSeparationComplete, func(status model.BatchSeparationStatus) {
			s.dispatch(func() { s.BatchSeparation.Set(status) })
		}),
		events.Subscribe(bus, events.BatchSeparationCancelled, func(status model.BatchSeparationStatus) {
			s.dispatch(func() { s.BatchSeparation.Set(status) })
		}),
		events.Subscribe(bus, events.ModelBootstrapProgress, func(status model.ModelBootstrapStatus) {
			s.dispatch(func() { s.ModelBootstrap.Set(status) })
		}),
		events.Subscribe(bus, events.ModelBootstrapReady, func(status model.ModelBootstrapStatus) {
			s.dispatch(func() { s.ModelBootstrap.Set(status) })
		}),
		events.Subscribe(bus, events.ModelBootstrapError, func(status model.ModelBootstrapStatus) {
			s.dispatch(func() { s.ModelBootstrap.Set(status) })
		}),
		events.Subscribe(bus, events.RuntimeBootstrapProgress, func(status model.RuntimeStatus) {
			s.dispatch(func() { s.RuntimeStatus.Set(status) })
		}),
		events.Subscribe(bus, events.RuntimeBootstrapReady, func(status model.RuntimeStatus) {
			s.dispatch(func() { s.RuntimeStatus.Set(status) })
		}),
		events.Subscribe(bus, events.RuntimeBootstrapError, func(status model.RuntimeStatus) {
			s.dispatch(func() { s.RuntimeStatus.Set(status) })
		}),
		events.Subscribe(bus, events.StreamingSignIn, func(session model.StreamingSession) {
			s.dispatch(func() {
				sessions := make(map[string]model.StreamingSession, len(s.StreamingSessions.Peek())+1)
				for id, item := range s.StreamingSessions.Peek() {
					sessions[id] = item
				}
				sessions[session.SourceID] = session
				s.StreamingSessions.Set(sessions)
				if session.SignedIn || session.Expired {
					if challenge := s.ActiveSignInChallenge.Peek(); challenge != nil && challenge.SourceID == session.SourceID {
						s.ActiveSignInChallenge.Set(nil)
					}
				}
			})
		}),
		events.Subscribe(bus, events.StreamingImportProgress, func(ev model.StreamingImportEvent) {
			s.dispatch(func() {
				state := StreamingImportState{Active: true}
				if current := s.StreamingImport.Peek(); current != nil {
					state = *current
					state.Active = true
				}
				state.SourceID = ev.SourceID
				state.JobID = ev.JobID
				state.Completed = ev.Completed
				state.Total = ev.Total
				track := ev
				state.LastTrack = &track
				s.StreamingImport.Set(&state)
			})
		}),
		events.Subscribe(bus, events.StreamingImportComplete, func(result model.StreamingImportProgress) {
			s.dispatch(func() {
				state := StreamingImportState{}
				if current := s.StreamingImport.Peek(); current != nil {
					state = *current
				}
				state.Active = result.Status == model.StreamingImportAwaitingDecision
				state.SourceID = result.SourceID
				copy := result
				state.Result = &copy
				s.StreamingImport.Set(&state)
			})
		}),
		events.Subscribe(bus, events.SourceRegistryLink, func(ev events.SourceRegistryLinkEvent) {
			s.dispatch(func() { s.PendingRegistryURL.Set(ev.DeepLinkURL) })
		}),
		events.Subscribe(bus, events.RemoteUploadProgress, func(status model.RemoteSyncStatus) {
			s.dispatch(func() { s.mergeRemoteUpload(status) })
		}),
		events.Subscribe(bus, events.RemoteUploadComplete, func(status model.RemoteSyncStatus) {
			s.dispatch(func() { s.mergeRemoteUpload(status) })
		}),
		events.Subscribe(bus, events.RemoteUploadError, func(status model.RemoteSyncStatus) {
			s.dispatch(func() { s.mergeRemoteUpload(status) })
		}),
		events.Subscribe(bus, events.RemoteSyncStatusChanged, func(diagnostics model.RemoteDiagnostics) {
			s.dispatch(func() {
				s.RemoteDiagnostics.Set(diagnostics)
				if diagnostics.Conflict != nil {
					s.upsertRemoteConflict(*diagnostics.Conflict)
				}
			})
		}),
		events.Subscribe(bus, events.RemoteConflict, func(conflict model.RemoteConflict) {
			s.dispatch(func() { s.upsertRemoteConflict(conflict) })
		}),
		events.Subscribe(bus, events.UpdateAvailable, func(update events.UpdateAvailableEvent) {
			s.dispatch(func() {
				copy := update
				s.UpdateAvailable.Set(&copy)
			})
		}),
		events.Subscribe(bus, events.AirPlayOutputState, func(state model.AirPlayState) {
			s.dispatch(func() { s.AirPlayState.Set(state) })
		}),
	}
	s.unsubscribe = unsubscribe
	s.subscribed = true
	s.subMu.Unlock()

	go func() {
		<-ctx.Done()
		s.subMu.Lock()
		unsubscribe := s.unsubscribe
		s.unsubscribe = nil
		s.subscribed = false
		s.subMu.Unlock()
		for _, off := range unsubscribe {
			off()
		}
	}()
}
