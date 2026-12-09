package uistate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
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
	Loading, Ready bool
	Registry       model.LibraryRegistrySnapshot
	Error          *model.CommandError
}

type StreamingImportState struct {
	SourceID, JobID  string
	Active           bool
	Completed, Total uint32
	LastTrack        *model.StreamingImportEvent
	Result           *model.StreamingImportProgress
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
	Title, Message, ConfirmLabel, CancelLabel string
	Danger                                    bool
	OnConfirm                                 func()
}

type InputDialog struct {
	Title, Message, Value, Placeholder, SubmitLabel string
	OnSubmit                                        func(string)
}

type SongEditDialog struct{ Song model.Song }
type SongPropertiesDialog struct{ SongID string }
type LyricsEditDialog struct{ SongID, Text string }

type SingerPickerDialog struct {
	QueueEntryID string
	Singer       *string
}
type PlayableMatchDialog struct {
	SongID string
	Match  *model.PlayableMatch
}
type LibraryDecisionDialog struct{ Conflict model.ImportConflictPrompt }
type CdgImportChoiceDialog struct{ AudioPaths, CdgPaths []string }

type RemoteWizardDialog struct {
	Provider                                  model.RemoteProvider
	DisplayName, ServerURL, RemoteRootLocator string
	RemotePathDisplay, ReauthorizeLibraryID   string
}

type IntegrityReportDialog struct{ Report *model.IntegrityReport }

type SourceActionDialog struct {
	SourceID, Action, Title, Message, ConfirmLabel string
	Danger                                         bool
}

type SourceMarketDialog struct{ Entry *model.SourceMarketEntry }
type YoutubeLinkDialog struct{ URL string }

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
	Kind           BannerKind
	Title, Message string
	Progress       float64
	Indeterminate  bool
	ActionLabel    string
	OnAction       func()
}

type AppStore struct {
	Services *contracts.RuntimeServices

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
	IsFullscreen                              *ui.Signal[bool]

	Songs           *ui.Signal[[]model.Song]
	SelectedSongIDs *ui.Signal[[]string]
	Playlists       *ui.Signal[[]model.Playlist]
	CurrentSong     *ui.Signal[*model.Song]
	LibraryStatus   *ui.Signal[LibraryStatus]
	IntegrityReport *ui.Signal[*model.IntegrityReport]

	Playback           *ui.Signal[model.PlaybackSnapshot]
	PlaybackPositionMS *ui.Signal[uint64]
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

	Lyrics                                        *ui.Signal[*model.LyricsDocument]
	LyricsLoading, LyricsRomanization, LyricsBlur *ui.Signal[bool]
	LyricsFontSize                                *ui.Signal[float32]
	LyricsOffsetMs                                *ui.Signal[int64]
	LyricsAlign                                   *ui.Signal[config.LyricsAlignment]
	PlainTextPage                                 *ui.Signal[model.PlainTextPageState]

	SeparationProgress *ui.Signal[map[string]model.SeparationStatus]
	BatchSeparation    *ui.Signal[model.BatchSeparationStatus]
	ModelBootstrap     *ui.Signal[model.ModelBootstrapStatus]
	RuntimeStatus      *ui.Signal[model.RuntimeStatus]
	UpdateAvailable    *ui.Signal[*events.UpdateAvailableEvent]

	StreamingSources                     *ui.Signal[[]model.StreamingSource]
	StreamingSessions                    *ui.Signal[map[string]model.StreamingSession]
	StreamingTracks                      *ui.Signal[[]model.StreamingTrack]
	StreamingPlaylists                   *ui.Signal[[]model.StreamingPlaylist]
	StreamingImport                      *ui.Signal[*StreamingImportState]
	ActiveSignInChallenge                *ui.Signal[*model.SignInChallenge]
	ActiveYoutubeURL, PendingRegistryURL *ui.Signal[string]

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

	lyricsMu       sync.Mutex
	lyricsCancel   context.CancelFunc
	lyricsSequence uint64

	cdgMu                                   sync.Mutex
	cdgRunning, cdgPending, cdgFrameVisible bool
	cdgPendingKey, cdgCurrentKey            playbackMediaKey
	cdgPublishedSongID                      string
	cdgPublishedFrame                       uint64
	cdgReady, cdgUnsupported                map[cdgMediaKey]bool
}

type playbackMediaKey struct {
	songID                 string
	generation, positionMS uint64
	state                  model.PlaybackState
}

type cdgMediaKey struct {
	songID     string
	generation uint64
}

func stateSignal[T comparable](v T) *ui.Signal[T] { return ui.NewSignal(v) }
func dataSignal[T any](v T) *ui.Signal[T]         { return ui.NewSignalFunc(v, nil) }

func ptr[T any](v T) *T { return &v }

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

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
	audioOutputDevice := stringValue(cfg.OutputDeviceID)
	isFullscreen := cfg.WindowState != nil && cfg.WindowState.FullScreen
	eq := model.DefaultEqSettings()
	eq.Enabled = cfg.EffectiveEqEnabled()
	for i, gain := range cfg.EffectiveEqGainsDB() {
		eq.Bands[i].GainDB = gain
	}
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

		ActiveView: stateSignal(ViewLibrary), ActiveStreamingSourceID: stateSignal(""),
		ActivePlaylistID: stateSignal(""), SidebarOpen: stateSignal(true),
		SidebarWidth: stateSignal(SidebarDefaultWidth), QueueOpen: stateSignal(false),
		SettingsOpen: stateSignal(false), SettingsTab: stateSignal(SettingsTabLibrary),
		AudienceOpen: stateSignal(false), ActiveMonitorID: stateSignal(""),
		SearchQuery: stateSignal(""), SortMode: stateSignal(cfg.EffectiveLibrarySortMode()),
		DarkMode: stateSignal(dark), ThemePreference: stateSignal(themePreference),
		CoverArtBackdrop: stateSignal(cfg.EffectiveCoverArtBackdrop()), HideBatchSeparate: stateSignal(cfg.EffectiveHideBatchSeparate()),
		HideUpgradeAll: stateSignal(cfg.EffectiveHideUpgradeAll()), AudioOutputDevice: stateSignal(audioOutputDevice),
		IsFullscreen: stateSignal(isFullscreen), Locale: stateSignal(locale),

		Songs: dataSignal[[]model.Song](nil), SelectedSongIDs: dataSignal[[]string](nil),
		Playlists: dataSignal[[]model.Playlist](nil), CurrentSong: dataSignal[*model.Song](nil),
		LibraryStatus: dataSignal(LibraryStatus{}), IntegrityReport: dataSignal[*model.IntegrityReport](nil),

		Playback:           dataSignal(model.PlaybackSnapshot{State: model.PlaybackIdle, StemVolumes: model.DefaultStemLevels(), TempoRate: 1}),
		PlaybackPositionMS: stateSignal(uint64(0)), Peaks: dataSignal(model.PeakLevels{}),
		StemLevels: stateSignal(model.DefaultStemLevels()), PitchSemitones: stateSignal(int8(0)),
		TempoRatio: stateSignal(float32(1)), EqSettings: stateSignal(eq),
		CrossfadeSettings: stateSignal(model.CrossfadeSettings{Enabled: cfg.EffectiveCrossfadeEnabled(), DurationMS: cfg.EffectiveCrossfadeDurationMS()}),
		Queue:             dataSignal[[]model.QueueItem](nil), QueueHistory: dataSignal[[]string](nil),
		Rotation: dataSignal(model.RotationState{Mode: model.RotationRoundRobin}), Waveform: dataSignal[*model.WaveformData](nil),
		CdgFrame: dataSignal[*model.CdgFrame](nil), Monitors: dataSignal[[]model.MonitorInfo](nil),
		AirPlayState: stateSignal(model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}),

		Lyrics: dataSignal[*model.LyricsDocument](nil), LyricsLoading: stateSignal(false),
		LyricsFontSize: stateSignal(float32(32 + 4*cfg.EffectiveLyricsFontStep())),
		LyricsOffsetMs: stateSignal(int64(0)), LyricsAlign: stateSignal(lyricsAlignment),
		LyricsRomanization: stateSignal(cfg.EffectiveLyricsRomanizationEnabled()),
		LyricsBlur:         stateSignal(cfg.EffectiveLyricsBlurInactive()),
		PlainTextPage:      dataSignal(model.PlainTextPageState{ActiveLineIndex: -1}),

		SeparationProgress: dataSignal(map[string]model.SeparationStatus{}), BatchSeparation: dataSignal(model.BatchSeparationStatus{}),
		ModelBootstrap: dataSignal(model.ModelBootstrapStatus{State: model.ModelBootstrapPending}),
		RuntimeStatus:  dataSignal(model.RuntimeStatus{State: model.RuntimeMissing}), UpdateAvailable: dataSignal[*events.UpdateAvailableEvent](nil),

		StreamingSources: dataSignal[[]model.StreamingSource](nil), StreamingSessions: dataSignal(map[string]model.StreamingSession{}),
		StreamingTracks: dataSignal[[]model.StreamingTrack](nil), StreamingPlaylists: dataSignal[[]model.StreamingPlaylist](nil),
		StreamingImport: dataSignal[*StreamingImportState](nil), ActiveSignInChallenge: dataSignal[*model.SignInChallenge](nil),
		ActiveYoutubeURL: stateSignal(""), PendingRegistryURL: stateSignal(""),

		RemoteLibraries: dataSignal[[]model.RegisteredLibrary](nil), RemoteSyncStatus: dataSignal(map[string]model.RemoteSyncStatus{}),
		RemoteConflicts: dataSignal[[]model.RemoteConflict](nil), RemoteCacheStats: stateSignal(model.RemoteCacheStats{}),
		RemoteDiagnostics: dataSignal(model.RemoteDiagnostics{}),

		ActiveDialog: dataSignal(ActiveDialogState{}), Banner: dataSignal[*BannerState](nil),
		Toasts: dataSignal[[]ToastNotification](nil), post: post,
	}
	ui.Watch(func() string { return stringValue(s.Playback.Get().SongID) }, s.handlePlaybackSongChange)
	ui.Watch(func() uint64 { return s.Playback.Get().PositionMS }, func(positionMS, _ uint64) {
		s.PlaybackPositionMS.Set(positionMS)
	})
	ui.Watch(func() playbackMediaKey {
		playback := s.Playback.Get()
		return playbackMediaKeyFor(playback, playback.PositionMS)
	}, s.handlePlaybackMediaKey)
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
		hydrateErr := firstError(registryErr, songsErr, playlistsErr, rotationErr)
		if hydrateErr != nil {
			s.LibraryStatus.Set(LibraryStatus{Error: commandError(hydrateErr)})
		} else {
			s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
		}
	}
	if host := s.Services.SourceHost; host != nil {
		ctx := context.Background()
		if sources, err := host.ListSources(ctx); err == nil {
			s.StreamingSources.Set(sources)
			s.StreamingSessions.Set(streamingSessions(ctx, host, sources))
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

func (s *AppStore) CloseDialog() { s.dispatch(func() { s.ActiveDialog.Set(ActiveDialogState{}) }) }

func (s *AppStore) ShowBanner(banner *BannerState) { s.dispatch(func() { s.Banner.Set(banner) }) }

func (s *AppStore) updateToasts(update func([]ToastNotification) []ToastNotification) {
	s.dispatch(func() { s.Toasts.Set(update(append([]ToastNotification(nil), s.Toasts.Peek()...))) })
}

func (s *AppStore) Notify(kind ToastKind, title, message string) string {
	id := fmt.Sprintf("toast-%d", s.toastSeq.Add(1))
	entry := ToastNotification{ID: id, Kind: kind, Title: title, Message: message, CreatedAt: time.Now()}
	if kind == ToastProgress {
		entry.Indeterminate = true
	}
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		items = append(items, entry)
		if len(items) > 5 {
			items = items[len(items)-5:]
		}
		return items
	})
	return id
}

func (s *AppStore) UpdateToast(id string, progress float64, message string) {
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		for i := range items {
			if items[i].ID == id {
				items[i].Progress = progress
				items[i].Indeterminate = false
				if message != "" {
					items[i].Message = message
				}
			}
		}
		return items
	})
}

func (s *AppStore) DismissToast(id string) {
	s.updateToasts(func(items []ToastNotification) []ToastNotification {
		if items == nil {
			items = []ToastNotification{}
		}
		return slices.DeleteFunc(items, func(item ToastNotification) bool { return item.ID == id })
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

func (s *AppStore) runWhen(ready bool, action string, fn func(context.Context) error) {
	if ready {
		s.Run(action, fn)
	}
}

func fetchValue[T any](s *AppStore, action string, fn func(context.Context) (T, error), apply func(T)) {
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

func fetchWhen[T any](s *AppStore, ready bool, action string, fn func(context.Context) (T, error), apply func(T)) {
	if ready {
		fetchValue(s, action, fn, apply)
	}
}

func (s *AppStore) RunValue(action string, fn func(context.Context) (any, error), apply func(any)) {
	fetchValue(s, action, fn, apply)
}

func (s *AppStore) playbackAction(action string, call func(context.Context) (model.PlaybackSnapshot, error), after func()) {
	fetchWhen(s, s.Services != nil && s.Services.Audio != nil, action, call, func(snapshot model.PlaybackSnapshot) {
		s.setPlaybackState(snapshot)
		if after != nil {
			after()
		}
	})
}

func (s *AppStore) queueAction(action string, call func(context.Context) ([]model.QueueItem, error)) {
	fetchWhen(s, s.Services != nil && s.Services.Audio != nil, action, call, func(items []model.QueueItem) { setSlice(s.Queue, items) })
}

type eventBinding struct {
	topics []string
	handle func(any)
}

func bindEvent[T any](store *AppStore, handler func(T), topics ...events.Topic[T]) eventBinding {
	names := make([]string, len(topics))
	for i, topic := range topics {
		names[i] = topic.Name()
	}
	return eventBinding{names, func(v any) { store.dispatch(func() { handler(v.(T)) }) }}
}

func bindRawEvent[T any](topic events.Topic[T], handler func(T)) eventBinding {
	return eventBinding{[]string{topic.Name()}, func(v any) { handler(v.(T)) }}
}

func (binding eventBinding) subscribe(bus *events.Bus) []func() {
	unsubscribe := make([]func(), 0, len(binding.topics))
	for _, name := range binding.topics {
		unsubscribe = append(unsubscribe, events.Subscribe(bus, events.NewTopic[any](name), binding.handle))
	}
	return unsubscribe
}

func signalSetter[T any](signal *ui.Signal[T]) func(T)  { return func(v T) { signal.Set(v) } }
func setSlice[T any](signal *ui.Signal[[]T], items []T) { signal.Set(slices.Clone(items)) }

func setMapValue[K comparable, V any](signal *ui.Signal[map[K]V], key K, value V) {
	items := maps.Clone(signal.Peek())
	items[key] = value
	signal.Set(items)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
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
		if err == nil {
			s.dispatch(func() {
				setSlice(s.Songs, songs)
				setSlice(s.Playlists, playlists)
				s.Rotation.Set(rotation)
				s.RemoteLibraries.Set(remoteLibraries(registry.Libraries))
				s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
				if songID := s.Playback.Peek().SongID; songID != nil {
					s.setCurrentSong(*songID)
				}
			})
			return nil
		}
		commandErr := commandError(err)
		s.dispatch(func() {
			status := s.LibraryStatus.Peek()
			status.Loading = false
			status.Error = commandErr
			s.LibraryStatus.Set(status)
		})
		return err
	})
}

func streamingSessions(ctx context.Context, host contracts.SourceHostService, sources []model.StreamingSource) map[string]model.StreamingSession {
	sessions := make(map[string]model.StreamingSession, len(sources))
	for _, source := range sources {
		if session, err := host.Session(ctx, source.SourceID); err == nil {
			sessions[source.SourceID] = session
		}
	}
	return sessions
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
	var peaks model.PeakLevels
	var peaksErr error
	fetchWhen(s, s.Services != nil && s.Services.Audio != nil, "Refresh playback", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		snapshot, err := s.Services.Audio.Snapshot(ctx)
		if err == nil {
			peaks, peaksErr = s.Services.Audio.PeakLevels(ctx)
		}
		return snapshot, err
	}, func(snapshot model.PlaybackSnapshot) {
		s.setPlaybackState(snapshot)
		if peaksErr == nil {
			s.Peaks.Set(peaks)
		}
	})
}

func (s *AppStore) RefreshStreaming() {
	var sessions map[string]model.StreamingSession
	fetchWhen(s, s.Services != nil && s.Services.SourceHost != nil, "Refresh streaming sources", func(ctx context.Context) ([]model.StreamingSource, error) {
		sources, err := s.Services.SourceHost.ListSources(ctx)
		if err == nil {
			sessions = streamingSessions(ctx, s.Services.SourceHost, sources)
		}
		return sources, err
	}, func(sources []model.StreamingSource) {
		setSlice(s.StreamingSources, sources)
		s.StreamingSessions.Set(sessions)
	})
}

func (s *AppStore) BeginStreamingSignIn(sourceID string) {
	fetchWhen(s, s.Services != nil && s.Services.SourceHost != nil, "Begin sign-in", func(ctx context.Context) (model.SignInChallenge, error) {
		return s.Services.SourceHost.BeginSignIn(ctx, sourceID)
	}, func(challenge model.SignInChallenge) { s.ActiveSignInChallenge.Set(ptr(challenge)) })
}

func (s *AppStore) RefreshRemote() {
	var stats model.RemoteCacheStats
	var statsErr error
	fetchWhen(s, s.Services != nil && s.Services.Remote != nil, "Refresh remote sync", func(ctx context.Context) (model.RemoteDiagnostics, error) {
		diagnostics, err := s.Services.Remote.Diagnostics(ctx)
		if err == nil {
			stats, statsErr = s.Services.Remote.CacheStats(ctx)
		}
		return diagnostics, err
	}, func(diagnostics model.RemoteDiagnostics) {
		s.RemoteDiagnostics.Set(diagnostics)
		if diagnostics.Conflict != nil {
			s.upsertRemoteConflict(*diagnostics.Conflict)
		}
		if statsErr == nil {
			s.RemoteCacheStats.Set(stats)
		}
	})
}

func (s *AppStore) RefreshMonitors() {
	var state model.AirPlayState
	var stateErr error
	fetchWhen(s, s.Services != nil && s.Services.AirPlay != nil, "Refresh monitors", func(ctx context.Context) ([]model.MonitorInfo, error) {
		monitors, err := s.Services.AirPlay.ListMonitors(ctx)
		if err == nil {
			state, stateErr = s.Services.AirPlay.OutputState(ctx)
		}
		return monitors, err
	}, func(monitors []model.MonitorInfo) {
		setSlice(s.Monitors, monitors)
		if stateErr == nil {
			s.AirPlayState.Set(state)
		}
	})
}

func (s *AppStore) PlaySong(songID string) {
	s.playbackAction("Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return s.Services.Audio.Load(ctx, songID, 0, true)
	}, func() { s.setCurrentSong(songID) })
}

func (s *AppStore) TogglePlayback() {
	playing := s.Playback.Peek().IsPlaying
	s.playbackAction("Toggle playback", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		if playing {
			return s.Services.Audio.Pause(ctx)
		}
		return s.Services.Audio.Play(ctx)
	}, nil)
}

func (s *AppStore) Seek(positionMS uint64) {
	s.playbackAction("Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return s.Services.Audio.Seek(ctx, positionMS)
	}, nil)
}

func (s *AppStore) SetVolume(volume float32) {
	s.playbackAction("Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		return s.Services.Audio.SetVolume(ctx, volume)
	}, nil)
}

func (s *AppStore) EnqueueSongs(songIDs []string, singer string) {
	s.queueAction("Enqueue songs", func(ctx context.Context) ([]model.QueueItem, error) {
		return s.Services.Audio.Enqueue(ctx, songIDs, singer)
	})
}

func (s *AppStore) PlayNextSongs(songIDs []string, singer string) {
	s.queueAction("Play songs next", func(ctx context.Context) ([]model.QueueItem, error) {
		return s.Services.Audio.PlayNext(ctx, songIDs, singer)
	})
}

func (s *AppStore) SetQueueOrder(entryIDs []string) {
	s.runWhen(s.Services != nil && s.Services.Audio != nil, "Reorder queue", func(ctx context.Context) error {
		if err := s.Services.Audio.SetQueueOrder(ctx, entryIDs); err != nil {
			return err
		}
		s.dispatch(func() {
			rank := make(map[string]int, len(entryIDs))
			for index, id := range entryIDs {
				rank[id] = index
			}
			items := slices.Clone(s.Queue.Peek())
			if len(items) != len(entryIDs) {
				return
			}
			if slices.ContainsFunc(items, func(item model.QueueItem) bool {
				_, ok := rank[item.ID]
				return !ok
			}) {
				return
			}
			sort.SliceStable(items, func(i, j int) bool { return rank[items[i].ID] < rank[items[j].ID] })
			s.Queue.Set(items)
		})
		return nil
	})
}

type audioPreviousTrack interface {
	Prev(context.Context) error
}

type audioNextTrack interface {
	Next(context.Context) error
}

func (s *AppStore) CanChangeTrack(previous bool) bool {
	if s.Services == nil || s.Services.Audio == nil {
		return false
	}
	if previous {
		_, ok := s.Services.Audio.(audioPreviousTrack)
		return ok
	}
	_, ok := s.Services.Audio.(audioNextTrack)
	return ok
}

func (s *AppStore) ChangeTrack(previous bool) {
	action := "Next track"
	if previous {
		action = "Previous track"
	}
	fetchWhen(s, s.Services != nil && s.Services.Audio != nil, action, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		audio := s.Services.Audio
		var change func(context.Context) error
		if previous {
			if service, ok := audio.(audioPreviousTrack); ok {
				change = service.Prev
			}
		} else if service, ok := audio.(audioNextTrack); ok {
			change = service.Next
		}
		if change == nil {
			return model.PlaybackSnapshot{}, fmt.Errorf("%s is unavailable", strings.ToLower(action))
		}
		if err := change(ctx); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return audio.Snapshot(ctx)
	}, s.setPlaybackState)
}

func (s *AppStore) PlayStreamingPreview(preview model.StreamingPreview) {
	s.runWhen(s.Services != nil && s.Services.Audio != nil, "Play streaming preview", func(ctx context.Context) error { return s.Services.Audio.PlayStream(ctx, preview) })
}

func (s *AppStore) DeleteRuntime() {
	s.runWhen(s.Services != nil && s.Services.Separator != nil, "Delete separation runtime", func(ctx context.Context) error {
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
	s.runWhen(s.Services != nil && s.Services.Catalog != nil, "Remember playable match", func(ctx context.Context) error {
		return s.Services.Catalog.RememberPlayableMatch(ctx, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID)
	})
}

func (s *AppStore) PinSong(songHash string) {
	s.runWhen(s.Services != nil && s.Services.Remote != nil, "Pin song", func(ctx context.Context) error { return s.Services.Remote.PinSong(ctx, songHash) })
}

func (s *AppStore) UnpinSong(songHash string) {
	s.runWhen(s.Services != nil && s.Services.Remote != nil, "Unpin song", func(ctx context.Context) error { return s.Services.Remote.UnpinSong(ctx, songHash) })
}

func (s *AppStore) SetRemoteCacheLimit(bytes uint64) {
	s.runWhen(s.Services != nil && s.Services.Remote != nil, "Set remote cache limit", func(ctx context.Context) error {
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

func (s *AppStore) LoadLyrics(songID string) { s.startLyricsLoad(songID) }

func (s *AppStore) cancelLyricsLoad() {
	s.lyricsMu.Lock()
	s.lyricsSequence++
	if s.lyricsCancel != nil {
		s.lyricsCancel()
		s.lyricsCancel = nil
	}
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
	s.lyricsMu.Unlock()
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
	media := cdgMediaKey{songID: key.songID, generation: key.generation}
	unsupported := s.cdgUnsupported[media]
	s.cdgMu.Unlock()
	if key.songID == "" || key.state == model.PlaybackIdle || s.Services == nil || s.Services.CDG == nil || unsupported || s.songKnownWithoutCDG(key.songID) {
		if previousKey != (playbackMediaKey{}) || s.CdgFrame.Peek() != nil {
			s.clearCdgFrame()
		}
		return
	}
	s.requestCdgPump(key)
}

func (s *AppStore) songKnownWithoutCDG(songID string) bool {
	if songID == "" {
		return false
	}
	if song := s.CurrentSong.Peek(); song != nil && song.Hash == songID {
		return song.CdgPath == nil && !song.IsMediaGZip()
	}
	return slices.ContainsFunc(s.Songs.Peek(), func(song model.Song) bool {
		return song.Hash == songID && song.CdgPath == nil && !song.IsMediaGZip()
	})
}

func (s *AppStore) clearCdgFrame() {
	s.cdgMu.Lock()
	s.cdgPending = false
	s.cdgPublishedSongID, s.cdgPublishedFrame, s.cdgFrameVisible = "", 0, false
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
	s.cdgPendingKey, s.cdgPending = key, true
	if s.cdgRunning {
		s.cdgMu.Unlock()
		return
	}
	s.cdgRunning = true
	s.cdgMu.Unlock()
	go s.cdgPumpLoop(service)
}

func (s *AppStore) markCdgMediaLocked(key cdgMediaKey, ready bool) {
	target, other := &s.cdgUnsupported, &s.cdgReady
	if ready {
		target, other = other, target
	}
	if *target == nil {
		*target = make(map[cdgMediaKey]bool)
	}
	(*target)[key] = true
	delete(*other, key)
}

func (s *AppStore) probeCdgStatus(service contracts.CdgService, key cdgMediaKey) bool {
	s.cdgMu.Lock()
	ready := s.cdgReady[key]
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
		case model.CdgReady:
			s.markCdgMediaLocked(key, true)
			return true
		case model.CdgNone, model.CdgError:
			s.markCdgMediaLocked(key, false)
			return false
		}
	}
	// Loading and ambiguous fake/legacy services still get one frame probe.
	return true
}

func (s *AppStore) cdgPumpLoop(service contracts.CdgService) {
	for {
		s.cdgMu.Lock()
		key := s.cdgPendingKey
		s.cdgPending = false
		s.cdgMu.Unlock()

		media := cdgMediaKey{songID: key.songID, generation: key.generation}
		var frame model.CdgFrame
		var err error
		if s.probeCdgStatus(service, media) {
			frame, err = service.Frame(context.Background())
		} else {
			err = errors.New("cdg unavailable")
		}

		s.cdgMu.Lock()
		current := s.cdgCurrentKey
		sameMedia := current.songID == key.songID && current.generation == key.generation && current.state != model.PlaybackIdle
		if err == nil && sameMedia && frame.TransportGeneration == key.generation {
			switch {
			case frame.FrameVersion > 0 && len(frame.RGBA) > 0:
				s.markCdgMediaLocked(media, true)
				if frame.FrameVersion != s.cdgPublishedFrame || key.songID != s.cdgPublishedSongID {
					s.cdgPublishedFrame, s.cdgPublishedSongID, s.cdgFrameVisible = frame.FrameVersion, key.songID, true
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

func (s *AppStore) setPlaybackState(snapshot model.PlaybackSnapshot) {
	s.Playback.Set(snapshot)
	s.PlaybackPositionMS.Set(snapshot.PositionMS)
	s.StemLevels.Set(snapshot.StemVolumes)
	s.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		s.TempoRatio.Set(snapshot.TempoRate)
	}
}

func (s *AppStore) setCurrentSong(songID string) {
	for _, song := range s.Songs.Peek() {
		if song.Hash == songID {
			s.CurrentSong.Set(ptr(song))
			return
		}
	}
}

func (s *AppStore) mergeSeparationStatus(status model.SeparationStatus) {
	setMapValue(s.SeparationProgress, status.SongID, status)
}

func (s *AppStore) upsertRemoteConflict(conflict model.RemoteConflict) {
	items := slices.Clone(s.RemoteConflicts.Peek())
	index := slices.IndexFunc(items, func(item model.RemoteConflict) bool { return item.OperationID == conflict.OperationID })
	if index >= 0 {
		items[index] = conflict
	} else {
		items = append(items, conflict)
	}
	s.RemoteConflicts.Set(items)
}

func (s *AppStore) mergeRemoteUpload(status model.RemoteSyncStatus) {
	setMapValue(s.RemoteSyncStatus, status.SongID, status)
}

func sameOptionalValue[T comparable](a, b *T) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func samePlaybackStructure(a, b model.PlaybackSnapshot) bool {
	return a.TransportGeneration == b.TransportGeneration && a.IsPlaying == b.IsPlaying &&
		a.State == b.State && a.HasStems == b.HasStems && a.Volume == b.Volume &&
		a.PitchSemitones == b.PitchSemitones && a.TempoRate == b.TempoRate &&
		sameOptionalValue(a.SongID, b.SongID) && sameOptionalValue(a.DurationMS, b.DurationMS)
}

func playbackMediaKeyFor(snapshot model.PlaybackSnapshot, positionMS uint64) playbackMediaKey {
	return playbackMediaKey{songID: stringValue(snapshot.SongID), generation: snapshot.TransportGeneration, positionMS: positionMS, state: snapshot.State}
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
	bindings := []eventBinding{
		bindEvent(s, func(ev model.PlaybackPositionEvent) {
			if !samePlaybackStructure(s.Playback.Peek(), ev.Snapshot) {
				s.setPlaybackState(ev.Snapshot)
			}
			s.PlaybackPositionMS.Set(ev.MS)
			s.handlePlaybackMediaKey(playbackMediaKeyFor(ev.Snapshot, ev.MS), playbackMediaKey{})
		}, events.PlaybackPosition),
		bindEvent(s, s.setPlaybackState, events.PlaybackStateChanged),
		bindEvent(s, signalSetter(s.Peaks), events.PlaybackPeaks),
		bindRawEvent(events.PlaybackError, func(ev model.PlaybackErrorEvent) {
			if ev.Error != nil {
				s.ReportError("Playback error", ev.Error)
			}
		}),
		bindEvent(s, func(ev model.TrackTransitionedEvent) { s.setCurrentSong(ev.ToSongID) }, events.TrackTransitioned),
		bindEvent(s, func(ev events.QueueUpdatedEvent) {
			setSlice(s.Queue, ev.Queue)
			setSlice(s.QueueHistory, ev.History)
		}, events.QueueUpdated),
		bindRawEvent(events.LibraryUpdated, func(events.LibraryUpdatedEvent) { s.RefreshLibrary() }),
		bindEvent(s, func(ev events.LyricsUpdatedEvent) {
			currentSongID := stringValue(s.Playback.Peek().SongID)
			if ev.SongID != "" && currentSongID != "" && ev.SongID != currentSongID {
				return
			}
			s.Lyrics.Set(ev.Lyrics)
			if ev.Lyrics != nil {
				s.LyricsOffsetMs.Set(ev.Lyrics.OffsetMS)
			}
		}, events.LyricsUpdated),
		bindEvent(s, func(progress model.SeparationProgress) {
			status := s.SeparationProgress.Peek()[progress.SongID]
			status.SongID = progress.SongID
			status.State = model.SeparationRunning
			status.Percent = progress.Percent
			s.mergeSeparationStatus(status)
		}, events.SeparationProgress),
		bindEvent(s, s.mergeSeparationStatus, events.SeparationComplete, events.SeparationError, events.SeparationCancelled),
		bindEvent(s, signalSetter(s.BatchSeparation), events.BatchSeparationProgress, events.BatchSeparationComplete, events.BatchSeparationCancelled),
		bindEvent(s, signalSetter(s.ModelBootstrap), events.ModelBootstrapProgress, events.ModelBootstrapReady, events.ModelBootstrapError),
		bindEvent(s, signalSetter(s.RuntimeStatus), events.RuntimeBootstrapProgress, events.RuntimeBootstrapReady, events.RuntimeBootstrapError),
		bindEvent(s, func(session model.StreamingSession) {
			setMapValue(s.StreamingSessions, session.SourceID, session)
			if session.SignedIn || session.Expired {
				if challenge := s.ActiveSignInChallenge.Peek(); challenge != nil && challenge.SourceID == session.SourceID {
					s.ActiveSignInChallenge.Set(nil)
				}
			}
		}, events.StreamingSignIn),
		bindEvent(s, func(ev model.StreamingImportEvent) {
			state := StreamingImportState{Active: true}
			if current := s.StreamingImport.Peek(); current != nil {
				state = *current
				state.Active = true
			}
			state.SourceID, state.JobID, state.Completed, state.Total = ev.SourceID, ev.JobID, ev.Completed, ev.Total
			state.LastTrack = ptr(ev)
			s.StreamingImport.Set(&state)
		}, events.StreamingImportProgress),
		bindEvent(s, func(result model.StreamingImportProgress) {
			state := StreamingImportState{}
			if current := s.StreamingImport.Peek(); current != nil {
				state = *current
			}
			state.Active = result.Status == model.StreamingImportAwaitingDecision
			state.SourceID = result.SourceID
			state.Result = ptr(result)
			s.StreamingImport.Set(&state)
		}, events.StreamingImportComplete),
		bindEvent(s, func(ev events.SourceRegistryLinkEvent) { s.PendingRegistryURL.Set(ev.DeepLinkURL) }, events.SourceRegistryLink),
		bindEvent(s, s.mergeRemoteUpload, events.RemoteUploadProgress, events.RemoteUploadComplete, events.RemoteUploadError),
		bindEvent(s, func(diagnostics model.RemoteDiagnostics) {
			s.RemoteDiagnostics.Set(diagnostics)
			if diagnostics.Conflict != nil {
				s.upsertRemoteConflict(*diagnostics.Conflict)
			}
		}, events.RemoteSyncStatusChanged),
		bindEvent(s, s.upsertRemoteConflict, events.RemoteConflict),
		bindEvent(s, func(update events.UpdateAvailableEvent) { s.UpdateAvailable.Set(ptr(update)) }, events.UpdateAvailable),
		bindEvent(s, signalSetter(s.AirPlayState), events.AirPlayOutputState),
	}
	var unsubscribe []func()
	for _, binding := range bindings {
		unsubscribe = append(unsubscribe, binding.subscribe(bus)...)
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
