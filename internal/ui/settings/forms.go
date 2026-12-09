package settings

// forms.go is the data-driven layer over the tree DSL: config-backed
// checkbox rows, divided section items, radio groups, key/value lists and
// the dialog footer buttons. Each helper emits the same element tree the
// hand-written pages used to; the win is that a page reads as data.

import (
	"context"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// flag is a checkbox row bound to one boolean preference: seeded from
// initial, every change runs set and persists through write.
func flag(store *uistate.AppStore, theme uikit.Theme, initial bool, labelKey, descKey, action string, set func(bool), write func(*config.AppConfig, bool)) kd {
	return func() {
		checkboxSetting(store, theme, initial, labelKey, descKey, func(v bool) {
			set(v)
			persistConfig(store, action, func(c *config.AppConfig) { write(c, v) })
		})
	}
}

// divs wraps each kid in the top-bordered column that separates items
// inside a settings card.
func divs(t th) func(...kd) kd {
	return func(kids ...kd) kd {
		out := make([]kd, len(kids))
		for i, k := range kids {
			out[i] = vc(t.div)(k)
		}
		return all(out...)
	}
}

// switchRow is the small pill switch plus its reactive label.
func switchRow(store *uistate.AppStore, t th, on *ui.Signal[bool], labelKey string) kd {
	return hr(ctr, g975)(func() { uikit.CompactSwitch(on, tr(store, labelKey), t.Theme) }, tt(store, labelKey, fs13, t.txt))
}

// kv is one label/value pair of a details list; empty value rows are kept,
// matching the hand-written dialogs.
type kv struct {
	label string
	value func() string
}

// kvRows renders kv entries through the shared kvRow layout.
func kvList(t th) func(...kv) kd {
	return func(rows ...kv) kd {
		out := make([]kd, len(rows))
		for i, r := range rows {
			r := r
			out[i] = func() { kvRow(t.Theme, r.label, r.value) }
		}
		return all(out...)
	}
}

// statRows renders right-aligned label/value lines in one g325 column.
func statRows(t th) func(...kd) kd {
	return func(rows ...kd) kd { return vc(g325)(rows...) }
}

// stat is one right-aligned label/value line.
func stat(t th, label func() string, value func() string, danger bool) kd {
	return func() { statRow(t.Theme, label, value, danger) }
}

// statK is stat for a translated label key.
func statK(store *uistate.AppStore, t th, labelKey string, value func() string, danger bool) kd {
	return stat(t, trd(store, labelKey), value, danger)
}

// actButton is a kid emitting one settings button.
func act(t th, label func() string, variant settingsButtonVariant, onClick func()) kd {
	return func() { uikit.CompactButton(t.Theme, label, variant, onClick) }
}

// actK is act for a translated label key.
func actK(store *uistate.AppStore, t th, labelKey string, variant settingsButtonVariant, onClick func()) kd {
	return act(t, trd(store, labelKey), variant, onClick)
}

// refreshRun runs act as a labeled task and triggers refresh when it
// succeeds, the dominant service-action shape of the settings pages.
func refreshRun(store *uistate.AppStore, label string, act func(ctx context.Context) error, refresh func()) func() {
	return func() {
		store.Run(tr(store, label), func(ctx context.Context) error {
			err := act(ctx)
			if err == nil && refresh != nil {
				refresh()
			}
			return err
		})
	}
}

// dlgBtn is a dialog footer button with the medium desktop metrics.
func dlgBtn[V ui.StringValue](t th, label V, variant settingsButtonVariant, onClick func()) kd {
	return func() {
		uikit.CompactButton(t.Theme, label, variant, onClick).Style(style.Padding(6.5, 13), style.MinHeight(29.25), fs13)
	}
}

// choice is one entry of a choice-button row.
type choice struct {
	title   func() string
	desc    func() string
	status  func() string
	picked  func() bool
	onClick func()
}

// choiceRow renders the two/three-up bordered choice cards in one row.
func choiceRow(t th, choices ...choice) kd {
	kids := make([]kd, len(choices))
	for i, c := range choices {
		c := c
		kids[i] = func() {
			uikit.CompactChoiceButton(t.Theme, c.title, c.desc, c.status, c.picked, c.onClick)
		}
	}
	return hr(fill, g65)(kids...)
}

// pickerButtons renders the small secondary add/open action row.
func pickerRow(kids ...kd) kd {
	return hr(g65, wrap)(kids...)
}

// sbtnK is sbtn as a kid.
func sbtnK[V ui.StringValue](t th, label V, icon uikit.IconName, onClick func()) kd {
	return func() { sbtn(t.Theme, label, icon, onClick) }
}

// gsbtnK is gsbtn as a kid.
func gsbtnK[V ui.StringValue](t th, label V, icon uikit.IconName, onClick func()) kd {
	return func() { gsbtn(t.Theme, label, icon, onClick) }
}

// field emits a muted label plus a full-width settings text field.
func field(store *uistate.AppStore, t th, labelKey string, value *ui.Signal[string], placeholder string) kd {
	return all(tt(store, labelKey, fs12, t.mut, medium), func() { uikit.CompactTextField(t.Theme, value, placeholder).Style(fill) })
}

// showInput opens the shared single-field input dialog.
func showInput(store *uistate.AppStore, title, message, value, placeholder, submitLabel string, onSubmit func(string)) {
	store.ShowDialog(uistate.ActiveDialogState{
		Kind: uistate.DialogInput, Input: &uistate.InputDialog{
			Title: title, Message: message, Value: value, Placeholder: placeholder, SubmitLabel: submitLabel, OnSubmit: onSubmit}})
}

// dlgS opens one modal shell with the exact chrome metrics, deriving theme
// and the close-wiring open signal from the store.
func dlgS(store *uistate.AppStore, title string, width, radius, alpha, pad float32, body, footer kd) {
	uikit.CompactModalShellExact(themeOf(store), dialogOpen(store), title, width, radius, alpha, pad, body, footer)
}

// footCancelConfirm is the standard cancel/confirm dialog footer.
func footCancelConfirm(store *uistate.AppStore, t th, confirmLabel string, danger bool, onConfirm func()) kd {
	return func() {
		uikit.CompactButton(t.Theme, trd(store, "common.cancel"), settingsButtonSecondary, func() { store.CloseDialog() }).Style(style.Padding(6.5, 13), style.MinHeight(29.25), fs13)
		if onConfirm != nil {
			variant := settingsButtonPrimary
			if danger {
				variant = settingsButtonDangerSolid
			}
			uikit.CompactButton(t.Theme, confirmLabel, variant, onConfirm)
		}
	}
}

// cancelBtn is the secondary cancel/close footer button.
func cancelBtn(store *uistate.AppStore, t th, label func() string) kd {
	return func() {
		uikit.CompactButtonEx(t.Theme, label, uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() }})
	}
}

// svcTask runs fn as a labeled store task when the needed service is wired,
// triggering refresh when the task succeeds. It collapses the dominant
// action shape of the settings pages: nil-guard, task, refresh-on-success.
func svcTask(store *uistate.AppStore, label string, fn func(context.Context) error, refresh func()) {
	store.Run(tr(store, label), func(ctx context.Context) error {
		err := fn(ctx)
		if err == nil && refresh != nil {
			refresh()
		}
		return err
	})
}
