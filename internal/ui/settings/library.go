package settings

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func iCloudSection(store *appstate.Store, theme uikit.Theme) {
	initial, _ := cfgValue(store, func(c *config.AppConfig) bool { return c.StreamingSourcesICloud })
	on := ui.NewSignal(initial)
	choosing := ui.NewSignal(false)
	section(store, "settings.library.icloudSection", func() {
		settingRow(store, "settings.library.icloudDrive", "settings.library.icloudDescription", func() {
			switchControl(store, tr(store, "settings.library.icloudDrive"), on)
		})
	})
	watchChanges(on.Get, func(enabled, _ bool) {
		if enabled {
			requestEnableICloud(store, choosing)
		} else {
			setICloudDriveEnabled(store, false, false)
		}
	})
	iCloudChoiceDialog(store, choosing, func(moveActive bool) {
		on.Set(true)
		setICloudDriveEnabled(store, true, moveActive)
	}, func() { on.Set(false) })
}

func requestEnableICloud(store *appstate.Store, choosing *ui.Signal[bool]) {
	if remoteICloudLibraryExists() || !hasActiveLocalLibrary(store) {
		setICloudDriveEnabled(store, true, false)
		return
	}
	choosing.Set(true)
}

func hasActiveLocalLibrary(store *appstate.Store) bool {
	registry := store.LibraryStatus.Peek().Registry
	if registry.ActiveLibraryID == nil {
		return false
	}
	for _, lib := range registry.Libraries {
		if lib.ID == *registry.ActiveLibraryID {
			return lib.Kind == model.LibraryKindLocal
		}
	}
	return false
}

func iCloudChoiceDialog(store *appstate.Store, open *ui.Signal[bool], choose func(bool), cancel func()) {
	ui.AlertDialog(open, trd(store, "settings.library.icloudDrive"), trd(store, "settings.library.icloudChoiceMessage"),
		ui.AlertButton{Label: tr(store, "common.cancel"), OnClick: cancel},
		ui.AlertButton{Label: tr(store, "settings.library.icloudCreate"), OnClick: func() { choose(false) }},
		ui.AlertButton{Label: tr(store, "settings.library.icloudMoveActive"), OnClick: func() { choose(true) }},
	)
}

func setICloudDriveEnabled(store *appstate.Store, enabled bool, moveActive bool) {
	if store.Services == nil || store.Services.Remote == nil || store.Services.SourceHost == nil || store.Services.Config == nil {
		return
	}
	store.Run(tr(store, "settings.library.icloudDrive"), func(ctx context.Context) error {
		cfgDir := store.Services.Config.Dir()
		if enabled {
			if _, err := store.Services.Remote.EnableICloudDrive(ctx, moveActive); err != nil {
				return err
			}
			target := remote.ICloudDriveSourcesRoot()
			if target == "" {
				return errors.New("iCloud Drive is not available")
			}
			if err := store.Services.SourceHost.MoveDataRoot(target, true); err != nil {
				return err
			}
		} else {
			target := filepath.Join(cfgDir, config.StreamingSourcesDirName)
			if err := store.Services.SourceHost.MoveDataRoot(target, false); err != nil {
				return err
			}
		}
		if err := store.Services.Config.Update(func(c *config.AppConfig) { c.StreamingSourcesICloud = enabled }); err != nil {
			return err
		}
		store.Post(func() { store.RefreshLibrary(); store.RefreshStreaming(); store.RefreshRemote() })
		return nil
	})
}

func syncStatusSection(store *appstate.Store, theme uikit.Theme, integrity *ui.Signal[*model.IntegrityReport]) {
	ui.Show(func() bool {
		registry := store.LibraryStatus.Get().Registry
		if registry.ActiveLibraryID == nil || store.RemoteState.Get() == "" {
			return false
		}
		for _, lib := range registry.Libraries {
			if lib.ID == *registry.ActiveLibraryID {
				return lib.Kind == model.LibraryKindRemote || lib.Kind == model.LibraryKindSyncedFolder
			}
		}
		return false
	}, func() {
		section(store, "settings.remoteStatus.label", func() {
			row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12), style.Padding(5, 0))
			row.Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
					ui.Text(func() string { return syncStateText(store, store.RemoteState.Get()) }).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.LineHeight(1.25))
					ui.Show(func() bool { return store.RemoteReconcile.Get().Running }, func() {
						ui.Text(func() string {
							store.Locale.Get()
							progress := store.RemoteReconcile.Get()
							return tr(store, "settings.remoteStatus.checkingFiles", map[string]any{"checked": progress.Checked, "total": progress.Total})
						}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim))
					})
					ui.Show(func() bool {
						progress := store.RemoteReconcile.Get()
						return progress.Finished && !progress.Running && (progress.AddedSongs > 0 || progress.MissingEntries > 0)
					}, func() {
						ui.Text(func() string {
							store.Locale.Get()
							progress := store.RemoteReconcile.Get()
							return trCount(store, "settings.remoteStatus.reconcileResult", progress.AddedSongs, map[string]any{"missing": progress.MissingEntries})
						}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim))
					})
					ui.Show(func() bool {
						return store.RemoteError.Get() != "" || store.RemoteState.Get() == remote.StateChoiceNeeded && !remoteSnapshotChoicePending(store)
					}, func() {
						ui.Text(func() string {
							store.Locale.Get()
							if err := strings.TrimSpace(store.RemoteError.Get()); err != "" {
								return err
							}
							return tr(store, "settings.remoteDiagnostics.conflictBody")
						}).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.25))
					})
				})
				ui.Show(func() bool {
					return store.RemoteState.Get() == remote.StateChoiceNeeded && !remoteSnapshotChoicePending(store)
				}, func() {
					textButton(trd(store, "settings.remoteStatus.conflictKeepComputer"), func() { resolveRemoteConflict(store, true) })
					textButton(trd(store, "settings.remoteStatus.conflictUseOther"), func() { resolveRemoteConflict(store, false) })
				}, func() {
					textButton(trd(store, "settings.remoteStatus.refresh"), func() { refreshActiveRemoteLibrary(store, integrity) })
				})
			})
		})
	})
}

func syncStateText(store *appstate.Store, state remote.State) string {
	switch state {
	case remote.StatePublishing:
		return tr(store, "settings.remoteStatus.publishing")
	case remote.StateChoiceNeeded:
		return tr(store, "settings.remoteStatus.choiceNeeded")
	case remote.StateOffline:
		return tr(store, "settings.remoteStatus.offline")
	case remote.StateUpToDate:
		return tr(store, "settings.remoteStatus.upToDate")
	default:
		return ""
	}
}

func offlineStorageSection(store *appstate.Store, theme uikit.Theme, confirming *ui.Signal[*confirmRequest]) {
	ui.Show(func() bool {
		for _, lib := range store.LibraryStatus.Get().Registry.Libraries {
			if lib.Kind == model.LibraryKindRemote || lib.Kind == model.LibraryKindSyncedFolder {
				return true
			}
		}
		return false
	}, func() {
		type option struct {
			label string
			bytes uint64
		}
		options := []option{{"512 MB", 512 << 20}, {"1 GB", 1 << 30}, {"2 GB", 2 << 30}, {"4 GB", 4 << 30}, {"8 GB", 8 << 30}}
		labels := make([]string, len(options))
		initial := "2 GB"
		configured, ok := cfgValue(store, func(c *config.AppConfig) uint64 { return c.EffectiveRemoteCacheBytesLimit() })
		for i, opt := range options {
			labels[i] = opt.label
			if ok && configured == opt.bytes {
				initial = opt.label
			}
		}
		selected := ui.NewSignal(initial)
		section(store, "settings.remoteCache.label", func() {
			ui.Text(trd(store, "settings.remoteCache.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3), style.Padding(0, 0, 4, 0))
			ui.Text(func() string {
				stats := store.RemoteCacheStats.Get()
				return tr(store, "settings.remoteCache.usage", map[string]any{"used": fmtBytes(stats.UsedBytes), "limit": fmtBytes(stats.LimitBytes)})
			}).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text), style.Padding(0, 0, 4, 0))
			settingRow(store, "settings.remoteCache.limit", "", func() {
				ui.Select(selected, labels).Label(tr(store, "settings.remoteCache.limit")).Style(style.Width(110), uikit.Tactilely(uikit.Raised))
			})
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(4, 0, 0, 0)).Children(func() {
				destructiveButton(trd(store, "settings.remoteCache.clearButton"), func() {
					askConfirm(confirming, tr(store, "settings.remoteCache.clearTitle"), tr(store, "settings.remoteCache.clearMessage"), tr(store, "settings.remoteCache.clearButton"), true, func() {
						if store.Services != nil && store.Services.Remote != nil {
							svcTask(store, "settings.remoteCache.clearButton", func(ctx context.Context) error { return store.Services.Remote.ClearCache(ctx) }, store.RefreshRemote)
						}
					})
				})
			})
		})
		watchChanges(selected.Get, func(label, _ string) {
			for _, opt := range options {
				if opt.label != label {
					continue
				}
				bytes := opt.bytes
				persistConfig(store, tr(store, "settings.remoteCache.limit"), func(c *config.AppConfig) { c.RemoteCacheBytesLimit = &bytes })
				if store.Services != nil && store.Services.Remote != nil {
					store.Run(tr(store, "settings.remoteCache.limit"), func(ctx context.Context) error {
						if err := store.Services.Remote.SetCacheLimit(ctx, bytes); err != nil {
							return err
						}
						store.Post(func() {
							stats := store.RemoteCacheStats.Peek()
							stats.LimitBytes = bytes
							store.RemoteCacheStats.Set(stats)
						})
						return nil
					})
				}
			}
		})
	})
}

func remoteProviderName(store *appstate.Store, provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return tr(store, "setup.remoteProvider.googleDrive.title")
	case model.RemoteProviderDropbox:
		return tr(store, "setup.remoteProvider.dropbox.title")
	case model.RemoteProviderWebDAV:
		return tr(store, "setup.remoteProvider.webdav.title")
	default:
		return string(provider)
	}
}

func remoteICloudRoot() string { return remoteICloudDriveRoot() }

func suggestedLibraryPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "OpenKara")
}

func addLibraryFlowView(store *appstate.Store, suggested, initialKind string, done func()) {
	kind := ui.NewSignal(initialKind)
	localPath := ui.NewSignal(suggested)
	synced := ui.NewSignal(false)
	cloud := newCloudLibraryFlow(store, done)

	choice := func(id, titleKey, detailKey string, compact bool) {
		width := []style.Attr{style.Width(style.Fill)}
		if compact {
			width = []style.Attr{style.Grow(1), style.MinWidth(0.01)}
		}
		row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(append(width, style.Align(style.Center), style.Gap(8), style.Padding(7, 8), style.Radius(7))...).OnClick(func() {
			kind.Set(id)
			providers := map[string]model.RemoteProvider{"google": model.RemoteProviderGoogleDrive, "dropbox": model.RemoteProviderDropbox, "webdav": model.RemoteProviderWebDAV}
			if provider, ok := providers[id]; ok {
				cloud.provider.Set(provider)
			}
		})
		row.Style(style.Background(func() style.Color {
			if kind.Get() == id {
				return style.Palette.SurfaceHover
			}
			return style.Color{}
		}))
		row.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
				ui.Text(trd(store, titleKey)).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
				if !compact {
					ui.Text(trd(store, detailKey)).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				}
			})
			ui.Text(func() string {
				if kind.Get() == id {
					return "✓"
				}
				return ""
			}).Style(style.Width(14), style.TextColor(style.Palette.Accent))
		})
	}

	ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		titleKey := "settings.library.addLibraryTitle"
		if initialKind != "folder" {
			titleKey = "settings.library.addRemoteLibrary"
		}
		if initialKind == "folder" {
			ui.Text(trd(store, titleKey)).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		} else {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(8)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(2)).Children(func() {
					ui.Text(trd(store, titleKey)).Style(style.FontSize(15), style.FontWeight(style.Semibold))
					ui.Text(trd(store, "settings.library.addRemoteLibraryDescription")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
				})
				close := ui.Button("").Label(tr(store, "common.close")).Style(style.Width(22), style.Height(22), style.Padding(0), style.Justify(style.Center), style.Align(style.Center), style.Radius(4), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(style.Palette.TextMuted), style.Hover(style.TextColor(style.Palette.Text)), style.NoShrink(true))
				close.OnClick(func() {
					if done != nil {
						done()
					}
				}).Children(func() { uikit.Icon(uikit.IconClose, 12) })
			})
		}
		if initialKind == "folder" {
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				choice("folder", "settings.library.addFolder", "settings.library.addFolderDescription", false)
				if runtime.GOOS == "darwin" && remoteICloudRoot() != "" {
					choice("icloud", "settings.library.icloudDrive", "settings.library.addICloudDescription", false)
				}
				choice("google", "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description", false)
				choice("dropbox", "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description", false)
				choice("webdav", "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description", false)
			})
		} else {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				choice("google", "setup.remoteProvider.googleDrive.title", "setup.remoteProvider.googleDrive.description", true)
				choice("dropbox", "setup.remoteProvider.dropbox.title", "setup.remoteProvider.dropbox.description", true)
				choice("webdav", "setup.remoteProvider.webdav.title", "setup.remoteProvider.webdav.description", true)
			})
		}
		ui.Dynamic(func() {
			switch kind.Get() {
			case "icloud":
				choosing := ui.NewSignal(false)
				ui.Text(trd(store, "settings.library.icloudDescription")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
					uikit.PrimaryButton(trd(store, "settings.library.addAction")).OnClick(func() { requestEnableICloud(store, choosing) })
				})
				iCloudChoiceDialog(store, choosing, func(move bool) {
					setICloudDriveEnabled(store, true, move)
					if done != nil {
						done()
					}
				}, nil)
			case "google", "dropbox", "webdav":
				cloudLibraryFlowView(store, cloud)
			default:
				field(store, "settings.library.folder", localPath, suggestedLibraryPath())
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Checkbox(synced, tr(store, "settings.library.syncedByOtherApp")).Style(style.Padding(2, 0), style.MinHeight(24), style.Grow(1))
					uikit.PlainButton(trd(store, "settings.library.browse")).OnClick(func() {
						pickFolder(store, tr(store, "settings.library.chooseFolder"), func(path string) { localPath.Set(path) })
					})
				})
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
					uikit.PrimaryButton(trd(store, "settings.library.addAction")).Disabled(func() bool { return strings.TrimSpace(localPath.Get()) == "" }).OnClick(func() {
						addLocalLibrary(store, strings.TrimSpace(localPath.Peek()), synced.Peek(), done)
					})
				})
			}
		})
	})
}

func addLocalLibrary(store *appstate.Store, path string, synced bool, done func()) {
	if store.Services == nil || store.Services.Library == nil || path == "" {
		return
	}
	store.Run(tr(store, "settings.library.addLibraryTitle"), func(ctx context.Context) error {
		var err error
		if synced && store.Services.Remote != nil {
			_, err = store.Services.Remote.RegisterSyncedFolder(ctx, path, "")
		} else {
			_, err = store.Services.Library.AddLocalLibrary(ctx, path)
		}
		if err == nil {
			store.Post(func() {
				store.RefreshLibrary()
				store.RefreshRemote()
				if done != nil {
					done()
				}
			})
		}
		return err
	})
}

type cloudLibraryFlow struct {
	provider    *ui.Signal[model.RemoteProvider]
	displayName *ui.Signal[string]
	serverURL   *ui.Signal[string]
	rootPath    *ui.Signal[string]
	username    *ui.Signal[string]
	password    *ui.Signal[string]
	status      *ui.Signal[string]
	authURL     *ui.Signal[string]
	busy        *ui.Signal[bool]
	mirror      *ui.Signal[bool]
	done        func()
	cancel      func()
	reauthorize *model.RegisteredLibrary
	confirming  *ui.Signal[*confirmRequest]
}

func newCloudLibraryFlow(store *appstate.Store, done func()) *cloudLibraryFlow {
	return &cloudLibraryFlow{
		provider: ui.NewSignal(model.RemoteProviderGoogleDrive), displayName: ui.NewSignal(""), serverURL: ui.NewSignal(""), rootPath: ui.NewSignal(""), username: ui.NewSignal(""), password: ui.NewSignal(""),
		status: ui.NewSignal(""), authURL: ui.NewSignal(""), busy: ui.NewSignal(false), mirror: ui.NewSignal(false), done: done,
		confirming: ui.NewSignal[*confirmRequest](nil),
	}
}

func newReauthorizeCloudLibraryFlow(store *appstate.Store, lib *model.RegisteredLibrary, done func()) *cloudLibraryFlow {
	flow := newCloudLibraryFlow(store, done)
	flow.reauthorize = lib
	flow.displayName.Set(lib.DisplayName)
	if lib.Provider != nil {
		flow.provider.Set(*lib.Provider)
	}
	if lib.ConnectionConfig != nil {
		flow.serverURL.Set(lib.ConnectionConfig.ServerURL)
		flow.username.Set(lib.ConnectionConfig.CredentialKey)
	}
	return flow
}

func activeLocalLibrary(store *appstate.Store) *model.RegisteredLibrary {
	registry := store.LibraryStatus.Get().Registry
	for i := range registry.Libraries {
		lib := &registry.Libraries[i]
		if registry.ActiveLibraryID != nil && lib.ID == *registry.ActiveLibraryID && lib.Kind == model.LibraryKindLocal {
			return lib
		}
	}
	return nil
}

func remoteConnectLabel(store *appstate.Store, provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return tr(store, "settings.library.connectGoogleDrive")
	case model.RemoteProviderDropbox:
		return tr(store, "settings.library.connectDropbox")
	default:
		return tr(store, "settings.library.connect")
	}
}

func cloudLibraryFlowView(store *appstate.Store, flow *cloudLibraryFlow) {
	provider := flow.provider.Get()
	if flow.reauthorize == nil {
		modeCard := func(mirror bool, titleKey, detail string) {
			row := ui.Row().Role(ui.RoleButton).Label(tr(store, titleKey)).Style(style.Grow(1), style.MinWidth(0.01), style.Gap(8), style.Padding(7, 8), style.Radius(7)).OnClick(func() { flow.mirror.Set(mirror) })
			row.Style(style.Background(func() style.Color {
				if flow.mirror.Get() == mirror {
					return style.Palette.SurfaceHover
				}
				return style.Color{}
			}), style.Dynamic(func() style.Attr {
				if uikit.Tactile.Get() && flow.mirror.Get() == mirror {
					return uikit.RaisedFace
				}
				return style.Of()
			}))
			row.Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(1)).Children(func() {
					ui.Text(trd(store, titleKey)).Style(style.FontSize(13), style.TextColor(style.Palette.Text))
					ui.Text(detail).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
				})
			})
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), uikit.Tactilely(uikit.Well, style.Padding(3), style.Radius(10), style.Gap(3))).Children(func() {
			modeCard(false, "settings.library.openRemoteLibrary", tr(store, "settings.library.openRemoteLibraryDescription"))
			mirrorDetail := tr(store, "settings.library.mirrorActiveLocalDescriptionNoLocal")
			if lib := activeLocalLibrary(store); lib != nil {
				mirrorDetail = tr(store, "settings.library.mirrorActiveLocalDescriptionWithName", map[string]any{"displayName": lib.DisplayName})
			}
			modeCard(true, "settings.library.createAndMirrorActiveLocal", mirrorDetail)
		})
	}
	if flow.reauthorize == nil {
		field(store, "settings.library.displayName", flow.displayName, tr(store, "settings.library.remoteLibraryDisplayName"))
	}
	// Reauthorizing reuses the saved folder, so the folder notes do not apply.
	if flow.reauthorize == nil {
		switch provider {
		case model.RemoteProviderGoogleDrive:
			ui.Text(trd(store, "settings.library.googleDriveBundledDescription")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		case model.RemoteProviderDropbox:
			ui.Text(trd(store, "settings.library.dropboxBundledDescription")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
		}
	}
	if provider == model.RemoteProviderWebDAV {
		field(store, "settings.library.webdavServerUrl", flow.serverURL, "https://")
		field(store, "settings.library.webdavLibraryPath", flow.rootPath, "/OpenKara")
		ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3)).Children(func() {
				ui.Text(trd(store, "settings.library.webdavUsername")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				ui.TextInput(flow.username).Autofill(ui.AutofillUsername).Label(tr(store, "settings.library.webdavUsername")).Style(style.Width(style.Fill))
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(3)).Children(func() {
				ui.Text(trd(store, "settings.library.webdavPassword")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				ui.TextInput(flow.password).Password(true).Autofill(ui.AutofillPassword).Label(tr(store, "settings.library.webdavPassword")).Style(style.Width(style.Fill))
			})
		})
	}
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
		if flow.cancel != nil {
			uikit.PlainButton(trd(store, "common.close")).OnClick(flow.cancel)
		}
		uikit.PrimaryButton(func() string {
			store.Locale.Get()
			if flow.busy.Get() {
				return tr(store, "settings.library.connecting")
			}
			if flow.mirror.Get() {
				return tr(store, "settings.library.createRemoteLibraryAndStartMirror")
			}
			return remoteConnectLabel(store, provider)
		}).Disabled(flow.busy.Get).OnClick(func() { connectCloudLibrary(store, flow) })
	})
	ui.Show(func() bool { return flow.status.Get() != "" }, func() {
		ui.Text(flow.status.Get).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.25))
	})
	ui.Show(func() bool { return flow.busy.Get() && flow.authURL.Get() != "" }, func() {
		textButton(trd(store, reopenSignInKey(provider)), func() {
			url := flow.authURL.Peek()
			store.Run(tr(store, reopenSignInKey(provider)), func(ctx context.Context) error {
				return store.Services.Remote.OpenAuthorizationURL(ctx, url)
			})
		})
	})
	localConfirmDialog(store, flow.confirming)
}

func reopenSignInKey(provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return "settings.library.openGoogleBrowserSignInAgain"
	case model.RemoteProviderDropbox:
		return "settings.library.openDropboxBrowserSignInAgain"
	default:
		return "settings.library.openBrowserSignInAgain"
	}
}

func signInOpenedText(store *appstate.Store, provider model.RemoteProvider) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return tr(store, "settings.library.googleSignInOpened")
	case model.RemoteProviderDropbox:
		return tr(store, "settings.library.dropboxSignInOpened")
	default:
		return tr(store, "settings.library.connecting")
	}
}

type remoteConnectResult struct {
	sessionID string
	err       error
}

func cloudConnection(flow *cloudLibraryFlow) model.RemoteConnectionConfig {
	provider := flow.provider.Peek()
	cfg := model.RemoteConnectionConfig{Type: provider, ServerURL: strings.TrimSpace(flow.serverURL.Peek())}
	if provider == model.RemoteProviderWebDAV {
		cfg.CredentialKey = strings.TrimSpace(flow.username.Peek())
		cfg.WebDAVPassword = flow.password.Peek()
	}
	return cfg
}

func connectCloudLibrary(store *appstate.Store, flow *cloudLibraryFlow) {
	if store.Services == nil || store.Services.Remote == nil || flow.busy.Peek() {
		return
	}
	cfg := cloudConnection(flow)
	if cfg.Type == model.RemoteProviderWebDAV {
		switch {
		case cfg.ServerURL == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterServerUrl"))
			return
		case cfg.CredentialKey == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterUsername"))
			return
		case cfg.WebDAVPassword == "":
			flow.status.Set(tr(store, "settings.library.webdavEnterPassword"))
			return
		}
	}
	flow.busy.Set(true)
	flow.status.Set(tr(store, "settings.library.connecting"))
	service := store.Services.Remote
	store.RunValue(tr(store, "settings.library.addLibraryTitle"), func(ctx context.Context) (any, error) {
		sessionID, err := awaitRemoteAuth(ctx, store, service, cfg, func(url string) {
			store.Post(func() {
				flow.authURL.Set(url)
				flow.status.Set(signInOpenedText(store, cfg.Type))
			})
		})
		return remoteConnectResult{sessionID, err}, nil
	}, func(value any) {
		result, _ := value.(remoteConnectResult)
		flow.busy.Set(false)
		flow.authURL.Set("")
		flow.status.Set("")
		if result.err != nil {
			if cfg.Type == model.RemoteProviderWebDAV {
				flow.status.Set(webDAVErrorText(store, result.err))
			} else {
				flow.status.Set(remoteConnectErrorText(store, cfg.Type, result.err))
			}
			return
		}
		name := strings.TrimSpace(flow.displayName.Peek())
		if name == "" {
			name = tr(store, "settings.library.remoteLibraryDisplayName")
		}
		candidate := model.RemoteLibraryCandidate{Provider: cfg.Type, DisplayName: name}
		if flow.reauthorize != nil {
			candidate.RemoteRootLocator = flow.reauthorize.RemoteRootLocator
			if cfg.Type == model.RemoteProviderWebDAV {
				if root := strings.TrimSpace(flow.rootPath.Peek()); root != "" {
					candidate.RemoteRootLocator = root
				}
			}
		} else if cfg.Type == model.RemoteProviderWebDAV {
			candidate.RemoteRootLocator = strings.TrimSpace(flow.rootPath.Peek())
			account := cfg.CredentialKey
			candidate.AccountID = &account
		}
		addCloudCandidate(store, flow, candidate)
	})
}

func remoteConnectErrorText(store *appstate.Store, provider model.RemoteProvider, err error) string {
	if provider == model.RemoteProviderGoogleDrive && strings.Contains(strings.ToLower(err.Error()), "oauth client id is missing") {
		return tr(store, "settings.library.googleDriveSignInNotConfigured")
	}
	return tr(store, "settings.library.remoteLibraryMissingId")
}

func webDAVErrorText(store *appstate.Store, err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "401") || strings.Contains(text, "403") || strings.Contains(text, "unauthor") || strings.Contains(text, "credential"):
		return tr(store, "settings.library.webdavSignInFailed")
	case strings.Contains(text, "no such host") || strings.Contains(text, "connection refused") || strings.Contains(text, "timeout") || strings.Contains(text, "network"):
		return tr(store, "settings.library.webdavUnreachable")
	default:
		return tr(store, "settings.library.webdavFolderFailed")
	}
}

type addCloudCandidateResult struct {
	remoteID     string
	choiceNeeded bool
	choices      []remote.ObjectChoice
	err          error
}

var remoteConnectSnapshotChoices = func(ctx context.Context, svc *remote.Service, remoteID string) (bool, []remote.ObjectChoice) {
	state, _ := svc.Status(remoteID)
	if state != remote.StateChoiceNeeded {
		return false, nil
	}
	choices, _ := svc.SnapshotChoices(ctx, remoteID)
	return true, choices
}

func addCloudCandidate(store *appstate.Store, flow *cloudLibraryFlow, candidate model.RemoteLibraryCandidate) {
	if store.Services == nil || store.Services.Remote == nil {
		return
	}
	cfg := cloudConnection(flow)
	mirrorSourceID := ""
	mirrorSourceName := ""
	if flow.reauthorize == nil && flow.mirror.Peek() {
		if lib := activeLocalLibrary(store); lib != nil {
			mirrorSourceID = lib.ID
			mirrorSourceName = lib.DisplayName
		} else {
			flow.status.Set(tr(store, "settings.library.mirrorActiveLocalDescriptionNoLocal"))
			return
		}
	}
	if flow.reauthorize != nil {
		run := func(relocate bool) {
			flow.busy.Set(true)
			store.RunValue(tr(store, "settings.library.reauthorizeRemoteRepository"), func(ctx context.Context) (any, error) {
				reconnect := store.Services.Remote.ReauthorizeRemoteLibrary
				if relocate {
					reconnect = store.Services.Remote.RelocateRemoteLibrary
				}
				if _, err := reconnect(ctx, flow.reauthorize.ID, candidate, cfg); err != nil {
					return err, nil
				}
				if store.Services.Library != nil {
					id := flow.reauthorize.ID
					_, err := store.Services.Library.SelectLibrary(ctx, &id)
					return err, nil
				}
				return error(nil), nil
			}, func(value any) {
				flow.busy.Set(false)
				if err, _ := value.(error); err != nil {
					flow.status.Set(tr(store, "settings.library.remoteLibraryMissingId"))
					return
				}
				store.Notify(appstate.ToastSuccess, tr(store, "settings.library.reauthorizeRemoteRepository"), tr(store, "settings.library.remoteLibraryConnected"))
				store.RefreshLibrary()
				store.RefreshRemote()
				if flow.done != nil {
					flow.done()
				}
			})
		}
		rootChanged := candidate.RemoteRootLocator != flow.reauthorize.RemoteRootLocator
		if candidate.Provider == model.RemoteProviderWebDAV {
			rootChanged = strings.Trim(candidate.RemoteRootLocator, "/") != strings.Trim(flow.reauthorize.RemoteRootLocator, "/")
		}
		if rootChanged {
			askConfirm(flow.confirming,
				tr(store, "settings.library.reauthorizeRemoteRepository"),
				tr(store, "settings.library.confirmRemoteRepositoryRelocation", map[string]any{"nextLocation": candidate.RemotePathDisplay}),
				tr(store, "common.confirm"), false,
				func() { run(true) })
			return
		}
		run(false)
		return
	}
	flow.busy.Set(true)
	store.RunValue(tr(store, "settings.library.addLibraryTitle"), func(ctx context.Context) (any, error) {
		if candidate.Provider != model.RemoteProviderWebDAV {
			created, err := store.Services.Remote.CreateRemoteLibrary(ctx, candidate.Provider, cfg, candidate.DisplayName)
			if err != nil {
				return addCloudCandidateResult{err: err}, nil
			}
			candidate = created
		}
		snapshot, err := store.Services.Remote.AddRemoteLibrary(ctx, candidate, cfg)
		if err != nil {
			return addCloudCandidateResult{err: err}, nil
		}
		remoteID := ""
		if snapshot.ActiveLibraryID != nil {
			remoteID = *snapshot.ActiveLibraryID
		}
		if mirrorSourceID != "" {
			if remoteID == "" {
				return addCloudCandidateResult{err: errors.New("remote library id missing")}, nil
			}
			if err := store.Services.Remote.MirrorLocalLibrary(ctx, mirrorSourceID, remoteID); err != nil {
				return addCloudCandidateResult{remoteID: remoteID, err: err}, nil
			}
		}
		var choiceNeeded bool
		var choices []remote.ObjectChoice
		if remoteID != "" {
			choiceNeeded, choices = remoteConnectSnapshotChoices(ctx, store.Services.Remote, remoteID)
		}
		// The user may have switched libraries while this ran; the choices
		// then belong to a library that is no longer active.
		if choiceNeeded && store.Services.Library != nil {
			if registry, err := store.Services.Library.RegistrySnapshot(ctx); err == nil && (registry.ActiveLibraryID == nil || *registry.ActiveLibraryID != remoteID) {
				choiceNeeded, choices = false, nil
			}
		}
		return addCloudCandidateResult{remoteID: remoteID, choiceNeeded: choiceNeeded, choices: choices}, nil
	}, func(value any) {
		flow.busy.Set(false)
		result, _ := value.(addCloudCandidateResult)
		if result.err != nil {
			flow.status.Set(tr(store, "settings.library.remoteLibraryMissingId"))
			return
		}
		if result.choiceNeeded {
			if len(result.choices) > 0 {
				store.RemoteState.Set(remote.StateChoiceNeeded)
				store.RemoteSnapshotChoices.Set(&appstate.RemoteSnapshotChoiceSet{LibraryID: result.remoteID, Choices: result.choices})
			}
			store.RefreshLibrary()
			store.RefreshRemote()
			if flow.done != nil {
				flow.done()
			}
			store.SettingsTab.Set(appstate.SettingsTabLibrary)
			store.SettingsOpen.Set(true)
			return
		}
		message := tr(store, "settings.library.remoteLibraryConnected")
		if mirrorSourceID != "" {
			message = tr(store, "settings.library.remoteLibraryCreatedAndMirroring", map[string]any{"displayName": mirrorSourceName})
		}
		store.Notify(appstate.ToastSuccess, tr(store, "settings.library.addLibraryTitle"), message)
		store.RefreshLibrary()
		store.RefreshRemote()
		if flow.done != nil {
			flow.done()
		}
	})
}
