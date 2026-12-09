package stage

import (
	"context"
	"fmt"
	"math/rand"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// Queue movement still uses the coordinator compatibility methods for
// per-item move/remove/clear; bulk ordering goes through AudioService.SetQueueOrder.
type queueReorderer interface {
	Reorder(entryID string, newIndex int) bool
}

type queueRemover interface {
	Remove(entryID string) bool
}

type queueClearer interface {
	Clear()
}

// QueuePanel is the collapsible right-side up-next queue panel.
func QueuePanel(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	filterSinger := ui.NewSignal("")
	root := ui.Box().Style(
		style.Width(0), style.When(store.QueueOpen, style.Width(280), style.BorderWidth(0, 0, 0, 1)),
		style.Height(style.Fill), style.NoShrink(true), style.Background(theme.Toolbar.Alpha(0.94)),
		style.BorderWidth(0), style.BorderColor(theme.Border.Alpha(0.86)), style.Overflow(style.ClipX),
	).Label("Queue panel")
	root.Children(func() {
		ui.Show(store.QueueOpen, func() {
			panel := ui.Column().Style(style.Width(280), style.Height(style.Fill))
			panel.Children(func() {
				header := ui.Row().Style(
					style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween),
					style.Padding(6.5, 13), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border.Alpha(0.86)), style.NoShrink(true),
				)
				header.Children(func() {
					title := ui.Row().Style(style.Align(style.Center), style.Gap(6.5))
					title.Children(func() {
						ui.Text("Up Next").Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.ControlPrimary))
						ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
							ui.Text(func() string {
								total := len(store.Queue.Get())
								if filter := filterSinger.Get(); filter != "" {
									return fmt.Sprintf("(%d/%d)", len(filteredQueueItems(store.Queue.Peek(), filter)), total)
								}
								return fmt.Sprintf("(%d)", total)
							}).Style(style.FontSize(13), style.TextColor(theme.TextDimmer))
						})
					})
					ui.Show(func() bool { return len(store.Queue.Get()) > 0 }, func() {
						button := ui.Button("Clear all").Style(
							style.Padding(3.25, 4.875), style.Radius(3.25), style.Background(style.Transparent),
							style.FontSize(11), style.TextColor(theme.TextDimmer),
							style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.ControlPrimary)),
						)
						button.OnClick(func() { clearQueue(store) })
					})
				})

				RotationControls(store, filterSinger)

				scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.Padding(3.25, 4.875))
				scroll.Children(func() {
					ui.DynamicOn(func() string { return queueRenderKey(store, filterSinger.Get()) }, func(string) {
						items := filteredQueueItems(store.Queue.Peek(), filterSinger.Peek())
						if len(items) == 0 {
							empty := ui.Box().Style(style.Width(style.Fill), style.MinHeight(104), style.Justify(style.Center), style.Align(style.Center))
							empty.Children(func() {
								ui.Text("Queue is empty").Style(style.FontSize(13), style.TextColor(theme.TextDimmer))
							})
							return
						}
						list := ui.Column().Style(style.Width(style.Fill), style.Gap(3.25))
						list.Children(func() {
							for i, item := range items {
								queueRow(store, theme, item, i, len(items))
							}
						})
					})
				})
			})
		})
	})
	return root
}

func queueRenderKey(store *uistate.AppStore, filter string) string {
	items := filteredQueueItems(store.Queue.Get(), filter)
	var b strings.Builder
	b.WriteString(filter)
	b.WriteByte('>')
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
func RotationControls(store *uistate.AppStore, filterSinger *ui.Signal[string]) ui.Element {
	theme := themeFor(store)
	adding := ui.NewSignal(false)
	newSinger := ui.NewSignal("")
	root := ui.Column().Style(
		style.Width(style.Fill), style.Gap(6.5), style.Padding(6.5, 9.75),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border.Alpha(0.86)), style.NoShrink(true),
	).Label("Rotation controls")
	root.Children(func() {
		header := ui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween))
		header.Children(func() {
			ui.Text("Singer").Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim))
			shuffle := ui.Button("").Label("Shuffle queue").Style(
				style.Padding(1.625, 6.5), style.Radius(3.25), style.BorderWidth(0), style.Background(style.Transparent), style.Gap(3.25),
				style.Align(style.Center), style.FontSize(11), style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.ControlPrimary)),
				style.Opacity(func() float32 {
					if len(store.Queue.Get()) <= 1 {
						return 0.3
					}
					return 1
				}),
			)
			shuffle.Disabled(func() bool { return len(store.Queue.Get()) <= 1 })
			shuffle.OnClick(func() { shuffleQueue(store) })
			shuffle.Children(func() {
				uikit.SvgIcon(lucideShuffle, 11).Style(style.TextColor(theme.TextDim))
				ui.Text("Shuffle").Style(style.FontSize(11), style.TextColor(theme.TextDim))
			})
		})

		ui.DynamicOn(func() string {
			return strings.Join(store.Rotation.Get().SingerNames, "|") + ">" + filterSinger.Get() + fmt.Sprint(adding.Get())
		}, func(string) {
			flow := ui.Row().Style(style.Wrap(true), style.Gap(3.25))
			flow.Children(func() {
				for _, name := range store.Rotation.Peek().SingerNames {
					singerTag(store, theme, filterSinger, name)
				}
				if adding.Peek() {
					field := uikit.TextField(theme, newSinger, "Singer name")
					field.Style(
						style.MinWidth(80), style.Width(80), style.Padding(1.625, 6.5), style.Radius(3.25),
						style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.FontSize(11),
					)
					field.OnSubmit(func() {
						addRotationSinger(store, newSinger.Peek())
						newSinger.Set("")
						adding.Set(false)
					})
					field.OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEscape {
							return false
						}
						newSinger.Set("")
						adding.Set(false)
						return true
					})
					field.Focus()
				} else {
					add := ui.Button("+ Assign Singer").Style(
						style.MinHeight(24), style.Padding(1.625, 6.5), style.Radius(3.25), style.BorderWidth(1), style.BorderStyle(style.Dashed),
						style.BorderColor(theme.Border), style.Background(style.Transparent), style.FontSize(11), style.TextColor(theme.TextDim),
						style.Hover(style.BorderColor(theme.Accent), style.TextColor(theme.Accent)),
					)
					add.OnClick(func() { adding.Set(true) })
				}
			})
		})
	})
	return root
}

func singerTag(store *uistate.AppStore, theme uikit.Theme, filterSinger *ui.Signal[string], name string) {
	selected := filterSinger.Peek() == name
	bg := theme.Hover
	fg := theme.Text
	weight := style.Regular
	if selected {
		bg = theme.Accent
		fg = theme.OnAccent
		weight = style.Medium
	}
	wrap := ui.Row().Style(style.Align(style.Center), style.Gap(0), style.Padding(0, 1.625, 0, 0), style.Radius(theme.Radius.Pill), style.Background(bg), style.NoShrink(true))
	wrap.Children(func() {
		tag := ui.Button(name).Label("Filter singer "+name).Style(
			style.MinHeight(24), style.MinWidth(0), style.Padding(3.25, 1.625, 3.25, 8.125), style.Radius(theme.Radius.Pill),
			style.BorderWidth(0), style.Background(style.Transparent), style.FontSize(11), style.FontWeight(weight), style.TextColor(fg),
			style.Hover(style.Background(style.Transparent), style.TextColor(fg)), style.Pressed(style.Background(style.Transparent), style.TextColor(fg)),
		)
		tag.OnClick(func() {
			if filterSinger.Peek() == name {
				filterSinger.Set("")
			} else {
				filterSinger.Set(name)
			}
		})
		remove := ui.Button("").Label("Remove singer "+name).Style(
			style.MinWidth(18), style.MinHeight(24), style.Width(18), style.Height(24), style.Padding(0),
			style.Justify(style.Center), style.Align(style.Center), style.Radius(theme.Radius.Circle),
			style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(fg.Alpha(0.62)),
			style.Hover(style.Background(style.Transparent), style.TextColor(fg)), style.Pressed(style.Background(style.Transparent), style.TextColor(fg)),
		)
		remove.OnClick(func() {
			requestRemoveRotationSinger(store, name, func() {
				if filterSinger.Peek() == name {
					filterSinger.Set("")
				}
			})
		})
		remove.Children(func() { uikit.Icon(uikit.IconClose, 10) })
	})
}

func requestRemoveRotationSinger(store *uistate.AppStore, name string, clearFilter func()) {
	assigned := make([]model.QueueItem, 0)
	for _, item := range store.Queue.Peek() {
		if item.Singer != nil && *item.Singer == name {
			assigned = append(assigned, item)
		}
	}
	remove := func() {
		for _, item := range assigned {
			removeQueueItem(store, item.ID)
		}
		removeRotationSinger(store, name)
		if clearFilter != nil {
			clearFilter()
		}
	}
	if len(assigned) == 0 {
		remove()
		return
	}
	store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogConfirmation, Confirmation: &uistate.ConfirmationDialog{
		Title:        "Remove singer?",
		Message:      "Songs assigned to this singer will be removed from the queue.",
		ConfirmLabel: "Remove singer",
		CancelLabel:  "Cancel",
		Danger:       true,
		OnConfirm:    remove,
	}})
}

func setRotationSingers(store *uistate.AppStore, singers []string) {
	state := store.Rotation.Peek()
	state.SingerNames = append([]string(nil), singers...)
	if len(singers) == 0 {
		state.CurrentIndex = 0
	} else if state.CurrentIndex >= len(singers) {
		state.CurrentIndex = len(singers) - 1
	}
	store.Rotation.Set(state)
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Set rotation singers", func(ctx context.Context) error {
		return store.Services.Library.SetRotationSingers(ctx, singers)
	})
}

func addRotationSinger(store *uistate.AppStore, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	singers := append([]string(nil), store.Rotation.Peek().SingerNames...)
	for _, existing := range singers {
		if existing == name {
			return
		}
	}
	singers = append(singers, name)
	setRotationSingers(store, singers)
}

func removeRotationSinger(store *uistate.AppStore, name string) {
	singers := store.Rotation.Peek().SingerNames
	out := make([]string, 0, len(singers))
	for _, singer := range singers {
		if singer != name {
			out = append(out, singer)
		}
	}
	setRotationSingers(store, out)
}

func shuffleQueue(store *uistate.AppStore) {
	items := append([]model.QueueItem(nil), store.Queue.Peek()...)
	if len(items) <= 1 {
		return
	}
	items = shuffledQueueItems(items)
	entryIDs := make([]string, 0, len(items))
	for _, item := range items {
		entryIDs = append(entryIDs, item.ID)
	}
	if store.Services != nil && store.Services.Audio != nil {
		store.SetQueueOrder(entryIDs)
		return
	}
	store.Queue.Set(items)
}

func shuffledQueueItems(items []model.QueueItem) []model.QueueItem {
	shuffle := func(values []model.QueueItem) {
		rand.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
	}
	hasAssignments := false
	groups := make(map[string][]model.QueueItem)
	unassigned := make([]model.QueueItem, 0, len(items))
	for _, item := range items {
		singer := ""
		if item.Singer != nil {
			singer = *item.Singer
		}
		if singer == "" {
			unassigned = append(unassigned, item)
			continue
		}
		hasAssignments = true
		groups[singer] = append(groups[singer], item)
	}
	if !hasAssignments {
		shuffle(items)
		return items
	}
	type singerGroup struct {
		items []model.QueueItem
	}
	ordered := make([]singerGroup, 0, len(groups))
	for _, group := range groups {
		shuffle(group)
		ordered = append(ordered, singerGroup{items: group})
	}
	shuffle(unassigned)
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if len(ordered[j].items) > len(ordered[i].items) {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	out := make([]model.QueueItem, 0, len(items))
	for {
		progressed := false
		for i := range ordered {
			if len(ordered[i].items) == 0 {
				continue
			}
			out = append(out, ordered[i].items[0])
			ordered[i].items = ordered[i].items[1:]
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return append(out, unassigned...)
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

func queueMenuText(store *uistate.AppStore, key, fallback string) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		if value := store.Services.I18n.T(key); value != key {
			return value
		}
	}
	return fallback
}

func attachQueueContextMenu(row ui.Element, build func(*ui.Menu)) {
	if runtime.GOOS == "darwin" {
		row.PopoverMenu(build)
		return
	}
	row.ContextMenu(build)
}

func playQueueItemNow(store *uistate.AppStore, item model.QueueItem) {
	store.PlaySong(item.SongID)
}

func queueRow(store *uistate.AppStore, theme uikit.Theme, item model.QueueItem, index, count int) {
	row := ui.Row().Style(
		style.Width(style.Fill), style.Align(style.Center), style.Gap(4.875), style.Padding(4.875, 9.75),
		style.Radius(theme.Radius.MD), style.Background(style.Transparent), style.BorderWidth(1), style.BorderColor(style.Transparent),
		style.Hover(style.Background(theme.Hover.Alpha(0.76))),
	).Label("Queue item " + stringOr(item.Title, item.SongID)).Group()
	attachQueueContextMenu(row, func(m *ui.Menu) {
		m.Item(queueMenuText(store, "queue.playNow", "Play Now")).OnClick(func() { playQueueItemNow(store, item) })
		m.Item(queueMenuText(store, "queue.assignSinger", "Assign Singer…")).OnClick(func() {
			store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSingerPicker, SingerPicker: &uistate.SingerPickerDialog{QueueEntryID: item.ID, Singer: item.Singer}})
		})
		m.Item(queueMenuText(store, "queue.removeFromQueue", "Remove from Queue")).Danger().OnClick(func() { removeQueueItem(store, item.ID) })
	})
	row.Children(func() {
		grip := ui.Button("").Label("Reorder queue item").Style(
			style.Width(20), style.Height(24), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
			style.Radius(4.875), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDimmer),
			style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.ControlPrimary)), style.Cursor(style.CursorGrab),
		)
		grip.Children(func() { uikit.SvgIcon(lucideGripVertical, 12) })

		movers := ui.Column().Style(style.NoShrink(true), style.Gap(0))
		movers.Children(func() {
			fullIndex := queueIndexByID(store.Queue.Peek(), item.ID)
			queueMoveButton(theme, "Move up", uikit.IconChevronUp, index == 0, func() { moveQueueItem(store, item.ID, fullIndex-1) })
			queueMoveButton(theme, "Move down", uikit.IconChevronDown, index == count-1, func() { moveQueueItem(store, item.ID, fullIndex+1) })
		})

		column := ui.Column().Style(style.Grow(1), style.Gap(1), style.MinWidth(0))
		column.Children(func() {
			ui.Text(stringOr(item.Title, item.SongID)).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.ControlPrimary), style.MaxLines(1))
			meta := stringOr(item.Artist, "Unknown artist")
			if item.Source != nil && *item.Source != "" {
				meta += " · " + *item.Source
			}
			ui.Text(meta).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.MaxLines(1))
		})

		if store.Rotation.Peek().Active {
			label := "Assign Singer"
			if item.Singer != nil && *item.Singer != "" {
				label = *item.Singer
			}
			chip := ui.Button(label).Label("Assign Singer").Style(
				style.Padding(1.625, 6.5), style.Radius(4.875), style.BorderWidth(1), style.BorderColor(theme.Border),
				style.Background(style.Transparent), style.FontSize(10), style.TextColor(theme.TextDim), style.NoShrink(true),
				style.Hover(style.BorderColor(theme.Accent), style.TextColor(theme.Accent)),
			)
			chip.OnClick(func() {
				store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogSingerPicker, SingerPicker: &uistate.SingerPickerDialog{QueueEntryID: item.ID, Singer: item.Singer}})
			})
		} else {
			// Keep the action reachable when rotation is off without showing a chip on every row.
			if item.Singer != nil && *item.Singer != "" {
				uikit.Badge(theme, *item.Singer, uikit.BadgeAccent)
			}
		}

		remove := ui.Button("").Label("Remove from queue").Style(
			style.Width(20), style.Height(24), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
			style.Radius(4.875), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDimmer), style.Opacity(0),
			style.GroupHover(style.Opacity(1)), style.GroupFocusWithin(style.Opacity(1)),
			style.Hover(style.TextColor(theme.ControlPrimary)),
		)
		remove.OnClick(func() { removeQueueItem(store, item.ID) })
		remove.Children(func() { uikit.Icon(uikit.IconClose, 12) })
	})
}

func queueMoveButton(theme uikit.Theme, label string, icon uikit.IconName, disabled bool, onClick func()) ui.Element {
	button := ui.Button("").Label(label).Style(
		style.Width(24), style.MinWidth(24), style.Height(24), style.MinHeight(24), style.Padding(0),
		style.Justify(style.Center), style.Align(style.Center), style.Radius(3.25), style.BorderWidth(0), style.Background(style.Transparent),
		style.TextColor(theme.TextDimmer), style.Opacity(func() float32 {
			if disabled {
				return 0.2
			}
			return 1
		}),
		style.Hover(style.TextColor(theme.ControlPrimary)),
	)
	if disabled {
		button.Disabled(true)
	}
	button.OnClick(onClick)
	button.Children(func() { uikit.Icon(icon, 10) })
	return button
}

func queueIndexByID(items []model.QueueItem, id string) int {
	for i, item := range items {
		if item.ID == id {
			return i
		}
	}
	return -1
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
