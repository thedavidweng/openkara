// Package settings implements the settings window, first-run setup,
// missing-library recovery, and the app's dialog and banner hosts.
package settings

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func themeOf(store *appstate.Store) uikit.Theme {
	return uikit.AdaptiveSettingsTheme()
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
	return store.TD(key, vars...)
}

func trCount(store *appstate.Store, key string, count int, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		if value := store.Services.I18n.TCount(key, count, vars...); value != key {
			return value
		}
	}
	return key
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

func cfgValue[T any](store *appstate.Store, read func(*config.AppConfig) T) (T, bool) {
	var zero T
	if store.Services == nil || store.Services.Config == nil {
		return zero, false
	}
	cfg := store.Services.Config.Config()
	return read(&cfg), true
}

func cfgSig[T comparable](store *appstate.Store, fallback T, read func(*config.AppConfig) T) *ui.Signal[T] {
	if configured, ok := cfgValue(store, read); ok {
		return ui.NewSignal(configured)
	}
	return ui.NewSignal(fallback)
}

func persistConfig(store *appstate.Store, action string, mutate func(*config.AppConfig)) error {
	if store.Services == nil || store.Services.Config == nil {
		return nil
	}
	if err := store.Services.Config.Update(mutate); err != nil {
		store.ReportError(action, err)
		return err
	}
	return nil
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
		err := run(ctx)
		if refresh != nil {
			refresh()
		}
		return err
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

// The settings pages are plain grouped rows, as in System Settings: no cards,
// no in-content window chrome, and controls on the trailing side.
func pageTitle(store *appstate.Store, key string) {
	theme := themeOf(store)
	ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Headline), style.FontWeight(style.Semibold), style.TextColor(theme.Text)).Role(ui.RoleHeading).Level(1)
}

func section(store *appstate.Store, titleKey string, body func()) {
	theme := themeOf(store)
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		if titleKey != "" {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim), style.Padding(0, 0, 6, 0)).Role(ui.RoleHeading).Level(2)
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(2), uikit.Tactilely(uikit.Panel, style.Padding(8, 14), style.Radius(10))).Children(body)
	})
}

func rowLabel(store *appstate.Store, key string) {
	theme := themeOf(store)
	ui.Text(trd(store, key)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
}

func settingRow(store *appstate.Store, labelKey, detailKey string, controls func()) {
	settingRowDetail(store, labelKey, func() string {
		if detailKey == "" {
			return ""
		}
		return tr(store, detailKey)
	}, controls)
}

func settingRowDetail(store *appstate.Store, labelKey string, detail func() string, controls func()) {
	theme := themeOf(store)
	originalDetail := detail
	detail = func() string {
		store.Locale.Get()
		return originalDetail()
	}
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(16), style.Padding(5, 0), style.MinHeight(28))
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			rowLabel(store, labelKey)
			ui.Show(func() bool { return detail() != "" }, func() {
				ui.Text(detail).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			})
		})
		if controls != nil {
			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(controls)
		}
	})
}

func switchControl(store *appstate.Store, label string, on *ui.Signal[bool]) {
	uikit.Switch(themeOf(store), on, label, nil)
}

func textButton[V ui.StringValue](label V, onClick func()) ui.Element {
	return uikit.PlainButton(label).OnClick(onClick).Style(style.MinHeight(24))
}

func destructiveButton[V ui.StringValue](label V, onClick func()) ui.Element {
	return uikit.PlainButton(label).OnClick(onClick).Style(style.MinHeight(24), style.TextColor(style.Palette.Danger))
}

func moreButton(store *appstate.Store, label string, build func(*ui.Menu)) ui.Element {
	return ui.Button("…").PopoverMenuButton(build).Label(label).Tooltip(tr(store, "settings.more")).Style(style.MinWidth(28), style.MinHeight(24), uikit.Tactilely(uikit.Raised))
}

func field(store *appstate.Store, labelKey string, value *ui.Signal[string], placeholder string) {
	theme := themeOf(store)
	ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Text(trd(store, labelKey)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		ui.TextInput(value).Placeholder(placeholder).Label(tr(store, labelKey)).Style(style.Width(style.Fill), uikit.Tactilely(uikit.Well))
	})
}

func detailLine[V ui.StringValue](label string, value V) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.Width(110), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(11), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0.01))
	})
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
	expectedValue, mismatchHint                     string
	linkLabel, linkURL                              string
	onSubmit                                        func(string)
}

func localConfirmDialog(store *appstate.Store, signal *ui.Signal[*confirmRequest]) {
	ui.DialogFor(signal, func(request *confirmRequest, panel ui.Element) {
		panel.Label(request.title).Style(style.Width(400), style.MaxWidth(400), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(request.title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(request.message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(trd(store, "common.cancel")).OnClick(func() { signal.Set(nil) })
			var confirm ui.Element
			if request.danger {
				confirm = uikit.PlainButton(request.confirmLabel).Style(uikit.Destructive)
			} else {
				confirm = uikit.PrimaryButton(request.confirmLabel)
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
		panel.Label(request.title).Style(style.Width(380), style.MaxWidth(380), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(request.title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		if request.message != "" {
			ui.Text(request.message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		}
		if request.linkURL != "" {
			ui.Link(request.linkLabel, request.linkURL).Style(style.FontSize(12))
		}
		value := ui.NewSignal(request.value)
		canSubmit := func() bool {
			trimmed := strings.TrimSpace(value.Get())
			if trimmed == "" {
				return false
			}
			return request.expectedValue == "" || trimmed == request.expectedValue
		}
		submit := func() {
			if !canSubmit() {
				return
			}
			input := strings.TrimSpace(value.Peek())
			signal.Set(nil)
			if request.onSubmit != nil {
				request.onSubmit(input)
			}
		}
		ui.TextInput(value).Placeholder(request.placeholder).OnSubmit(submit).Label(request.title).Style(style.Width(style.Fill)).Focus()
		ui.Show(func() bool {
			trimmed := strings.TrimSpace(value.Get())
			return request.expectedValue != "" && trimmed != "" && trimmed != request.expectedValue && request.mismatchHint != ""
		}, func() {
			ui.Text(request.mismatchHint).Role(ui.RoleAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.LineHeight(1.3))
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(trd(store, "common.cancel")).OnClick(func() { signal.Set(nil) })
			uikit.PrimaryButton(strv(&request.submitLabel, tr(store, "common.save"))).Disabled(func() bool { return !canSubmit() }).OnClick(submit)
		})
	})
}

func askConfirm(signal *ui.Signal[*confirmRequest], title, message, label string, danger bool, run func()) {
	signal.Set(&confirmRequest{title: title, message: message, confirmLabel: label, danger: danger, onConfirm: run})
}
