package stage

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/align"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type wordTimer interface {
	Plan(ctx context.Context, songID string) (align.Plan, error)
	Create(ctx context.Context, songID string, report func(align.Status)) error
	Cancel()
}

func (p *lyricsSourcePanel) loadTimingPlan() {
	songID := p.songID.Peek()
	p.timingPlan.Set(align.Plan{})
	if p.timer == nil {
		return
	}
	p.store.Run(tr(p.store, "lyrics.createWordTiming"), func(ctx context.Context) error {
		plan, err := p.timer.Plan(ctx, songID)
		p.store.Dispatch(func() {
			if p.songID.Peek() == songID {
				p.timingPlan.Set(plan)
			}
		})
		return err
	})
}

func (p *lyricsSourcePanel) createWordTiming() {
	songID, store := p.songID.Peek(), p.store
	if store.WordTiming.Peek().Phase != align.PhaseIdle {
		return
	}
	store.WordTiming.Set(align.Status{SongID: songID, Phase: align.PhaseAligning})
	action := tr(store, "lyrics.createWordTiming")
	store.Run(action, func(ctx context.Context) error {
		err := p.timer.Create(ctx, songID, func(status align.Status) {
			store.Dispatch(func() { store.WordTiming.Set(status) })
		})
		store.Dispatch(func() {
			store.WordTiming.Set(align.Status{})
			if errors.Is(err, align.ErrMismatch) {
				store.Notify(appstate.ToastError, action, tr(store, "lyrics.wordTimingMismatch"))
			}
			if p.songID.Peek() == songID {
				p.load(songID)
			}
		})
		if errors.Is(err, align.ErrMismatch) || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	})
}

func (p *lyricsSourcePanel) wordTimingStatus() string {
	status := p.store.WordTiming.Get()
	percent := 0
	if status.Total > 0 {
		percent = int(100 * status.Done / status.Total)
	}
	switch {
	case status.SongID != p.songID.Get():
		return tr(p.store, "lyrics.wordTimingOther")
	case status.Phase == align.PhaseDownloading:
		return tr(p.store, "lyrics.wordTimingDownloading", map[string]any{"percent": percent})
	}
	return tr(p.store, "lyrics.wordTimingRunning", map[string]any{"percent": percent})
}

func (p *lyricsSourcePanel) wordTimingRow(theme uikit.Theme) {
	if p.timer == nil {
		return
	}
	running := func() bool { return p.store.WordTiming.Get().Phase != align.PhaseIdle }
	available := func() bool { return p.timingPlan.Get().Available }
	hint := func(text func() string) ui.Element {
		return ui.Text(text).Style(style.FontSize(12), style.LineHeight(1.3), style.TextColor(theme.TextDim))
	}
	button := func(key string, onClick func()) {
		uikit.Button(theme, tr(p.store, key), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: onClick}).Style(style.Width(style.Fill))
	}
	column := func(children func()) {
		panelDivider(theme)
		ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 8, 6, 8)).Children(children)
	}
	ui.Show(func() bool { return available() && !running() }, func() {
		column(func() {
			button("lyrics.createWordTiming", p.createWordTiming)
			ui.Show(func() bool { return p.timingPlan.Get().Download > 0 }, func() {
				hint(func() string {
					return tr(p.store, "lyrics.wordTimingDownload", map[string]any{"size": fmt.Sprintf("%d MB", (p.timingPlan.Get().Download+999_999)/1_000_000)})
				})
			})
		})
	})
	ui.Show(running, func() {
		column(func() {
			hint(p.wordTimingStatus).Role(ui.RoleStatus)
			ui.ProgressBar(func() float64 {
				status := p.store.WordTiming.Get()
				if status.Total == 0 {
					return -1
				}
				return float64(status.Done) / float64(status.Total)
			}).Label(tr(p.store, "lyrics.createWordTiming")).Style(style.Width(style.Fill))
			button("lyrics.cancelWordTiming", p.timer.Cancel)
		})
	})
}
