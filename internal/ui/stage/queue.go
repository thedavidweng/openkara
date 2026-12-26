package stage

import (
	"context"
	"fmt"
	"math/rand"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// Queue movement still uses the coordinator compatibility methods for
// per-item move/remove/clear; bulk ordering goes through AudioService.SetQueueOrder.
func queueCoordinator(store *appstate.Store) (*audio.QueueCoordinator, bool) {
	if store == nil || store.Services == nil || store.Services.Audio == nil {
		return nil, false
	}
	return store.Services.Audio.QueueCoordinator, true
}

// QueuePanel is the collapsible right-side up-next queue panel.
func QueuePanel(store *appstate.Store) ui.Element {
	QueueDialogHost(store)
	theme := themeFor(store)
	filterSinger := ui.NewSignal("")
	liftedID := ui.NewSignal("")
	announcement := ui.NewSignal("")
	root := ui.Column().Style(
		style.Width(0), style.When(store.QueueOpen, style.Width(280), style.BorderWidth(0, 0, 0, 1)), style.Height(style.Fill),
		style.NoShrink(true), style.Background(theme.Toolbar.Alpha(0.94)), style.BorderColor(theme.Border), style.Overflow(style.ClipX),
	).Role(ui.RoleRegion).Label(tr(store, "a11y.queuePanel")).Hidden(func() bool { return !store.QueueOpen.Get() })
	root.Children(func() {
		// Only screen readers take this in: sighted visitors see the row move.
		ui.Text(announcement).Role(ui.RoleStatus).Style(style.Position(style.Absolute), style.Width(1), style.Height(1), style.Overflow(style.Clip), style.TextColor(style.Transparent))
		ui.Show(store.QueueOpen, func() {
			header := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Padding(7, 12), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border), style.NoShrink(true))
			header.Children(func() {
				title := ui.Row().Style(style.Align(style.Center), style.Gap(6))
				title.Children(func() {
					ui.Text(tr(store, "queue.upNext")).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.ControlPrimary)).Role(ui.RoleHeading).Level(2)
					ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
						ui.Text(func() string {
							total, filter := len(store.Queue.Get()), filterSinger.Get()
							return pick(filter != "", fmt.Sprintf("(%d/%d)", len(filteredQueueItems(store.Queue.Peek(), filter)), total), fmt.Sprintf("(%d)", total))
						}).Style(style.FontSize(13), style.TextColor(theme.TextDimmer))
					})
				})
				ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
					uikit.Button(theme, tr(store, "queue.clearAll"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { clearQueue(store) }})
				})
			})
			RotationControls(store, filterSinger)
			scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.Padding(4, 5))
			scroll.Children(func() {
				items := func() []model.QueueItem { return filteredQueueItems(store.Queue.Get(), filterSinger.Get()) }
				ui.Show(func() bool { return len(items()) == 0 }, func() {
					empty := ui.Box().Style(style.Width(style.Fill), style.MinHeight(100), style.Justify(style.Center), style.Align(style.Center))
					empty.Children(func() { ui.Text(tr(store, "queue.empty")).Style(style.FontSize(13), style.TextColor(theme.TextDimmer)) })
				}, func() {
					list := ui.Column().Role(ui.RoleList).Label(tr(store, "queue.upNext")).Style(style.Width(style.Fill), style.Gap(3))
					list.Children(func() {
						ui.For(items, func(item model.QueueItem) string { return item.ID }, func(item model.QueueItem) {
							queueRow(store, theme, item, liftedID, announcement)
						})
					})
				})
			})
		})
	})
	return root
}

func filteredQueueItems(items []model.QueueItem, singer string) []model.QueueItem {
	if singer == "" {
		return items
	}
	out := make([]model.QueueItem, 0, len(items))
	for _, item := range items {
		if item.Singer != nil && *item.Singer == singer {
			out = append(out, item)
		}
	}
	return out
}

// RotationControls is the queue header's compact singer filter and ordering section.
func RotationControls(store *appstate.Store, filterSinger *ui.Signal[string]) ui.Element {
	theme := themeFor(store)
	adding, newSinger := ui.NewSignal(false), ui.NewSignal("")
	root := ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(7, 10), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border), style.NoShrink(true)).Label(tr(store, "a11y.rotationControls"))
	root.Children(func() {
		header := ui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween))
		header.Children(func() {
			ui.Text(tr(store, "rotation.singer")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim)).Role(ui.RoleHeading).Level(3)
			ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
				uikit.Button(theme, tr(store, "rotation.nextSinger"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: tr(store, "rotation.nextSinger"), Disabled: func() bool { return len(store.Rotation.Get().SingerNames) == 0 }, OnClick: func() {
					state := store.Rotation.Peek()
					if len(state.SingerNames) > 0 {
						state.CurrentIndex = (state.CurrentIndex + 1) % len(state.SingerNames)
						setRotationState(store, state)
					}
				}})
				uikit.Button(theme, tr(store, "queue.shuffle"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh, AriaLabel: tr(store, "queue.shuffle"), Disabled: func() bool { return len(store.Queue.Get()) <= 1 }, OnClick: func() { shuffleQueue(store) }})
			})
		})
		flow := ui.Row().Style(style.Wrap(true), style.Gap(3))
		flow.Children(func() {
			ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(name string) string {
				return name + fmt.Sprint(filterSinger.Get() == name)
			}, func(name string) { singerTag(store, theme, filterSinger, name) })
			ui.Show(adding, func() {
				field := uikit.TextField(theme, newSinger, tr(store, "rotation.singerName"))
				field.Style(style.MinWidth(80), style.Width(80), style.Padding(2, 6), style.FontSize(11))
				close := func() { newSinger.Set(""); adding.Set(false) }
				field.OnSubmit(func() { addRotationSinger(store, newSinger.Peek()); close() })
				field.OnTextKey(func(k ui.TextKey) bool {
					if k.Key != ui.KeyEscape {
						return false
					}
					close()
					return true
				})
				field.Focus()
			}, func() {
				label := func() string {
					store.Locale.Get()
					return "+ " + tr(store, "rotation.addSinger")
				}
				uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { adding.Set(true) }})
			})
		})
	})
	return root
}

func singerTag(store *appstate.Store, theme uikit.Theme, filterSinger *ui.Signal[string], name string) {
	selected := filterSinger.Peek() == name
	bg := pick(selected, theme.Accent, theme.Hover)
	fg := pick(selected, theme.OnAccent, theme.Text)
	weight := pick(selected, style.Medium, style.Regular)
	wrap := ui.Row().Style(style.Align(style.Center), style.Padding(0, 1, 0, 0), style.Radius(theme.Radius.Pill), style.Background(bg), style.NoShrink(true))
	wrap.Children(func() {
		tag := ui.Button(name).Label(tr(store, "queue.filterSinger", map[string]any{"singer": name})).Checked(selected).Style(style.MinHeight(24), style.MinWidth(24), style.Padding(2, 1, 2, 8), style.Radius(theme.Radius.Pill), style.BorderWidth(0), style.Background(style.Transparent), style.FontSize(11), style.FontWeight(weight), style.TextColor(fg))
		tag.OnClick(func() { filterSinger.Set(pick(filterSinger.Peek() == name, "", name)) })
		remove := stageIconButton(tr(store, "queue.removeSinger", map[string]any{"singer": name}), 24, 24, theme.Radius.Circle, style.MinWidth(24), style.TextColor(fg.Alpha(0.7)), style.Hover(style.Background(style.Transparent), style.TextColor(fg)))
		remove.OnClick(func() {
			requestRemoveRotationSinger(store, name, func() {
				if filterSinger.Peek() == name {
					filterSinger.Set("")
				}
			})
		}).Children(func() { uikit.Icon(uikit.IconClose, 10) })
	})
}

func requestRemoveRotationSinger(store *appstate.Store, name string, clearFilter func()) {
	if name == "" {
		return
	}
	assigned := filteredQueueItems(store.Queue.Peek(), name)
	remove := func() {
		for _, item := range assigned {
			removeQueueItem(store, item.ID)
		}
		removeRotationSinger(store, name)
		clearFilter()
	}
	if len(assigned) == 0 {
		remove()
		return
	}
	removeSingerDialog.Set(&queueConfirm{onConfirm: remove})
}

func setRotationState(store *appstate.Store, state model.RotationState) {
	state.SingerNames = slices.Clone(state.SingerNames)
	if len(state.SingerNames) == 0 {
		state.CurrentIndex = 0
	} else {
		state.CurrentIndex = min(max(state.CurrentIndex, 0), len(state.SingerNames)-1)
	}
	store.Rotation.Set(state)
	if store.Services != nil && store.Services.Audio != nil {
		store.Services.Audio.SetRotationState(state)
	}
	if store.Services != nil && store.Services.Library != nil {
		store.Run("Set rotation singers", func(ctx context.Context) error { return store.Services.Library.SetRotationState(ctx, state) })
	}
}

func setRotationSingers(store *appstate.Store, singers []string) {
	state := store.Rotation.Peek()
	state.SingerNames = append([]string(nil), singers...)
	state.CurrentIndex = min(state.CurrentIndex, max(0, len(singers)-1))
	setRotationState(store, state)
}

func addRotationSinger(store *appstate.Store, name string) {
	name = strings.TrimSpace(name)
	if name == "" || slices.Contains(store.Rotation.Peek().SingerNames, name) {
		return
	}
	setRotationSingers(store, append(slices.Clone(store.Rotation.Peek().SingerNames), name))
}

func removeRotationSinger(store *appstate.Store, name string) {
	state := store.Rotation.Peek()
	removed := slices.Index(state.SingerNames, name)
	if removed < 0 {
		return
	}
	state.SingerNames = slices.Delete(slices.Clone(state.SingerNames), removed, removed+1)
	switch {
	case len(state.SingerNames) == 0:
		state.CurrentIndex = 0
	case removed < state.CurrentIndex:
		state.CurrentIndex--
	case state.CurrentIndex >= len(state.SingerNames):
		state.CurrentIndex = 0
	}
	setRotationState(store, state)
}

func shuffleQueue(store *appstate.Store) {
	items := shuffledQueueItems(slices.Clone(store.Queue.Peek()))
	if len(items) <= 1 {
		return
	}
	if store.Services != nil && store.Services.Audio != nil {
		entryIDs := make([]string, 0, len(items))
		for _, item := range items {
			entryIDs = append(entryIDs, item.ID)
		}
		store.Run("Reorder queue", func(ctx context.Context) error {
			return store.Services.Audio.SetQueueOrder(ctx, entryIDs)
		})
		return
	}
	store.Queue.Set(items)
}

func shuffledQueueItems(items []model.QueueItem) []model.QueueItem {
	if len(items) <= 1 {
		return items
	}
	shuffle := func(values []model.QueueItem) {
		rand.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
	}
	groups := make(map[string][]model.QueueItem)
	unassigned := make([]model.QueueItem, 0, len(items))
	for _, item := range items {
		if item.Singer == nil || *item.Singer == "" {
			unassigned = append(unassigned, item)
		} else {
			groups[*item.Singer] = append(groups[*item.Singer], item)
		}
	}
	ordered := make([][]model.QueueItem, 0, len(groups))
	assigned := 0
	for _, group := range groups {
		shuffle(group)
		assigned += len(group)
		ordered = append(ordered, group)
	}
	shuffle(unassigned)
	slices.SortStableFunc(ordered, func(a, b []model.QueueItem) int { return len(b) - len(a) })
	out := make([]model.QueueItem, 0, len(items))
	for round := 0; len(out) < assigned; round++ {
		for _, group := range ordered {
			if round < len(group) {
				out = append(out, group[round])
			}
		}
	}
	return append(out, unassigned...)
}

func queueMenuText(store *appstate.Store, key, fallback string) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		if value := store.Services.I18n.T(key); value != key {
			return value
		}
	}
	return fallback
}

func attachQueueContextMenu(row ui.Element, build func(*ui.Menu)) {
	pick(runtime.GOOS == "darwin", row.PopoverMenu, row.ContextMenu)(uikit.StyledMenu(build))
}

func queueRow(store *appstate.Store, theme uikit.Theme, item model.QueueItem, liftedID *ui.Signal[string], announce *ui.Signal[string]) {
	lifted := func() bool { return liftedID.Get() == item.ID }
	row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5), style.Padding(5, 8), style.Radius(theme.Radius.MD), style.Hover(style.Background(theme.Hover)), style.Dynamic(func() style.Attr {
		if lifted() {
			if uikit.Tactile.Get() {
				return style.Of(style.BorderWidth(1), style.BorderColor(style.Transparent), uikit.Chip(theme.Accent), style.Shadow(style.BoxShadow{Spread: 1, Color: theme.Accent.Alpha(0.45), Inset: true}, style.BoxShadow{Y: 8, Blur: 20, Spread: -6, Color: style.RGBA(0, 0, 0, 0.5)}))
			}
			return style.Of(style.Background(theme.AccentSoft), style.BorderWidth(1), style.BorderColor(theme.Accent.Alpha(0.45)))
		}
		return style.Of(style.BorderWidth(1), style.BorderColor(style.Transparent))
	})).Label(tr(store, "queue.item", map[string]any{"title": stringOr(item.Title, item.SongID)})).Role(ui.RoleListItem).Group()
	assignSinger := func() {
		singerDialog.Set(&singerRequest{entryID: item.ID, singer: item.Singer})
	}
	title := func() string { return stringOr(item.Title, item.SongID) }
	announceDrop := func() {
		items := store.Queue.Peek()
		at := queueIndexByID(items, item.ID)
		if at > 0 {
			announce.Set(tr(store, "queue.dragEndAfter", map[string]any{"title": title(), "overTitle": stringOr(items[at-1].Title, items[at-1].SongID)}))
		} else if len(items) > 1 {
			announce.Set(tr(store, "queue.dragEndBefore", map[string]any{"title": title(), "overTitle": stringOr(items[1].Title, items[1].SongID)}))
		}
	}
	attachQueueContextMenu(row, func(m *ui.Menu) {
		m.Item(queueMenuText(store, "queue.playNow", "Play Now")).OnClick(func() { playNow(store, item.SongID) })
		items := store.Queue.Peek()
		at := queueIndexByID(items, item.ID)
		move := func(by int) func() {
			return func() {
				moveQueueItem(store, item.ID, queueIndexByID(store.Queue.Peek(), item.ID)+by)
				announceDrop()
			}
		}
		m.Item(tr(store, "queue.moveUp")).Disabled(at <= 0).OnClick(move(-1))
		m.Item(tr(store, "queue.moveDown")).Disabled(at >= len(items)-1).OnClick(move(1))
		m.Item(queueMenuText(store, "queue.assignSinger", "Assign Singer…")).OnClick(assignSinger)
		m.Item(queueMenuText(store, "queue.removeFromQueue", "Remove from Queue")).Danger().OnClick(func() { removeQueueItem(store, item.ID) })
	})
	row.Children(func() {
		handle := ui.Button("⋮⋮").Label(tr(store, "queue.reorder", map[string]any{"title": title()})).Tooltip(tr(store, "queue.dragToReorder")).Description(tr(store, "queue.dragInstructions")).Style(
			style.Width(24), style.MinWidth(24), style.Height(36), style.MinHeight(36), style.Padding(0), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDimmer), style.FontSize(12), style.Cursor(style.CursorPointer), style.NoShrink(true),
			style.Hover(style.TextColor(theme.Text)), style.Dynamic(func() style.Attr {
				if lifted() {
					return style.Of(style.TextColor(theme.Accent))
				}
				return style.Of()
			}))
		toggleLift := func() {
			if lifted() {
				liftedID.Set("")
				announceDrop()
			} else {
				liftedID.Set(item.ID)
				announce.Set(tr(store, "queue.dragStart", map[string]any{"title": title()}))
			}
		}
		handle.OnClick(toggleLift)
		handle.OnKey(func(k ui.KeyEvent) bool {
			if !lifted() {
				return false
			}
			fullIndex := queueIndexByID(store.Queue.Peek(), item.ID)
			switch k.Key {
			case ui.KeyUp:
				moveQueueItem(store, item.ID, fullIndex-1)
				return true
			case ui.KeyDown:
				moveQueueItem(store, item.ID, fullIndex+1)
				return true
			case ui.KeyEscape:
				liftedID.Set("")
				announce.Set(tr(store, "queue.dragCancel"))
				return true
			case ui.KeyEnter, ui.KeySpace:
				liftedID.Set("")
				announceDrop()
				return true
			}
			return false
		})
		column := ui.Column().Style(style.Grow(1), style.Gap(1), style.MinWidth(0))
		column.Children(func() {
			ui.Text(title()).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.MaxLines(1))
			meta := stringOr(item.Artist, tr(store, "common.unknownArtist"))
			if item.Source != nil && *item.Source != "" {
				meta += " · " + *item.Source
			}
			ui.Text(meta).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.MaxLines(1))
		})
		if store.Rotation.Peek().Active {
			uikit.Button(theme, stringOr(item.Singer, tr(store, "rotation.assignSinger")), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: tr(store, "rotation.assignSinger"), OnClick: assignSinger})
		} else if item.Singer != nil && *item.Singer != "" {
			uikit.Badge(theme, *item.Singer, uikit.BadgeAccent)
		}
		remove := stageIconButton(tr(store, "queue.remove", map[string]any{"title": title()}), 24, 24, 6, style.TextColor(theme.TextDimmer), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.GroupFocusWithin(style.Opacity(1)), style.Hover(style.TextColor(theme.Text)))
		remove.OnClick(func() { removeQueueItem(store, item.ID) }).Children(func() { uikit.Icon(uikit.IconClose, 12) })
	})
}

func queueIndexByID(items []model.QueueItem, id string) int {
	return slices.IndexFunc(items, func(item model.QueueItem) bool { return item.ID == id })
}

func moveQueueItem(store *appstate.Store, entryID string, newIndex int) {
	items := slices.Clone(store.Queue.Peek())
	oldIndex := queueIndexByID(items, entryID)
	if oldIndex < 0 || newIndex < 0 || newIndex >= len(items) {
		return
	}
	item := items[oldIndex]
	items = slices.Insert(slices.Delete(items, oldIndex, oldIndex+1), newIndex, item)
	if backend, ok := queueCoordinator(store); ok {
		backend.Reorder(entryID, newIndex)
	}
	store.Queue.Set(items)
}

func removeQueueItem(store *appstate.Store, entryID string) {
	items := store.Queue.Peek()
	index := queueIndexByID(items, entryID)
	if index < 0 {
		return
	}
	if backend, ok := queueCoordinator(store); ok {
		backend.Remove(entryID)
	}
	store.Queue.Set(slices.Delete(slices.Clone(items), index, index+1))
}

func clearQueue(store *appstate.Store) {
	if len(store.Queue.Peek()) == 0 {
		return
	}
	if backend, ok := queueCoordinator(store); ok {
		backend.Clear()
	}
	store.Queue.Set(nil)
}
