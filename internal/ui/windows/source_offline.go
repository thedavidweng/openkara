package windows

import (
	"context"
	"maps"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// SetOfflineStatus shows which songs of a source are on this device.
func SetOfflineStatus(store *appstate.Store, status model.OfflineStatus) {
	statuses := maps.Clone(store.OfflineSongs.Peek())
	statuses[status.SourceID] = status
	store.OfflineSongs.Set(statuses)
}

// NotifyOfflineFailed says that a run of downloads left songs out.
func NotifyOfflineFailed(store *appstate.Store) {
	store.Notify(appstate.ToastError, tr(store, "catalog.streaming.offline.failed"), tr(store, "catalog.streaming.offline.failedHint"))
}

func (b *sourceBrowser) offlineStatus() model.OfflineStatus {
	return b.store.OfflineSongs.Get()[b.source.SourceID]
}

func (b *sourceBrowser) offlineState(track model.StreamingTrack) model.OfflineSongState {
	return b.offlineStatus().Songs[track.RemoteTrackID]
}

// watchOffline keeps the list of downloaded songs in step with the downloads.
func (b *sourceBrowser) watchOffline() {
	runValue(b.store, "Open downloaded songs", func(context.Context) (model.OfflineStatus, error) {
		return b.store.Services.Catalog.OfflineStatus(b.source.SourceID)
	}, func(status model.OfflineStatus) { SetOfflineStatus(b.store, status) })
	ui.Watch(func() int { return b.offlineStatus().Downloaded }, func(int, int) {
		page := b.roots["offline"]
		if page == nil {
			return
		}
		runValue(b.store, "List downloaded songs", func(context.Context) ([]model.StreamingTrack, error) {
			return b.store.Services.Catalog.OfflineTracks(b.source.SourceID, "")
		}, page.tracks.Set)
	})
}

func (b *sourceBrowser) queueOffline(run func(context.Context) (left int, err error)) {
	runValue(b.store, "Download songs", run, func(left int) {
		if left == 0 {
			return
		}
		limit := b.offlineStatus().Limit
		if limit == 0 {
			b.store.Notify(appstate.ToastWarning, b.tr("offline.notAllowed"), b.tr("offline.notAllowedHint", map[string]any{"name": b.source.Name}))
			return
		}
		b.store.Notify(appstate.ToastWarning, b.tr("offline.limitReached"), b.tr("offline.limitHint", map[string]any{"limit": limit}))
	})
}

func (b *sourceBrowser) download(track model.StreamingTrack) {
	b.queueOffline(func(context.Context) (int, error) {
		return b.store.Services.Catalog.DownloadOffline(b.source.SourceID, []string{track.RemoteTrackID})
	})
}

func (b *sourceBrowser) removeDownload(track model.StreamingTrack) {
	b.store.Run("Remove download", func(context.Context) error {
		return b.store.Services.Catalog.RemoveOffline(b.source.SourceID, []string{track.RemoteTrackID})
	})
}

// downloadAllButton downloads a playlist, or the liked songs when playlistID
// is empty.
func (b *sourceBrowser) downloadAllButton(playlistID string) ui.Element {
	listing := ui.NewSignal(false)
	return uikit.Button(b.theme, b.tr("offline.downloadAll"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconDownload, Loading: listing.Get, OnClick: func() {
		listing.Set(true)
		b.queueOffline(func(ctx context.Context) (int, error) {
			defer b.store.Post(func() { listing.Set(false) })
			return b.store.Services.Catalog.DownloadOfflineList(ctx, b.source.SourceID, playlistID)
		})
	}})
}

// offlineHeader counts the downloaded songs against the account's limit.
func (b *sourceBrowser) offlineHeader() {
	confirming := ui.NewSignal(false)
	ui.Show(func() bool { return b.offlineStatus().Downloaded != 0 }, func() {
		uikit.Row(10, func() {
			ui.Text(func() string {
				status := b.offlineStatus()
				return b.tr("offline.usage", map[string]any{"count": status.Downloaded, "limit": status.Limit})
			}).Style(style.FontSize(b.theme.Type.Small), style.TextColor(b.theme.TextDim), style.FontFeatures("tnum"))
			uikit.Btn(b.theme, b.tr("offline.removeAll"), uikit.ButtonSecondary, func() { confirming.Set(true) }).Style(style.MinHeight(24), style.FontSize(b.theme.Type.Small))
		}).Style(style.Align(style.Center))
	})
	ui.Dialog(confirming, func(panel ui.Element) {
		title := b.tr("offline.removeAllTitle", map[string]any{"name": b.source.Name})
		panel.Label(title).Style(style.Width(380), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Text(b.tr("offline.removeAllBody")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.Wrap(true))
		uikit.Row(8, func() {
			uikit.PlainButton(tr(b.store, "common.cancel")).OnClick(func() { confirming.Set(false) })
			uikit.PlainButton(b.tr("offline.removeAll")).Style(uikit.Destructive).OnClick(func() {
				confirming.Set(false)
				b.store.Run("Remove downloads", func(context.Context) error {
					return b.store.Services.Catalog.RemoveOffline(b.source.SourceID, nil)
				})
			})
		}).Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(6, 0, 0, 0))
	})
}

// offlineBar follows a run of downloads. One song shows on its row alone.
func (b *sourceBrowser) offlineBar() {
	ui.Show(func() bool { return b.offlineStatus().Total > 1 }, func() {
		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(5), style.Padding(8, 10), style.Margin(0, 0, 12, 0), style.Background(b.theme.SurfaceRaised), style.BorderWidth(1), style.BorderColor(b.theme.Border), style.Radius(b.theme.Radius.MD)).Children(func() {
			uikit.Row(10, func() {
				ui.Text(func() string {
					status := b.offlineStatus()
					return b.tr("offline.progress", map[string]any{"completed": status.Completed, "total": status.Total})
				}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(b.theme.Text), style.FontFeatures("tnum"), style.Grow(1), style.MinWidth(0.01))
				uikit.PlainButton(tr(b.store, "common.cancel")).OnClick(func() {
					b.store.Run("Cancel downloads", func(context.Context) error {
						return b.store.Services.Catalog.CancelOfflineDownloads(b.source.SourceID)
					})
				}).Style(style.MinHeight(24))
			}).Style(style.Width(style.Fill), style.Align(style.Center))
			ui.ProgressBar(func() float64 {
				status := b.offlineStatus()
				return float64(status.Completed) / float64(max(1, status.Total))
			}).Label(b.tr("offline.downloading")).Style(style.Width(style.Fill))
		})
	})
}

func offlineButton(store *appstate.Store, theme uikit.Theme, track model.StreamingTrack, actions trackActions) {
	ui.DynamicOn(func() model.OfflineSongState { return actions.offline(track) }, func(state model.OfflineSongState) {
		switch state {
		case model.OfflineSongDownloaded:
			label := tr(store, "catalog.streaming.offline.remove")
			uikit.IconBtn(theme, uikit.IconCheck, label, func() { actions.removeDownload(track) }).Tooltip(label).Style(style.TextColor(theme.Success))
		case model.OfflineSongQueued:
			label := tr(store, "catalog.streaming.statusQueued")
			uikit.IconBtn(theme, uikit.IconDownload, label, nil).Tooltip(label).Disabled(true)
		case model.OfflineSongDownloading:
			ui.Box().Style(style.Width(28), style.Height(28), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				uikit.Spinner(theme).Label(tr(store, "catalog.streaming.offline.downloading")).Style(style.Width(14), style.Height(14))
			})
		default:
			label := tr(store, "catalog.streaming.offline.download")
			uikit.IconBtn(theme, uikit.IconDownload, label, func() { actions.download(track) }).Tooltip(label)
		}
	})
}
