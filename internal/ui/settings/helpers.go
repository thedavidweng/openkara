// Package settings implements the onboarding wizard, missing-library
// recovery flow, settings overlay, and dialog/banner hosts for the MyGo UI.
package settings

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func themeOf(store *uistate.AppStore) uikit.Theme {
	return uikit.ThemeForMode(store.DarkMode.Peek())
}

// tr translates key through the app translator, falling back to the key
// itself when no translator is wired (tests, nil services).
func tr(store *uistate.AppStore, key string, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		if v := store.Services.I18n.T(key, vars...); v != key {
			return v
		}
	}
	return key
}

// trd is tr as a reactive string binding: it re-reads the locale signal so
// texts refresh when the language switches live.
func trd(store *uistate.AppStore, key string, vars ...map[string]any) func() string {
	return func() string {
		store.Locale.Get()
		return tr(store, key, vars...)
	}
}

func heading(theme uikit.Theme, store *uistate.AppStore, key string) ui.Element {
	return ui.Text(trd(store, key)).Style(
		style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
}

func bodyText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
}

func mutedText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
}

// kvRow renders one label/value line of a details section.
func kvRow[V ui.StringValue](theme uikit.Theme, label string, value V) ui.Element {
	row := ui.Row().Style(style.Gap(theme.Spacing.MD), style.Align(style.Start))
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextSubtle), style.Width(170), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
	})
	return row
}

func fmtBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func fmtDurationMS(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	total := ms / 1000
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func strv(p *string, fallback string) string {
	if p == nil || *p == "" {
		return fallback
	}
	return *p
}

// cfgValue reads an effective config value, nil-safe, since the effective
// getters have pointer receivers and Config() returns a copy.
func cfgValue[T any](store *uistate.AppStore, read func(*config.AppConfig) T) (T, bool) {
	var zero T
	if store.Services == nil || store.Services.Config == nil {
		return zero, false
	}
	cfg := store.Services.Config.Config()
	return read(&cfg), true
}

// persistConfig mutates and saves the app config through the manager, nil-safe.
func persistConfig(store *uistate.AppStore, action string, fn func(c *config.AppConfig)) {
	if store.Services == nil || store.Services.Config == nil {
		return
	}
	if err := store.Services.Config.Update(fn); err != nil {
		store.ReportError(action, err)
	}
}

// pickFolder opens the native directory picker off the UI thread and invokes
// onPicked with the chosen path. Cancellation is silent.
func pickFolder(store *uistate.AppStore, title string, onPicked func(path string)) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		onPicked(paths[0])
	}()
}

// confirm routes a destructive/confirming action through the shared dialog.
func confirm(store *uistate.AppStore, title, message, confirmLabel string, danger bool, onConfirm func()) {
	store.ShowDialog(uistate.ActiveDialogState{
		Kind: uistate.DialogConfirmation,
		Confirmation: &uistate.ConfirmationDialog{
			Title:        title,
			Message:      message,
			ConfirmLabel: confirmLabel,
			CancelLabel:  tr(store, "common.cancel"),
			Danger:       danger,
			OnConfirm:    onConfirm,
		},
	})
}
