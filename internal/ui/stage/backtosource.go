package stage

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// backToSourceButton returns from the stage to the source page it covers.
func backToSourceButton(store *appstate.Store, theme uikit.Theme) {
	ui.DynamicOn(func() string {
		if source := store.SourceBehindLyrics(); source != nil {
			return source.Name
		}
		return ""
	}, func(name string) {
		if name == "" {
			return
		}
		label := tr(store, "lyrics.backToSource", map[string]any{"name": name})
		ui.Button("").Label(label).Tooltip(label).OnClick(func() { store.ActiveView.Set(appstate.ViewStreaming) }).Style(
			style.Position(style.Absolute), style.Left(lyricsToolbarInset), style.Top(lyricsToolbarInset), style.ZIndex(11),
			style.Height(34), style.Padding(0, 12, 0, 8), style.Gap(4), style.Align(style.Center), style.Radius(10),
			style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.7)),
			style.TextColor(theme.Text), style.Cursor(style.CursorPointer), style.Hover(style.Background(theme.SurfaceMuted)), uikit.Tactilely(uikit.Raised),
		).Children(func() {
			uikit.Icon(uikit.IconChevronLeft, 14).Style(style.NoShrink(true))
			ui.Text(name).Style(style.FontSize(13), style.FontWeight(style.Medium), style.SingleLine(true))
		})
	})
}
