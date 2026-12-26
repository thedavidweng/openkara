package shell

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// ToastHost renders store notifications in the same bottom-right surface the
// web UI used for calm, dismissible messages.
func ToastHost(store *appstate.Store) ui.Element {
	theme := uikit.AdaptiveTheme()
	root := ui.Column().Style(
		style.Position(style.Absolute), style.Right(16), style.Bottom(96), style.Width(320), style.Gap(8), style.ZIndex(100),
	)
	root.Children(func() {
		ui.Dynamic(func() {
			for _, request := range store.PhoneRemote.Get().MicRequests {
				micRequestCard(store, theme, request)
			}
		})
		ui.Dynamic(func() {
			for _, toast := range store.Toasts.Get() {
				toastCard(store, theme, toast)
			}
		})
	})
	return root
}

// micRequestCard stays until the host answers, and does not cover the stage.
func micRequestCard(store *appstate.Store, theme uikit.Theme, request model.GuestMicRequest) {
	title := tr(store, "settings.phoneRemote.micRequestUnnamed")
	if request.Name != "" {
		title = tr(store, "settings.phoneRemote.micRequest", map[string]any{"name": request.Name})
	}
	ui.Row().Role(ui.RoleAlert).Label(title).Style(
		style.Width(style.Fill), style.Align(style.Start), style.Gap(10), style.Padding(10, 12),
		style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Shadow(theme.Shadow), uikit.Notice,
	).Children(func() {
		ui.Box().Style(style.Width(14), style.Align(style.Center)).Children(func() {
			uikit.Icon(uikit.IconMic, 14).Style(style.TextColor(theme.Info))
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Wrap(true))
			ui.Text(tr(store, "settings.phoneRemote.micRequestBody")).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			ui.Row().Style(style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
				uikit.PrimaryButton(tr(store, "settings.phoneRemote.micRequestAllow")).OnClick(func() { store.AnswerGuestMic(request.ID, true) })
				uikit.PlainButton(tr(store, "settings.phoneRemote.micRequestDeny")).OnClick(func() { store.AnswerGuestMic(request.ID, false) })
			})
		})
	})
}

func toastCard(store *appstate.Store, theme uikit.Theme, toast appstate.ToastNotification) ui.Element {
	color, icon := theme.Info, uikit.IconInfo
	switch toast.Kind {
	case appstate.ToastError:
		color, icon = theme.Danger, uikit.IconWarning
	case appstate.ToastWarning:
		color, icon = theme.Warning, uikit.IconWarning
	case appstate.ToastSuccess:
		color, icon = theme.Success, uikit.IconCheck
	}
	role := ui.RoleStatus
	if toast.Kind == appstate.ToastError || toast.Kind == appstate.ToastWarning {
		role = ui.RoleAlert
	}
	card := ui.Row().Role(role).Label(toast.Title).Style(
		style.Width(style.Fill), style.Align(style.Start), style.Gap(10), style.Padding(10, 12),
		style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Shadow(theme.Shadow), uikit.Notice,
	)
	card.Children(func() {
		ui.Box().Style(style.Width(14), style.Align(style.Center)).Children(func() {
			uikit.Icon(icon, 14).Style(style.TextColor(color))
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
			ui.Text(toast.Title).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.Text))
			if toast.Message != "" {
				ui.Text(toast.Message).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			}
			if toast.Kind == appstate.ToastProgress {
				if toast.Indeterminate {
					ui.ProgressBar(-1.0).Label(toast.Title).Style(style.Width(style.Fill), style.Margin(4, 0, 0, 0))
				} else {
					ui.ProgressBar(toast.Progress).Label(toast.Title).Style(style.Width(style.Fill), style.Margin(4, 0, 0, 0))
				}
			}
			if toast.Action != nil {
				// The action wears the tactile face in either look: it is the
				// one thing on the card to press, and it previews the tactile
				// design the intro offers.
				ui.Button(toast.ActionLabel).Style(style.AlignSelf(style.Start), style.MinHeight(24), style.Padding(0, 10), style.Margin(6, 0, 0, 0), style.Radius(6),
					style.FontSize(11), style.FontWeight(style.Medium), uikit.EmphasisAccent).OnClick(func() {
					toast.Action()
					store.DismissToast(toast.ID)
				})
			}
			if toast.Kind == appstate.ToastError {
				ui.Row().Style(style.Gap(12), style.Padding(3, 0, 0, 0)).Children(func() {
					if toast.RetryAction != nil {
						ui.Button(store.TD("common.tryAgain")).Style(style.FontSize(11), style.TextColor(theme.Accent), style.Background(style.Transparent), style.BorderWidth(0), style.Padding(0), style.MinHeight(24)).OnClick(func() {
							toast.RetryAction()
							store.DismissToast(toast.ID)
						})
					}
					ui.Button(store.TD("settings.about.copyDebugInfo")).Style(style.FontSize(11), style.TextColor(theme.Accent), style.Background(style.Transparent), style.BorderWidth(0), style.Padding(0), style.MinHeight(24)).OnClick(func() {
						appstate.CopyDebugInfoWithError(store, nil, toast.Title, toast.Message)
					})
				})
			}
		})
		close := ui.Button("").Label(tr(store, "common.close")).Style(
			style.Width(24), style.Height(24), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
			style.Radius(4), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDimmer),
			style.Hover(style.TextColor(theme.Text)),
		)
		close.OnClick(func() { store.DismissToast(toast.ID) }).Children(func() { uikit.Icon(uikit.IconClose, 12) })
	})
	return card
}
