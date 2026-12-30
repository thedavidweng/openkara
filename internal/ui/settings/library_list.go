package settings

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func libraryPage(store *appstate.Store, theme uikit.Theme) {
	adding := ui.NewSignal(false)
	addingKind := ui.NewSignal("folder")
	deleting := ui.NewSignal[*inputRequest](nil)
	reauthorizing := ui.NewSignal[*model.RegisteredLibrary](nil)
	renaming := ui.NewSignal[*inputRequest](nil)
	confirming := ui.NewSignal[*confirmRequest](nil)
	integrity := ui.NewSignal[*model.IntegrityReport](nil)

	pageTitle(store, "settings.pages.library")
	section(store, "settings.library.label", func() {
		ui.Show(func() bool { return len(store.LibraryStatus.Get().Registry.Libraries) == 0 }, func() {
			ui.Text(trd(store, "settings.library.noLibrary")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim), style.Padding(4, 0))
		})
		ui.For(func() []model.RegisteredLibrary { return store.LibraryStatus.Get().Registry.Libraries }, func(lib model.RegisteredLibrary) string { return lib.ID }, func(lib model.RegisteredLibrary) {
			libraryRow(store, theme, lib, deleting, confirming, reauthorizing, renaming, integrity)
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Padding(8, 0, 0, 0)).Children(func() {
			addLocal := func(titleKey string) {
				pickFolder(store, tr(store, titleKey), func(path string) {
					addLocalLibrary(store, path, false, nil)
				})
			}
			uikit.PlainButton(trd(store, "settings.library.newLibrary")).Label(tr(store, "settings.library.newLibrary")).OnClick(func() {
				addLocal("setup.dialogTitleCreate")
			}).Style(style.MinHeight(28))
			uikit.PlainButton(trd(store, "settings.library.openLibrary")).Label(tr(store, "settings.library.openLibrary")).OnClick(func() {
				addLocal("setup.dialogTitleOpen")
			}).Style(style.MinHeight(28))
			uikit.PlainButton(trd(store, "settings.library.addRemoteLibrary")).Label(tr(store, "settings.library.addRemoteLibrary")).OnClick(func() {
				addingKind.Set("google")
				adding.Set(true)
			}).Style(style.MinHeight(28))
		})
	})
	iTunesLibrarySection(store)
	if runtime.GOOS == "darwin" && remoteICloudRoot() != "" {
		iCloudSection(store, theme)
	}
	syncStatusSection(store, theme, integrity)
	offlineStorageSection(store, theme, confirming)

	ui.Dialog(adding, func(panel ui.Element) {
		titleKey := "settings.library.addLibraryTitle"
		if addingKind.Peek() != "folder" {
			titleKey = "settings.library.addRemoteLibrary"
		}
		panel.Label(tr(store, titleKey)).Style(style.Width(520), style.MaxWidth(520), uikit.Dialog)
		addLibraryFlowView(store, "", addingKind.Peek(), func() { adding.Set(false) })
		ui.Show(func() bool { return addingKind.Get() == "folder" }, func() {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(4, 0, 0, 0)).Children(func() {
				uikit.PlainButton(trd(store, "common.close")).OnClick(func() { adding.Set(false) })
			})
		})
	})
	ui.DialogFor(reauthorizing, func(lib *model.RegisteredLibrary, panel ui.Element) {
		panel.Label(tr(store, "settings.library.reauthorizeRemoteRepository")).Style(style.Width(520), style.MaxWidth(520), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(tr(store, "settings.library.reauthorizeRemoteRepository")).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(tr(store, "settings.library.reauthorizeRemoteRepositoryDescription")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		flow := newReauthorizeCloudLibraryFlow(store, lib, func() { reauthorizing.Set(nil) })
		flow.cancel = func() { reauthorizing.Set(nil) }
		cloudLibraryFlowView(store, flow)
	})
	localInputDialog(store, renaming)
	localInputDialog(store, deleting)
	localConfirmDialog(store, confirming)
	integrityReportDialog(store, integrity)
}

func iTunesLibrarySection(store *appstate.Store) {
	section(store, "", func() {
		iTunes := cfgSig(store, false, func(c *config.AppConfig) bool { return c.EffectiveITunesSourceEnabled() })
		settingRow(store, "settings.onlineSources.itunes", "settings.onlineSources.itunesDescription", func() {
			switchControl(store, tr(store, "settings.onlineSources.itunes"), iTunes)
		})
		watchChanges(iTunes.Get, func(value, _ bool) {
			persistConfig(store, tr(store, "settings.onlineSources.itunes"), func(c *config.AppConfig) { c.ITunesSourceEnabled = &value })
			if store.Services != nil && store.Services.SourceHost != nil {
				store.SetSourceEnabled("itunes", value)
			}
		})
	})
}

func libraryRow(store *appstate.Store, theme uikit.Theme, lib model.RegisteredLibrary, deleting *ui.Signal[*inputRequest], confirming *ui.Signal[*confirmRequest], reauthorizing *ui.Signal[*model.RegisteredLibrary], renaming *ui.Signal[*inputRequest], integrity *ui.Signal[*model.IntegrityReport]) {
	active := func() bool {
		id := store.LibraryStatus.Get().Registry.ActiveLibraryID
		return id != nil && *id == lib.ID
	}
	// Network mounts can stall os.Stat, so probe off the UI thread.
	missing := ui.NewSignal(false)
	if lib.Kind == model.LibraryKindLocal && lib.RootPath != "" {
		window := ui.Current()
		go func() {
			_, err := os.Stat(lib.RootPath)
			window.Post(func() { missing.Set(err != nil) })
		}()
	}
	row := ui.Column().Style(style.Width(style.Fill), style.Padding(7, 0))
	row.Children(func() {
		header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.MinHeight(32))
		header.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
				ui.Text(lib.DisplayName).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.MaxLines(1))
				ui.Text(func() string {
					store.Locale.Get()
					location := lib.RootPath
					if location == "" {
						location = lib.RemotePathDisplay
					}
					if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
						location = remoteProviderName(store, *lib.Provider) + " · " + location
					}
					if missing.Get() {
						location += " · " + tr(store, "settings.streaming.states.unavailable")
					}
					// The sync state has its own section below; only the access
					// notice belongs to the row, beside its Reauthorize button.
					if remoteDriveReauthorizationNeeded(store, lib, active()) {
						location += "\n" + tr(store, "settings.library.driveNeedsAllFilesAccess")
					}
					return location
				}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
			})
			ui.Show(func() bool { return remoteDriveReauthorizationNeeded(store, lib, active()) }, func() {
				textButton(trd(store, "settings.library.reauthorizeRemoteRepository"), func() {
					copy := lib
					reauthorizing.Set(&copy)
				})
			})
			ui.Show(active, func() {
				ui.Text(trd(store, "settings.library.active")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Accent), style.NoShrink(true))
			}, func() {
				textButton(trd(store, "settings.library.use"), func() { selectLibrary(store, lib.ID) })
			})
			moreButton(store, tr(store, "settings.library.moreActions", map[string]any{"name": lib.DisplayName}), func(m *ui.Menu) {
				m.Item(tr(store, "settings.library.renameLibrary")).OnClick(func() { renameLibrary(store, lib, renaming) })
				m.Item(tr(store, "settings.library.reveal")).OnClick(func() { revealLibrary(store, lib) })
				if lib.Kind == model.LibraryKindRemote || lib.Kind == model.LibraryKindSyncedFolder {
					m.Item(tr(store, "settings.library.refreshRemoteRepository")).OnClick(func() { refreshRemoteLibrary(store, lib.ID, integrity) })
				}
				if lib.Kind == model.LibraryKindRemote {
					m.Item(tr(store, "settings.library.reauthorizeRemoteRepository")).OnClick(func() {
						copy := lib
						reauthorizing.Set(&copy)
					})
				}
				if active() && lib.Kind != model.LibraryKindRemote {
					m.Item(tr(store, "settings.integrity.checkButton")).OnClick(func() { checkLibraryIntegrity(store, integrity) })
				}
				m.Separator()
				m.Item(tr(store, "settings.library.removeLibrary")).OnClick(func() {
					confirmDisconnectLibrary(store, lib, confirming)
				})
				m.Item(tr(store, "settings.library.deleteLibrary")).Danger().OnClick(func() {
					confirmDeleteLibrary(store, lib, deleting, confirming)
				})
			})
		})
		ui.Show(func() bool { return len(remoteSnapshotChoicesFor(store, lib, active())) != 0 }, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(6, 0, 0, 0)).Children(func() {
				ui.Text(trd(store, "settings.library.snapshotChoiceNeeded")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Text), style.LineHeight(1.25))
				ui.Column().Style(style.Width(style.Fill), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(8)).Children(func() {
					ui.For(func() []remote.ObjectChoice { return remoteSnapshotChoicesFor(store, lib, active()) }, func(choice remote.ObjectChoice) string { return choice.ID }, func(choice remote.ObjectChoice) {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(4, 4, 4, 10)).Children(func() {
							ui.Text(snapshotChoiceDetails(choice)).Style(style.Grow(1), style.FontSize(theme.Type.Caption+1), style.TextColor(theme.Text))
							textButton(trd(store, "settings.library.useSnapshotCopy"), func() { chooseRemoteSnapshot(store, lib.ID, choice.ID) }).Label(func() string {
								store.Locale.Get()
								return tr(store, "settings.library.useSnapshotCopy") + " · " + snapshotChoiceDetails(choice)
							})
						})
					})
				})
			})
		})
	})
}

func remoteSnapshotChoicesFor(store *appstate.Store, lib model.RegisteredLibrary, active bool) []remote.ObjectChoice {
	if !active || store.RemoteState.Get() != remote.StateChoiceNeeded {
		return nil
	}
	set := store.RemoteSnapshotChoices.Get()
	if set == nil || set.LibraryID != lib.ID {
		return nil
	}
	return set.Choices
}

func snapshotChoiceDetails(choice remote.ObjectChoice) string {
	parts := []string{formatBytes(uint64(max(choice.Size, 0)))}
	if !choice.ModifiedTime.IsZero() {
		parts = append(parts, choice.ModifiedTime.Local().Format("2006-01-02 15:04"))
	}
	return strings.Join(parts, " · ")
}

func chooseRemoteSnapshot(store *appstate.Store, libraryID, fileID string) {
	if store.Services == nil || store.Services.Remote == nil {
		return
	}
	svcTask(store, "settings.library.useSnapshotCopy", func(ctx context.Context) error {
		return store.Services.Remote.ChooseSnapshot(ctx, libraryID, fileID)
	}, func() { store.RefreshRemote(); store.RefreshLibrary() })
}

func remoteSnapshotChoicePending(store *appstate.Store) bool {
	set := store.RemoteSnapshotChoices.Get()
	return set != nil && len(set.Choices) != 0
}

func remoteDriveReauthorizationNeeded(store *appstate.Store, lib model.RegisteredLibrary, active bool) bool {
	return active && lib.Kind == model.LibraryKindRemote && lib.Provider != nil && *lib.Provider == model.RemoteProviderGoogleDrive && store.RemoteReauthorizationNeeded.Get()
}

func selectLibrary(store *appstate.Store, id string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	svcTask(store, "settings.library.use", func(ctx context.Context) error {
		_, err := store.Services.Library.SelectLibrary(ctx, &id)
		return err
	}, func() { store.RefreshLibrary(); store.RefreshRemote() })
}

func refreshRemoteLibrary(store *appstate.Store, id string, integrity *ui.Signal[*model.IntegrityReport]) {
	if store.Services == nil || store.Services.Remote == nil {
		return
	}
	service := store.Services.Remote
	svcTask(store, "settings.library.refreshRemoteRepository", func(ctx context.Context) error {
		return service.CheckLibrary(ctx, id)
	}, func() {
		_, report := service.ReconcileStatus(id)
		if report != nil {
			store.Post(func() {
				store.IntegrityReport.Set(report)
				registry := store.LibraryStatus.Get().Registry
				activeForCleanup := registry.ActiveLibraryID != nil && *registry.ActiveLibraryID == id
				if activeForCleanup && len(report.MissingPrimaryMedia) != 0 {
					integrity.Set(report)
				}
			})
		}
		store.RefreshLibrary()
		store.RefreshRemote()
	})
}

func refreshActiveRemoteLibrary(store *appstate.Store, integrity *ui.Signal[*model.IntegrityReport]) {
	registry := store.LibraryStatus.Get().Registry
	if registry.ActiveLibraryID != nil {
		refreshRemoteLibrary(store, *registry.ActiveLibraryID, integrity)
	}
}

func renameLibrary(store *appstate.Store, lib model.RegisteredLibrary, renaming *ui.Signal[*inputRequest]) {
	titleKey := "settings.library.renameLocalLibrary"
	if lib.Kind == model.LibraryKindRemote {
		titleKey = "settings.library.renameRemoteRepository"
	}
	renaming.Set(&inputRequest{title: tr(store, titleKey), value: lib.DisplayName, submitLabel: tr(store, "common.save"), onSubmit: func(name string) {
		name = strings.TrimSpace(name)
		if store.Services == nil || store.Services.Library == nil || name == "" {
			return
		}
		svcTask(store, "settings.library.renameLibrary", func(ctx context.Context) error {
			_, err := store.Services.Library.RenameLibrary(ctx, lib.ID, name)
			return err
		}, store.RefreshLibrary)
	}})
}

func revealLibrary(store *appstate.Store, lib model.RegisteredLibrary) {
	path := lib.RootPath
	if path == "" {
		return
	}
	store.Run(tr(store, "settings.library.reveal"), func(context.Context) error { return openFolder(path) })
}

func openFolder(path string) error {
	if path == "" {
		return os.ErrNotExist
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func checkLibraryIntegrity(store *appstate.Store, integrity *ui.Signal[*model.IntegrityReport]) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.RunValue(tr(store, "settings.integrity.checkButton"), func(ctx context.Context) (any, error) {
		report, err := store.Services.Library.CheckLibraryIntegrity(ctx)
		return &report, err
	}, func(value any) {
		report, _ := value.(*model.IntegrityReport)
		store.IntegrityReport.Set(report)
		integrity.Set(report)
	})
}

func libraryLocation(lib model.RegisteredLibrary) string {
	if lib.RootPath != "" {
		return lib.RootPath
	}
	return lib.RemotePathDisplay
}

func confirmDisconnectLibrary(store *appstate.Store, lib model.RegisteredLibrary, confirming *ui.Signal[*confirmRequest]) {
	vars := map[string]any{
		"appName":     tr(store, "app.name"),
		"displayName": lib.DisplayName,
	}
	key := "settings.library.confirmDisconnectLocal"
	if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
		key = "settings.library.confirmDisconnectRemote"
		vars["provider"] = remoteProviderName(store, *lib.Provider)
	}
	askConfirm(confirming, tr(store, "settings.library.removeLibrary"), tr(store, key, vars), tr(store, "settings.library.removeLibrary"), true, func() {
		deleteLibrary(store, lib, false)
	})
}

func confirmPermanentDeleteLibrary(store *appstate.Store, lib model.RegisteredLibrary, confirming *ui.Signal[*confirmRequest]) {
	vars := map[string]any{
		"appName":     tr(store, "app.name"),
		"displayName": lib.DisplayName,
	}
	key := "settings.library.confirmDeleteLocal"
	if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
		key = "settings.library.confirmDeleteRemote"
		vars["provider"] = remoteProviderName(store, *lib.Provider)
		vars["path"] = libraryLocation(lib)
	}
	askConfirm(confirming, tr(store, "settings.library.deleteLibrary"), tr(store, key, vars), tr(store, "settings.library.deleteLibrary"), true, func() {
		deleteLibrary(store, lib, true)
	})
}

func confirmDeleteLibrary(store *appstate.Store, lib model.RegisteredLibrary, deleting *ui.Signal[*inputRequest], confirming *ui.Signal[*confirmRequest]) {
	path := libraryLocation(lib)
	message := ""
	if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
		message = tr(store, "settings.library.deleteRemoteRepositoryWarning", map[string]any{
			"provider":         remoteProviderName(store, *lib.Provider),
			"path":             path,
			"disconnectAction": tr(store, "settings.library.removeLibrary"),
		})
	}
	deleting.Set(&inputRequest{
		title:         tr(store, "settings.library.typeToConfirmDelete", map[string]any{"displayName": lib.DisplayName}),
		message:       message,
		submitLabel:   tr(store, "common.confirm"),
		expectedValue: lib.DisplayName,
		mismatchHint:  tr(store, "settings.library.confirmNameMismatch", map[string]any{"displayName": lib.DisplayName}),
		onSubmit: func(name string) {
			if name == lib.DisplayName {
				confirmPermanentDeleteLibrary(store, lib, confirming)
			}
		},
	})
}

func deleteLibrary(store *appstate.Store, lib model.RegisteredLibrary, deleteFiles bool) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run(tr(store, "settings.library.removeLibrary"), func(ctx context.Context) error {
		var err error
		remoteDeleted := true
		if lib.Kind != model.LibraryKindLocal && store.Services.Remote != nil {
			var result model.DeleteLibraryResult
			result, err = store.Services.Remote.DeleteLibrary(ctx, lib.ID, deleteFiles)
			remoteDeleted = result.RemoteRepositoryDeleted == nil || *result.RemoteRepositoryDeleted
		} else {
			_, err = store.Services.Library.DeleteLibrary(ctx, lib.ID, deleteFiles)
		}
		if err == nil {
			store.Post(func() {
				if deleteFiles && lib.Kind == model.LibraryKindRemote && !remoteDeleted && lib.Provider != nil {
					store.Notify(appstate.ToastWarning, tr(store, "settings.library.deleteLibrary"), tr(store, "settings.library.remoteDeletionSkipped", map[string]any{
						"provider":         remoteProviderName(store, *lib.Provider),
						"disconnectAction": tr(store, "settings.library.removeLibrary"),
					}))
				}
				store.RefreshLibrary()
				store.RefreshRemote()
			})
		}
		return err
	})
}
