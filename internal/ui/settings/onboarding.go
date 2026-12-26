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
	"github.com/thedavidweng/openkara/internal/ui/uikit"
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

// setupPage is the shared frame of first-run setup and library recovery: one
// centered column, like main's LibrarySetup (max-w-md, space-y-8).
func setupPage(body func()) ui.Element {
	window := ui.Current().Size()
	root := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill))
	root.Children(func() {
		// Centered in the space under the title bar; scrolls when taller.
		ui.Column().Style(style.Width(style.Fill), style.MinHeight(func() float32 { return window.Get().Height - 48 }), style.Align(style.Center), style.Justify(style.Center), style.Padding(24, 24, 48, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(448), style.Gap(32), style.Align(style.Center)).Children(body)
		})
	})
	return root
}

func setupStepDots(current int) {
	ui.Row().Style(style.Gap(8), style.Justify(style.Center)).Children(func() {
		for i := range 3 {
			color := style.Palette.Border
			if i <= current {
				color = setupAccent
			}
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(color))
		}
	})
}

func setupHeader(store *appstate.Store, icon uikit.IconName, titleKey, descriptionKey string) {
	ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(16)).Children(func() {
		uikit.Icon(icon, 32).Style(style.TextColor(setupAccent))
		ui.Text(trd(store, titleKey)).Role(ui.RoleHeading).Level(1).Style(style.FontSize(24), style.FontWeight(style.Bold), style.TextColor(style.Palette.Text), style.TextAlign(style.Center))
		if descriptionKey != "" {
			ui.Text(trd(store, descriptionKey)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.6), style.TextAlign(style.Center))
		}
	})
}

// setupCard is one choice in a setup step: a leading icon or badge, a title,
// optional secondary lines, and a check mark while selected.
type setupCard struct {
	label    string
	leading  func()
	title    func() string
	subtitle func() string
	detail   func() string
	selected func() bool
	onClick  func()
}

func (c setupCard) render() {
	selected := c.selected
	if selected == nil {
		selected = func() bool { return false }
	}
	align := style.Center
	if c.subtitle != nil {
		align = style.Start
	}
	ui.Row().Role(ui.RoleButton).Label(c.label).Focusable().OnClick(c.onClick).Style(
		style.Width(style.Fill), style.Align(align), style.Gap(12), style.Padding(16, 20), style.Radius(8), style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			if selected() {
				return setupCardSelected
			}
			return setupCardIdle
		}),
		uikit.Choice(selected, setupAccent),
	).Children(func() {
		if c.leading != nil {
			c.leading()
		}
		ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
			ui.Text(c.title).Style(style.FontSize(14), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
			if c.subtitle != nil {
				ui.Text(c.subtitle).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.35))
			}
			if c.detail != nil {
				ui.Text(c.detail).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.Opacity(0.8), style.LineHeight(1.35))
			}
		})
		ui.Show(selected, func() {
			uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(setupAccent))
		})
	})
}

// The app's own accent, not the system one, so setup matches the main window.
var (
	setupAccent     = style.LightDark(uikit.ThemeForMode(false).Accent, uikit.ThemeForMode(true).Accent)
	setupAccentSoft = style.LightDark(uikit.ThemeForMode(false).AccentSoft, uikit.ThemeForMode(true).AccentSoft)
)

var (
	setupCardIdle     = style.Of(style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Hover(style.Background(style.Palette.SurfaceHover)))
	setupCardSelected = style.Of(style.BorderColor(setupAccent), style.Background(setupAccentSoft))
)

func setupIcon(icon uikit.IconName) func() {
	return func() {
		uikit.Icon(icon, 20).Style(style.TextColor(setupAccent), style.Margin(1, 0, 0, 0))
	}
}

func setupCards(cards ...setupCard) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		for _, card := range cards {
			card.render()
		}
	})
}

func setupBack(store *appstate.Store, onClick func()) {
	ui.Row().Role(ui.RoleButton).Label(tr(store, "setup.back")).Focusable().OnClick(onClick).Style(
		style.Gap(4), style.Align(style.Center), style.Padding(4, 8), style.TextColor(style.Palette.TextMuted), style.Hover(style.TextColor(style.Palette.Text)),
	).Children(func() {
		uikit.Icon(uikit.IconChevronLeft, 14)
		ui.Text(trd(store, "setup.back")).Style(style.FontSize(13))
	})
}

func setupMessage(text func() string, alert bool) {
	ui.Show(func() bool { return text() != "" }, func() {
		color := style.Palette.TextMuted
		if alert {
			color = style.Palette.Danger
		}
		label := ui.Text(text).Style(style.FontSize(13), style.TextColor(color), style.LineHeight(1.35), style.TextAlign(style.Center))
		if alert {
			label.Role(ui.RoleAlert)
		}
	})
}

// LibrarySetupView is first-run setup: language, library location, separation
// mode. It never requires an account; remote libraries are one of the choices.
func LibrarySetupView(store *appstate.Store) ui.Element {
	step := ui.NewSignal(0)
	remoteSetup := ui.NewSignal(false)
	return setupPage(func() {
		ui.Dynamic(func() { setupStepDots(step.Get()) })
		ui.Dynamic(func() {
			switch step.Get() {
			case 0:
				setupLanguageStep(store, step)
			case 1:
				ui.Dynamic(func() {
					if remoteSetup.Get() {
						setupRemoteProviderStep(store, remoteSetup, func() { step.Set(2) })
					} else {
						setupLibraryStep(store, step, remoteSetup)
					}
				})
			default:
				setupStemModeStep(store, step)
			}
		})
	})
}

func setupLibraryStep(store *appstate.Store, step *ui.Signal[int], remoteSetup *ui.Signal[bool]) {
	next := func() { step.Set(2) }
	setupHeader(store, uikit.IconMusic, "setup.welcome", "setup.description")
	setupCards(
		setupCard{label: tr(store, "setup.createNew"), leading: setupIcon(uikit.IconPlus), title: trd(store, "setup.createNew"), subtitle: trd(store, "setup.createNewDescription"), onClick: func() {
			pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) { addLocalLibrary(store, path, false, next) })
		}},
		setupCard{label: tr(store, "setup.openExisting"), leading: setupIcon(uikit.IconFolder), title: trd(store, "setup.openExisting"), subtitle: trd(store, "setup.openExistingDescription"), onClick: func() {
			pickFolder(store, tr(store, "setup.dialogTitleOpen"), func(path string) { addLocalLibrary(store, path, false, next) })
		}},
		setupCard{label: tr(store, "setup.useRemoteRepository"), leading: setupIcon(uikit.IconCloud), title: trd(store, "setup.useRemoteRepository"), subtitle: trd(store, "setup.openRemoteLibraryDescription"), onClick: func() { remoteSetup.Set(true) }},
	)
	setupBack(store, func() { step.Set(0) })
}

func setupRemoteProviderStep(store *appstate.Store, remoteSetup *ui.Signal[bool], next func()) {
	cloud := newCloudLibraryFlow(store, next)
	selected := ui.NewSignal("")
	setupHeader(store, uikit.IconCloud, "setup.openRemoteLibrary", "setup.openRemoteLibraryDescription")
	var cards []setupCard
	for _, provider := range []struct {
		id              model.RemoteProvider
		title, describe string
	}{
		{model.RemoteProviderGoogleDrive, "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description"},
		{model.RemoteProviderDropbox, "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description"},
		{model.RemoteProviderWebDAV, "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description"},
	} {
		cards = append(cards, setupCard{
			label: tr(store, provider.title), title: trd(store, provider.title), subtitle: trd(store, provider.describe),
			selected: func() bool { return selected.Get() == string(provider.id) },
			onClick: func() {
				selected.Set(string(provider.id))
				cloud.provider.Set(provider.id)
			},
		})
	}
	setupCards(cards...)
	ui.Dynamic(func() {
		if selected.Get() != "" {
			ui.Column().Style(style.Width(style.Fill), style.Gap(12), style.Padding(16), style.Radius(8), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), uikit.Tactilely(uikit.Panel)).Children(func() { cloudLibraryFlowView(store, cloud) })
		}
	})
	setupBack(store, func() { remoteSetup.Set(false) })
}

func setupStemModeStep(store *appstate.Store, step *ui.Signal[int]) {
	initial := cfgSig(store, string(model.StemModeFour), func(c *config.AppConfig) string { return string(c.EffectiveStemMode()) }).Peek()
	choice := ui.NewSignal(model.StemMode(initial))
	setupHeader(store, uikit.IconSliders, "setup.chooseStemMode", "setup.stemModeDescription")
	setupCards(
		setupCard{label: tr(store, "setup.twoStem"), leading: setupIcon(uikit.IconMic), title: trd(store, "setup.twoStem"), subtitle: trd(store, "setup.twoStemSubtitle"), detail: trd(store, "setup.twoStemDetail"),
			selected: func() bool { return choice.Get() == model.StemModeTwo }, onClick: func() { choice.Set(model.StemModeTwo) }},
		setupCard{label: tr(store, "setup.fourStem"), leading: setupIcon(uikit.IconSliders), title: trd(store, "setup.fourStem"), subtitle: trd(store, "setup.fourStemSubtitle"), detail: trd(store, "setup.fourStemDetail"),
			selected: func() bool { return choice.Get() == model.StemModeFour }, onClick: func() { choice.Set(model.StemModeFour) }},
	)
	ui.Text(trd(store, "setup.modelDownloadHint")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.TextAlign(style.Center), style.LineHeight(1.4))
	uikit.PrimaryButton(trd(store, "setup.getStarted")).OnClick(func() {
		value := choice.Peek()
		persistConfig(store, tr(store, "setup.chooseStemMode"), func(c *config.AppConfig) { c.StemMode = &value })
		if store.Services != nil && store.Services.Separator != nil {
			store.Services.Separator.SetStemMode(value)
		}
		store.ActiveView.Set(appstate.ViewLibrary)
	}).Style(style.Width(style.Fill), style.Height(40), style.FontSize(14))
	setupBack(store, func() { step.Set(1) })
}

func setupLanguageStep(store *appstate.Store, step *ui.Signal[int]) {
	search := ui.NewSignal("")
	locales := supportedLocales(store)
	setupHeader(store, uikit.IconGlobe, "setup.chooseLanguage", "")
	ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		if len(locales) > 6 {
			ui.TextInput(search).Placeholder(tr(store, "common.search")).Label(tr(store, "common.search")).Style(style.Width(style.Fill), style.Height(40), style.FontSize(14), uikit.Tactilely(uikit.Well))
		}
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(420), style.Radius(10), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), uikit.Tactilely(uikit.Panel)).Children(func() {
			ui.Column().Style(style.Width(style.Fill)).Children(func() {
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
				}, func(locale onboardingLocale) string { return locale.code }, func(locale onboardingLocale) {
					// A plain grouped list: hairline between rows, a check on the current language.
					divider := style.BorderWidth(0, 0, 1, 0)
					if locale.code == locales[len(locales)-1].code {
						divider = style.BorderWidth(0)
					}
					ui.Row().Role(ui.RoleButton).Label(locale.name).Focusable().OnClick(func() {
						setLocale(store, locale.code)
						step.Set(1)
					}).Style(style.Width(style.Fill), style.Height(44), style.Align(style.Center), style.Gap(12), style.Padding(0, 16),
						divider, style.BorderColor(style.Palette.Border), style.Hover(style.Background(style.Palette.SurfaceHover)), style.Pressed(style.Background(style.Palette.SurfacePressed)),
					).Children(func() {
						ui.Text(locale.name).Style(style.Grow(1), style.FontSize(14), style.TextColor(style.Palette.Text))
						ui.Show(func() bool { return store.Locale.Get() == locale.code }, func() {
							uikit.Icon(uikit.IconCheck, 16).Style(style.TextColor(setupAccent))
						})
					})
				})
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

func recoveryAction(icon uikit.IconName, title, description string, onClick func()) setupCard {
	card := setupCard{label: title, leading: setupIcon(icon), title: func() string { return title }, onClick: onClick}
	if description != "" {
		card.subtitle = func() string { return description }
	}
	return card
}

// MissingLibraryRecoveryView names the unavailable path and offers recovery
// without making the user inspect configuration files.
func MissingLibraryRecoveryView(store *appstate.Store) ui.Element {
	recoveryError := ui.NewSignal("")
	remoteSetup := ui.NewSignal(false)
	library := func() model.LibraryRegistrySnapshot { return store.LibraryStatus.Get().Registry }
	run := func(action func(context.Context) error) { runMissingLibraryRecovery(store, recoveryError, action) }
	return setupPage(func() {
		ui.Dynamic(func() {
			if remoteSetup.Get() {
				setupRemoteProviderStep(store, remoteSetup, func() { remoteSetup.Set(false) })
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(16)).Children(func() {
				setupHeader(store, uikit.IconWarning, "libraryRecovery.title", "")
				ui.Text(func() string {
					if unavailable := library().ActiveLibraryUnavailable; unavailable != nil {
						return unavailable.Path
					}
					return ""
				}).Style(style.FontSize(12), style.TextColor(style.Palette.Text), style.Padding(6, 10), style.Background(style.Palette.Surface), style.Radius(6), style.TextAlign(style.Center))
				ui.Text(func() string {
					key := "libraryRecovery.descriptionNotFound"
					if unavailable := library().ActiveLibraryUnavailable; unavailable != nil && unavailable.Reason == "not_openable" {
						key = "libraryRecovery.descriptionNotOpenable"
					}
					return tr(store, key)
				}).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.6), style.TextAlign(style.Center))
			})
			setupMessage(recoveryError.Get, true)
			setupCards(
				recoveryAction(uikit.IconRefresh, tr(store, "libraryRecovery.retry"), tr(store, "libraryRecovery.retryDescription"), func() {
					if store.Services == nil || store.Services.Library == nil {
						return
					}
					if id := store.LibraryStatus.Peek().Registry.ActiveLibraryID; id != nil {
						run(func(ctx context.Context) error {
							_, err := store.Services.Library.SelectLibrary(ctx, id)
							return err
						})
					}
				}),
				recoveryAction(uikit.IconFolder, tr(store, "libraryRecovery.locate"), tr(store, "libraryRecovery.locateDescription"), func() {
					pickFolder(store, tr(store, "libraryRecovery.dialogTitleLocate"), func(path string) {
						run(func(ctx context.Context) error {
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
				}),
				recoveryAction(uikit.IconPlus, tr(store, "libraryRecovery.createNew"), tr(store, "setup.createNewDescription"), func() {
					pickFolder(store, tr(store, "setup.dialogTitleCreate"), func(path string) {
						run(func(ctx context.Context) error {
							if store.Services == nil || store.Services.Library == nil {
								return nil
							}
							_, err := store.Services.Library.AddLocalLibrary(ctx, path)
							return err
						})
					})
				}),
				recoveryAction(uikit.IconCloud, tr(store, "setup.useRemoteRepository"), tr(store, "setup.openRemoteLibraryDescription"), func() {
					remoteSetup.Set(true)
				}),
			)
			ui.Dynamic(func() {
				registry := library()
				var others []setupCard
				for _, lib := range registry.Libraries {
					if registry.ActiveLibraryID != nil && lib.ID == *registry.ActiveLibraryID {
						continue
					}
					others = append(others, recoveryAction(uikit.IconMusic, lib.DisplayName, first_nonempty(lib.RootPath, lib.RemotePathDisplay), func() {
						run(func(ctx context.Context) error {
							if store.Services == nil || store.Services.Library == nil {
								return nil
							}
							_, err := store.Services.Library.SelectLibrary(ctx, &lib.ID)
							return err
						})
					}))
				}
				if len(others) == 0 {
					return
				}
				ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
					ui.Text(trd(store, "libraryRecovery.otherLibraries")).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextColor(style.Palette.TextMuted))
					setupCards(others...)
				})
			})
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
