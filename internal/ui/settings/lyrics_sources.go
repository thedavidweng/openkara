package settings

import (
	"context"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/lyrics"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var (
	chevronUp   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m18 15-6-6-6 6"/></svg>`))
	chevronDown = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg>`))
)

var lyricsSourceNames = map[string]string{
	lyrics.SourceAMLL: "AMLL", lyrics.SourceLRCLIB: "LRCLIB", lyrics.SourceMusixmatch: "Musixmatch", lyrics.SourceLrcAPI: "LrcAPI",
}

const musixmatchKeyURL = "https://developer.musixmatch.com/"

type lyricsSourceList struct {
	store   *appstate.Store
	sources *ui.Signal[[]config.LyricsSourcePreference]
	hasKey  *ui.Signal[bool]
	input   *ui.Signal[*inputRequest]
}

// lyricsSourcesSection lists the online lyrics sources in the user's order.
func lyricsSourcesSection(store *appstate.Store) {
	saved, _ := cfgValue(store, func(c *config.AppConfig) []config.LyricsSourcePreference { return c.EffectiveLyricsSources() })
	if saved == nil {
		saved = (&config.AppConfig{}).EffectiveLyricsSources()
	}
	list := &lyricsSourceList{store: store, sources: ui.NewSignalFunc(saved, nil), hasKey: ui.NewSignal(false), input: ui.NewSignal[*inputRequest](nil)}
	if store.Services != nil && store.Services.Lyrics != nil {
		store.Run(tr(store, "settings.lyricsSources.keyTitle"), func(context.Context) error {
			key, err := store.Services.Lyrics.MusixmatchKey()
			store.Dispatch(func() { list.hasKey.Set(key != "") })
			return err
		})
	}
	localInputDialog(store, list.input)
	section(store, "settings.lyricsSources.label", func() {
		theme := themeOf(store)
		ui.Text(trd(store, "settings.lyricsSources.description")).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3), style.Padding(0, 0, 4, 0))
		rows := ui.Column().Role(ui.RoleList).Label(tr(store, "settings.lyricsSources.label")).Style(style.Width(style.Fill), style.Gap(2))
		rows.Children(func() {
			ui.For(list.shown, func(p config.LyricsSourcePreference) string { return p.ID }, func(p config.LyricsSourcePreference) { list.row(p.ID) })
		})
	})
}

// shown leaves out the streaming row until the user has a streaming source.
func (l *lyricsSourceList) shown() []config.LyricsSourcePreference {
	streaming := len(l.store.StreamingSources.Get()) > 0
	return slices.DeleteFunc(slices.Clone(l.sources.Get()), func(p config.LyricsSourcePreference) bool {
		return p.ID == lyrics.SourceStreaming && !streaming
	})
}

func (l *lyricsSourceList) name(id string) string {
	if name, ok := lyricsSourceNames[id]; ok {
		return name
	}
	return tr(l.store, "settings.lyricsSources.streaming")
}

func preferenceIndex(list []config.LyricsSourcePreference, id string) int {
	return slices.IndexFunc(list, func(p config.LyricsSourcePreference) bool { return p.ID == id })
}

func (l *lyricsSourceList) row(id string) {
	store, theme, name := l.store, themeOf(l.store), l.name(id)
	at := func() int { return preferenceIndex(l.shown(), id) }
	on := ui.NewSignal(l.enabled(id))
	// A failed save sets the old list again, which must also turn the switch back.
	ui.WatchFunc(func() bool { _ = l.sources.Get(); return l.enabled(id) }, func(value, _ bool) { on.Set(value) }, nil)
	row := ui.Row().Role(ui.RoleListItem).Label(func() string {
		return tr(store, "settings.lyricsSources.position", map[string]any{"name": name, "position": at() + 1, "total": len(l.shown())})
	}).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(4, 0), style.MinHeight(32))
	row.Children(func() {
		move := func(icon *ui.SVG, label string, by int, disabled func() bool) {
			button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: label, Tooltip: label, Disabled: disabled, OnClick: func() { l.move(id, by) }})
			button.Style(style.Width(24), style.MinWidth(24), style.Height(24), style.MinHeight(24), style.Padding(0), style.Radius(6)).Children(func() { uikit.SvgIcon(icon, 14) })
		}
		ui.Row().Style(style.NoShrink(true)).Children(func() {
			move(chevronUp, tr(store, "settings.lyricsSources.moveUp", map[string]any{"name": name}), -1, func() bool { return at() <= 0 })
			move(chevronDown, tr(store, "settings.lyricsSources.moveDown", map[string]any{"name": name}), 1, func() bool { return at() >= len(l.shown())-1 })
		})
		ui.Text(name).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		if id == lyrics.SourceMusixmatch {
			ui.Show(l.hasKey, func() {
				moreButton(store, tr(store, "settings.lyricsSources.keyTitle"), func(m *ui.Menu) {
					m.Item(tr(store, "settings.lyricsSources.changeKey")).OnClick(func() { l.askKey(false) })
					m.Item(tr(store, "settings.lyricsSources.removeKey")).Danger().OnClick(func() { l.saveKey("", false) })
				})
			}, func() {
				ui.Link(trd(store, "settings.lyricsSources.getKey"), musixmatchKeyURL).Style(style.FontSize(12), style.NoShrink(true))
				textButton(trd(store, "settings.lyricsSources.addKey"), func() { l.askKey(true) })
			})
		}
		uikit.Switch(theme, on, name, func() {
			if on.Peek() && id == lyrics.SourceMusixmatch && !l.hasKey.Peek() {
				on.Set(false)
				l.askKey(true)
				return
			}
			l.enable(id, on.Peek())
		})
	})
}

func (l *lyricsSourceList) enabled(id string) bool {
	list := l.sources.Peek()
	at := preferenceIndex(list, id)
	return at >= 0 && list[at].Enabled
}

func (l *lyricsSourceList) enable(id string, enabled bool) {
	list := slices.Clone(l.sources.Peek())
	at := preferenceIndex(list, id)
	if at < 0 {
		return
	}
	list[at].Enabled = enabled
	if l.save(list) && enabled {
		l.sourcesChanged()
	}
}

// move steps over a row that is not shown, so every press has a visible effect.
func (l *lyricsSourceList) move(id string, by int) {
	shown := l.shown()
	to := preferenceIndex(shown, id) + by
	if to < 0 || to >= len(shown) {
		return
	}
	list := slices.Clone(l.sources.Peek())
	from, target := preferenceIndex(list, id), preferenceIndex(list, shown[to].ID)
	moved := list[from]
	l.save(slices.Insert(slices.Delete(list, from, from+1), target, moved))
}

func (l *lyricsSourceList) save(list []config.LyricsSourcePreference) bool {
	if persistConfig(l.store, tr(l.store, "settings.lyricsSources.label"), func(c *config.AppConfig) { c.LyricsSources = slices.Clone(list) }) != nil {
		l.sources.Set(slices.Clone(l.sources.Peek()))
		return false
	}
	l.sources.Set(list)
	return true
}

func (l *lyricsSourceList) sourcesChanged() {
	if l.store.Services == nil || l.store.Services.Lyrics == nil {
		return
	}
	// Without a library there is nothing to look up again.
	go func() { _ = l.store.Services.Lyrics.SourcesChanged(context.Background()) }()
}

func (l *lyricsSourceList) askKey(enable bool) {
	l.input.Set(&inputRequest{
		title: tr(l.store, "settings.lyricsSources.keyTitle"), message: tr(l.store, "settings.lyricsSources.keyMessage"),
		linkLabel: tr(l.store, "settings.lyricsSources.getKey"), linkURL: musixmatchKeyURL,
		submitLabel: tr(l.store, "common.save"), onSubmit: func(key string) { l.saveKey(key, enable) },
	})
}

func (l *lyricsSourceList) saveKey(key string, enable bool) {
	if l.store.Services == nil || l.store.Services.Lyrics == nil {
		return
	}
	l.store.Run(tr(l.store, "settings.lyricsSources.keyTitle"), func(context.Context) error {
		if err := l.store.Services.Lyrics.SetMusixmatchKey(key); err != nil {
			return err
		}
		l.store.Dispatch(func() {
			l.hasKey.Set(key != "")
			switch {
			case key == "":
				l.enable(lyrics.SourceMusixmatch, false)
			case enable:
				l.enable(lyrics.SourceMusixmatch, true)
			default:
				l.sourcesChanged()
			}
		})
		return nil
	})
}
