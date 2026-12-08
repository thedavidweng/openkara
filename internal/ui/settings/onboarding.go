package settings

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

type onboardingLocale struct {
	code string
	name string
}

func supportedLocales(store *uistate.AppStore) []onboardingLocale {
	if store.Services != nil && store.Services.I18n != nil {
		items := store.Services.I18n.SupportedLocales()
		out := make([]onboardingLocale, 0, len(items))
		for _, item := range items {
			out = append(out, onboardingLocale{code: item.Code, name: item.NativeName})
		}
		for i, item := range out {
			if item.code == "en" && i != 0 {
				copy(out[1:i+1], out[:i])
				out[0] = item
				break
			}
		}
		return out
	}
	// shortcut: mirror of i18n native names for nil-service tests; drop if i18n exposes them statically.
	return []onboardingLocale{
		{"en", "English"}, {"de", "Deutsch"}, {"es", "Español"}, {"fr", "Français"},
		{"id", "Bahasa Indonesia"}, {"it", "Italiano"}, {"ja", "日本語"}, {"ko", "한국어"},
		{"nl", "Nederlands"}, {"pl", "Polski"}, {"pt-BR", "Português (Brasil)"}, {"ru", ""},
		{"th", "ไทย"}, {"tr", "Türkçe"}, {"vi", "Tiếng Việt"}, {"zh-CN", "简体中文"}, {"zh-TW", "繁體中文"},
	}
}

func setLocale(store *uistate.AppStore, code string) {
	if store.Services != nil && store.Services.I18n != nil {
		store.Services.I18n.SetLocale(code)
	}
	store.Locale.Set(code)
	persistConfig(store, "Save language", func(c *config.AppConfig) { c.Language = &code })
}

func finishOnboarding(store *uistate.AppStore) {
	store.ActiveView.Set(uistate.ViewLibrary)
}

func addLibraryAt(store *uistate.AppStore, path string, after func()) {
	if store.Services == nil || store.Services.Library == nil {
		if after != nil {
			after()
		}
		return
	}
	store.Run(tr(store, "setup.settingUp"), func(ctx context.Context) error {
		_, err := store.Services.Library.AddLocalLibrary(ctx, path)
		return err
	})
	if after != nil {
		after()
	}
}

func wizardStepDots(theme uikit.Theme, step *ui.Signal[int]) {
	ui.Row().Style(style.Justify(style.Center), style.Gap(6.5), style.Width(style.Fill)).Children(func() {
		visualStep := step.Get()
		if visualStep == 2 {
			visualStep = 1
		}
		for i := 0; i < 3; i++ {
			i := i
			ui.Box().Style(
				style.Width(4.875), style.Height(4.875), style.Radius(999),
				style.Background(func() style.Color {
					if i <= visualStep {
						return theme.ControlPrimary
					}
					return theme.Border
				}()),
			)
		}
	})
}

func wizardHeader(store *uistate.AppStore, theme uikit.Theme, icon uikit.IconName, titleKey, descKey string) {
	ui.Column().Style(style.Align(style.Center), style.Gap(13), style.Width(style.Fill)).Children(func() {
		uikit.Icon(icon, 32).Style(style.TextColor(theme.ControlPrimary))
		ui.Text(trd(store, titleKey)).Style(style.FontSize(19.5), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center))
		if descKey != "" {
			ui.Text(trd(store, descKey)).Style(style.FontSize(14), style.TextColor(theme.TextDim), style.LineHeight(1.39), style.TextAlign(style.Center))
		}
	})
}

func wizardChoice(store *uistate.AppStore, theme uikit.Theme, icon uikit.IconName, titleKey, descKey, detailKey string, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(
		style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Start), style.Gap(9.75),
		style.Padding(13, 16.25), style.Radius(settingsControlRad),
		style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.Hover(style.Background(theme.Hover)),
		style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder)),
	).Label(tr(store, titleKey))
	if selected != nil {
		btn.Selected(selected)
	}
	btn.OnClick(onClick)
	btn.Children(func() {
		uikit.Icon(icon, 20).Style(style.TextColor(theme.ControlPrimary), style.MarginTop(1.5))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1), style.Align(style.Start)).Children(func() {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text))
			if descKey != "" {
				ui.Text(trd(store, descKey)).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.LineHeight(1.35))
			}
			if detailKey != "" {
				ui.Text(trd(store, detailKey)).Style(style.FontSize(11), style.TextColor(theme.TextDimmer), style.LineHeight(1.32))
			}
		})
		if selected != nil {
			ui.Show(selected, func() {
				uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(theme.ControlPrimary), style.MarginTop(1.5))
			})
		}
	})
	return btn
}

func wizardTextBack(store *uistate.AppStore, theme uikit.Theme, onClick func()) {
	btn := ui.Button("").Style(
		style.Background(style.Transparent), style.BorderWidth(0), style.Padding(3.25), style.FontSize(13), style.TextColor(theme.TextDim),
		style.Hover(style.TextColor(theme.Text)), style.Align(style.Center), style.Justify(style.Center), style.Gap(3.25),
	).Label(tr(store, "setup.back"))
	btn.OnClick(onClick)
	btn.Children(func() {
		uikit.Icon(uikit.IconChevronLeft, 14)
		ui.Text(trd(store, "setup.back"))
	})
}

// LibrarySetupView is the multi-step first-run onboarding wizard: language,
// library folder, optional remote provider, and default stem mode.
func LibrarySetupView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	step := ui.NewSignal(0)
	search := ui.NewSignal("")
	stemMode := ui.NewSignal(string(model.StemModeFour))
	if v, ok := cfgValue(store, func(c *config.AppConfig) model.StemMode { return c.EffectiveStemMode() }); ok {
		stemMode.Set(string(v))
	}
	locales := supportedLocales(store)

	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Surface),
		style.Align(style.Center), style.Justify(style.Center),
	)
	root.Children(func() {
		container := ui.Column().Style(
			style.Width(style.Fill), style.MaxWidth(364), style.Margin(0, style.AutoMargin),
			style.Padding(0, 19.5), style.Gap(26), style.Align(style.Center),
		)
		container.Children(func() {
			wizardStepDots(theme, step)
			ui.Dynamic(func() {
				switch step.Get() {
				case 0:
					languageStep(store, theme, locales, search, step)
				case 1:
					folderStep(store, theme, step)
				case 2:
					remoteStep(store, theme, step)
				default:
					stemStep(store, theme, stemMode, step)
				}
			})
		})
	})
	return root
}

func wizardNav(theme uikit.Theme, store *uistate.AppStore, step *ui.Signal[int], back, next int, nextLabel string) ui.Element {
	row := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center))
	row.Children(func() {
		if back >= 0 {
			settingsWrappedButton(theme, trd(store, "setup.back"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, OnClick: func() { step.Set(back) },
			})
		}
		ui.Spacer()
		if next >= 0 {
			settingsWrappedButton(theme, nextLabel, uikit.ButtonOptions{
				OnClick: func() { step.Set(next) },
			})
		}
	})
	return row
}

func languageStep(store *uistate.AppStore, theme uikit.Theme, locales []onboardingLocale, search *ui.Signal[string], step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconGlobe, "setup.chooseLanguage", "")
	ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
		field := settingsTextField(theme, search, tr(store, "common.search"))
		field.Style(style.Width(style.Fill), style.FontSize(14), style.Padding(8.125, 9.75), style.Background(theme.Sidebar), style.Radius(settingsControlRad))
		scroll := ui.ScrollView().Style(style.Height(420), style.Width(style.Fill))
		scroll.Children(func() {
			list := ui.Column().Style(style.Gap(9.75), style.Width(style.Fill))
			list.Children(func() {
				ui.For(func() []onboardingLocale {
					query := strings.ToLower(strings.TrimSpace(search.Get()))
					if query == "" {
						return locales
					}
					out := make([]onboardingLocale, 0, len(locales))
					for _, locale := range locales {
						if strings.Contains(strings.ToLower(locale.name), query) || strings.Contains(strings.ToLower(locale.code), query) {
							out = append(out, locale)
						}
					}
					return out
				}, func(l onboardingLocale) string { return l.code }, func(l onboardingLocale) {
					selected := func() bool { return store.Locale.Get() == l.code }
					btn := ui.Button("").Style(
						style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75),
						style.Padding(13, 16.25), style.Radius(settingsControlRad),
						style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
						style.Hover(style.Background(theme.Hover)),
						style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder)),
					).Label(l.name).Selected(selected)
					btn.OnClick(func() {
						setLocale(store, l.code)
						step.Set(1)
					})
					btn.Children(func() {
						badge := ui.Row().Style(style.Width(26), style.Height(26), style.Radius(999), style.Background(theme.Hover), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
						badge.Children(func() {
							text := strings.ToUpper(strings.Split(l.code, "-")[0])
							if len(text) > 2 {
								text = text[:2]
							}
							if l.code == "zh-CN" {
								text = "简"
							} else if l.code == "zh-TW" {
								text = "繁"
							}
							ui.Text(text).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.Text))
						})
						ui.Text(l.name).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Grow(1))
						ui.Show(selected, func() {
							uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(theme.ControlPrimary))
						})
					})
				})
			})
		})
	})
}

func folderStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconMusic, "setup.welcome", "setup.description")
	ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
		chooseFolder := func(titleKey, descKey string) func() {
			return func() {
				pickFolder(store, tr(store, titleKey), func(path string) {
					addLibraryAt(store, path, func() { step.Set(3) })
				})
			}
		}
		wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, chooseFolder("setup.dialogTitleCreate", "setup.createNewDescription"))
		wizardChoice(store, theme, uikit.IconFolder, "setup.openExisting", "setup.openExistingDescription", "", nil, chooseFolder("setup.dialogTitleOpen", "setup.openExistingDescription"))
		wizardChoice(store, theme, uikit.IconGlobe, "setup.useRemoteRepository", "setup.openRemoteLibraryDescription", "", nil, func() { step.Set(2) })
	})
	wizardTextBack(store, theme, func() { step.Set(0) })
}

func remoteStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconCloud, "setup.openRemoteLibrary", "setup.openRemoteLibraryDescription")
	ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
		providers := []struct {
			provider model.RemoteProvider
			titleKey string
			descKey  string
		}{
			{model.RemoteProviderGoogleDrive, "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description"},
			{model.RemoteProviderDropbox, "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description"},
			{model.RemoteProviderWebDAV, "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description"},
		}
		for _, p := range providers {
			provider := p.provider
			wizardChoice(store, theme, uikit.IconCloud, p.titleKey, p.descKey, "", nil, func() {
				store.ShowDialog(uistate.ActiveDialogState{
					Kind:         uistate.DialogRemoteWizard,
					RemoteWizard: &uistate.RemoteWizardDialog{Provider: provider},
				})
				step.Set(3)
			})
		}
	})
	wizardTextBack(store, theme, func() { step.Set(1) })
}

func stemStep(store *uistate.AppStore, theme uikit.Theme, stemMode *ui.Signal[string], step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconSliders, "setup.chooseStemMode", "setup.stemModeDescription")
	ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
		modes := []struct {
			mode     model.StemMode
			icon     uikit.IconName
			titleKey string
			subKey   string
			detail   string
		}{
			{model.StemModeTwo, uikit.IconMic, "setup.twoStem", "setup.twoStemSubtitle", "setup.twoStemDetail"},
			{model.StemModeFour, uikit.IconSliders, "setup.fourStem", "setup.fourStemSubtitle", "setup.fourStemDetail"},
		}
		for _, m := range modes {
			mode := m.mode
			wizardChoice(store, theme, m.icon, m.titleKey, m.subKey, m.detail,
				func() bool { return stemMode.Get() == string(mode) },
				func() {
					stemMode.Set(string(mode))
					v := mode
					persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &v })
				})
		}
	})
	ui.Text(trd(store, "setup.modelDownloadHint")).Style(style.FontSize(12), style.TextColor(theme.TextDimmer), style.TextAlign(style.Center))
	settingsButton(theme, trd(store, "setup.getStarted"), settingsButtonPrimary, func() { finishOnboarding(store) }).Style(
		style.Width(style.Fill), style.MinHeight(39), style.Padding(9.75, 16.25), style.FontSize(14), style.FontWeight(style.Medium), style.Radius(settingsControlRad),
	)
	wizardTextBack(store, theme, func() { step.Set(1) })
}

// MissingLibraryRecoveryView is shown when the configured active library
// folder is unavailable: retry, locate the moved folder, or pick another
// registered library.
func MissingLibraryRecoveryView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Surface),
		style.Align(style.Center), style.Justify(style.Center),
	)
	root.Children(func() {
		container := ui.Column().Style(
			style.Width(style.Fill), style.MaxWidth(364), style.Margin(0, style.AutoMargin),
			style.Padding(26, 19.5), style.Gap(19.5), style.Align(style.Center),
		)
		container.Children(func() {
			ui.Column().Style(style.Align(style.Center), style.Gap(13), style.Width(style.Fill)).Children(func() {
				uikit.Icon(uikit.IconWarning, 32).Style(style.TextColor(theme.ControlPrimary))
				ui.Text(trd(store, "libraryRecovery.title")).Style(style.FontSize(19.5), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center))
				ui.Text(func() string {
					store.LibraryStatus.Get()
					unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
					if unavailable == nil {
						return ""
					}
					return unavailable.Path
				}).Style(
					style.FontSize(12), style.TextColor(theme.Text), style.Background(theme.Sidebar),
					style.Padding(6.5, 9.75), style.Radius(settingsControlRad), style.TextAlign(style.Center),
				)
				ui.Text(func() string {
					store.Locale.Get()
					unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
					key := "libraryRecovery.descriptionNotFound"
					if unavailable != nil && unavailable.Reason == "not_openable" {
						key = "libraryRecovery.descriptionNotOpenable"
					}
					return tr(store, key)
				}).Style(style.FontSize(14), style.TextColor(theme.TextDim), style.LineHeight(1.39), style.TextAlign(style.Center))
			})

			ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
				wizardChoice(store, theme, uikit.IconRefresh, "libraryRecovery.retry", "libraryRecovery.retryDescription", "", nil, func() {
					if store.Services == nil || store.Services.Library == nil {
						store.RefreshLibrary()
						return
					}
					store.Run(tr(store, "libraryRecovery.retry"), func(ctx context.Context) error {
						_, err := store.Services.Library.CheckActiveLibraryAvailability(ctx)
						if err == nil {
							store.RefreshLibrary()
						}
						return err
					})
				})
				wizardChoice(store, theme, uikit.IconFolder, "libraryRecovery.locate", "libraryRecovery.locateDescription", "", nil, func() {
					pickFolder(store, tr(store, "libraryRecovery.dialogTitleLocate"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				})
				wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, func() {
					pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				})
			})

			ui.Dynamic(func() {
				libs := store.LibraryStatus.Get().Registry.Libraries
				active := store.LibraryStatus.Get().Registry.ActiveLibraryID
				var others []model.RegisteredLibrary
				for _, lib := range libs {
					if active == nil || lib.ID != *active {
						others = append(others, lib)
					}
				}
				if len(others) == 0 {
					return
				}
				ui.Column().Style(style.Width(style.Fill), style.Gap(9.75)).Children(func() {
					ui.Text(trd(store, "libraryRecovery.otherLibraries")).Style(
						style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim), style.TextAlign(style.Center))
					for _, lib := range others {
						lib := lib
						wizardChoice(store, theme, uikit.IconMusic, lib.DisplayName, "", "", nil, func() {
							if store.Services == nil || store.Services.Library == nil {
								return
							}
							store.Run(tr(store, "libraryRecovery.otherLibraries"), func(ctx context.Context) error {
								_, err := store.Services.Library.SelectLibrary(ctx, &lib.ID)
								if err == nil {
									store.RefreshLibrary()
								}
								return err
							})
						})
					}
				})
			})
		})
	})
	return root
}
