package settings

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/apple"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// appleAccounts is the Apple account manager of the online sources page:
// native Apple ID sign-in is what makes member audio playable, so accounts
// are added here rather than inside any one source.
func appleAccounts(store *appstate.Store, theme uikit.Theme) {
	if store.Services == nil || store.Services.Apple == nil {
		return
	}
	provider := store.Services.Apple
	initial := provider.Accounts()
	accounts := ui.NewSignalFunc(initial, nil)
	musicKitAvailable := provider.MusicKitAvailable()
	musicKitSession := ui.NewSignalFunc(provider.MusicKitSession(), nil)
	subscriptions := ui.NewSignalFunc[map[string]apple.Subscription](nil, nil)
	itunesCounts := ui.NewSignalFunc[map[string]int](nil, nil)
	adding := ui.NewSignal(false)
	confirming := ui.NewSignal[*confirmRequest](nil)

	probeAccountDetails := func(list []apple.Account, force bool) {
		for _, account := range list {
			id := account.ID
			if force || subscriptions.Peek()[id].State == "" {
				store.RunValue(tr(store, "settings.apple.refresh"), func(ctx context.Context) (any, error) {
					status, err := provider.SubscriptionStatus(ctx, id)
					if err != nil {
						return nil, nil
					}
					return map[string]apple.Subscription{id: status}, nil
				}, func(value any) {
					entry, _ := value.(map[string]apple.Subscription)
					for key, status := range entry {
						merged := map[string]apple.Subscription{}
						for k, v := range subscriptions.Peek() {
							merged[k] = v
						}
						merged[key] = status
						subscriptions.Set(merged)
					}
				})
			}
			if _, ok := itunesCounts.Peek()[id]; force || !ok {
				store.RunValue(tr(store, "settings.apple.refresh"), func(ctx context.Context) (any, error) {
					tracks, err := provider.CloudLibraryTracks(ctx, id, force)
					if err != nil {
						return nil, nil
					}
					return map[string]int{id: len(tracks)}, nil
				}, func(value any) {
					entry, _ := value.(map[string]int)
					for key, count := range entry {
						merged := map[string]int{}
						for k, v := range itunesCounts.Peek() {
							merged[k] = v
						}
						merged[key] = count
						itunesCounts.Set(merged)
					}
				})
			}
		}
	}
	refreshITunes := func() {
		if store.Services != nil && store.Services.SourceHost != nil {
			store.Run(tr(store, "settings.apple.refresh"), func(ctx context.Context) error {
				_ = store.Services.SourceHost.RefreshSource(ctx, "itunes")
				store.RefreshStreaming()
				return nil
			})
		} else {
			store.RefreshStreaming()
		}
	}
	refresh := func() {
		list := provider.Accounts()
		accounts.Set(list)
		probeAccountDetails(list, false)
		refreshITunes()
	}
	forceRefresh := func() {
		list := provider.Accounts()
		accounts.Set(list)
		probeAccountDetails(list, true)
		refreshITunes()
	}
	probeAccountDetails(initial, false)

	section(store, "settings.apple.title", func() {
		ui.Text(trd(store, "settings.apple.description")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3), style.Padding(0, 0, 4, 0))
		if musicKitAvailable {
			ui.Dynamic(func() {
				appleMusicKitRow(store, provider, musicKitSession.Get(), func(next *apple.MusicKitSession) {
					musicKitSession.Set(next)
					refreshITunes()
				})
			})
		}
		ui.Dynamic(func() {
			list := accounts.Get()
			if len(list) == 0 {
				ui.Text(trd(store, "settings.apple.empty")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.Padding(4, 0, 4, 0))
				return
			}
			subs := subscriptions.Get()
			counts := itunesCounts.Get()
			for _, account := range list {
				count, hasCount := counts[account.ID]
				appleAccountRow(store, theme, provider, account, subscriptionKey(subs[account.ID]), count, hasCount, confirming, refresh)
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
			ui.Show(func() bool { return len(accounts.Get()) > 0 }, func() {
				uikit.PlainButton(trd(store, "catalog.streaming.refresh")).OnClick(forceRefresh)
			})
			uikit.PlainButton(trd(store, "settings.apple.addAccount")).OnClick(func() { adding.Set(true) })
		})
	})

	appleLoginDialog(store, provider, adding, refresh)
	localConfirmDialog(store, confirming)
}

func appleMusicKitRow(store *appstate.Store, provider *apple.Provider, session *apple.MusicKitSession, onChanged func(*apple.MusicKitSession)) {
	ui.Row().Role(ui.RoleGroup).Label(tr(store, "settings.apple.musicKitTitle")).Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Text(trd(store, "settings.apple.musicKitTitle")).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
			detailStyle := []style.Attr{style.FontSize(11), style.TextColor(style.Palette.TextMuted)}
			if session != nil && session.UserToken != "" {
				ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
					if session.Storefront != "" {
						ui.Text(session.Storefront).Style(detailStyle...)
						ui.Text("·").Style(detailStyle...)
					}
					ui.Text(trd(store, "settings.apple.musicKitConnected")).Style(detailStyle...)
				})
			} else {
				ui.Text(trd(store, "settings.apple.musicKitHint")).Style(detailStyle...)
			}
		})
		if session != nil && session.UserToken != "" {
			textButton(trd(store, "settings.apple.musicKitDisconnect"), func() {
				store.Run(tr(store, "settings.apple.musicKitDisconnect"), func(_ context.Context) error {
					if err := provider.DisconnectMusicKit(); err != nil {
						return err
					}
					onChanged(nil)
					return nil
				})
			})
		} else {
			textButton(trd(store, "settings.apple.musicKitAuthorize"), func() {
				store.RunValue(tr(store, "settings.apple.musicKitAuthorize"), func(ctx context.Context) (any, error) {
					return provider.AuthorizeMusicKit(ctx)
				}, func(value any) {
					if next, ok := value.(*apple.MusicKitSession); ok && next != nil {
						onChanged(next)
					}
				})
			})
		}
	})
}

func subscriptionKey(status apple.Subscription) string {
	switch {
	case status.Active != nil && *status.Active:
		return "settings.apple.subscriptionActive"
	case status.State == "expired":
		return "settings.apple.subscriptionExpired"
	case status.Active != nil && !*status.Active:
		return "settings.apple.subscriptionInactive"
	default:
		return ""
	}
}

func appleAccountRow(store *appstate.Store, theme uikit.Theme, provider *apple.Provider, account apple.Account, subKey string, itunesCount int, hasITunesCount bool, confirming *ui.Signal[*confirmRequest], refresh func()) {
	ui.Row().Role(ui.RoleGroup).Label(account.Name).Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(account.Name).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
				if account.Default {
					ui.Text(trd(store, "settings.apple.defaultBadge")).Style(style.FontSize(10), style.TextColor(style.Palette.Accent))
				}
			})
			ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
				shown := false
				separator := func() {
					if shown {
						ui.Text("·").Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
					}
					shown = true
				}
				detailStyle := []style.Attr{style.FontSize(11), style.TextColor(style.Palette.TextMuted)}
				if account.Region != "" {
					separator()
					ui.Text(account.Region).Style(detailStyle...)
				}
				if subKey != "" {
					separator()
					ui.Text(trd(store, subKey)).Style(detailStyle...)
				}
				if hasITunesCount && itunesCount > 0 {
					separator()
					ui.Text(trd(store, "settings.apple.itunesSongCount", map[string]any{"count": itunesCount})).Style(detailStyle...)
				}
				if !account.Ready {
					separator()
					ui.Text(trd(store, "settings.apple.signInAgain")).Style(detailStyle...)
				}
			})
		})
		if !account.Default {
			textButton(trd(store, "settings.apple.setDefault"), func() {
				store.RunValue(tr(store, "settings.apple.setDefault"), func(_ context.Context) (any, error) {
					return nil, provider.SetDefaultAccount(account.ID)
				}, func(any) {
					refresh()
				})
			})
		}
		textButton(trd(store, "settings.apple.remove"), func() {
			confirming.Set(&confirmRequest{
				title:        tr(store, "settings.apple.removeConfirmTitle"),
				message:      tr(store, "settings.apple.removeConfirmMessage", map[string]any{"name": account.Name}),
				confirmLabel: tr(store, "settings.apple.remove"),
				danger:       true,
				onConfirm: func() {
					store.RunValue(tr(store, "settings.apple.remove"), func(_ context.Context) (any, error) {
						return nil, provider.RemoveAccount(account.ID)
					}, func(any) {
						refresh()
					})
				},
			})
		})
	})
}

type appleLoginState struct {
	username *ui.Signal[string]
	password *ui.Signal[string]
	code     *ui.Signal[string]
	loginID  *ui.Signal[string]
	status   *ui.Signal[string]
	busy     *ui.Signal[bool]
}

func appleLoginDialog(store *appstate.Store, provider *apple.Provider, adding *ui.Signal[bool], refresh func()) {
	ui.DialogFor(adding, func(open bool, panel ui.Element) {
		if !open {
			return
		}
		flow := &appleLoginState{
			username: ui.NewSignal(""),
			password: ui.NewSignal(""),
			code:     ui.NewSignal(""),
			loginID:  ui.NewSignal(""),
			status:   ui.NewSignal(""),
			busy:     ui.NewSignal(false),
		}
		panel.Label(tr(store, "settings.apple.signInTitle")).Style(style.Width(380), style.MaxWidth(380), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(trd(store, "settings.apple.signInTitle")).Style(style.FontSize(15), style.FontWeight(style.Semibold))

		cancel := func() {
			if id := flow.loginID.Peek(); id != "" {
				provider.CancelLogin(id)
			}
			adding.Set(false)
		}

		ui.Dynamic(func() {
			if flow.loginID.Get() == "" {
				ui.Text(trd(store, "settings.apple.signInDescription")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
				field(store, "settings.apple.appleID", flow.username, "name@example.com")
				ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
					ui.Text(trd(store, "settings.apple.password")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
					ui.TextInput(flow.password).Password(true).Autofill(ui.AutofillPassword).Label(tr(store, "settings.apple.password")).Style(style.Width(style.Fill), uikit.Tactilely(uikit.Well))
				})
			} else {
				ui.Text(trd(store, "settings.apple.twoFactorDescription")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
				ui.TextInput(flow.code).Placeholder("123456").Label(tr(store, "settings.apple.verificationCode")).Style(style.Width(style.Fill), uikit.Tactilely(uikit.Well)).Focus()
			}
		})

		ui.Show(func() bool { return flow.status.Get() != "" }, func() {
			ui.Text(flow.status.Get).Role(ui.RoleAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.LineHeight(1.3))
		})

		submit := func() {
			if flow.busy.Peek() {
				return
			}
			if id := flow.loginID.Peek(); id != "" {
				code := strings.TrimSpace(flow.code.Peek())
				if code == "" {
					return
				}
				flow.busy.Set(true)
				flow.status.Set("")
				store.RunValue(tr(store, "settings.apple.signingIn"), func(ctx context.Context) (any, error) {
					result, err := provider.SubmitTwoFactor(ctx, id, code)
					return appleLoginOutcome{result, err}, nil
				}, func(value any) {
					flow.busy.Set(false)
					appleLoginDone(store, flow, adding, value, refresh)
				})
				return
			}
			username := strings.TrimSpace(flow.username.Peek())
			password := flow.password.Peek()
			if username == "" || password == "" {
				return
			}
			flow.busy.Set(true)
			flow.status.Set("")
			store.RunValue(tr(store, "settings.apple.signingIn"), func(ctx context.Context) (any, error) {
				result, err := provider.StartLogin(ctx, username, password)
				return appleLoginOutcome{result, err}, nil
			}, func(value any) {
				flow.busy.Set(false)
				flow.password.Set("")
				appleLoginDone(store, flow, adding, value, refresh)
			})
		}

		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(trd(store, "common.cancel")).OnClick(cancel)
			uikit.PrimaryButton(func() string {
				store.Locale.Get()
				if flow.busy.Get() {
					return tr(store, "settings.apple.signingIn")
				}
				if flow.loginID.Get() != "" {
					return tr(store, "settings.apple.verify")
				}
				return tr(store, "settings.apple.signIn")
			}).Disabled(func() bool {
				if flow.busy.Get() {
					return true
				}
				if flow.loginID.Get() != "" {
					return strings.TrimSpace(flow.code.Get()) == ""
				}
				return strings.TrimSpace(flow.username.Get()) == "" || flow.password.Get() == ""
			}).OnClick(submit)
		})
	})
}

func appleLoginDone(store *appstate.Store, flow *appleLoginState, adding *ui.Signal[bool], value any, refresh func()) {
	outcome, ok := value.(appleLoginOutcome)
	if !ok {
		flow.status.Set(tr(store, "settings.apple.errorSignIn"))
		return
	}
	if outcome.err != nil {
		flow.status.Set(appleLoginErrorText(store, outcome.err))
		return
	}
	switch outcome.result.Status {
	case "needs_2fa":
		flow.loginID.Set(outcome.result.LoginID)
		flow.code.Set("")
	case "logged_in":
		adding.Set(false)
		refresh()
		store.RefreshStreaming()
	default:
		flow.status.Set(tr(store, "settings.apple.errorSignIn"))
	}
}

type appleLoginOutcome struct {
	result apple.LoginResult
	err    error
}

func appleLoginErrorText(store *appstate.Store, err error) string {
	store.Locale.Get()
	switch apple.ClassifyLoginError(err) {
	case apple.LoginErrorAuthentication:
		return tr(store, "settings.apple.errorAuthentication")
	case apple.LoginErrorInvalidCode:
		return tr(store, "settings.apple.errorInvalidCode")
	case apple.LoginErrorDeviceLimit:
		return tr(store, "settings.apple.errorDeviceLimit")
	case apple.LoginErrorAccountExists:
		return tr(store, "settings.apple.errorAccountExists")
	default:
		return tr(store, "settings.apple.errorSignIn")
	}
}
