// Package settings implements the onboarding wizard, missing-library
// recovery flow, settings overlay, and dialog/banner hosts for the MyGo UI.
package settings

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func themeOf(store *appstate.Store) uikit.Theme {
	return uikit.SettingsTheme(store.DarkMode.Peek())
}

// tr translates key, falling back to the key when no translator is wired.
func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		if value := store.Services.I18n.T(key, vars...); value != key {
			return value
		}
	}
	return key
}

// trd is the reactive form of tr: reading Locale makes text rebuild after a
// live language change.
func trd(store *appstate.Store, key string, vars ...map[string]any) func() string {
	return func() string {
		store.Locale.Get()
		return tr(store, key, vars...)
	}
}

func strv(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}

func fmtBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func fmtDurationMS(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	seconds := ms / 1000
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func cfgValue[T any](store *appstate.Store, read func(*config.AppConfig) T) (T, bool) {
	var zero T
	if store.Services == nil || store.Services.Config == nil {
		return zero, false
	}
	cfg := store.Services.Config.Config()
	return read(&cfg), true
}

func cfgSig[T comparable](store *appstate.Store, fallback T, read func(*config.AppConfig) T) *ui.Signal[T] {
	value := ui.NewSignal(fallback)
	if configured, ok := cfgValue(store, read); ok {
		value.Set(configured)
	}
	return value
}

func persistConfig(store *appstate.Store, action string, mutate func(*config.AppConfig)) {
	if store.Services == nil || store.Services.Config == nil {
		return
	}
	if err := store.Services.Config.Update(mutate); err != nil {
		store.ReportError(action, err)
	}
}

func runList[T any](store *appstate.Store, label string, fetch func(context.Context) ([]T, error), set func([]T)) {
	store.RunValue(label, func(ctx context.Context) (any, error) { return fetch(ctx) }, func(value any) {
		if items, ok := value.([]T); ok {
			set(items)
		}
	})
}

func svcTask(store *appstate.Store, label string, run func(context.Context) error, refresh func()) {
	store.Run(tr(store, label), func(ctx context.Context) error {
		if err := run(ctx); err != nil {
			return err
		}
		if refresh != nil {
			refresh()
		}
		return nil
	})
}

func pickFolder(_ *appstate.Store, title string, onPicked func(string)) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, Directory: true})
		if err == nil && len(paths) > 0 {
			onPicked(paths[0])
		}
	}()
}

func confirm(store *appstate.Store, title, message, confirmLabel string, danger bool, onConfirm func()) {
	store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogConfirmation, Confirmation: &appstate.ConfirmationDialog{
		Title: title, Message: message, ConfirmLabel: confirmLabel, CancelLabel: tr(store, "common.cancel"), Danger: danger, OnConfirm: onConfirm,
	}})
}

func byteProgress(downloaded, total *uint64) any {
	if downloaded != nil && total != nil && *total > 0 {
		d, t := *downloaded, *total
		return func() float64 { return float64(d) / float64(t) }
	}
	return nil
}

// settingsSection is the single shared card shape used by the settings pages.
func settingsSection(store *appstate.Store, theme uikit.Theme, titleKey, descriptionKey string, bodies ...func()) {
	card := uikit.Card(theme).Style(style.Width(style.Fill))
	card.Children(func() {
		uikit.SectionHeader(theme, trd(store, titleKey))
		if descriptionKey != "" {
			uikit.CompactDescription(theme, trd(store, descriptionKey))
		}
		for _, body := range bodies {
			body()
		}
	})
}

// settingToggle renders one accessible switch plus reactive copy and returns
// its signal. apply is wired by the caller because most settings also update
// store state or services.
func settingToggle(store *appstate.Store, theme uikit.Theme, initial bool, labelKey, descriptionKey string, apply func(bool)) *ui.Signal[bool] {
	on := ui.NewSignal(initial)
	col := ui.Column().Style(style.Gap(3))
	col.Children(func() {
		row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
		row.Children(func() {
			ui.Switch(on, "").Label(tr(store, labelKey))
			ui.Text(trd(store, labelKey)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		})
		if descriptionKey != "" {
			uikit.CompactDescription(theme, trd(store, descriptionKey))
		}
	})
	ui.Watch(on.Get, func(value, _ bool) { apply(value) })
	return on
}

func smallButton[V ui.StringValue](theme uikit.Theme, label V, icon uikit.IconName, onClick func()) ui.Element {
	return uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: icon, OnClick: onClick})
}

func detailRow[V ui.StringValue](theme uikit.Theme, label string, value V) {
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(theme.Spacing.MD))
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextSubtle), style.Width(150), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
	})
}

func labeledField(store *appstate.Store, theme uikit.Theme, labelKey string, value *ui.Signal[string], placeholder string) {
	col := ui.Column().Style(style.Gap(3))
	col.Children(func() {
		uikit.CompactFieldLabel(theme, trd(store, labelKey))
		uikit.TextField(theme, value, placeholder).Style(style.Width(style.Fill))
	})
}

type settingChoice struct {
	title, description, status func() string
	selected                   func() bool
	onClick                    func()
}

// choiceButtons renders a wrapping set of selectable setting cards.
func choiceButtons(theme uikit.Theme, choices ...settingChoice) {
	row := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Wrap(true), style.Width(style.Fill))
	row.Children(func() {
		for _, choice := range choices {
			uikit.CompactChoiceButton(theme, choice.title, choice.description, choice.status, choice.selected, choice.onClick)
		}
	})
}

type enumChoice[T comparable] struct {
	value                    T
	titleKey, descriptionKey string
}

// enumConfigChoices renders a card-choice group bound to one config value.
func enumConfigChoices[T comparable](store *appstate.Store, theme uikit.Theme, fallback T, read func(*config.AppConfig) T, action string, write func(*config.AppConfig, T), choices ...enumChoice[T]) *ui.Signal[T] {
	selected := cfgSig(store, fallback, read)
	items := make([]settingChoice, 0, len(choices))
	for _, choice := range choices {
		choice := choice
		items = append(items, settingChoice{
			trd(store, choice.titleKey), trd(store, choice.descriptionKey), nil,
			func() bool { return selected.Get() == choice.value },
			func() {
				selected.Set(choice.value)
				persistConfig(store, action, func(c *config.AppConfig) { write(c, choice.value) })
			},
		})
	}
	choiceButtons(theme, items...)
	return selected
}

func showInput(store *appstate.Store, title, message, value, placeholder, submitLabel string, onSubmit func(string)) {
	store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogInput, Input: &appstate.InputDialog{
		Title: title, Message: message, Value: value, Placeholder: placeholder, SubmitLabel: submitLabel, OnSubmit: onSubmit,
	}})
}

func dialogOpen(store *appstate.Store) *ui.Signal[bool] {
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(value, _ bool) {
		if !value {
			store.CloseDialog()
		}
	})
	return open
}

func modal(store *appstate.Store, title string, width float32, body, footer func()) {
	uikit.Modal(themeOf(store), dialogOpen(store), title, width, body, footer)
}

func closeDialogButton[V ui.StringValue](store *appstate.Store, theme uikit.Theme, label V) {
	uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() }})
}

func cancelConfirmButtons(store *appstate.Store, theme uikit.Theme, confirmLabel string, danger bool, onConfirm func()) {
	closeDialogButton(store, theme, trd(store, "common.cancel"))
	variant := uikit.ButtonPrimary
	if danger {
		variant = uikit.ButtonDanger
	}
	uikit.Button(theme, confirmLabel, uikit.ButtonOptions{Variant: variant, OnClick: onConfirm})
}

func resolveRemoteConflict(store *appstate.Store, keepLocal bool) {
	if store.Services == nil || store.Services.Remote == nil || store.Services.Config == nil {
		return
	}
	cfg := store.Services.Config.Config()
	if cfg.ActiveLibraryID == nil {
		return
	}
	libraryID := *cfg.ActiveLibraryID
	service := store.Services.Remote
	store.Run("Resolve remote conflict", func(ctx context.Context) error {
		if err := service.Resolve(ctx, libraryID, keepLocal); err != nil {
			return err
		}
		store.RefreshRemote()
		return nil
	})
}

func setICloudDriveEnabled(store *appstate.Store, enabled bool, moveActive bool) {
	if store.Services == nil || store.Services.Remote == nil || store.Services.SourceHost == nil || store.Services.Config == nil {
		return
	}
	store.Run("Update iCloud Drive", func(ctx context.Context) error {
		cfgDir := store.Services.Config.Dir()
		if enabled {
			if _, err := store.Services.Remote.EnableICloudDrive(ctx, moveActive); err != nil {
				return err
			}
			target := remote.ICloudDriveSourcesRoot()
			if target == "" {
				return errors.New("iCloud Drive is not available")
			}
			if err := store.Services.SourceHost.MoveDataRoot(target, true); err != nil {
				return err
			}
		} else {
			target := filepath.Join(cfgDir, config.StreamingSourcesDirName)
			if err := store.Services.SourceHost.MoveDataRoot(target, false); err != nil {
				return err
			}
		}
		if err := store.Services.Config.Update(func(c *config.AppConfig) { c.StreamingSourcesICloud = enabled }); err != nil {
			return err
		}
		store.RefreshLibrary()
		store.RefreshStreaming()
		return nil
	})
}
