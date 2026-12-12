package settings

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type onboardingLocale struct{ code, name string }

func supportedLocales(store *appstate.Store) []onboardingLocale {
	if store.Services != nil && store.Services.I18n != nil {
		items := store.Services.I18n.SupportedLocales()
		locales := make([]onboardingLocale, 0, len(items))
		for _, item := range items {
			locales = append(locales, onboardingLocale{item.Code, item.NativeName})
		}
		for i, locale := range locales {
			if locale.code == "en" && i != 0 {
				copy(locales[1:i+1], locales[:i])
				locales[0] = locale
				break
			}
		}
		return locales
	}
	return []onboardingLocale{{"en", "English"}, {"zh-CN", "简体中文"}}
}

func setLocale(store *appstate.Store, code string) {
	if store.Services != nil && store.Services.I18n != nil {
		store.Services.I18n.SetLocale(code)
	}
	if mygo.App.IsReady() && mygo.App.ChosenLocale() != code {
		mygo.App.SetLocale(code)
	}
	store.Locale.Set(code)
	persistConfig(store, tr(store, "settings.language.label"), func(c *config.AppConfig) { c.Language = &code })
}

func centeredView(width float32, body func()) ui.Element {
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Background(style.Palette.Background))
	root.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(width), style.Padding(24), style.Gap(18)).Children(body)
	})
	return root
}

// LibrarySetupView is first-run setup: language, library location, separation
// mode, done. It never requires an account; cloud libraries are only a choice
// in the same Add library flow used by Settings.
func LibrarySetupView(store *appstate.Store) ui.Element {
	step := ui.NewSignal(0)
	remoteSetup := ui.NewSignal(false)
	mode := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) })
	return centeredView(520, func() {
		ui.Dynamic(func() {
			switch step.Get() {
			case 0:
				setupLanguageStep(store, step)
			case 1:
				ui.Dynamic(func() {
					if remoteSetup.Get() {
						setupRemoteProviderStep(store, step, remoteSetup)
						return
					}
					ui.Text(trd(store, "setup.welcome")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
					ui.Text(trd(store, "setup.description")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
					ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						setupLibraryChoice(store, "setup.createNew", "setup.createNewDescription", func() {
							pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
								addLocalLibrary(store, path, false, func() { step.Set(2) })
							})
						})
						setupLibraryChoice(store, "setup.openExisting", "setup.openExistingDescription", func() {
							pickFolder(store, tr(store, "setup.dialogTitleOpen"), func(path string) {
								addLocalLibrary(store, path, false, func() { step.Set(2) })
							})
						})
						setupLibraryChoice(store, "setup.useRemoteRepository", "setup.openRemoteLibraryDescription", func() { remoteSetup.Set(true) })
					})
					ui.Row().Style(style.Width(style.Fill)).Children(func() {
						ui.Button(trd(store, "setup.back")).OnClick(func() { step.Set(0) })
					})
				})
			case 2:
				ui.Text(trd(store, "setup.chooseStemMode")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
				ui.Text(trd(store, "setup.stemModeDescription")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
				choice := ui.NewSignal(1)
				if mode.Peek() == string(model.StemModeTwo) {
					choice.Set(0)
				}
				ui.Segmented(choice, tr(store, "settings.stemMode.twoStem"), tr(store, "settings.stemMode.fourStem")).Label(tr(store, "setup.chooseStemMode"))
				ui.Text(trd(store, "setup.modelDownloadHint")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween)).Children(func() {
					ui.Button(trd(store, "setup.back")).OnClick(func() { step.Set(1) })
					ui.PrimaryButton(trd(store, "setup.continue")).OnClick(func() {
						value := model.StemModeFour
						if choice.Peek() == 0 {
							value = model.StemModeTwo
						}
						persistConfig(store, tr(store, "setup.chooseStemMode"), func(c *config.AppConfig) { c.StemMode = &value })
						if store.Services != nil && store.Services.Separator != nil {
							store.Services.Separator.SetStemMode(value)
						}
						step.Set(3)
					})
				})
			default:
				ui.Text(trd(store, "setup.doneTitle")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
				ui.Text(trd(store, "setup.doneDescription")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
					ui.PrimaryButton(trd(store, "setup.getStarted")).OnClick(func() { store.ActiveView.Set(appstate.ViewLibrary) })
				})
			}
		})
	})
}

func setupLibraryChoice(store *appstate.Store, titleKey, descriptionKey string, onClick func()) {
	ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Focusable().OnClick(onClick).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(9, 11), style.Radius(8), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
			ui.Text(trd(store, descriptionKey)).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		})
	})
}

func setupRemoteProviderStep(store *appstate.Store, step *ui.Signal[int], remoteSetup *ui.Signal[bool]) {
	cloud := newCloudLibraryFlow(store, func() { step.Set(2) })
	selected := ui.NewSignal("")
	ui.Text(trd(store, "setup.openRemoteLibrary")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
	ui.Text(trd(store, "setup.openRemoteLibraryDescription")).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		for _, provider := range []struct {
			id       model.RemoteProvider
			title    string
			describe string
		}{
			{model.RemoteProviderGoogleDrive, "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description"},
			{model.RemoteProviderDropbox, "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description"},
			{model.RemoteProviderWebDAV, "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description"},
		} {
			provider := provider
			setupLibraryChoice(store, provider.title, provider.describe, func() {
				selected.Set(string(provider.id))
				cloud.provider.Set(provider.id)
			})
		}
	})
	ui.Dynamic(func() {
		if selected.Get() != "" {
			cloudLibraryFlowView(store, cloud)
		}
	})
	ui.Row().Style(style.Width(style.Fill)).Children(func() {
		ui.Button(trd(store, "setup.back")).OnClick(func() { remoteSetup.Set(false) })
	})
}

func setupLanguageStep(store *appstate.Store, step *ui.Signal[int]) {
	search := ui.NewSignal("")
	locales := supportedLocales(store)
	ui.Text(trd(store, "setup.chooseLanguage")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
	ui.TextInput(search).Placeholder(tr(store, "common.search")).Label(tr(store, "common.search")).Style(style.Width(style.Fill))
	scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Height(360))
	scroll.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
			ui.For(func() []onboardingLocale {
				query := strings.ToLower(strings.TrimSpace(search.Get()))
				if query == "" {
					return locales
				}
				out := make([]onboardingLocale, 0, len(locales))
				for _, locale := range locales {
					if strings.Contains(strings.ToLower(locale.name), query) || strings.Contains(locale.code, query) {
						out = append(out, locale)
					}
				}
				return out
			}, func(locale onboardingLocale) string { return locale.code }, func(locale onboardingLocale) {
				ui.Button(locale.name).OnClick(func() {
					setLocale(store, locale.code)
					step.Set(1)
				}).Style(style.Width(style.Fill), style.Justify(style.Start), style.MinHeight(28))
			})
		})
	})
}

func runMissingLibraryRecovery(store *appstate.Store, recoveryError *ui.Signal[string], action func(context.Context) error) {
	if action == nil {
		return
	}
	recoveryError.Set("")
	go func() {
		err := action(context.Background())
		store.Post(func() {
			if err != nil {
				recoveryError.Set(err.Error())
				return
			}
			store.RefreshLibrary()
			store.RefreshRemote()
		})
	}()
}

func recoveryAction(title, description string, onClick func()) ui.Element {
	return ui.Button("").Label(title).OnClick(onClick).Style(style.Width(style.Fill), style.Padding(9, 11), style.Align(style.Start), style.Gap(2), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(8)).Children(func() {
		ui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text))
		if description != "" {
			ui.Text(description).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		}
	})
}

// MissingLibraryRecoveryView names the unavailable path and offers recovery
// without making the user inspect configuration files.
func MissingLibraryRecoveryView(store *appstate.Store) ui.Element {
	recoveryError := ui.NewSignal("")
	return centeredView(440, func() {
		ui.Text(trd(store, "libraryRecovery.title")).Style(style.FontSize(20), style.FontWeight(style.Semibold))
		ui.Text(func() string {
			if unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable; unavailable != nil {
				return unavailable.Path
			}
			return ""
		}).Style(style.FontSize(12), style.TextColor(style.Palette.Text), style.Padding(7, 9), style.Background(style.Palette.Surface), style.Radius(6))
		ui.Text(func() string {
			key := "libraryRecovery.descriptionNotFound"
			if unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable; unavailable != nil && unavailable.Reason == "not_openable" {
				key = "libraryRecovery.descriptionNotOpenable"
			}
			return tr(store, key)
		}).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
		ui.Show(func() bool { return recoveryError.Get() != "" }, func() {
			ui.Text(func() string { return recoveryError.Get() }).Role(ui.RoleAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.LineHeight(1.3))
		})
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			recoveryAction(tr(store, "libraryRecovery.retry"), tr(store, "libraryRecovery.retryDescription"), func() {
				if store.Services == nil || store.Services.Library == nil {
					return
				}
				if id := store.LibraryStatus.Peek().Registry.ActiveLibraryID; id != nil {
					runMissingLibraryRecovery(store, recoveryError, func(ctx context.Context) error {
						_, err := store.Services.Library.SelectLibrary(ctx, id)
						return err
					})
				}
			})
			recoveryAction(tr(store, "libraryRecovery.locate"), tr(store, "libraryRecovery.locateDescription"), func() {
				pickFolder(store, tr(store, "libraryRecovery.dialogTitleLocate"), func(path string) {
					runMissingLibraryRecovery(store, recoveryError, func(ctx context.Context) error {
						if store.Services == nil || store.Services.Library == nil {
							return nil
						}
						snap, err := store.Services.Library.AddLocalLibrary(ctx, path)
						if err != nil {
							return err
						}
						missingID := store.LibraryStatus.Peek().Registry.ActiveLibraryID
						if missingID != nil && snap.ActiveLibraryID != nil && *snap.ActiveLibraryID != *missingID {
							_, _ = store.Services.Library.DeleteLibrary(ctx, *missingID, false)
						}
						return nil
					})
				})
			})
			recoveryAction(tr(store, "libraryRecovery.createNew"), tr(store, "setup.createNewDescription"), func() {
				pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
					runMissingLibraryRecovery(store, recoveryError, func(ctx context.Context) error {
						if store.Services == nil || store.Services.Library == nil {
							return nil
						}
						_, err := store.Services.Library.AddLocalLibrary(ctx, path)
						return err
					})
				})
			})
		})
		ui.Dynamic(func() {
			registry := store.LibraryStatus.Get().Registry
			shown := false
			for _, lib := range registry.Libraries {
				if registry.ActiveLibraryID != nil && lib.ID == *registry.ActiveLibraryID {
					continue
				}
				lib := lib
				if !shown {
					ui.Text(trd(store, "libraryRecovery.otherLibraries")).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextColor(style.Palette.TextMuted), style.Padding(10, 0, 0, 0))
					shown = true
				}
				ui.Row().Role(ui.RoleButton).Label(lib.DisplayName).Focusable().OnClick(func() {
					runMissingLibraryRecovery(store, recoveryError, func(ctx context.Context) error {
						if store.Services == nil || store.Services.Library == nil {
							return nil
						}
						_, err := store.Services.Library.SelectLibrary(ctx, &lib.ID)
						return err
					})
				}).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(7, 9), style.Radius(7), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0.01)).Children(func() {
						ui.Text(lib.DisplayName).Style(style.FontSize(13))
						ui.Text(first_nonempty(lib.RootPath, lib.RemotePathDisplay)).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.MaxLines(1))
					})
				})
			}
		})
	})
}

func first_nonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
