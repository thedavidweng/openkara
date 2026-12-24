package state

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/phone"
)

// T translates a user-visible string through the app's selected locale.
func (s *Store) T(key string, vars ...map[string]any) string {
	if s != nil && s.Services != nil && s.Services.I18n != nil {
		return s.Services.I18n.T(key, vars...)
	}
	return key
}

// TD is the dynamic form of T for reactive text.
func (s *Store) TD(key string, vars ...map[string]any) func() string {
	return func() string {
		s.Locale.Get()
		return s.T(key, vars...)
	}
}

// SaveConfig persists one settings mutation without blocking the UI thread.
func (s *Store) SaveConfig(action string, mutate func(*config.AppConfig)) {
	if s == nil || s.Services == nil || s.Services.Config == nil || mutate == nil {
		return
	}
	manager := s.Services.Config
	s.Run(action, func(context.Context) error { return manager.Update(mutate) })
}

// Playback runs one audio operation and applies its returned snapshot. Engine
// events remain authoritative; this covers verbs that do not emit one.
func (s *Store) RunPlayback(action string, call func(context.Context) (model.PlaybackSnapshot, error)) {
	if s == nil || s.Services == nil || s.Services.Audio == nil || call == nil {
		return
	}
	s.RunValue(action, func(ctx context.Context) (any, error) { return call(ctx) }, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			s.ApplyPlaybackSnapshot(snapshot)
		}
	})
}

func (s *Store) ModelPreparing() bool {
	if s == nil {
		return false
	}
	return s.ModelBootstrap.Peek().State == model.ModelBootstrapDownloading
}

// SeparateSongs starts batch stem separation when the separator service exists.
func (s *Store) SeparateSongs(ids []string) {
	if len(ids) == 0 || s == nil || s.Services == nil || s.Services.Separator == nil || s.ModelPreparing() {
		return
	}
	s.Run("Separate stems", func(ctx context.Context) error {
		return s.Services.Separator.StartBatch(ctx, ids)
	})
}

func (s *Store) PlaySong(songID string) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	if current := s.PlaybackSnapshot().SongID; current != nil && *current != songID {
		if queue := s.Queue.Peek(); slices.ContainsFunc(queue, func(item model.QueueItem) bool { return item.SongID == songID }) {
			s.notifyQueued("queue.alreadyQueuedToast", songID, queue)
			return
		}
		engine := s.Services.Audio
		s.RunValue(s.T("library.addToQueue"), func(ctx context.Context) (any, error) { return engine.Enqueue(ctx, []string{songID}, "") }, func(value any) {
			s.notifyQueued("queue.addedToast", songID, value.([]model.QueueItem))
		})
		return
	}
	s.PlayNow(songID)
}

// notifyQueued tells the user the song waits in Up Next: activating a song
// never cuts off the one being sung.
func (s *Store) notifyQueued(key, songID string, queue []model.QueueItem) {
	title := s.T("common.unknownTitle")
	for _, item := range queue {
		if item.SongID == songID && item.Title != nil && *item.Title != "" {
			title = *item.Title
		}
	}
	s.Notify(ToastSuccess, s.T(key, map[string]any{"title": title}), s.T("queue.addedToastHint"))
}

func (s *Store) PlayNow(songID string) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	s.RunPlayback(s.T("library.playNow"), func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Load(ctx, songID, 0, true) })
}

func (s *Store) TogglePlayback() {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	snapshot := s.PlaybackSnapshot()
	if snapshot.State == model.PlaybackLoading {
		return
	}
	engine := s.Services.Audio
	if snapshot.IsPlaying {
		s.RunPlayback("Pause", engine.Pause)
		return
	}
	if snapshot.SongID == nil && len(s.Queue.Peek()) == 0 {
		return
	}
	s.RunPlayback("Play", engine.Play)
}

func (s *Store) Seek(positionMS uint64) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	s.RunPlayback("Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Seek(ctx, positionMS) })
}

func (s *Store) ToggleMute() {
	volume := s.Playback.Peek().Volume
	if volume > 0 {
		s.muteReturnVolumeBits.Store(uint64(math.Float32bits(volume)))
		s.SetVolume(0)
		return
	}
	restore := math.Float32frombits(uint32(s.muteReturnVolumeBits.Load()))
	if restore <= 0 || restore > 1 {
		restore = 1
	}
	s.SetVolume(restore)
}

// SetVolume sets the master volume. Calls run one at a time and skip to the
// newest volume, so a quick scroll or drag ends where the user left it.
func (s *Store) SetVolume(volume float32) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	if s.volumeWanted.Swap(&volume) != nil {
		return
	}
	s.RunPlayback("Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) {
		for {
			wanted := s.volumeWanted.Load()
			snapshot, err := engine.SetVolume(ctx, *wanted)
			if s.volumeWanted.CompareAndSwap(wanted, nil) {
				return snapshot, err
			}
		}
	})
}

func (s *Store) ChangeTrack(previous bool) {
	if s == nil || s.Services == nil || s.Services.Audio == nil {
		return
	}
	engine := s.Services.Audio
	change, action := engine.Next, "Next track"
	if previous {
		change, action = engine.Prev, "Previous track"
	}
	s.RunPlayback(action, func(ctx context.Context) (model.PlaybackSnapshot, error) {
		if err := change(ctx); err != nil {
			return model.PlaybackSnapshot{}, err
		}
		return engine.Snapshot(ctx)
	})
}

func (s *Store) PlaybackSnapshot() model.PlaybackSnapshot { return s.Playback.Peek() }

func (s *Store) ToggleLyricsRomanization() {
	next := !s.LyricsRomanization.Peek()
	s.LyricsRomanization.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
	if next {
		s.MaybeGenerateRomanization()
	}
}

func (s *Store) SetLyricsStyle(next config.LyricsStyle) {
	s.LyricsStyle.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) { cfg.LyricsStyle = &next })
}

// SetAudienceLyricsStyle gives the audience display a style of its own, or
// has it follow the main window when next is empty.
func (s *Store) SetAudienceLyricsStyle(next config.LyricsStyle) {
	s.AudienceLyricsStyle.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) {
		cfg.AudienceLyricsStyle = nil
		if next != "" {
			cfg.AudienceLyricsStyle = &next
		}
	})
}

// DisplayedLyricsStyle is the style of the audience display or the main window.
func (s *Store) DisplayedLyricsStyle(audience bool) config.LyricsStyle {
	if own := s.AudienceLyricsStyle.Get(); audience && own != "" {
		return own
	}
	return s.LyricsStyle.Get()
}

func (s *Store) ToggleLyricsAlignment() {
	next := config.LyricsAlignmentCenter
	if s.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
		next = config.LyricsAlignmentLeft
	}
	s.LyricsAlign.Set(next)
	s.SaveConfig("Save lyrics settings", func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
}

func (s *Store) applyMicrophoneState(state model.MicrophoneState) {
	s.Microphone.Set(state)
}

func (s *Store) runMicrophone(action string, call func(context.Context) (model.MicrophoneState, error), persist func(*config.AppConfig, model.MicrophoneState)) {
	if s == nil || s.Services == nil || s.Services.Microphone == nil || call == nil {
		return
	}
	s.RunValue(action, func(ctx context.Context) (any, error) { return call(ctx) }, func(value any) {
		state, ok := value.(model.MicrophoneState)
		if !ok {
			return
		}
		s.applyMicrophoneState(state)
		if persist != nil {
			s.SaveConfig("Save microphone settings", func(cfg *config.AppConfig) { persist(cfg, state) })
		}
	})
}

// AdoptPhoneMicrophone follows a phone turning the microphone on or off, and
// keeps the sound it set. Whether the microphone is on is not kept: the phone
// may be gone the next time OpenKara starts.
func (s *Store) AdoptPhoneMicrophone(state model.MicrophoneState) {
	before := s.Microphone.Peek()
	s.applyMicrophoneState(state)
	if before.Gain == state.Gain && before.Reverb == state.Reverb && before.PopFilter == state.PopFilter {
		return
	}
	s.SaveConfig("Save microphone settings", func(cfg *config.AppConfig) {
		cfg.MicrophoneGain, cfg.MicrophoneReverb, cfg.MicrophonePopFilter = &state.Gain, &state.Reverb, &state.PopFilter
	})
}

func (s *Store) RefreshMicrophone() {
	if s == nil || s.Services == nil || s.Services.Microphone == nil {
		return
	}
	s.dispatch(func() { s.Microphone.Set(s.Services.Microphone.State()) })
}

func (s *Store) SetMicrophoneEnabled(enabled bool) {
	s.runMicrophone("Set microphone monitoring", func(ctx context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetEnabled(ctx, enabled)
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophoneEnabled = &state.Enabled })
}

func (s *Store) SetMicrophoneDevice(deviceID string) {
	s.runMicrophone("Set microphone device", func(ctx context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetDevice(deviceID)
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophoneDeviceID = &state.DeviceID })
}

func (s *Store) SetMicrophoneGain(gain float32) {
	s.runMicrophone("Set microphone level", func(context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetGain(gain), nil
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophoneGain = &state.Gain })
}

// SetPhoneMicrophoneLevel sets one singing phone's own level, which is not kept
// in the settings: the phone belongs to this session.
func (s *Store) SetPhoneMicrophoneLevel(slot int, level float32) {
	s.runMicrophone("Set phone microphone level", func(context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetPhoneLevel(slot, level), nil
	}, nil)
}

func (s *Store) SetMicrophoneReverb(amount float32) {
	s.runMicrophone("Set microphone reverb", func(context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetReverb(amount), nil
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophoneReverb = &state.Reverb })
}

func (s *Store) SetMicrophonePopFilter(enabled bool) {
	s.runMicrophone("Set microphone pop filter", func(context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetPopFilter(enabled), nil
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophonePopFilter = &state.PopFilter })
}

func (s *Store) SetMicrophoneExclusive(enabled bool) {
	s.runMicrophone("Set microphone exclusive mode", func(context.Context) (model.MicrophoneState, error) {
		return s.Services.Microphone.SetExclusive(enabled)
	}, func(cfg *config.AppConfig, state model.MicrophoneState) { cfg.MicrophoneExclusive = &state.Exclusive })
}

func (s *Store) OpenMicrophoneSystemSettings() {
	if s == nil || s.Services == nil || s.Services.Microphone == nil {
		return
	}
	s.Run("Open microphone settings", func(context.Context) error { return s.Services.Microphone.OpenSystemSettings() })
}

func (s *Store) RefreshPhoneRemote() {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	s.dispatch(func() { s.PhoneRemote.Set(s.Services.Phone.Status()) })
}

// The guest session commands run in click order on the UI thread, like
// SetGuestFullControl: Show then End must leave the session ended.
func (s *Store) ShowGuestQR() {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	status, err := s.Services.Phone.ShowGuestQR()
	s.PhoneRemote.Set(status)
	if err == nil {
		return
	}
	message := "settings.phoneRemote.guestStartFailed"
	if status.GuestActive && !status.GuestUnavailable {
		message = "settings.phoneRemote.guestSaveFailed"
	}
	s.ReportError(s.T("settings.phoneRemote.showGuestQR"), errors.New(s.T(message)))
}

func (s *Store) HideGuestQR() {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	status, err := s.Services.Phone.HideGuestQR()
	s.PhoneRemote.Set(status)
	if err != nil {
		s.ReportError(s.T("settings.phoneRemote.hideGuestQR"), errors.New(s.T("settings.phoneRemote.guestHideSaveFailed")))
	}
}

func (s *Store) EndGuestSession() {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	status, err := s.Services.Phone.EndGuestSession()
	s.PhoneRemote.Set(status)
	if err != nil {
		s.ReportError(s.T("settings.phoneRemote.endGuestSession"), errors.New(s.T("settings.phoneRemote.guestHideSaveFailed")))
		return
	}
	s.Notify(ToastSuccess, s.T("settings.phoneRemote.endGuestSession"), s.T("settings.phoneRemote.guestEnded"))
}

func (s *Store) SetGuestFullControl(full bool) {
	s.updateGuests("settings.phoneRemote.guestPermission", func(service *phone.Service) error { return service.SetGuestFullControl(full) })
}

func (s *Store) SetGuestSource(id string, allowed bool) {
	s.updateGuests("settings.phoneRemote.guestSources", func(service *phone.Service) error { return service.SetGuestSource(id, allowed) })
}

func (s *Store) SetGuestMicrophone(mode model.GuestMicrophone) {
	s.updateGuests("settings.phoneRemote.guestMic", func(service *phone.Service) error { return service.SetGuestMicrophone(mode) })
}

func (s *Store) AnswerGuestMic(id string, allow bool) {
	s.updateGuests("", func(service *phone.Service) error { service.AnswerGuestMic(id, allow); return nil })
}

// updateGuests applies changes in click order so a late upgrade cannot undo a
// downgrade.
func (s *Store) updateGuests(titleKey string, change func(*phone.Service) error) {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	service := s.Services.Phone
	if err := change(service); err != nil {
		s.ReportError(s.T(titleKey), errors.New(s.T("settings.phoneRemote.guestSaveFailed")))
	}
	s.PhoneRemote.Set(service.Status())
}

// RenewPhoneQR replaces the Settings pairing link and disconnects its phones.
func (s *Store) RenewPhoneQR() {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	status, err := s.Services.Phone.Renew()
	s.PhoneRemote.Set(status)
	if err != nil {
		s.ReportError(s.T("settings.phoneRemote.newQR"), errors.New(s.T("settings.phoneRemote.newQRFailed")))
		return
	}
	s.Notify(ToastSuccess, s.T("settings.phoneRemote.newQR"), s.T("settings.phoneRemote.newQRDone"))
}

func (s *Store) SetPhoneSeparateRequests(separate bool) {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	service := s.Services.Phone
	if err := service.SetSeparateRequests(separate); err != nil {
		s.ReportError(s.T("settings.phoneRemote.separateRequests"), errors.New(s.T("settings.phoneRemote.separateRequestsSaveFailed")))
	}
	s.PhoneRemote.Set(service.Status())
}

func (s *Store) SetPhoneRemoteEnabled(enabled bool) {
	if s == nil || s.Services == nil || s.Services.Phone == nil {
		return
	}
	service := s.Services.Phone
	startFailed := func(err error) error {
		return errors.New(s.T("settings.phoneRemote.startFailed", map[string]any{"error": err.Error()}))
	}
	s.Run(s.T("settings.phoneRemote.enable"), func(context.Context) error {
		var status model.PhoneRemoteStatus
		var err error
		if enabled {
			status, err = service.Start()
		} else {
			status = service.Stop()
		}
		s.dispatch(func() { s.PhoneRemote.Set(status) })
		if err != nil && enabled {
			return startFailed(err)
		}
		return err
	})
}
