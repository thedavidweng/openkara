package settings

import (
	"time"

	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/remote"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

const snapshotKey = "settings.library.snapshot."

func sortedCopies(in []remote.ObjectChoice) []remote.ObjectChoice {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b remote.ObjectChoice) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func snapshotPicker(store *appstate.Store, theme uikit.Theme, lib model.RegisteredLibrary) {
	if lib.Kind != model.LibraryKindRemote {
		return
	}
	pending := func() bool {
		set := store.RemoteSnapshotChoices.Get()
		return store.RemoteState.Get() == remote.StateChoiceNeeded && set != nil && set.LibraryID == lib.ID && len(set.Choices) > 0
	}
	ui.DynamicOn(pending, func(required bool) {
		if !required && (lib.Provider == nil || *lib.Provider != model.RemoteProviderGoogleDrive) {
			return
		}
		open := ui.NewSignal(required)
		var cancel context.CancelFunc
		committed := false
		ui.Watch(open.Get, func(now, was bool) {
			if was && !now {
				if cancel != nil {
					cancel()
				}
				if required && !committed {
					cancelSnapshotConnection(store, lib.ID)
				}
			}
		})
		textButton(trd(store, snapshotKey+"reselect"), func() { open.Set(true) })
		ui.Dialog(open, func(panel ui.Element) {
			committed = false
			dialogCtx, stop := context.WithCancel(context.Background())
			cancel = stop
			ui.OnCleanup(stop)
			var initial []remote.ObjectChoice
			if required {
				initial = sortedCopies(store.RemoteSnapshotChoices.Peek().Choices)
			}
			choices := ui.NewSignal(&initial)
			selected := ui.NewSignal("")
			busy := ui.NewSignal(false)
			message := ui.NewSignal("")
			if len(initial) > 0 && initial[0].Changed {
				message.Set(tr(store, snapshotKey+"changed"))
			}
			title := tr(store, snapshotKey+"title")
			// All candidates must be compared together after a retry. Never keep a
			// selection across a changed candidate set or a failed final review.
			type result struct {
				items   []remote.ObjectChoice
				err     error
				changed bool
			}
			run := func(id string) {
				if busy.Peek() || store.Services == nil || store.Services.Remote == nil {
					return
				}
				svc := store.Services.Remote
				busy.Set(true)
				message.Set("")
				store.RunValue(title, func(ctx context.Context) (any, error) {
					ctx, release := context.WithCancel(ctx)
					defer release()
					unregister := context.AfterFunc(dialogCtx, release)
					defer unregister()
					if dialogCtx.Err() != nil {
						return result{err: context.Canceled}, nil
					}
					if id != "" {
						err := svc.ChooseSnapshot(ctx, lib.ID, id)
						if !errors.Is(err, remote.ErrChoiceNeeded) {
							return result{err: err}, nil
						}
					}
					items, err := svc.ReselectSnapshotChoices(ctx, lib.ID)
					return result{sortedCopies(items), err, id != ""}, nil
				}, func(v any) {
					if dialogCtx.Err() != nil {
						return
					}
					r := v.(result)
					busy.Set(false)
					if id != "" && !r.changed && r.err == nil {
						committed = true
						open.Set(false)
						store.RefreshLibrary()
						store.RefreshRemote()
						return
					}
					if !open.Peek() {
						return
					}
					if r.changed {
						selected.Set("")
					}
					if r.err != nil {
						message.Set(tr(store, snapshotKey+"failed"))
						return
					}
					before := *choices.Peek()
					changed := len(before) > 0 && !slices.EqualFunc(before, r.items, func(a, b remote.ObjectChoice) bool {
						return a.ID == b.ID && a.Size == b.Size && a.ModifiedTime.Equal(b.ModifiedTime) && (a.ID != selected.Peek() || b.Problem == "")
					})
					if changed || r.changed || len(r.items) == 0 {
						selected.Set("")
						message.Set(tr(store, snapshotKey+"changed"))
					}
					choices.Set(&r.items)
				})
			}
			if !required {
				run("")
			}
			size := ui.Current().Size()
			width := func() float32 {
				limit := float32(800)
				if len(*choices.Get()) > 2 {
					limit = 1060
				}
				return min(limit, size.Get().Width-16)
			}
			panel.Label(title).Style(uikit.Dialog, style.MaxWidth(1060), style.Width(func() style.Length { return style.Px(width()) }), style.Padding(24, 28), style.Gap(16), style.Radius(22), style.Background(theme.Surface))
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(12)).Children(func() {
				ui.Text(title).Style(style.FontSize(22), style.FontWeight(style.Bold), style.TextColor(theme.Text), style.Grow(1), style.Wrap(true))
				textButton(trd(store, "common.cancel"), func() { open.Set(false) }).Style(style.MinHeight(36), style.FontSize(15))
			})
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(func() style.Length { return style.Px(max(80, size.Get().Height-195)) })).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
					path := lib.RemotePathDisplay
					if lib.Provider != nil {
						path = remoteProviderName(store, *lib.Provider) + " / " + path
					}
					ui.Text(path).Style(style.FontSize(15), style.TextColor(theme.Text), style.FontWeight(style.Semibold), style.Wrap(true))
					ui.Text(tr(store, "settings.library.snapshotChoiceNeeded")).Style(style.FontSize(15), style.TextColor(theme.TextDim), style.Wrap(true))
					ui.Show(busy.Get, func() { ui.Text(tr(store, "common.loading")).Style(style.TextColor(theme.TextDim)) })
					ui.Show(func() bool { return message.Get() != "" }, func() {
						ui.Text(message.Get).Style(style.TextColor(theme.Danger), style.Wrap(true))
						textButton(trd(store, "common.retry"), func() { run("") }).Disabled(busy.Get)
					})
					ui.DynamicOn(choices.Get, func(items *[]remote.ObjectChoice) {
						snapshotGrid(store, theme, *items, width, selected, busy, func() { run("") })
					})
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.Padding(12, 0, 0, 0)).Children(func() {
				uikit.PrimaryButton(trd(store, snapshotKey+"confirm")).Style(style.MinHeight(44), style.MinWidth(160), style.Radius(22), style.FontSize(15)).Disabled(func() bool { return selected.Get() == "" || busy.Get() }).OnClick(func() {
					if id := selected.Peek(); id != "" {
						run(id)
					}
				})
			})
		})
	})
}

// timeText formats a modification time for the card details line.
func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func snapshotGrid(store *appstate.Store, t uikit.Theme, items []remote.ObjectChoice, width func() float32, selected *ui.Signal[string], busy *ui.Signal[bool], retry func()) {
	if len(items) == 0 {
		return
	}
	failures := 0
	partial := false
	same := len(items) == 2
	for _, c := range items {
		if c.Problem != "" {
			failures++
		}
		partial = partial || c.Partial
		same = same && len(c.Unique) == 0 && c.Count == items[0].Count
	}
	notice := ""
	switch {
	case failures == len(items):
		notice = "allFailed"
	case failures > 0:
		notice = "someFailed"
	case partial:
		notice = "partial"
	case same:
		notice = "same"
	}
	if notice != "" {
		ui.Text(tr(store, snapshotKey+notice)).Style(style.TextColor(t.Text), style.FontSize(14), style.Wrap(true))
	}
	ui.DynamicOn(func() int { return min(len(items), 3, max(1, int(width()-44)/297)) }, func(cols int) {
		for start := 0; start < len(items); start += cols {
			ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Start)).Children(func() {
				for offset := range cols {
					i := start + offset
					if i >= len(items) {
						ui.Box().Style(style.Width(0), style.Grow(1))
						continue
					}
					snapshotCard(store, t, i, items[i], notice == "", selected, busy, retry)
				}
			})
		}
	})
}

func snapshotCard(store *appstate.Store, t uikit.Theme, index int, c remote.ObjectChoice, compare bool, selected *ui.Signal[string], busy *ui.Signal[bool], retry func()) {
	suffix := ""
	for n := index + 1; n > 0; n = (n - 1) / 26 {
		suffix = string(rune('A'+(n-1)%26)) + suffix
	}
	name := tr(store, snapshotKey+"name", map[string]any{"suffix": suffix})
	size := formatBytes(uint64(max(0, c.Size)))
	details := size
	if !c.ModifiedTime.IsZero() {
		details = tr(store, snapshotKey+"modified", map[string]any{
			"time": c.ModifiedTime.Local().Format("2006-01-02 15:04"), "size": size,
		})
	}
	// A copy that could not be read has no song count. Its prominent line
	// carries the reason instead, so nothing looks like a reading.
	reason := ""
	if c.Problem != "" {
		reason = c.Problem
		switch reason {
		case "format", "download", "forbidden", "version":
		default:
			reason = "failed"
		}
		if when := timeText(c.ModifiedTime); when != "" {
			details = tr(store, snapshotKey+"modified", map[string]any{"time": when, "size": size})
		} else {
			details = size
		}
	}
	chosen := func() bool { return selected.Get() == c.ID }
	ui.Column().Style(style.Width(0), style.Grow(1), style.MinWidth(0.01), style.Padding(16), style.Gap(12), style.Background(t.SurfaceMuted), style.Radius(18), style.BorderWidth(2), style.BorderColor(func() style.Color {
		if chosen() {
			return t.Text
		}
		return style.Transparent
	})).Children(func() {
		header := ui.Column().Style(style.Width(style.Fill), style.Gap(8))
		count := trCount(store, "catalog.streaming.songCount", c.Count)
		if c.Problem == "" {
			header.Role(ui.RoleRadio).Label(name+" · "+details+" · "+count).Focusable().Checked(chosen).OnClick(func() { selected.Set(c.ID) }).Style(style.Cursor(style.CursorPointer), style.Checked(style.Background(style.Transparent)))
		}
		header.Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Text(name).Style(style.Grow(1), style.FontSize(18), style.FontWeight(style.Semibold), style.TextColor(t.Text))
				if c.Selected {
					ui.Text(tr(store, "settings.library.active")).Style(style.TextColor(t.TextDim), style.Padding(0, 8))
				}
				if c.Problem == "" {
					ui.Text(func() string {
						if chosen() {
							return "✓"
						}
						return ""
					}).Style(style.Width(23), style.Height(23), style.Radius(12), style.BorderWidth(1), style.BorderColor(t.TextDim), style.Background(func() style.Color {
						if chosen() {
							return t.Text
						}
						return style.Transparent
					}), style.TextColor(t.Surface), style.FontSize(17), style.TextAlign(style.Center))
				}
			})
			ui.Text(details).Style(style.FontSize(14), style.TextColor(t.TextDim), style.Wrap(true))
			if c.Problem == "" {
				ui.Text(count).Style(style.FontSize(26), style.FontWeight(style.Bold), style.TextColor(t.Text))
			} else {
				ui.Text(tr(store, snapshotKey+reason)).Style(style.FontSize(17), style.FontWeight(style.Semibold), style.TextColor(t.Text), style.Wrap(true))
			}
		})
		if c.Problem != "" {
			textButton(trd(store, "common.retry"), retry).Label(tr(store, snapshotKey+"retryCopy", map[string]any{"name": name})).Disabled(busy.Get)
		} else if compare {
			expanded := ui.NewSignal(true)
			all := ui.NewSignal(false)
			label := tr(store, snapshotKey+"uniqueCount", map[string]any{"count": len(c.Unique)})
			ui.Button(func() string {
				if expanded.Get() {
					return label + "  ▴"
				}
				return label + "  ▾"
			}).Label(label+" · "+name).Expanded(expanded).Disabled(len(c.Unique) == 0).OnClick(func() { expanded.Set(!expanded.Peek()) }).Style(style.Width(style.Fill), style.MinHeight(50), style.FontSize(15), style.FontWeight(style.Semibold), style.Background(style.Transparent), style.TextColor(t.Text), style.BorderWidth(1, 0, 0, 0), style.BorderColor(t.Border))
			ui.Show(expanded.Get, func() {
				ui.DynamicOn(all.Get, func(showAll bool) {
					for i, song := range c.Unique {
						if i >= 5 && !showAll {
							break
						}
						title, artist, _ := strings.Cut(song, " — ")
						ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
							ui.Text(fmt.Sprintf("%d.  %s", i+1, title)).Style(style.FontSize(17), style.TextColor(t.Text), style.FontWeight(style.Semibold), style.Wrap(true))
							if artist != "" {
								ui.Text(artist).Style(style.FontSize(15), style.TextColor(t.TextDim), style.Wrap(true))
							}
						})
					}
					if len(c.Unique) > 5 && !showAll {
						textButton(trd(store, "catalog.streaming.showAll"), func() { all.Set(true) }).Label(tr(store, snapshotKey+"showAllCopy", map[string]any{"name": name}))
					}
				})
			})
		}
	})
}

// AddRemoteLibrary activates before discovery. Roll back only that transaction,
// never an existing selection or a later switch made in another window.
func cancelSnapshotConnection(store *appstate.Store, id string) {
	set := store.RemoteSnapshotChoices.Peek()
	if set == nil || set.LibraryID != id || set.Prior == nil || store.Services.Library == nil {
		return
	}
	prior := set.Prior
	if prior.ActiveLibraryID != nil && *prior.ActiveLibraryID == id {
		return
	}
	svcTask(store, "common.cancel", func(ctx context.Context) error {
		current, err := store.Services.Library.RegistrySnapshot(ctx)
		if err != nil || current.ActiveLibraryID == nil || *current.ActiveLibraryID != id {
			return err
		}
		if _, err := store.Services.Library.SelectLibrary(ctx, prior.ActiveLibraryID); err != nil {
			return err
		}
		for _, existing := range prior.Libraries {
			if existing.ID == id {
				return nil
			}
		}
		// Only unregister a newly added local mirror; never delete remote files.
		_, err = store.Services.Remote.DeleteLibrary(ctx, id, false)
		return err
	}, func() { store.RefreshLibrary(); store.RefreshRemote() })
}
