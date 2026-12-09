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
		{"th", "ไทย"}, {"tr", "Türkçe"}, {"vi", "Tiếng Việt"}, {"zh-CN", "简体中文"}, {"zh-TW", "繁體中文"}}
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
	if store.Services != nil && store.Services.Library != nil {
		store.Run(tr(store, "setup.settingUp"), func(ctx context.Context) error {
			_, err := store.Services.Library.AddLocalLibrary(ctx, path)
			return err
		})
	}
	if after != nil {
		after()
	}
}

func wizardStepDots(theme uikit.Theme, step *ui.Signal[int]) {
	hr(style.Justify(style.Center), g65, fill)(func() {
		visualStep := step.Get()
		if visualStep == 2 {
			visualStep = 1
		}
		for i := 0; i < 3; i++ {
			i := i
			ui.Box().Style(style.Width(4.875), style.Height(4.875), style.Radius(999), style.Background(func() style.Color {
				if i <= visualStep {
					return theme.ControlPrimary
				}
				return theme.Border
			}()))
		}
	})()
}

func wizardHeader(store *uistate.AppStore, theme uikit.Theme, icon uikit.IconName, titleKey, descKey string) {
	vc(ctr, g13, fill)(ico(icon, 32, style.TextColor(theme.ControlPrimary)),
		tt(store, titleKey, style.FontSize(19.5), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center)),
		cond(descKey != "", tt(store, descKey, fs14, style.TextColor(theme.TextDim), style.LineHeight(1.39), style.TextAlign(style.Center))))()
}

func wizardChoice(store *uistate.AppStore, theme uikit.Theme, icon uikit.IconName, titleKey, descKey, detailKey string, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(fill, style.Direction(style.Horizontal), start, g975, style.Padding(13, 16.25), style.Radius(settingsControlRad),
		style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Hover(style.Background(theme.Hover)),
		style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder))).Label(tr(store, titleKey))
	if selected != nil {
		btn.Selected(selected)
	}
	btn.OnClick(onClick)
	btn.Children(func() {
		uikit.Icon(icon, 20).Style(style.TextColor(theme.ControlPrimary), style.MarginTop(1.5))
		vc(grow1, minw0, g1, start)(tt(store, titleKey, fs14, medium, style.TextColor(theme.Text)),
			cond(descKey != "", tt(store, descKey, fs12, style.TextColor(theme.TextDim), lh135)),
			cond(detailKey != "", tt(store, detailKey, fs11, style.TextColor(theme.TextDimmer), lh132)))()
		if selected != nil {
			ui.Show(selected, func() {
				uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(theme.ControlPrimary), style.MarginTop(1.5))
			})
		}
	})
	return btn
}

func wizardTextBack(store *uistate.AppStore, theme uikit.Theme, onClick func()) {
	btn := ui.Button("").Style(style.Background(style.Transparent), style.BorderWidth(0), style.Padding(3.25), fs13, style.TextColor(theme.TextDim),
		style.Hover(style.TextColor(theme.Text)), ctr, style.Justify(style.Center), g325).Label(tr(store, "setup.back"))
	btn.OnClick(onClick)
	btn.Children(func() {
		uikit.Icon(uikit.IconChevronLeft, 14)
		ui.Text(trd(store, "setup.back"))
	})
}

// centeredView is the shared full-pane centered narrow column of the
// onboarding and recovery views.
func centeredView(theme uikit.Theme, maxWidth float32, pad style.Attr, gap float32, body func()) ui.Element {
	root := ui.Column().Style(fill, fillH, style.Background(theme.Surface), ctr, style.Justify(style.Center))
	root.Children(func() {
		vc(fill, style.MaxWidth(maxWidth), style.Margin(0, style.AutoMargin), pad, style.Gap(gap), ctr)(func() { body() })()
	})
	return root
}

// LibrarySetupView is the multi-step first-run onboarding wizard: language,
// library folder, optional remote provider, and default stem mode.
func LibrarySetupView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	step := ui.NewSignal(0)
	search := ui.NewSignal("")
	stemMode := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) })
	locales := supportedLocales(store)
	return centeredView(theme, 364, style.Padding(0, 19.5), 26, func() {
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
}

func languageStep(store *uistate.AppStore, theme uikit.Theme, locales []onboardingLocale, search *ui.Signal[string], step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconGlobe, "setup.chooseLanguage", "")
	vc(fill, g975)(func() {
		field := uikit.CompactTextField(theme, search, tr(store, "common.search"))
		field.Style(fill, fs14, style.Padding(8.125, 9.75), style.Background(theme.Sidebar), style.Radius(settingsControlRad))
		scroll := ui.ScrollView().Style(style.Height(420), fill)
		scroll.Children(func() {
			vc(g975, fill)(func() {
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
					btn := ui.Button("").Style(fill, ctr, g975, style.Padding(13, 16.25), style.Radius(settingsControlRad),
						style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Hover(style.Background(theme.Hover)),
						style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder))).Label(l.name).Selected(selected)
					btn.OnClick(func() {
						setLocale(store, l.code)
						step.Set(1)
					})
					btn.Children(all(func() {
						badge := ui.Row().Style(style.Width(26), style.Height(26), style.Radius(999), style.Background(theme.Hover), ctr, style.Justify(style.Center), noshr)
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
							ui.Text(text).Style(fs13, medium, style.TextColor(theme.Text))
						})
					}, tx(l.name, fs14, medium, style.TextColor(theme.Text), grow1),
						cond(selected, ico(uikit.IconCheck, 16, style.TextColor(theme.ControlPrimary)))))
				})
			})()
		})
	})()
}

// pickLibraryFolder returns the shared choose-a-folder click action.
func pickLibraryFolder(store *uistate.AppStore, titleKey string, after func()) func() {
	return func() {
		pickFolder(store, tr(store, titleKey), func(path string) {
			addLibraryAt(store, path, after)
		})
	}
}

func folderStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconMusic, "setup.welcome", "setup.description")
	vc(fill, g975)(func() {
		wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleCreate", func() { step.Set(3) }))
	}, func() {
		wizardChoice(store, theme, uikit.IconFolder, "setup.openExisting", "setup.openExistingDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleOpen", func() { step.Set(3) }))
	}, func() {
		wizardChoice(store, theme, uikit.IconGlobe, "setup.useRemoteRepository", "setup.openRemoteLibraryDescription", "", nil, func() { step.Set(2) })
	})()
	wizardTextBack(store, theme, func() { step.Set(0) })
}

func remoteStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconCloud, "setup.openRemoteLibrary", "setup.openRemoteLibraryDescription")
	vc(fill, g975)(func() {
		providers := []struct {
			provider model.RemoteProvider
			titleKey string
			descKey  string
		}{
			{model.RemoteProviderGoogleDrive, "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description"},
			{model.RemoteProviderDropbox, "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description"},
			{model.RemoteProviderWebDAV, "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description"}}
		for _, p := range providers {
			provider := p.provider
			wizardChoice(store, theme, uikit.IconCloud, p.titleKey, p.descKey, "", nil, func() {
				store.ShowDialog(uistate.ActiveDialogState{
					Kind: uistate.DialogRemoteWizard, RemoteWizard: &uistate.RemoteWizardDialog{Provider: provider}})
				step.Set(3)
			})
		}
	})()
	wizardTextBack(store, theme, func() { step.Set(1) })
}

func stemStep(store *uistate.AppStore, theme uikit.Theme, stemMode *ui.Signal[string], step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconSliders, "setup.chooseStemMode", "setup.stemModeDescription")
	vc(fill, g975)(func() {
		modes := []struct {
			mode     model.StemMode
			icon     uikit.IconName
			titleKey string
			subKey   string
			detail   string
		}{
			{model.StemModeTwo, uikit.IconMic, "setup.twoStem", "setup.twoStemSubtitle", "setup.twoStemDetail"},
			{model.StemModeFour, uikit.IconSliders, "setup.fourStem", "setup.fourStemSubtitle", "setup.fourStemDetail"}}
		for _, m := range modes {
			mode := m.mode
			wizardChoice(store, theme, m.icon, m.titleKey, m.subKey, m.detail, func() bool { return stemMode.Get() == string(mode) }, func() {
				stemMode.Set(string(mode))
				persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &mode })
			})
		}
	})()
	tt(store, "setup.modelDownloadHint", fs12, style.TextColor(theme.TextDimmer), style.TextAlign(style.Center))()
	uikit.CompactButton(theme, trd(store, "setup.getStarted"), settingsButtonPrimary, func() { finishOnboarding(store) }).Style(
		fill, style.MinHeight(39), style.Padding(9.75, 16.25), fs14, medium, style.Radius(settingsControlRad))
	wizardTextBack(store, theme, func() { step.Set(1) })
}

// MissingLibraryRecoveryView is shown when the configured active library
// folder is unavailable: retry, locate the moved folder, or pick another
// registered library.
func MissingLibraryRecoveryView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	return centeredView(theme, 364, style.Padding(26, 19.5), 19.5, func() {
		vc(ctr, g13, fill)(ico(uikit.IconWarning, 32, style.TextColor(theme.ControlPrimary)),
			tt(store, "libraryRecovery.title", style.FontSize(19.5), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center)),
			tx(func() string {
				store.LibraryStatus.Get()
				unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
				if unavailable == nil {
					return ""
				}
				return unavailable.Path
			}, fs12, style.TextColor(theme.Text), style.Background(theme.Sidebar),
				style.Padding(6.5, 9.75), style.Radius(settingsControlRad), style.TextAlign(style.Center)), tx(func() string {
				store.Locale.Get()
				unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
				key := "libraryRecovery.descriptionNotFound"
				if unavailable != nil && unavailable.Reason == "not_openable" {
					key = "libraryRecovery.descriptionNotOpenable"
				}
				return tr(store, key)
			}, fs14, style.TextColor(theme.TextDim), style.LineHeight(1.39), style.TextAlign(style.Center)))()

		vc(fill, g975)(func() {
			wizardChoice(store, theme, uikit.IconRefresh, "libraryRecovery.retry", "libraryRecovery.retryDescription", "", nil, func() {
				if store.Services == nil || store.Services.Library == nil {
					store.RefreshLibrary()
					return
				}
				svcTask(store, "libraryRecovery.retry", func(ctx context.Context) error {
					_, err := store.Services.Library.CheckActiveLibraryAvailability(ctx)
					return err
				}, store.RefreshLibrary)
			})
		}, func() {
			wizardChoice(store, theme, uikit.IconFolder, "libraryRecovery.locate", "libraryRecovery.locateDescription", "", nil, pickLibraryFolder(store, "libraryRecovery.dialogTitleLocate", func() { store.RefreshLibrary() }))
		}, func() {
			wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleCreate", func() { store.RefreshLibrary() }))
		})()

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
			vc(fill, g975)(tt(store, "libraryRecovery.otherLibraries", fs12, medium, style.TextColor(theme.TextDim), style.TextAlign(style.Center)), func() {
				for _, lib := range others {
					lib := lib
					wizardChoice(store, theme, uikit.IconMusic, lib.DisplayName, "", "", nil, func() {
						if store.Services == nil || store.Services.Library == nil {
							return
						}
						svcTask(store, "libraryRecovery.otherLibraries", func(ctx context.Context) error {
							_, err := store.Services.Library.SelectLibrary(ctx, &lib.ID)
							return err
						}, store.RefreshLibrary)
					})
				}
			})()
		})
	})
}
