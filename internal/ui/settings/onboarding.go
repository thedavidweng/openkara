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
		return out
	}
	// shortcut: mirror of i18n native names for nil-service tests; drop if i18n exposes them statically.
	return []onboardingLocale{
		{"de", "Deutsch"}, {"en", "English"}, {"es", "Español"}, {"fr", "Français"},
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
		style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Background),
		style.Align(style.Center), style.Justify(style.Center), style.Padding(theme.Spacing.XXL),
	)
	root.Children(func() {
		card := uikit.Card(theme).Style(style.Width(520), style.MaxHeight(640), style.Gap(theme.Spacing.LG))
		card.Children(func() {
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
			uikit.Button(theme, trd(store, "setup.back"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, OnClick: func() { step.Set(back) },
			})
		}
		ui.Spacer()
		if next >= 0 {
			uikit.Button(theme, nextLabel, uikit.ButtonOptions{
				OnClick: func() { step.Set(next) },
			})
		}
	})
	return row
}

func languageStep(store *uistate.AppStore, theme uikit.Theme, locales []onboardingLocale, search *ui.Signal[string], step *ui.Signal[int]) {
	heading(theme, store, "setup.chooseLanguage")
	field := uikit.TextField(theme, search, tr(store, "common.search"))
	field.Style(style.Width(style.Fill))
	scroll := ui.ScrollView().Style(style.Height(260), style.Width(style.Fill))
	scroll.Children(func() {
		list := ui.Column().Style(style.Gap(2), style.Width(style.Fill))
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
				btn := uikit.Button(theme, func() string {
					if selected() {
						return "✓ " + l.name
					}
					return l.name
				}, uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary,
					OnClick: func() { setLocale(store, l.code) },
				})
				btn.Style(style.Width(style.Fill), style.Justify(style.Start))
			})
		})
	})
	nextRow := ui.Row().Style(style.Justify(style.End))
	nextRow.Children(func() {
		uikit.Button(theme, trd(store, "common.confirm"), uikit.ButtonOptions{OnClick: func() { step.Set(1) }})
	})
}

func folderStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	heading(theme, store, "setup.welcome")
	mutedText(theme, trd(store, "setup.description"))
	choose := func(titleKey string, descKey string) {
		row := uikit.Button(theme, trd(store, titleKey), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, Size: uikit.ButtonLarge, Icon: uikit.IconFolder,
			OnClick: func() {
				pickFolder(store, tr(store, titleKey), func(path string) {
					addLibraryAt(store, path, func() { step.Set(2) })
				})
			},
		})
		row.Style(style.Width(style.Fill), style.Justify(style.Start))
		mutedText(theme, trd(store, descKey)).Style(style.MarginTop(-theme.Spacing.SM))
	}
	choose("setup.createNew", "setup.createNewDescription")
	choose("setup.openExisting", "setup.openExistingDescription")
	wizardNav(theme, store, step, 0, -1, "")
}

func remoteStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	heading(theme, store, "setup.openRemoteLibrary")
	mutedText(theme, trd(store, "setup.openRemoteLibraryDescription"))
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
		uikit.Button(theme, trd(store, p.titleKey), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, Icon: uikit.IconCloud,
			OnClick: func() {
				store.ShowDialog(uistate.ActiveDialogState{
					Kind:         uistate.DialogRemoteWizard,
					RemoteWizard: &uistate.RemoteWizardDialog{Provider: provider},
				})
				step.Set(3)
			},
		}).Style(style.Width(style.Fill), style.Justify(style.Start))
		mutedText(theme, trd(store, p.descKey)).Style(style.MarginTop(-theme.Spacing.SM))
	}
	row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
	row.Children(func() {
		uikit.Button(theme, trd(store, "setup.back"), uikit.ButtonOptions{
			Variant: uikit.ButtonGhost, OnClick: func() { step.Set(1) },
		})
		ui.Spacer()
		uikit.Button(theme, trd(store, "common.close"), uikit.ButtonOptions{
			Variant: uikit.ButtonGhost, OnClick: func() { step.Set(3) },
		})
	})
}

func stemStep(store *uistate.AppStore, theme uikit.Theme, stemMode *ui.Signal[string], step *ui.Signal[int]) {
	heading(theme, store, "setup.chooseStemMode")
	mutedText(theme, trd(store, "setup.stemModeDescription"))
	modes := []struct {
		mode     model.StemMode
		titleKey string
		subKey   string
		detail   string
	}{
		{model.StemModeTwo, "setup.twoStem", "setup.twoStemSubtitle", "setup.twoStemDetail"},
		{model.StemModeFour, "setup.fourStem", "setup.fourStemSubtitle", "setup.fourStemDetail"},
	}
	row := ui.Row().Style(style.Gap(theme.Spacing.MD), style.Width(style.Fill))
	row.Children(func() {
		for _, m := range modes {
			mode := m.mode
			card := ui.Column().Style(
				style.Grow(1), style.Padding(theme.Spacing.MD), style.Gap(4),
				style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD),
				style.BorderWidth(1), style.BorderColor(theme.Border),
			)
			card.Children(func() {
				ui.Text(func() string {
					title := tr(store, m.titleKey)
					if stemMode.Get() == string(mode) {
						return "✓ " + title
					}
					return title
				}).Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.BodyLarge))
				ui.Text(trd(store, m.subKey)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
				ui.Text(trd(store, m.detail)).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextSubtle))
			})
			card.OnClick(func() {
				stemMode.Set(string(mode))
				v := mode
				persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &v })
			})
		}
	})
	mutedText(theme, trd(store, "setup.modelDownloadHint"))
	row2 := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
	row2.Children(func() {
		uikit.Button(theme, trd(store, "setup.back"), uikit.ButtonOptions{
			Variant: uikit.ButtonGhost, OnClick: func() { step.Set(2) },
		})
		ui.Spacer()
		uikit.Button(theme, trd(store, "setup.getStarted"), uikit.ButtonOptions{
			OnClick: func() { finishOnboarding(store) },
		})
	})
}

// MissingLibraryRecoveryView is shown when the configured active library
// folder is unavailable: retry, locate the moved folder, or pick another
// registered library.
func MissingLibraryRecoveryView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Background),
		style.Align(style.Center), style.Justify(style.Center), style.Padding(theme.Spacing.XXL),
	)
	root.Children(func() {
		card := uikit.Card(theme).Style(style.Width(520), style.Gap(theme.Spacing.MD))
		card.Children(func() {
			uikit.Icon(uikit.IconWarning, 36).Style(style.TextColor(theme.Warning))
			heading(theme, store, "libraryRecovery.title")
			ui.Text(func() string {
				store.Locale.Get()
				unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
				key := "libraryRecovery.descriptionNotFound"
				if unavailable != nil && unavailable.Reason == "not_openable" {
					key = "libraryRecovery.descriptionNotOpenable"
				}
				text := tr(store, key)
				if unavailable != nil && unavailable.Path != "" {
					return unavailable.Path + "\n" + text
				}
				return text
			}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextMuted))

			uikit.Button(theme, trd(store, "libraryRecovery.retry"), uikit.ButtonOptions{
				Icon: uikit.IconRefresh,
				OnClick: func() {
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
				},
			}).Style(style.Width(style.Fill), style.Justify(style.Start))
			mutedText(theme, trd(store, "libraryRecovery.retryDescription")).Style(style.MarginTop(-theme.Spacing.SM))

			uikit.Button(theme, trd(store, "libraryRecovery.locate"), uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Icon: uikit.IconFolder,
				OnClick: func() {
					pickFolder(store, tr(store, "libraryRecovery.dialogTitleLocate"), func(path string) {
						addLibraryAt(store, path, func() { store.RefreshLibrary() })
					})
				},
			}).Style(style.Width(style.Fill), style.Justify(style.Start))
			mutedText(theme, trd(store, "libraryRecovery.locateDescription")).Style(style.MarginTop(-theme.Spacing.SM))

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
				uikit.Divider(theme)
				ui.Text(trd(store, "libraryRecovery.otherLibraries")).Style(
					style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.TextMuted))
				for _, lib := range others {
					uikit.Button(theme, lib.DisplayName, uikit.ButtonOptions{
						Variant: uikit.ButtonGhost, Icon: uikit.IconFolder,
						OnClick: func() {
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
						},
					}).Style(style.Width(style.Fill), style.Justify(style.Start))
				}
			})
		})
	})
	return root
}
