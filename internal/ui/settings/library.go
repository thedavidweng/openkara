package settings

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func libraryPage(store *uistate.AppStore, theme uikit.Theme) {
	settingsSection(store, theme, "settings.library.label", "", func() {
		ui.Show(func() bool { return len(store.LibraryStatus.Get().Registry.Libraries) == 0 }, func() {
			ui.Text(trd(store, "settings.library.noLibrary")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim))
		})
		libraryList(store, theme)
		pick := func(titleKey string) func() { return pickLibraryFolder(store, titleKey, store.RefreshLibrary) }
		actions := ui.Row().Style(style.Gap(theme.Spacing.SM), style.Wrap(true))
		actions.Children(func() {
			smallButton(theme, trd(store, "settings.library.newLibrary"), uikit.IconPlus, pick("setup.dialogTitleCreate"))
			smallButton(theme, trd(store, "settings.library.openLibrary"), uikit.IconFolder, pick("setup.dialogTitleOpen"))
			smallButton(theme, trd(store, "settings.library.addRemoteLibrary"), uikit.IconGlobe, func() {
				store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogRemoteWizard, RemoteWizard: &uistate.RemoteWizardDialog{}})
			})
			if runtime.GOOS == "darwin" && remoteICloudAvailable() {
				smallButton(theme, trd(store, "settings.library.icloudDrive"), uikit.IconCloud, func() {
					store.Run(tr(store, "settings.library.icloudDrive"), func(ctx context.Context) error {
						_, err := store.Services.Remote.EnableICloudDrive(ctx)
						if err == nil {
							store.RefreshLibrary()
						}
						return err
					})
				})
			}
		})
	})
	remoteCacheSection(store, theme)
	remoteDiagnosticsSection(store, theme)
}

func remoteICloudAvailable() bool { return remoteICloudRoot() != "" }
func remoteICloudRoot() string    { return remoteICloudDriveRoot() }

func libraryList(store *uistate.AppStore, theme uikit.Theme) {
	ui.For(func() []model.RegisteredLibrary { return store.LibraryStatus.Get().Registry.Libraries }, func(lib model.RegisteredLibrary) string { return lib.ID }, func(lib model.RegisteredLibrary) {
		active := func() bool {
			id := store.LibraryStatus.Get().Registry.ActiveLibraryID
			return id != nil && *id == lib.ID
		}
		insetPanel(theme, func() {
			head := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM))
			head.Children(func() {
				icon := uikit.IconMusic
				if lib.Kind == model.LibraryKindRemote {
					icon = uikit.IconGlobe
				}
				uikit.Icon(icon, 14).Style(style.TextColor(theme.TextDim), style.NoShrink(true))
				ui.Text(lib.DisplayName).Style(style.FontWeight(style.Medium), style.TextColor(theme.Text), style.Grow(1), style.MaxLines(1))
				ui.Show(active, func() { uikit.Icon(uikit.IconCheck, 14).Style(style.TextColor(theme.Accent)) })
			})
			ui.Text(func() string {
				path := lib.RootPath
				if path == "" {
					path = lib.RemotePathDisplay
				}
				if lib.Kind == model.LibraryKindRemote && lib.Provider != nil {
					path = string(*lib.Provider) + " · " + path
				}
				return path
			}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.MaxLines(1))
			libraryRowActions(store, theme, lib, active)
		})
	})
}

func libraryRowActions(store *uistate.AppStore, theme uikit.Theme, lib model.RegisteredLibrary, active func() bool) {
	deleteLibrary := func(labelKey string, destroy bool) {
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		store.Run(tr(store, labelKey), func(ctx context.Context) error {
			_, err := store.Services.Library.DeleteLibrary(ctx, lib.ID, destroy)
			if err == nil {
				store.RefreshLibrary()
			}
			return err
		})
	}
	row := ui.Row().Style(style.Gap(2))
	row.Children(func() {
		if lib.Kind != model.LibraryKindRemote && active() {
			uikit.IconBtn(theme, uikit.IconCheck, tr(store, "settings.integrity.checkButton"), func() {
				if store.Services == nil || store.Services.Library == nil {
					return
				}
				store.RunValue(tr(store, "settings.integrity.checkButton"), func(ctx context.Context) (any, error) {
					report, err := store.Services.Library.CheckLibraryIntegrity(ctx)
					return &report, err
				}, func(value any) {
					report, _ := value.(*model.IntegrityReport)
					store.IntegrityReport.Set(report)
					store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogIntegrityReport, IntegrityReport: &uistate.IntegrityReportDialog{Report: report}})
				})
			})
		}
		uikit.IconBtn(theme, uikit.IconEdit, tr(store, "settings.library.renameLibrary"), func() {
			showInput(store, tr(store, "settings.library.renameLibrary"), "", lib.DisplayName, "", tr(store, "common.save"), func(name string) {
				name = strings.TrimSpace(name)
				if store.Services == nil || store.Services.Library == nil || name == "" {
					return
				}
				svcTask(store, "settings.library.renameLibrary", func(ctx context.Context) error {
					_, err := store.Services.Library.RenameLibrary(ctx, lib.ID, name)
					return err
				}, store.RefreshLibrary)
			})
		})
		uikit.IconBtn(theme, uikit.IconClose, tr(store, "settings.library.removeLibrary"), func() {
			message := tr(store, "settings.library.confirmDisconnectLocal", map[string]any{"appName": "OpenKara"})
			if lib.Kind == model.LibraryKindRemote {
				provider := tr(store, "settings.library.thisLibrary")
				if lib.Provider != nil {
					keys := map[model.RemoteProvider]string{
						model.RemoteProviderGoogleDrive: "setup.remoteProvider.googleDrive.title",
						model.RemoteProviderDropbox:     "setup.remoteProvider.dropbox.title",
						model.RemoteProviderWebDAV:      "setup.remoteProvider.webdav.title",
					}
					if key, ok := keys[*lib.Provider]; ok {
						provider = tr(store, key)
					}
				}
				message = tr(store, "settings.library.confirmDisconnectRemote", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara", "provider": provider})
			}
			confirm(store, tr(store, "settings.library.removeLibrary"), message, tr(store, "common.confirm"), true, func() { deleteLibrary("settings.library.removeLibrary", false) })
		})
		if lib.Kind != model.LibraryKindRemote {
			uikit.IconBtn(theme, uikit.IconTrash, tr(store, "settings.library.deleteLibrary"), func() {
				showInput(store, tr(store, "settings.library.typeToConfirmDelete", map[string]any{"displayName": lib.DisplayName}),
					tr(store, "settings.library.confirmDeleteLocal", map[string]any{"displayName": lib.DisplayName, "appName": "OpenKara"}),
					"", lib.DisplayName, tr(store, "common.confirm"), func(name string) {
						if name != lib.DisplayName {
							store.Notify(uistate.ToastError, tr(store, "settings.library.deleteLibrary"), tr(store, "settings.library.confirmNameMismatch", map[string]any{"displayName": lib.DisplayName}))
							return
						}
						deleteLibrary("settings.library.deleteLibrary", true)
					})
			}).Style(style.TextColor(theme.Danger))
		}
	})
}

func remoteCacheSection(store *uistate.AppStore, theme uikit.Theme) {
	type option struct {
		label string
		bytes uint64
	}
	options := []option{{"512 MB", 512 << 20}, {"1 GB", 1 << 30}, {"2 GB", 2 << 30}, {"4 GB", 4 << 30}, {"8 GB", 8 << 30}}
	labels := make([]string, len(options))
	selected := ui.NewSignal("2 GB")
	configured, hasConfigured := cfgValue(store, func(c *config.AppConfig) uint64 { return c.EffectiveRemoteCacheBytesLimit() })
	for i, opt := range options {
		labels[i] = opt.label
		if hasConfigured && configured == opt.bytes {
			selected.Set(opt.label)
		}
	}
	ui.Watch(selected.Get, func(label, _ string) {
		for _, opt := range options {
			if opt.label == label {
				bytes := opt.bytes
				persistConfig(store, "Save remote cache limit", func(c *config.AppConfig) { c.RemoteCacheBytesLimit = &bytes })
				store.SetRemoteCacheLimit(opt.bytes)
			}
		}
	})
	settingsSection(store, theme, "settings.remoteCache.label", "settings.remoteCache.description", func() {
		ui.Text(func() string {
			stats := store.RemoteCacheStats.Get()
			entries := fmt.Sprint(stats.EntryCount)
			if stats.PinnedCount > 0 {
				entries = fmt.Sprintf("%d (%d %s)", stats.EntryCount, stats.PinnedCount, tr(store, "settings.remoteCache.pinned"))
			}
			return fmt.Sprintf("%s: %s / %s\n%s: %s", tr(store, "settings.remoteCache.used"), fmtBytes(stats.UsedBytes), fmtBytes(stats.LimitBytes), tr(store, "settings.remoteCache.entries"), entries)
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
		limit := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Spacing.SM))
		limit.Children(func() {
			ui.Text("Cache size limit").Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.Grow(1))
			uikit.Select(theme, selected, labels).Style(style.Width(110)).Label("Remote cache size limit")
		})
		uikit.Button(theme, trd(store, "settings.remoteCache.clearButton"), uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: func() {
			if store.Services != nil && store.Services.Remote != nil {
				svcTask(store, "settings.remoteCache.clearButton", func(ctx context.Context) error { return store.Services.Remote.ClearCache(ctx) }, store.RefreshRemote)
			}
		}}).Style(style.AlignSelf(style.Start))
	})
}

func remoteDiagnosticsSection(store *uistate.AppStore, theme uikit.Theme) {
	ui.Show(func() bool { return store.RemoteDiagnostics.Get().HasActiveRemote }, func() {
		settingsSection(store, theme, "settings.remoteDiagnostics.label", "settings.remoteDiagnostics.description", func() {
			ui.Show(func() bool { return store.RemoteDiagnostics.Get().Conflict != nil }, func() { remoteConflictPanel(store, theme) })
			ui.Text(func() string {
				diag := store.RemoteDiagnostics.Get()
				lines := []string{
					tr(store, "settings.remoteDiagnostics.state") + ": " + syncStateText(store, diag.LocalState),
					tr(store, "settings.remoteDiagnostics.generation") + ": " + fmt.Sprint(diag.CommittedGeneration),
				}
				if diag.RepositoryID != nil {
					id := strv(diag.RepositoryID, "")
					if len(id) > 8 {
						id = id[:8]
					}
					lines = append(lines, tr(store, "settings.remoteDiagnostics.repositoryId")+": "+id)
				}
				if diag.LastErrorCode != nil {
					lines = append(lines, tr(store, "settings.remoteDiagnostics.lastError")+": "+strv(diag.LastErrorCode, ""))
				}
				return strings.Join(lines, "\n")
			}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
			ui.Show(func() bool { return len(store.RemoteDiagnostics.Get().RecentOperations) > 0 }, func() {
				ui.Text(trd(store, "settings.remoteDiagnostics.recentOps")).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
				ui.For(func() []model.RemoteOperation { return store.RemoteDiagnostics.Get().RecentOperations }, func(op model.RemoteOperation) string { return op.OperationID }, func(op model.RemoteOperation) {
					text := string(op.Kind) + " · " + string(op.State)
					if op.ErrorCode != nil {
						text += " · " + strv(op.ErrorCode, "")
					}
					ui.Text(text).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDim))
				})
			})
			smallButton(theme, trd(store, "settings.remoteDiagnostics.refresh"), uikit.IconRefresh, store.RefreshRemote).Style(style.AlignSelf(style.Start))
		})
	})
}

func syncStateText(store *uistate.AppStore, state string) string {
	switch state {
	case "publishing":
		return tr(store, "settings.remoteDiagnostics.statePublishing")
	case "choice_needed":
		return tr(store, "settings.remoteDiagnostics.stateChoiceNeeded")
	case "offline":
		return tr(store, "settings.remoteDiagnostics.stateOffline")
	default:
		return tr(store, "settings.remoteDiagnostics.stateUpToDate")
	}
}

func remoteConflictPanel(store *uistate.AppStore, theme uikit.Theme) {
	insetPanel(theme, func() {
		ui.Text(trd(store, "settings.remoteDiagnostics.conflictTitle")).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Danger))
		ui.Text(trd(store, "settings.remoteDiagnostics.conflictBody")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		ui.Text(func() string {
			conflict := store.RemoteDiagnostics.Get().Conflict
			if conflict == nil {
				return ""
			}
			names := make([]string, 0, len(conflict.Songs))
			for _, song := range conflict.Songs {
				names = append(names, strv(song.Title, song.SongID))
			}
			return tr(store, "settings.remoteDiagnostics.conflictSongs") + " " + strings.Join(names, ", ")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
		resolve := func(resolution model.RemoteConflictResolution) func() {
			return func() {
				conflict := store.RemoteDiagnostics.Peek().Conflict
				if store.Services == nil || store.Services.Remote == nil || conflict == nil {
					return
				}
				ids := make([]string, 0, len(conflict.Songs))
				for _, song := range conflict.Songs {
					ids = append(ids, song.SongID)
				}
				svcTask(store, "settings.remoteDiagnostics.label", func(ctx context.Context) error {
					return store.Services.Remote.ResolveConflict(ctx, conflict.OperationID, resolution, ids)
				}, store.RefreshRemote)
			}
		}
		row := ui.Row().Style(style.Gap(theme.Spacing.SM))
		row.Children(func() {
			smallButton(theme, trd(store, "settings.remoteDiagnostics.conflictKeepLocal"), "", resolve(model.RemoteConflictKeepLocal))
			smallButton(theme, trd(store, "settings.remoteDiagnostics.conflictUseRemote"), "", resolve(model.RemoteConflictUseRemote))
		})
	})
}
