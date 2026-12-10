package uistate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/airplay"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	"github.com/thedavidweng/openkara/internal/separator"
	"github.com/thedavidweng/openkara/internal/sourcehost"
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
	DialogICloudChoice      DialogKind = "icloud_choice"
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

type ICloudChoiceDialog struct{}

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
	ICloudChoice    *ICloudChoiceDialog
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
	Services *app.Services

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

	post     atomic.Value // stores MainThreadPoster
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
	cdgStatus                               map[cdgMediaKey]bool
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

func dataSignal[T any](v T) *ui.Signal[T] { return ui.NewSignalFunc(v, nil) }

func ptr[T any](v T) *T { return &v }

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func NewAppStore(services *app.Services, post MainThreadPoster, systemDark ...func() bool) *AppStore {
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

		ActiveView: ui.NewSignal(ViewLibrary), ActiveStreamingSourceID: ui.NewSignal(""), ActivePlaylistID: ui.NewSignal(""),
		SidebarOpen: ui.NewSignal(true), SidebarWidth: ui.NewSignal(SidebarDefaultWidth), QueueOpen: ui.NewSignal(false),
		SettingsOpen: ui.NewSignal(false), SettingsTab: ui.NewSignal(SettingsTabLibrary), AudienceOpen: ui.NewSignal(false),
		ActiveMonitorID: ui.NewSignal(""), SearchQuery: ui.NewSignal(""), SortMode: ui.NewSignal(cfg.EffectiveLibrarySortMode()),
		DarkMode: ui.NewSignal(dark), ThemePreference: ui.NewSignal(themePreference), CoverArtBackdrop: ui.NewSignal(cfg.EffectiveCoverArtBackdrop()),
		HideBatchSeparate: ui.NewSignal(cfg.EffectiveHideBatchSeparate()), HideUpgradeAll: ui.NewSignal(cfg.EffectiveHideUpgradeAll()),
		AudioOutputDevice: ui.NewSignal(stringValue(cfg.OutputDeviceID)), IsFullscreen: ui.NewSignal(cfg.WindowState != nil && cfg.WindowState.FullScreen),
		Locale: ui.NewSignal(locale),

		Songs: dataSignal[[]model.Song](nil), SelectedSongIDs: dataSignal[[]string](nil),
		Playlists: dataSignal[[]model.Playlist](nil), CurrentSong: dataSignal[*model.Song](nil),
		LibraryStatus: dataSignal(LibraryStatus{}), IntegrityReport: dataSignal[*model.IntegrityReport](nil),

		Playback:           dataSignal(model.PlaybackSnapshot{State: model.PlaybackIdle, StemVolumes: model.DefaultStemLevels(), TempoRate: 1}),
		PlaybackPositionMS: ui.NewSignal(uint64(0)), Peaks: dataSignal(model.PeakLevels{}), StemLevels: ui.NewSignal(model.DefaultStemLevels()),
		PitchSemitones: ui.NewSignal(int8(0)), TempoRatio: ui.NewSignal(float32(1)), EqSettings: ui.NewSignal(eq),
		CrossfadeSettings: ui.NewSignal(model.CrossfadeSettings{Enabled: cfg.EffectiveCrossfadeEnabled(), DurationMS: cfg.EffectiveCrossfadeDurationMS()}),
		Queue:             dataSignal[[]model.QueueItem](nil), QueueHistory: dataSignal[[]string](nil), Rotation: dataSignal(model.RotationState{Mode: model.RotationRoundRobin}),
		Waveform: dataSignal[*model.WaveformData](nil), CdgFrame: dataSignal[*model.CdgFrame](nil), Monitors: dataSignal[[]model.MonitorInfo](nil),
		AirPlayState: ui.NewSignal(model.AirPlayState{Mode: model.AirPlayAudienceIdle, Phase: model.AirPlayPhaseIdle}),

		Lyrics: dataSignal[*model.LyricsDocument](nil), LyricsLoading: ui.NewSignal(false),
		LyricsFontSize: ui.NewSignal(float32(32 + 4*cfg.EffectiveLyricsFontStep())), LyricsOffsetMs: ui.NewSignal(int64(0)),
		LyricsAlign: ui.NewSignal(lyricsAlignment), LyricsRomanization: ui.NewSignal(cfg.EffectiveLyricsRomanizationEnabled()),
		LyricsBlur: ui.NewSignal(cfg.EffectiveLyricsBlurInactive()), PlainTextPage: dataSignal(model.PlainTextPageState{ActiveLineIndex: -1}),

		SeparationProgress: dataSignal(map[string]model.SeparationStatus{}), BatchSeparation: dataSignal(model.BatchSeparationStatus{}),
		ModelBootstrap: dataSignal(model.ModelBootstrapStatus{State: model.ModelBootstrapPending}),
		RuntimeStatus:  dataSignal(model.RuntimeStatus{State: model.RuntimeMissing}),

		StreamingSources: dataSignal[[]model.StreamingSource](nil), StreamingSessions: dataSignal(map[string]model.StreamingSession{}),
		StreamingTracks: dataSignal[[]model.StreamingTrack](nil), StreamingPlaylists: dataSignal[[]model.StreamingPlaylist](nil),
		StreamingImport: dataSignal[*StreamingImportState](nil), ActiveSignInChallenge: dataSignal[*model.SignInChallenge](nil),
		ActiveYoutubeURL: ui.NewSignal(""), PendingRegistryURL: ui.NewSignal(""),

		RemoteLibraries: dataSignal[[]model.RegisteredLibrary](nil), RemoteSyncStatus: dataSignal(map[string]model.RemoteSyncStatus{}),
		RemoteConflicts: dataSignal[[]model.RemoteConflict](nil), RemoteCacheStats: ui.NewSignal(model.RemoteCacheStats{}),
		RemoteDiagnostics: dataSignal(model.RemoteDiagnostics{}),

		ActiveDialog: dataSignal(ActiveDialogState{}), Banner: dataSignal[*BannerState](nil), Toasts: dataSignal[[]ToastNotification](nil),
	}
	s.post.Store(post)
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
	s.post.Store(post)
}

func (s *AppStore) dispatch(fn func()) { s.post.Load().(MainThreadPoster)(fn) }

func (s *AppStore) services() app.Services {
	if s.Services == nil {
		return app.Services{}
	}
	return *s.Services
}

func (s *AppStore) HydrateStartup() {
	services := s.services()
	if library := services.Library; library != nil {
		ctx := context.Background()
		registry, registryErr := library.RegistrySnapshot(ctx)
		songs, songsErr := library.ListSongs(ctx)
		playlists, playlistsErr := library.ListPlaylists(ctx)
		rotation, rotationErr := library.RotationState(ctx)
		setIfOK(s.RemoteLibraries, remoteLibraries(registry.Libraries), registryErr)
		setIfOK(s.Songs, songs, songsErr)
		setIfOK(s.Playlists, playlists, playlistsErr)
		setIfOK(s.Rotation, rotation, rotationErr)
		errs := []error{registryErr, songsErr, playlistsErr, rotationErr}
		hydrateErr := error(nil)
		if index := slices.IndexFunc(errs, func(err error) bool { return err != nil }); index >= 0 {
			hydrateErr = errs[index]
		}
		if hydrateErr != nil {
			s.LibraryStatus.Set(LibraryStatus{Error: commandError(hydrateErr)})
		} else {
			s.LibraryStatus.Set(LibraryStatus{Ready: true, Registry: registry})
		}
	}
	if host := services.SourceHost; host != nil {
		ctx := context.Background()
		if sources, err := host.ListSources(ctx); err == nil {
			s.StreamingSources.Set(sources)
			sessions, _ := streamingSessions(host, ctx, sources)
			s.StreamingSessions.Set(sessions)
		}
	}
}

func (s *AppStore) SetSidebarWidth(width float32) {
	s.dispatch(func() { s.SidebarWidth.Set(max(SidebarMinWidth, min(SidebarMaxWidth, width))) })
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
		return items[max(0, len(items)-5):]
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

func runService[S any](s *AppStore, service S, action string, call func(S, context.Context) error) {
	fetchService(s, service, action, func(service S, ctx context.Context) (struct{}, error) {
		return struct{}{}, call(service, ctx)
	}, nil)
}

func nilService[S any](service S) bool {
	value := reflect.ValueOf(service)
	return !value.IsValid() || (value.Kind() == reflect.Pointer && value.IsNil())
}

func fetchService[S any, T any](s *AppStore, service S, action string, call func(S, context.Context) (T, error), apply func(T)) {
	if nilService(service) {
		return
	}
	fetchValue(s, action, func(ctx context.Context) (T, error) { return call(service, ctx) }, apply)
}

func fetchServicePair[S any, T any, U any](s *AppStore, service S, action string, load func(S, context.Context) (T, error), extra func(S, context.Context, T) (U, error), apply func(T, U, error)) {
	var extraValue U
	var extraErr error
	fetchService(s, service, action, func(service S, ctx context.Context) (T, error) {
		value, err := load(service, ctx)
		if err == nil && extra != nil {
			extraValue, extraErr = extra(service, ctx, value)
		}
		return value, err
	}, func(value T) { apply(value, extraValue, extraErr) })
}

func extra0[S any, T any, U any](method func(S, context.Context) (U, error)) func(S, context.Context, T) (U, error) {
	return func(service S, ctx context.Context, _ T) (U, error) { return method(service, ctx) }
}

func bind1[S any, A any, R any](method func(S, context.Context, A) (R, error), arg A) func(S, context.Context) (R, error) {
	return func(service S, ctx context.Context) (R, error) { return method(service, ctx, arg) }
}

func bind2[S any, A any, B any, R any](method func(S, context.Context, A, B) (R, error), a A, b B) func(S, context.Context) (R, error) {
	return func(service S, ctx context.Context) (R, error) { return method(service, ctx, a, b) }
}

func bindErr1[S any, A any](method func(S, context.Context, A) error, arg A) func(S, context.Context) error {
	return func(service S, ctx context.Context) error { return method(service, ctx, arg) }
}

func bindErrValue1[S any, A any](method func(S, context.Context, A) error, arg A) func(S, context.Context) (A, error) {
	return func(service S, ctx context.Context) (A, error) { return arg, method(service, ctx, arg) }
}

func (s *AppStore) RunValue(action string, fn func(context.Context) (any, error), apply func(any)) {
	fetchValue(s, action, fn, apply)
}

func (s *AppStore) playbackAction(action string, call func(*audio.Engine, context.Context) (model.PlaybackSnapshot, error), after func()) {
	fetchService(s, s.services().Audio, action, call, func(snapshot model.PlaybackSnapshot) {
		s.setPlaybackState(snapshot)
		if after != nil {
			after()
		}
	})
}

func (s *AppStore) queueAction(action string, call func(*audio.Engine, context.Context) ([]model.QueueItem, error)) {
	fetchService(s, s.services().Audio, action, call, func(items []model.QueueItem) { setSlice(s.Queue, items) })
}

func setSlice[T any](signal *ui.Signal[[]T], items []T) { signal.Set(slices.Clone(items)) }

func setIfOK[T any](signal *ui.Signal[T], value T, err error) {
	if err == nil {
		signal.Set(value)
	}
}

func setMapValue[K comparable, V any](signal *ui.Signal[map[K]V], key K, value V) {
	items := maps.Clone(signal.Peek())
	items[key] = value
	signal.Set(items)
}

func (s *AppStore) RefreshLibrary() {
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
			status.Loading, status.Error = false, commandErr
			s.LibraryStatus.Set(status)
		})
		return err
	})
}

func streamingSessions(host *sourcehost.Host, ctx context.Context, sources []model.StreamingSource) (map[string]model.StreamingSession, error) {
	sessions := make(map[string]model.StreamingSession, len(sources))
	for _, source := range sources {
		if session, err := host.Session(ctx, source.SourceID); err == nil {
			sessions[source.SourceID] = session
		}
	}
	return sessions, nil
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
	fetchServicePair(s, s.services().Audio, "Refresh playback", (*audio.Engine).Snapshot, extra0[*audio.Engine, model.PlaybackSnapshot]((*audio.Engine).PeakLevels),
		func(snapshot model.PlaybackSnapshot, peaks model.PeakLevels, peaksErr error) {
			s.setPlaybackState(snapshot)
			if peaksErr == nil {
				s.Peaks.Set(peaks)
			}
		})
}

func (s *AppStore) RefreshStreaming() {
	fetchServicePair(s, s.services().SourceHost, "Refresh streaming sources", (*sourcehost.Host).ListSources, streamingSessions,
		func(sources []model.StreamingSource, sessions map[string]model.StreamingSession, _ error) {
			setSlice(s.StreamingSources, sources)
			s.StreamingSessions.Set(sessions)
		})
}

func (s *AppStore) BeginStreamingSignIn(sourceID string) {
	fetchService(s, s.services().SourceHost, "Begin sign-in", bind1((*sourcehost.Host).BeginSignIn, sourceID), func(challenge model.SignInChallenge) { s.ActiveSignInChallenge.Set(ptr(challenge)) })
}

func (s *AppStore) RefreshRemote() {
	fetchServicePair(s, s.services().Remote, "Refresh remote sync", (*remote.Service).Diagnostics, extra0[*remote.Service, model.RemoteDiagnostics]((*remote.Service).CacheStats),
		func(diagnostics model.RemoteDiagnostics, stats model.RemoteCacheStats, statsErr error) {
			s.applyRemoteDiagnostics(diagnostics)
			if statsErr == nil {
				s.RemoteCacheStats.Set(stats)
			}
		})
}

func (s *AppStore) ResolveRemoteConflict(keepLocal bool) {
	if s.services().Remote == nil {
		return
	}
	resolution := model.RemoteConflictUseRemote
	if keepLocal {
		resolution = model.RemoteConflictKeepLocal
	}
	s.Run("Resolve remote conflict", func(ctx context.Context) error {
		if err := s.services().Remote.ResolveConflict(ctx, "", resolution, nil); err != nil {
			return err
		}
		s.RefreshRemote()
		return nil
	})
}

func (s *AppStore) SetICloudDriveEnabled(enabled bool, moveActive bool) {
	if s.services().Remote == nil || s.services().SourceHost == nil || s.services().Config == nil {
		return
	}
	s.Run("Update iCloud Drive", func(ctx context.Context) error {
		cfgDir := s.services().Config.Dir()
		if enabled {
			if _, err := s.services().Remote.EnableICloudDrive(ctx, moveActive); err != nil {
				return err
			}
			target := remote.ICloudDriveSourcesRoot()
			if target == "" {
				return errors.New("iCloud Drive is not available")
			}
			if err := s.services().SourceHost.MoveDataRoot(target, true); err != nil {
				return err
			}
		} else {
			target := filepath.Join(cfgDir, config.StreamingSourcesDirName)
			if err := s.services().SourceHost.MoveDataRoot(target, false); err != nil {
				return err
			}
		}
		if err := s.services().Config.Update(func(c *config.AppConfig) { c.StreamingSourcesICloud = enabled }); err != nil {
			return err
		}
		s.RefreshLibrary()
		s.RefreshStreaming()
		return nil
	})
}

func (s *AppStore) RefreshMonitors() {
	fetchServicePair(s, s.services().AirPlay, "Refresh monitors", (*airplay.Service).ListMonitors, extra0[*airplay.Service, []model.MonitorInfo]((*airplay.Service).OutputState),
		func(monitors []model.MonitorInfo, state model.AirPlayState, stateErr error) {
			setSlice(s.Monitors, monitors)
			if stateErr == nil {
				s.AirPlayState.Set(state)
			}
		})
}

func (s *AppStore) PlaySong(songID string) {
	s.playbackAction("Play song", func(audio *audio.Engine, ctx context.Context) (model.PlaybackSnapshot, error) {
		return audio.Load(ctx, songID, 0, true)
	}, func() { s.setCurrentSong(songID) })
}

func (s *AppStore) TogglePlayback() {
	method := (*audio.Engine).Play
	if s.Playback.Peek().IsPlaying {
		method = (*audio.Engine).Pause
	}
	s.playbackAction("Toggle playback", method, nil)
}

func (s *AppStore) Seek(positionMS uint64) {
	s.playbackAction("Seek", bind1((*audio.Engine).Seek, positionMS), nil)
}

func (s *AppStore) SetVolume(volume float32) {
	s.playbackAction("Set volume", bind1((*audio.Engine).SetVolume, volume), nil)
}

func (s *AppStore) EnqueueSongs(songIDs []string, singer string) {
	s.queueAction("Enqueue songs", bind2((*audio.Engine).Enqueue, songIDs, singer))
}

func (s *AppStore) PlayNextSongs(songIDs []string, singer string) {
	s.queueAction("Play songs next", bind2((*audio.Engine).PlayNext, songIDs, singer))
}

func (s *AppStore) SetQueueOrder(entryIDs []string) {
	fetchService(s, s.services().Audio, "Reorder queue", bindErrValue1((*audio.Engine).SetQueueOrder, entryIDs), func(entryIDs []string) {
		rank := make(map[string]int, len(entryIDs))
		for index, id := range entryIDs {
			rank[id] = index
		}
		items := slices.Clone(s.Queue.Peek())
		invalid := len(items) != len(entryIDs) || slices.ContainsFunc(items, func(item model.QueueItem) bool {
			_, ok := rank[item.ID]
			return !ok
		})
		if invalid {
			return
		}
		sort.SliceStable(items, func(i, j int) bool { return rank[items[i].ID] < rank[items[j].ID] })
		s.Queue.Set(items)
	})
}

func trackChanger(engine *audio.Engine, previous bool) func(context.Context) error {
	if engine == nil {
		return nil
	}
	if previous {
		return engine.Prev
	}
	return engine.Next
}

func (s *AppStore) CanChangeTrack(previous bool) bool {
	audio := s.services().Audio
	return audio != nil && trackChanger(audio, previous) != nil
}

func (s *AppStore) ChangeTrack(previous bool) {
	action := "Next track"
	if previous {
		action = "Previous track"
	}
	fetchService(s, s.services().Audio, action, func(audio *audio.Engine, ctx context.Context) (model.PlaybackSnapshot, error) {
		change := trackChanger(audio, previous)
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
	runService(s, s.services().Audio, "Play streaming preview", bindErr1((*audio.Engine).PlayStream, preview))
}

func (s *AppStore) DeleteRuntime() {
	runService(s, s.services().Separator, "Delete separation runtime", func(separator *separator.Service, ctx context.Context) error {
		if err := separator.DeleteRuntime(ctx); err != nil {
			return err
		}
		if status, err := separator.RuntimeStatus(ctx); err == nil {
			s.dispatch(func() { s.RuntimeStatus.Set(status) })
		}
		return nil
	})
}

func (s *AppStore) RememberPlayableMatch(sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) {
	runService(s, s.services().Catalog, "Remember playable match", func(catalog *catalog.Service, ctx context.Context) error {
		return catalog.RememberPlayableMatch(ctx, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID)
	})
}

func (s *AppStore) PinSong(songHash string) {
	runService(s, s.services().Remote, "Pin song", bindErr1((*remote.Service).PinSong, songHash))
}

func (s *AppStore) UnpinSong(songHash string) {
	runService(s, s.services().Remote, "Unpin song", bindErr1((*remote.Service).UnpinSong, songHash))
}

func (s *AppStore) SetRemoteCacheLimit(bytes uint64) {
	fetchService(s, s.services().Remote, "Set remote cache limit", bindErrValue1((*remote.Service).SetCacheLimit, bytes), func(bytes uint64) {
		stats := s.RemoteCacheStats.Peek()
		stats.LimitBytes = bytes
		s.RemoteCacheStats.Set(stats)
	})
}

func (s *AppStore) LoadLyrics(songID string) { s.startLyricsLoad(songID) }

func (s *AppStore) replaceLyricsCancel(cancel context.CancelFunc) uint64 {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	s.lyricsSequence++
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	s.lyricsCancel = cancel
	return s.lyricsSequence
}

func (s *AppStore) startLyricsLoad(songID string) {
	if songID == "" || s.Services == nil || s.Services.Lyrics == nil {
		s.replaceLyricsCancel(nil)
		if s.Lyrics.Peek() != nil || s.LyricsLoading.Peek() {
			s.dispatch(func() {
				s.Lyrics.Set(nil)
				s.LyricsLoading.Set(false)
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
			}
		})
	}()
}

func (s *AppStore) handlePlaybackSongChange(songID, previousSongID string) {
	if songID != "" || previousSongID != "" {
		s.startLyricsLoad(songID)
	}
}

func (s *AppStore) handlePlaybackMediaKey(key, previousKey playbackMediaKey) {
	s.cdgMu.Lock()
	s.cdgCurrentKey = key
	media := cdgMediaKey{songID: key.songID, generation: key.generation}
	ready, known := s.cdgStatus[media]
	unsupported := known && !ready
	s.cdgMu.Unlock()
	if key.songID == "" || key.state == model.PlaybackIdle || s.services().CDG == nil || unsupported || s.songKnownWithoutCDG(key.songID) {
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

func (s *AppStore) markCdgMediaLocked(key cdgMediaKey, ready bool) {
	if s.cdgStatus == nil {
		s.cdgStatus = make(map[cdgMediaKey]bool)
	}
	s.cdgStatus[key] = ready
}

func (s *AppStore) probeCdgStatus(service *cdg.Service, key cdgMediaKey) bool {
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

func (s *AppStore) cdgPumpLoop(service *cdg.Service) {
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
	songs := s.Songs.Peek()
	if index := slices.IndexFunc(songs, func(song model.Song) bool { return song.Hash == songID }); index >= 0 {
		s.CurrentSong.Set(ptr(songs[index]))
	}
}

func (s *AppStore) applyRemoteDiagnostics(diagnostics model.RemoteDiagnostics) {
	s.RemoteDiagnostics.Set(diagnostics)
	if diagnostics.Conflict != nil {
		s.upsertRemoteConflict(*diagnostics.Conflict)
	}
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

func (s *AppStore) SubscribeEvents(_ context.Context, separationComplete ...func(model.SeparationStatus)) {
	s.subMu.Lock()
	if s.subscribed {
		s.subMu.Unlock()
		return
	}
	s.subscribed = true
	s.subMu.Unlock()

	services := s.services()
	if audioService := services.Audio; audioService != nil {
		audioService.SetHooks(audio.Hooks{
			Position: func(ev model.PlaybackPositionEvent) {
				if services.CDG != nil {
					services.CDG.ObservePlayback(ev)
				}
				if services.AirPlay != nil {
					services.AirPlay.ObservePlayback(ev)
				}
				s.dispatch(func() {
					if !samePlaybackStructure(s.Playback.Peek(), ev.Snapshot) {
						s.setPlaybackState(ev.Snapshot)
					}
					s.PlaybackPositionMS.Set(ev.MS)
					s.handlePlaybackMediaKey(playbackMediaKeyFor(ev.Snapshot, ev.MS), playbackMediaKey{})
				})
			},
			State: func(snapshot model.PlaybackSnapshot) { s.dispatch(func() { s.setPlaybackState(snapshot) }) },
			Peaks: func(peaks model.PeakLevels) { s.dispatch(func() { s.Peaks.Set(peaks) }) },
			Error: func(ev model.PlaybackErrorEvent) {
				if ev.Error != nil {
					s.ReportError("Playback error", ev.Error)
				}
			},
			TrackTransition: func(ev model.TrackTransitionedEvent) { s.dispatch(func() { s.setCurrentSong(ev.ToSongID) }) },
			Queue: func(ev audio.QueueUpdate) {
				s.dispatch(func() {
					setSlice(s.Queue, ev.Queue)
					setSlice(s.QueueHistory, ev.History)
				})
			},
		})
	}
	if libraryService := services.Library; libraryService != nil {
		libraryService.SetUpdateHook(func(string) {
			if services.Remote != nil {
				services.Remote.TriggerSync()
			}
			s.RefreshLibrary()
		})
	}
	if lyricsService := services.Lyrics; lyricsService != nil {
		lyricsService.SetUpdateHook(func(ev lyrics.Update) {
			s.dispatch(func() {
				currentSongID := stringValue(s.Playback.Peek().SongID)
				if ev.SongID != "" && currentSongID != "" && ev.SongID != currentSongID {
					return
				}
				s.Lyrics.Set(ev.Lyrics)
				if ev.Lyrics != nil {
					s.LyricsOffsetMs.Set(ev.Lyrics.OffsetMS)
				}
			})
		})
	}
	if separatorService := services.Separator; separatorService != nil {
		separatorService.SetHooks(separator.Hooks{
			Progress: func(progress model.SeparationProgress) {
				s.dispatch(func() {
					status := s.SeparationProgress.Peek()[progress.SongID]
					status.SongID, status.State, status.Percent = progress.SongID, model.SeparationRunning, progress.Percent
					setMapValue(s.SeparationProgress, status.SongID, status)
				})
			},
			Status: func(status model.SeparationStatus) {
				s.dispatch(func() { setMapValue(s.SeparationProgress, status.SongID, status) })
			},
			Batch:   func(status model.BatchSeparationStatus) { s.dispatch(func() { s.BatchSeparation.Set(status) }) },
			Model:   func(status model.ModelBootstrapStatus) { s.dispatch(func() { s.ModelBootstrap.Set(status) }) },
			Runtime: func(status model.RuntimeStatus) { s.dispatch(func() { s.RuntimeStatus.Set(status) }) },
		})
	}
	if host := services.SourceHost; host != nil {
		host.SetSignInHook(func(session model.StreamingSession) {
			s.dispatch(func() {
				setMapValue(s.StreamingSessions, session.SourceID, session)
				challenge := s.ActiveSignInChallenge.Peek()
				if (session.SignedIn || session.Expired) && challenge != nil && challenge.SourceID == session.SourceID {
					s.ActiveSignInChallenge.Set(nil)
				}
			})
		})
	}
	if catalogService := services.Catalog; catalogService != nil {
		catalogService.SetHooks(catalog.Hooks{
			ImportProgress: func(ev model.StreamingImportEvent) {
				s.dispatch(func() {
					state := StreamingImportState{Active: true}
					if current := s.StreamingImport.Peek(); current != nil {
						state = *current
						state.Active = true
					}
					state.SourceID, state.JobID, state.Completed, state.Total = ev.SourceID, ev.JobID, ev.Completed, ev.Total
					state.LastTrack = ptr(ev)
					s.StreamingImport.Set(&state)
				})
			},
			ImportComplete: func(result model.StreamingImportProgress) {
				s.dispatch(func() {
					state := StreamingImportState{}
					if current := s.StreamingImport.Peek(); current != nil {
						state = *current
					}
					state.Active = result.Status == model.StreamingImportAwaitingDecision
					state.SourceID = result.SourceID
					state.Result = ptr(result)
					s.StreamingImport.Set(&state)
				})
			},
			LibraryChanged: func(string) { s.RefreshLibrary() },
		})
	}
	if remoteService := services.Remote; remoteService != nil {
		remoteService.SetHooks(remote.Hooks{
			UploadProgress: func(status model.RemoteSyncStatus) {
				s.dispatch(func() { setMapValue(s.RemoteSyncStatus, status.SongID, status) })
			},
			UploadComplete: func(status model.RemoteSyncStatus) {
				s.dispatch(func() { setMapValue(s.RemoteSyncStatus, status.SongID, status) })
			},
			Diagnostics: func(diagnostics model.RemoteDiagnostics) {
				s.dispatch(func() { s.applyRemoteDiagnostics(diagnostics) })
			},
		})
	}
	if airplayService := services.AirPlay; airplayService != nil {
		airplayService.SetStateHook(func(state model.AirPlayState) { s.dispatch(func() { s.AirPlayState.Set(state) }) })
	}
}
