package stage

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// mobileLyricsMessage is what StageOptions.MobileText shows in place of
// lyrics, or "" when there are some.
func mobileLyricsMessage(store *appstate.Store, key lyricsViewKey) string {
	switch {
	case !key.options.MobileText:
		return ""
	case key.songID == "":
		return tr(store, "phone.nothingPlaying")
	case key.loading:
		return tr(store, "lyrics.loadingLyrics")
	case key.doc == nil || len(key.doc.Lines) == 0:
		return tr(store, "lyrics.noLyrics")
	}
	return ""
}

func renderMobileLyricsMessage(theme uikit.Theme, message string) {
	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center), style.PaddingX(24)).Children(func() {
		ui.Text(message).Role(ui.RoleStatus).Style(style.FontSize(17), style.TextAlign(style.Center), style.TextColor(theme.TextDim))
	})
}

func renderMobilePlainLyrics(theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	text := style.Of(style.Width(style.Fill), style.TextAlign(style.Start), style.LineHeight(1.35))
	uikit.Col(14, func() {
		for i, line := range doc.Lines {
			uikit.Col(lyricRowGap, func() {
				ui.Text(line.Text).Style(text, style.FontSize(key.atStep(22)), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
				if !key.roman {
					return
				}
				if roman := effectiveRoman(line, i, key); roman != nil {
					ui.Text(*roman).Style(text, style.FontSize(key.romanSize()), style.FontWeight(style.Medium), key.romanGap(lyricRowGap), style.TextColor(key.romanColor(theme.TextDim)))
				}
			}).Style(style.Width(style.Fill))
		}
	}).Style(style.Width(style.Fill), style.MaxWidth(lyricsColumnMaxWidth), style.MarginX(style.AutoMargin))
}
