package state

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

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
