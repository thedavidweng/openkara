package stage

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/align"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var lucideLibrary = lucideSVG(`<path d="m16 6 4 14"/><path d="M12 6v14"/><path d="M8 8v12"/><path d="M4 4v16"/>`)

// sourceCheckInterval limits how often opening the panel asks the online
// sources again for the same song.
const sourceCheckInterval = 10 * time.Minute

// automaticSource is the radio value of the choice that OpenKara makes.
const automaticSource = model.LyricsSource("")

type lyricsSources interface {
	SourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error)
	RefreshSourceOptions(ctx context.Context, songID string) (model.LyricsOptions, error)
	UseSource(ctx context.Context, songID string, source model.LyricsSource) (model.LyricsDocument, error)
}

type lyricsSourcePanel struct {
	store    *appstate.Store
	service  lyricsSources
	songID   *ui.Signal[string]
	options  *ui.Signal[model.LyricsOptions]
	selected *ui.Signal[model.LyricsSource]
	checking *ui.Signal[bool]
	// checked is when each song's sources last answered without a failure.
	checked map[string]time.Time
	// timer is nil where words cannot be timed.
	timer      wordTimer
	timingPlan *ui.Signal[align.Plan]
}

// lyricsSourceButton opens the panel that shows each source's lyrics for the
// song with their timing level, and switches between them. A streaming preview
// stores no lyrics, so it has nothing to switch between.
func lyricsSourceButton(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool]) {
	if store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	panel := newLyricsSourcePanel(store, store.Services.Lyrics)
	if timer := store.Services.WordTiming; timer != nil {
		panel.timer = timer
	}
	librarySong := func() bool {
		_, _, preview := model.ParseStreamingQueueID(currentLyricsKey(store).songID)
		return !preview
	}
	ui.Show(librarySong, func() {
		button := compactLyricsButton(theme, tr(store, "lyrics.sourceTooltip"), lucideLibrary, false, func() {
			if !open.Peek() {
				panel.load(currentLyricsKey(store).songID)
			}
			open.Set(!open.Peek())
		})
		button.Style(style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text))).Checked(open.Get)
		ui.PopoverBase(button, open, func(el ui.Element) {
			el.Style(stepperPanel(theme), style.Width(264)).Label(tr(store, "lyrics.sourceTooltip"))
			panel.build(theme)
		}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6})
	})
}

func newLyricsSourcePanel(store *appstate.Store, service lyricsSources) *lyricsSourcePanel {
	return &lyricsSourcePanel{
		store: store, service: service, songID: ui.NewSignal(""), options: ui.NewSignalFunc(model.LyricsOptions{}, nil),
		selected: ui.NewSignal(automaticSource), checking: ui.NewSignal(false), checked: map[string]time.Time{},
		timingPlan: ui.NewSignal(align.Plan{}),
	}
}

func (p *lyricsSourcePanel) show(options model.LyricsOptions) {
	p.options.Set(options)
	p.selected.Set(automaticSource)
	if !options.Automatic {
		p.selected.Set(currentOption(options))
	}
}

func currentOption(options model.LyricsOptions) model.LyricsSource {
	for _, option := range options.Options {
		if option.Current {
			return option.Source
		}
	}
	return automaticSource
}

// load shows the stored results at once, then what the sources answer now.
func (p *lyricsSourcePanel) load(songID string) {
	p.songID.Set(songID)
	p.show(model.LyricsOptions{Automatic: true})
	p.loadTimingPlan()
	stale := time.Since(p.checked[songID]) > sourceCheckInterval
	p.checking.Set(stale)
	action := tr(p.store, "lyrics.sourceTooltip")
	apply := func(options model.LyricsOptions, last bool) {
		p.store.Dispatch(func() {
			if p.songID.Peek() != songID {
				return
			}
			p.show(options)
			if last {
				p.checking.Set(false)
				if len(options.Failed) == 0 {
					p.checked[songID] = time.Now()
				}
			}
		})
	}
	p.store.Run(action, func(ctx context.Context) error {
		options, err := p.service.SourceOptions(ctx, songID)
		if err == nil {
			apply(options, false)
			if !stale {
				return nil
			}
			options, err = p.service.RefreshSourceOptions(ctx, songID)
		}
		if err != nil {
			p.store.Dispatch(func() { p.checking.Set(false) })
			return err
		}
		apply(options, true)
		return nil
	})
}

func (p *lyricsSourcePanel) use(source model.LyricsSource) {
	songID := p.songID.Peek()
	p.store.Run(tr(p.store, "lyrics.sourceTooltip"), func(ctx context.Context) error {
		_, err := p.service.UseSource(ctx, songID, source)
		options, listErr := p.service.SourceOptions(ctx, songID)
		if listErr == nil {
			p.store.Dispatch(func() {
				if p.songID.Peek() == songID {
					options.Failed = p.options.Peek().Failed
					p.show(options)
					p.loadTimingPlan()
				}
			})
		}
		return err
	})
}

func (p *lyricsSourcePanel) build(theme uikit.Theme) {
	ui.RadioGroup(func() {
		p.row(theme, automaticSource, tr(p.store, "lyrics.sourceAutomatic"), func() string {
			options := p.options.Get()
			if source := currentOption(options); options.Automatic && source != automaticSource {
				return lyricsSourceName(p.store, source)
			}
			return ""
		})
		panelDivider(theme)
		ui.For(func() []model.LyricsOption { return p.options.Get().Options }, func(option model.LyricsOption) string {
			return string(option.Source) + "/" + string(option.Timing)
		}, func(option model.LyricsOption) {
			timing := tr(p.store, "lyrics.timing_"+string(option.Timing))
			p.row(theme, option.Source, lyricsSourceName(p.store, option.Source), func() string { return timing })
		})
	}).Label(tr(p.store, "lyrics.sourceTooltip")).Style(style.Width(style.Fill), style.Gap(1))
	status := func() string {
		if p.checking.Get() {
			return tr(p.store, "lyrics.sourceChecking")
		}
		failed := p.options.Get().Failed
		if len(failed) == 0 {
			return ""
		}
		names := make([]string, len(failed))
		for i, id := range failed {
			names[i] = lyricsSourceName(p.store, model.LyricsSource(id))
		}
		return tr(p.store, "lyrics.sourceFailed", map[string]any{"sources": strings.Join(names, ", ")})
	}
	ui.Show(func() bool { return status() != "" }, func() {
		ui.Text(status).Role(ui.RoleStatus).Style(style.Padding(6, 8, 4, 8), style.FontSize(12), style.LineHeight(1.3), style.TextColor(theme.TextDim))
	})
	p.wordTimingRow(theme)
}

func (p *lyricsSourcePanel) row(theme uikit.Theme, source model.LyricsSource, name string, detail func() string) {
	row := ui.RadioBase(p.selected, source).Label(func() string { return strings.TrimSpace(name + " " + detail()) }).OnChange(func() { p.use(source) })
	row.Style(style.Direction(style.Horizontal), style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(6, 8), style.MinHeight(28), style.Radius(7), style.Cursor(style.CursorPointer), style.Hover(style.Background(theme.Hover)), style.Checked(style.Background(theme.SelectedBg)))
	row.Children(func() {
		check := ui.Box().Style(style.Width(14), style.Height(14), style.NoShrink(true), style.TextColor(theme.Text), style.Opacity(func() float32 {
			return pick[float32](p.selected.Get() == source, 1, 0)
		}))
		check.Children(func() { uikit.SvgIcon(lucideCheck, 14) })
		ui.Text(name).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(13), style.TextColor(theme.Text), style.MaxLines(1))
		ui.Text(detail).Style(style.FontSize(12), style.TextColor(theme.TextDim), style.NoShrink(true))
	})
}

// lyricsSourceName also accepts the settings ID of an online source.
func lyricsSourceName(store *appstate.Store, source model.LyricsSource) string {
	id := string(source)
	switch {
	case strings.HasPrefix(id, "manual"):
		return tr(store, "lyrics.sourceManual")
	case strings.HasPrefix(id, "sidecar"):
		return tr(store, "lyrics.sourceFile")
	case source == model.LyricsSourceEmbedded:
		return tr(store, "lyrics.sourceEmbedded")
	case source == model.LyricsSourceLRCLib, id == "lrclib":
		return "LRCLIB"
	case source == model.LyricsSourceAMLL:
		return "AMLL"
	case source == model.LyricsSourceMusixmatch:
		return "Musixmatch"
	case source == model.LyricsSourceAligned:
		return "OpenKara"
	case source == model.LyricsSourceLRCAPI, source == model.LyricsSourceLRCAPITTML, id == "lrcapi":
		return "LrcAPI"
	}
	for _, installed := range store.StreamingSources.Peek() {
		if id == "streaming:"+installed.SourceID {
			return installed.Name
		}
	}
	return tr(store, "lyrics.sourceStreaming")
}

var lucideCheck = lucideSVG(`<path d="M20 6 9 17l-5-5"/>`)
