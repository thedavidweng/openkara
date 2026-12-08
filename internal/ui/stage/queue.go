package stage

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// Queue mutation methods are not in contracts.AudioService yet; the concrete
// audio engine implements them through QueueCoordinator, so these small
// structural interfaces use it when present and keep the UI responsive otherwise.
type queueReorderer interface {
	Reorder(entryID string, newIndex int) bool
}

type queueRemover interface {
	Remove(entryID string) bool
}

type queueClearer interface {
	Clear()
}

// QueuePanel is the collapsible right-side now-playing/up-next queue panel.
func QueuePanel(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Box().Style(
		style.Width(0), style.When(store.QueueOpen, style.Width(330), style.BorderWidth(0, 0, 0, 1)),
		style.Height(style.Fill), style.NoShrink(true), style.Background(theme.Surface),
		style.BorderWidth(0), style.BorderColor(theme.Border),
	).Label("Queue panel")
	root.Children(func() {
		ui.Show(store.QueueOpen, func() {
			panel := ui.Column().Style(style.Width(330), style.Height(style.Fill), style.Gap(8), style.Padding(10))
			panel.Children(func() {
				header := ui.Row().Style(style.Align(style.Center), style.Gap(8))
				header.Children(func() {
					ui.Text("Queue").Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
					uikit.Badge(theme, func() string { return fmt.Sprintf("%d", len(store.Queue.Get())) }, uikit.BadgeAccent)
					ui.Spacer()
					uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconClose, AriaLabel: "Close queue", OnClick: func() { store.QueueOpen.Set(false) }})
				})
				RotationControls(store)
				nowPlayingQueueRow(store, theme)
				upNextHeader(store, theme)
				scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1))
				scroll.Children(func() {
					ui.DynamicOn(func() string { return queueRenderKey(store) }, func(string) {
						items := store.Queue.Peek()
						if len(items) == 0 {
							uikit.EmptyState(theme, uikit.IconQueue, "Queue is empty", "Add songs from the library to build the rotation.")
							return
						}
						for i, item := range items {
							queueRow(store, theme, item, i, len(items))
						}
					})
				})
			})
		})
	})
	return root
}

func queueRenderKey(store *uistate.AppStore) string {
	items := store.Queue.Get()
	var b strings.Builder
	for _, item := range items {
		b.WriteString(item.ID)
		b.WriteByte('|')
		b.WriteString(item.SongID)
		b.WriteByte('|')
		if item.Singer != nil {
			b.WriteString(*item.Singer)
		}
		b.WriteByte(';')
	}
	return b.String()
}

// RotationControls is the queue header's singer-rotation control strip.
func RotationControls(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Gap(7), style.Padding(8), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD)).Label("Rotation controls")
	active := ui.NewSignal(store.Rotation.Peek().Active)
	ui.Watch(func() bool { return store.Rotation.Get().Active }, func(v, _ bool) {
		if v != active.Peek() {
			active.Set(v)
		}
	})
	ui.Watch(func() bool { return active.Get() }, func(v, _ bool) {
		if v != store.Rotation.Peek().Active {
			setRotationActive(store, v)
		}
	})
	root.Children(func() {
		row := ui.Row().Style(style.Align(style.Center), style.Gap(8))
		row.Children(func() {
			uikit.Icon(uikit.IconMic, 17).Style(style.TextColor(theme.Accent))
			ui.Text("Singer rotation").Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			ui.Spacer()
			uikit.Switch(theme, active, "Enable singer rotation")
		})
		row2 := ui.Row().Style(style.Align(style.Center), style.Gap(6))
		row2.Children(func() {
			uikit.Button(theme, func() string {
				if store.Rotation.Get().Mode == model.RotationRoundRobin {
					return "Round robin"
				}
				return "Single singer"
			}, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() {
				mode := model.RotationRoundRobin
				if store.Rotation.Peek().Mode == model.RotationRoundRobin {
					mode = model.RotationSingle
				}
				setRotationMode(store, mode)
			}})
			ui.Show(func() bool {
				rotation := store.Rotation.Get()
				return rotation.Active && rotation.Mode == model.RotationRoundRobin
			}, func() {
				uikit.Badge(theme, "Auto-interleave", uikit.BadgeAccent)
			})
		})
		ui.DynamicOn(func() string { return strings.Join(store.Rotation.Get().SingerNames, "|") }, func(string) {
			names := store.Rotation.Peek().SingerNames
			if len(names) == 0 {
				ui.Text("No singers configured").Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
				return
			}
			flow := ui.Row().Style(style.Gap(5))
			flow.Children(func() {
				for i, name := range names {
					variant := uikit.BadgeNeutral
					if i == store.Rotation.Peek().CurrentIndex && store.Rotation.Peek().Active {
						variant = uikit.BadgeAccent
					}
					uikit.Badge(theme, name, variant)
				}
			})
		})
	})
	return root
}

func setRotationActive(store *uistate.AppStore, active bool) {
	state := store.Rotation.Peek()
	state.Active = active
	store.Rotation.Set(state)
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Set singer rotation", func(ctx context.Context) error {
		return store.Services.Library.SetRotationActive(ctx, active)
	})
}

func setRotationMode(store *uistate.AppStore, mode model.RotationMode) {
	state := store.Rotation.Peek()
	state.Mode = mode
	store.Rotation.Set(state)
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Set rotation mode", func(ctx context.Context) error {
		return store.Services.Library.SetRotationMode(ctx, mode)
	})
}

func nowPlayingQueueRow(store *uistate.AppStore, theme uikit.Theme) {
	uikit.SectionHeader(theme, "Now playing")
	ui.DynamicOn(func() string {
		snapshot := store.Playback.Get()
		if snapshot.SongID == nil {
			return ""
		}
		return *snapshot.SongID
	}, func(songID string) {
		if songID == "" {
			ui.Text("Nothing playing").Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			return
		}
		row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(7), style.Background(theme.AccentSoft), style.Radius(theme.Radius.MD))
		row.Children(func() {
			uikit.Icon(uikit.IconMusic, 18).Style(style.TextColor(theme.Accent))
			ui.Column().Style(style.Grow(1), style.Gap(1)).Children(func() {
				ui.Text(func() string {
					if song := store.CurrentSong.Get(); song != nil {
						return stringOr(song.Title, songID)
					}
					return songID
				}).Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.MaxLines(1))
				ui.Text(func() string {
					if song := store.CurrentSong.Get(); song != nil {
						return stringOr(song.Artist, "Unknown artist")
					}
					return ""
				}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted), style.MaxLines(1))
			})
		})
	})
}

func upNextHeader(store *uistate.AppStore, theme uikit.Theme) {
	row := ui.Row().Style(style.Align(style.Center), style.MinHeight(32))
	row.Children(func() {
		ui.Text("Up next").Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
		ui.Spacer()
		uikit.Button(theme, "Clear", uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, Icon: uikit.IconTrash, Disabled: func() bool { return len(store.Queue.Get()) == 0 }, OnClick: func() {
			clearQueue(store)
		}})
	})
}

func queueRow(store *uistate.AppStore, theme uikit.Theme, item model.QueueItem, index, count int) {
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7), style.Padding(6), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceRaised), style.BorderWidth(1), style.BorderColor(theme.Border)).Label("Queue item " + stringOr(item.Title, item.SongID))
	row.Children(func() {
		ui.Textf("%d", index+1).Style(style.Width(20), style.FontSize(theme.Type.Small), style.TextColor(theme.TextSubtle), style.TextAlign(style.End))
		ui.Column().Style(style.Grow(1), style.Gap(2), style.MinWidth(0)).Children(func() {
			ui.Text(stringOr(item.Title, item.SongID)).Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.MaxLines(1))
			meta := stringOr(item.Artist, "Unknown artist")
			if item.Source != nil && *item.Source != "" {
				meta += " · " + *item.Source
			}
			ui.Text(meta).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted), style.MaxLines(1))
			if item.Singer != nil && *item.Singer != "" {
				uikit.Badge(theme, *item.Singer, uikit.BadgeAccent)
			}
		})
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconChevronUp, AriaLabel: "Move up", Disabled: index == 0, OnClick: func() {
			moveQueueItem(store, item.ID, index-1)
		}})
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconChevronDown, AriaLabel: "Move down", Disabled: index == count-1, OnClick: func() {
			moveQueueItem(store, item.ID, index+1)
		}})
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconMic, AriaLabel: "Assign singer", OnClick: func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSingerPicker, SingerPicker: &uistate.SingerPickerDialog{QueueEntryID: item.ID, Singer: item.Singer}})
		}})
		uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconTrash, AriaLabel: "Remove from queue", OnClick: func() {
			removeQueueItem(store, item.ID)
		}})
	})
}

func queueItemsWithout(items []model.QueueItem, index int) []model.QueueItem {
	out := make([]model.QueueItem, 0, len(items)-1)
	out = append(out, items[:index]...)
	out = append(out, items[index+1:]...)
	return out
}

func moveQueueItem(store *uistate.AppStore, entryID string, newIndex int) {
	items := append([]model.QueueItem(nil), store.Queue.Peek()...)
	oldIndex := -1
	for i, item := range items {
		if item.ID == entryID {
			oldIndex = i
			break
		}
	}
	if oldIndex < 0 || newIndex < 0 || newIndex >= len(items) {
		return
	}
	item := items[oldIndex]
	items = queueItemsWithout(items, oldIndex)
	items = append(items[:newIndex], append([]model.QueueItem{item}, items[newIndex:]...)...)
	if store.Services != nil && store.Services.Audio != nil {
		if backend, ok := store.Services.Audio.(queueReorderer); ok {
			backend.Reorder(entryID, newIndex)
		}
	}
	store.Queue.Set(items)
}

func removeQueueItem(store *uistate.AppStore, entryID string) {
	items := store.Queue.Peek()
	kept := make([]model.QueueItem, 0, len(items))
	removed := false
	for _, item := range items {
		if item.ID == entryID {
			removed = true
			continue
		}
		kept = append(kept, item)
	}
	if !removed {
		return
	}
	if store.Services != nil && store.Services.Audio != nil {
		if backend, ok := store.Services.Audio.(queueRemover); ok {
			backend.Remove(entryID)
		}
	}
	store.Queue.Set(kept)
}

func clearQueue(store *uistate.AppStore) {
	if len(store.Queue.Peek()) == 0 {
		return
	}
	if store.Services != nil && store.Services.Audio != nil {
		if backend, ok := store.Services.Audio.(queueClearer); ok {
			backend.Clear()
		}
	}
	store.Queue.Set(nil)
}
