// Package settings implements the settings window, first-run setup,
// missing-library recovery, and the app's dialog and banner hosts.
package settings

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func themeOf(store *appstate.Store) uikit.Theme {
	return uikit.SettingsTheme(store.DarkMode.Peek())
}

func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		if value := store.Services.I18n.T(key, vars...); value != key {
			return value
		}
	}
	return key
}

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

func pickFolder(store *appstate.Store, title string, onPicked func(string)) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, Directory: true, CreateDirectories: true})
		if err == nil && len(paths) > 0 {
			store.Post(func() { onPicked(paths[0]) })
		}
	}()
}

func watchChanges[T comparable](compute func() T, apply func(T, T)) {
	first := true
	ui.Watch(compute, func(value, previous T) {
		if first {
			first = false
			return
		}
		apply(value, previous)
	})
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

// The settings pages are plain grouped rows, as in System Settings: no cards,
// no in-content window chrome, and controls on the trailing side.
func pageTitle(store *appstate.Store, key string) {
	theme := themeOf(store)
	ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Headline), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
}

func section(store *appstate.Store, titleKey string, body func()) {
	theme := themeOf(store)
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		if titleKey != "" {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim), style.Padding(0, 0, 6, 0))
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(body)
	})
}

func rowLabel(store *appstate.Store, key string) {
	theme := themeOf(store)
	ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
}

func settingRow(store *appstate.Store, labelKey, detailKey string, controls func()) {
	theme := themeOf(store)
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(16), style.Padding(5, 0), style.MinHeight(28))
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			rowLabel(store, labelKey)
			if detailKey != "" {
				ui.Text(trd(store, detailKey)).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			}
		})
		if controls != nil {
			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(controls)
		}
	})
}

func switchControl(store *appstate.Store, label string, on *ui.Signal[bool]) ui.Element {
	return ui.Switch(on, "").Label(label).Style(style.Padding(2, 0), style.MinHeight(24))
}

func textButton[V ui.StringValue](label V, onClick func()) ui.Element {
	return ui.Button(label).OnClick(onClick).Style(style.MinHeight(24))
}

func destructiveButton[V ui.StringValue](label V, onClick func()) ui.Element {
	return ui.Button(label).OnClick(onClick).Style(style.MinHeight(24), style.TextColor(style.Palette.Danger))
}

func moreButton(store *appstate.Store, label string, build func(*ui.Menu)) ui.Element {
	return ui.Button("…").PopoverMenuButton(build).Label(label).Tooltip(tr(store, "settings.more")).Style(style.MinWidth(28), style.MinHeight(24))
}

func field(store *appstate.Store, labelKey string, value *ui.Signal[string], placeholder string) {
	theme := themeOf(store)
	ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Text(trd(store, labelKey)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		ui.TextInput(value).Placeholder(placeholder).Label(tr(store, labelKey)).Style(style.Width(style.Fill))
	})
}

func detailLine[V ui.StringValue](label string, value V) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.Width(110), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(11), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0.01))
	})
}

func modal(store *appstate.Store, title string, width float32, body, footer func()) {
	ui.Dialog(dialogOpen(store), func(panel ui.Element) {
		panel.Label(title).Style(style.Width(width), style.MaxWidth(width), style.Padding(18), style.Gap(12))
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		if body != nil {
			ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(body)
		}
		if footer != nil {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(footer)
		}
	})
}

func closeDialogButton[V ui.StringValue](store *appstate.Store, label V) {
	ui.Button(label).OnClick(func() { store.CloseDialog() })
}

func byteProgress(downloaded, total *uint64) any {
	if downloaded != nil && total != nil && *total > 0 {
		d, t := *downloaded, *total
		return func() float64 { return float64(d) / float64(t) }
	}
	return nil
}

type confirmRequest struct {
	title, message, confirmLabel string
	danger                       bool
	onConfirm                    func()
}

type inputRequest struct {
	title, message, value, placeholder, submitLabel string
	onSubmit                                        func(string)
}

func localConfirmDialog(store *appstate.Store, signal *ui.Signal[*confirmRequest]) {
	ui.DialogFor(signal, func(request *confirmRequest, panel ui.Element) {
		panel.Label(request.title).Style(style.Width(400), style.MaxWidth(400), style.Padding(18), style.Gap(12))
		ui.Text(request.title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(request.message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			ui.Button(trd(store, "common.cancel")).OnClick(func() { signal.Set(nil) })
			confirm := ui.PrimaryButton(request.confirmLabel)
			if request.danger {
				confirm = ui.Button(request.confirmLabel).Style(style.TextColor(style.Palette.Danger))
			}
			confirm.OnClick(func() {
				signal.Set(nil)
				if request.onConfirm != nil {
					request.onConfirm()
				}
			})
		})
	})
}

func localInputDialog(store *appstate.Store, signal *ui.Signal[*inputRequest]) {
	ui.DialogFor(signal, func(request *inputRequest, panel ui.Element) {
		panel.Label(request.title).Style(style.Width(380), style.MaxWidth(380), style.Padding(18), style.Gap(12))
		ui.Text(request.title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		if request.message != "" {
			ui.Text(request.message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		}
		value := ui.NewSignal(request.value)
		submit := func() {
			signal.Set(nil)
			if request.onSubmit != nil {
				request.onSubmit(value.Peek())
			}
		}
		ui.TextInput(value).Placeholder(request.placeholder).OnSubmit(submit).Label(request.title).Style(style.Width(style.Fill)).Focus()
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			ui.Button(trd(store, "common.cancel")).OnClick(func() { signal.Set(nil) })
			ui.PrimaryButton(strv(&request.submitLabel, tr(store, "common.save"))).OnClick(submit)
		})
	})
}

func askConfirm(signal *ui.Signal[*confirmRequest], title, message, label string, danger bool, run func()) {
	signal.Set(&confirmRequest{title: title, message: message, confirmLabel: label, danger: danger, onConfirm: run})
}
