package settings

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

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
