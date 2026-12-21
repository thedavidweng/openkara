package settings

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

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
