// Package settings implements the onboarding wizard, missing-library
// recovery flow, settings overlay, and dialog/banner hosts for the MyGo UI.
package settings

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func themeOf(store *uistate.AppStore) uikit.Theme {
	return uikit.SettingsTheme(store.DarkMode.Peek())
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

func bodyText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
}

func mutedText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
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

// runList fetches a list through a store.RunValue task and delivers it to
// set when the result has the expected type.
func runList[T any](store *uistate.AppStore, label string, fetch func(context.Context) ([]T, error), set func([]T)) {
	store.RunValue(label, func(ctx context.Context) (any, error) { return fetch(ctx) }, func(v any) {
		if items, ok := v.([]T); ok {
			set(items)
		}
	})
}

// pickFolder opens the native directory picker off the UI thread and invokes
// onPicked with the chosen path. Cancellation is silent.
func pickFolder(store *uistate.AppStore, title string, onPicked func(path string)) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title: title, Directory: true})
		if err != nil || len(paths) == 0 {
			return
		}
		onPicked(paths[0])
	}()
}

// confirm routes a destructive/confirming action through the shared dialog.
func confirm(store *uistate.AppStore, title, message, confirmLabel string, danger bool, onConfirm func()) {
	store.ShowDialog(uistate.ActiveDialogState{
		Kind: uistate.DialogConfirmation, Confirmation: &uistate.ConfirmationDialog{
			Title: title, Message: message, ConfirmLabel: confirmLabel, CancelLabel: tr(store, "common.cancel"), Danger: danger, OnConfirm: onConfirm}})
}

// The settings UI follows the web app's compact 13px-root scale. These
// constants deliberately sit between the coarse uikit spacing steps.
const (
	settingsPagePad    = float32(16.25)
	settingsPagePadXL  = float32(32.5)
	settingsPageGap    = float32(19.5)
	settingsCardPad    = float32(16.25)
	settingsCardGap    = float32(9.75)
	settingsControlGap = float32(6.5)
	settingsRadius     = float32(6.5)
	settingsControlRad = float32(6.5)
	settingsButtonRad  = float32(4.875)
	settingsNavWidth   = float32(143)
)

func dlgCloseBtn[V ui.StringValue](store *uistate.AppStore, theme uikit.Theme, label V) ui.Element {
	return uikit.CompactButtonEx(theme, label, uikit.ButtonOptions{
		Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() }})
}

func settingsCheckboxRow(store *uistate.AppStore, theme uikit.Theme, on *ui.Signal[bool], labelKey, descKey string) {
	ui.Column().Style(style.Gap(3.25)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(9.75)).Children(func() {
			uikit.CompactCheckbox(on, tr(store, labelKey), theme)
			ui.Text(trd(store, labelKey)).Style(style.FontSize(13), style.TextColor(theme.Text))
		})
		if descKey != "" {
			uikit.CompactDescription(theme, trd(store, descKey))
		}
	})
}

// checkboxSetting wires a compact checkbox row to a fresh bool signal and
// runs apply on every change, including the initial fire of the watch. It
// returns the signal for callers that bind against it elsewhere.

func checkboxSetting(store *uistate.AppStore, theme uikit.Theme, initial bool, labelKey, descKey string, apply func(v bool)) *ui.Signal[bool] {
	on := ui.NewSignal(initial)
	settingsCheckboxRow(store, theme, on, labelKey, descKey)
	ui.Watch(on.Get, func(v, _ bool) { apply(v) })
	return on
}

// statRow renders one right-aligned label/value line inside a settings
// section, the value in danger red when asked.

// Compact widget aliases: the implementations live in uikit.
type settingsButtonVariant = uikit.CompactButtonVariant

const (
	settingsButtonPrimary       = uikit.CompactButtonPrimary
	settingsButtonSecondary     = uikit.CompactButtonSecondary
	settingsButtonGhost         = uikit.CompactButtonGhost
	settingsButtonDangerOutline = uikit.CompactButtonDangerOutline
	settingsButtonDangerSolid   = uikit.CompactButtonDangerSolid
)

func byteProgress(downloaded, total *uint64) any {
	if downloaded != nil && total != nil && *total > 0 {
		d, t := *downloaded, *total
		return func() float64 { return float64(d) / float64(t) }
	}
	return nil
}
func statRow[L ui.StringValue, V ui.StringValue](theme uikit.Theme, label L, value V, danger bool) {
	ui.Row().Style(style.Width(style.Fill)).Children(func() {
		ui.Text(label).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.Grow(1))
		color := theme.Text
		if danger {
			color = theme.Danger
		}
		ui.Text(value).Style(style.FontSize(12), style.TextColor(color))
	})
}

// sbtn is the small icon+label button shorthand used across settings surfaces.
func sbtn[V ui.StringValue](theme uikit.Theme, label V, icon uikit.IconName, onClick func()) ui.Element {
	return uikit.CompactButtonEx(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: icon, OnClick: onClick})
}

// gsbtn is the ghost variant of sbtn.
func gsbtn[V ui.StringValue](theme uikit.Theme, label V, icon uikit.IconName, onClick func()) ui.Element {
	return uikit.CompactButtonEx(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: icon, OnClick: onClick})
}
