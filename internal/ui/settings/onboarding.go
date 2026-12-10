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
	code, name string
}

func supportedLocales(store *uistate.AppStore) []onboardingLocale {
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

func addLibraryAt(store *uistate.AppStore, path string, synced bool, after func()) {
	if store.Services != nil && store.Services.Library != nil {
		store.Run(tr(store, "setup.settingUp"), func(ctx context.Context) error {
			if synced && store.Services.Remote != nil {
				_, err := store.Services.Remote.RegisterSyncedFolder(ctx, path, "")
				return err
			}
			_, err := store.Services.Library.AddLocalLibrary(ctx, path)
			return err
		})
	}
	if after != nil {
		after()
	}
}

func centeredView(theme uikit.Theme, width float32, body func()) ui.Element {
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Surface), style.Align(style.Center), style.Justify(style.Center))
	root.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(width), style.Padding(20), style.Gap(theme.Spacing.XL), style.Align(style.Center)).Children(body)
	})
	return root
}

func wizardHeader(store *uistate.AppStore, theme uikit.Theme, icon uikit.IconName, titleKey, descriptionKey string) {
	uikit.Col(theme.Spacing.MD,
		func() { uikit.Icon(icon, 32).Style(style.TextColor(theme.ControlPrimary)) },
		func() {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(theme.Type.Display-8), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center))
		},
		func() {
			if descriptionKey != "" {
				ui.Text(trd(store, descriptionKey)).Style(style.FontSize(theme.Type.BodyLarge), style.TextColor(theme.TextDim), style.TextAlign(style.Center), style.LineHeight(1.35))
			}
		},
	).Style(style.Align(style.Center), style.Width(style.Fill))
}

func wizardChoice(store *uistate.AppStore, theme uikit.Theme, _ uikit.IconName, titleKey, descriptionKey, detailKey string, selected func() bool, onClick func()) {
	if selected == nil {
		selected = func() bool { return false }
	}
	description := func() string {
		store.Locale.Get()
		parts := []string{}
		for _, key := range []string{descriptionKey, detailKey} {
			if key != "" {
				parts = append(parts, tr(store, key))
			}
		}
		return strings.Join(parts, "\n")
	}
	uikit.CompactChoiceButton(theme, trd(store, titleKey), description, nil, selected, onClick).Style(style.Width(style.Fill))
}

func wizardBack(store *uistate.AppStore, theme uikit.Theme, onClick func()) {
	uikit.Button(theme, trd(store, "setup.back"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Icon: uikit.IconChevronLeft, OnClick: onClick})
}

func wizardDots(theme uikit.Theme, step *ui.Signal[int]) {
	uikit.Row(theme.Spacing.SM, func() {
		visualStep := step.Get()
		if visualStep == 2 {
			visualStep = 1
		}
		for i := range 3 {
			color := theme.Border
			if i <= visualStep {
				color = theme.ControlPrimary
			}
			ui.Box().Style(style.Width(5), style.Height(5), style.Radius(theme.Radius.Circle), style.Background(color))
		}
	}).Style(style.Justify(style.Center), style.Width(style.Fill))
}

// LibrarySetupView is the first-run wizard: language, library location,
// optional remote library, and default stem separation mode.
func LibrarySetupView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	step := ui.NewSignal(0)
	search := ui.NewSignal("")
	stemMode := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) })
	locales := supportedLocales(store)
	return centeredView(theme, 380, func() {
		wizardDots(theme, step)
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
	uikit.TextField(theme, search, tr(store, "common.search")).Style(style.Width(style.Fill))
	scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Height(390))
	scroll.Children(func() {
		uikit.Col(theme.Spacing.SM, func() {
			ui.For(func() []onboardingLocale {
				query := strings.ToLower(strings.TrimSpace(search.Get()))
				if query == "" {
					return locales
				}
				matches := make([]onboardingLocale, 0, len(locales))
				for _, locale := range locales {
					if strings.Contains(strings.ToLower(locale.name), query) || strings.Contains(strings.ToLower(locale.code), query) {
						matches = append(matches, locale)
					}
				}
				return matches
			}, func(locale onboardingLocale) string { return locale.code }, func(locale onboardingLocale) {
				selected := func() bool { return store.Locale.Get() == locale.code }
				wizardChoice(store, theme, uikit.IconGlobe, locale.name, "", "", selected, func() {
					setLocale(store, locale.code)
					step.Set(1)
				})
			})
		}).Style(style.Width(style.Fill))
	})
}

func pickLibraryFolder(store *uistate.AppStore, titleKey string, synced *ui.Signal[bool], after func()) func() {
	return func() {
		pickFolder(store, tr(store, titleKey), func(path string) { addLibraryAt(store, path, synced != nil && synced.Peek(), after) })
	}
}

func syncedFolderCheckbox(store *uistate.AppStore, theme uikit.Theme, synced *ui.Signal[bool]) {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
	row.Children(func() {
		ui.Switch(synced, "").Label(tr(store, "settings.library.syncedByOtherApp"))
		ui.Text(trd(store, "settings.library.syncedByOtherApp")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
	})
}

func folderStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconMusic, "setup.welcome", "setup.description")
	synced := ui.NewSignal(false)
	syncedFolderCheckbox(store, theme, synced)
	wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleCreate", synced, func() { step.Set(3) }))
	wizardChoice(store, theme, uikit.IconFolder, "setup.openExisting", "setup.openExistingDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleOpen", synced, func() { step.Set(3) }))
	wizardChoice(store, theme, uikit.IconGlobe, "setup.useRemoteRepository", "setup.openRemoteLibraryDescription", "", nil, func() { step.Set(2) })
	wizardBack(store, theme, func() { step.Set(0) })
}

func remoteStep(store *uistate.AppStore, theme uikit.Theme, step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconCloud, "setup.openRemoteLibrary", "setup.openRemoteLibraryDescription")
	providers := []struct {
		provider           model.RemoteProvider
		title, description string
	}{
		{model.RemoteProviderGoogleDrive, "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description"},
		{model.RemoteProviderDropbox, "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description"},
		{model.RemoteProviderWebDAV, "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description"},
	}
	for _, item := range providers {
		provider := item.provider
		wizardChoice(store, theme, uikit.IconCloud, item.title, item.description, "", nil, func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogRemoteWizard, RemoteWizard: &uistate.RemoteWizardDialog{Provider: provider}})
			step.Set(3)
		})
	}
	wizardBack(store, theme, func() { step.Set(1) })
}

func stemStep(store *uistate.AppStore, theme uikit.Theme, stemMode *ui.Signal[string], step *ui.Signal[int]) {
	wizardHeader(store, theme, uikit.IconSliders, "setup.chooseStemMode", "setup.stemModeDescription")
	modes := []struct {
		mode                    model.StemMode
		icon                    uikit.IconName
		title, subtitle, detail string
	}{
		{model.StemModeTwo, uikit.IconMic, "setup.twoStem", "setup.twoStemSubtitle", "setup.twoStemDetail"},
		{model.StemModeFour, uikit.IconSliders, "setup.fourStem", "setup.fourStemSubtitle", "setup.fourStemDetail"},
	}
	for _, item := range modes {
		mode := item.mode
		wizardChoice(store, theme, item.icon, item.title, item.subtitle, item.detail, func() bool { return stemMode.Get() == string(mode) }, func() {
			stemMode.Set(string(mode))
			persistConfig(store, "Save stem mode", func(c *config.AppConfig) { c.StemMode = &mode })
		})
	}
	ui.Text(trd(store, "setup.modelDownloadHint")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDimmer), style.TextAlign(style.Center))
	uikit.Button(theme, trd(store, "setup.getStarted"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonLarge, OnClick: func() {
		store.ActiveView.Set(uistate.ViewLibrary)
	}}).Style(style.Width(style.Fill))
	wizardBack(store, theme, func() { step.Set(1) })
}

// MissingLibraryRecoveryView lets the user retry, relocate, recreate, or
// switch away from an unavailable active library.
func MissingLibraryRecoveryView(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	return centeredView(theme, 390, func() {
		uikit.Icon(uikit.IconWarning, 32).Style(style.TextColor(theme.Warning))
		ui.Text(trd(store, "libraryRecovery.title")).Style(style.FontSize(theme.Type.Display-8), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.TextAlign(style.Center))
		ui.Text(func() string {
			unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable
			if unavailable == nil {
				return ""
			}
			return unavailable.Path
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Background(theme.SurfaceRaised), style.Padding(7, 10), style.Radius(theme.Radius.MD), style.TextAlign(style.Center))
		ui.Text(func() string {
			store.Locale.Get()
			key := "libraryRecovery.descriptionNotFound"
			if unavailable := store.LibraryStatus.Get().Registry.ActiveLibraryUnavailable; unavailable != nil && unavailable.Reason == "not_openable" {
				key = "libraryRecovery.descriptionNotOpenable"
			}
			return tr(store, key)
		}).Style(style.FontSize(theme.Type.BodyLarge), style.TextColor(theme.TextDim), style.TextAlign(style.Center), style.LineHeight(1.35))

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
		wizardChoice(store, theme, uikit.IconFolder, "libraryRecovery.locate", "libraryRecovery.locateDescription", "", nil, pickLibraryFolder(store, "libraryRecovery.dialogTitleLocate", nil, store.RefreshLibrary))
		wizardChoice(store, theme, uikit.IconPlus, "setup.createNew", "setup.createNewDescription", "", nil, pickLibraryFolder(store, "setup.dialogTitleCreate", nil, store.RefreshLibrary))

		ui.Dynamic(func() {
			registry := store.LibraryStatus.Get().Registry
			shown := 0
			for _, library := range registry.Libraries {
				if registry.ActiveLibraryID != nil && library.ID == *registry.ActiveLibraryID {
					continue
				}
				if shown == 0 {
					ui.Text(trd(store, "libraryRecovery.otherLibraries")).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Medium), style.TextColor(theme.TextDim), style.TextAlign(style.Center))
				}
				shown++
				library := library
				wizardChoice(store, theme, uikit.IconMusic, library.DisplayName, "", "", nil, func() {
					if store.Services == nil || store.Services.Library == nil {
						return
					}
					svcTask(store, "libraryRecovery.otherLibraries", func(ctx context.Context) error {
						_, err := store.Services.Library.SelectLibrary(ctx, &library.ID)
						return err
					}, store.RefreshLibrary)
				})
			}
		})
	})
}
