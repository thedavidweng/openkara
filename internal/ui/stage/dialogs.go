package stage

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

type lyricsEditRequest struct{ songID, text string }
type singerRequest struct {
	entryID string
	singer  *string
}
type queueConfirm struct{ onConfirm func() }

type lyricsEditFormatStatus struct {
	key               string
	saveable, invalid bool
}

func lyricsEditStatus(raw string) lyricsEditFormatStatus {
	if strings.TrimSpace(raw) == "" {
		return lyricsEditFormatStatus{key: "lyrics.supportsFormats"}
	}
	recognized, err := lyricengine.Recognize(raw)
	if err != nil {
		return lyricsEditFormatStatus{key: "lyrics.parseError", invalid: true}
	}
	status := lyricsEditFormatStatus{key: "lyrics.detectedPlain", saveable: true}
	switch recognized.Format {
	case lyricengine.FormatTTML:
		status.key = "lyrics.detectedTtml"
	case lyricengine.FormatLYS:
		status.key = "lyrics.detectedLys"
	case lyricengine.FormatLRC:
		status.key = "lyrics.detectedLrc"
		if lyricengine.HasWordTokens(recognized.Lines) {
			status.key = "lyrics.detectedLrcWord"
		}
	}
	return status
}

var (
	lyricsEditDialog   = ui.NewSignal[*lyricsEditRequest](nil)
	singerDialog       = ui.NewSignal[*singerRequest](nil)
	removeSingerDialog = ui.NewSignal[*queueConfirm](nil)
)

func stageDialogPanel(panel ui.Element, title string, width float32, body, footer func()) {
	panel.Label(title).Style(style.Width(width), style.MaxWidth(width), style.Padding(18), style.Gap(12), uikit.Dialog)
	ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(body)
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(footer)
}

// LyricsDialogHost is local to the stage feature whose edit button opens it.
func LyricsDialogHost(store *appstate.Store) ui.Element {
	root := ui.Column()
	root.Children(func() {
		ui.DialogFor(lyricsEditDialog, func(d *lyricsEditRequest, panel ui.Element) {
			close := func() { lyricsEditDialog.Set(nil) }
			text := ui.NewSignal(d.text)
			if d.text == "" && store.Services != nil && store.Services.Lyrics != nil {
				store.RunValue(tr(store, "lyrics.editLyrics"), func(ctx context.Context) (any, error) { return store.Services.Lyrics.Lyrics(ctx, d.songID, nil) }, func(value any) {
					if doc, ok := value.(model.LyricsDocument); ok && doc.RawLRC != "" {
						text.Set(doc.RawLRC)
					}
				})
			}
			status := ui.NewMemo(func() lyricsEditFormatStatus { return lyricsEditStatus(text.Get()) })
			stageDialogPanel(panel, tr(store, "lyrics.editLyrics"), 680, func() {
				ui.TextArea(text).Label(tr(store, "lyrics.editLyrics")).Style(style.Width(style.Fill), style.Height(260))
				ui.Text(func() string {
					store.Locale.Get()
					return tr(store, status.Get().key)
				}).Style(style.FontSize(11), style.TextColor(func() style.Color { return pick(!status.Get().invalid, style.Palette.TextMuted, style.Palette.Danger) }))
				ui.Row().Style(style.Gap(8)).Children(func() {
					uikit.PlainButton(store.TD("lyrics.importFile")).OnClick(func() {
						go func() {
							paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: tr(store, "lyrics.importFile")})
							if err == nil && len(paths) > 0 && store.Services != nil && store.Services.Lyrics != nil {
								path := paths[0]
								store.RunValue(tr(store, "lyrics.importFile"), func(ctx context.Context) (any, error) {
									if err := store.Services.Lyrics.Import(ctx, d.songID, path); err != nil {
										return nil, err
									}
									return store.Services.Lyrics.Lyrics(ctx, d.songID, nil)
								}, func(value any) {
									if doc, ok := value.(model.LyricsDocument); ok {
										text.Set(doc.RawLRC)
									}
								})
							}
						}()
					})
					uikit.PlainButton(store.TD("library.delete")).Style(style.TextColor(style.Palette.Danger)).OnClick(func() {
						close()
						if store.Services != nil && store.Services.Lyrics != nil {
							store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Delete(ctx, d.songID) })
						}
					})
				})
			}, func() {
				uikit.PlainButton(store.TD("common.cancel")).OnClick(close)
				uikit.PrimaryButton(store.TD("common.save")).Disabled(func() bool { return !status.Get().saveable }).OnClick(func() {
					close()
					if store.Services != nil && store.Services.Lyrics != nil {
						raw := text.Peek()
						store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Save(ctx, d.songID, raw) })
					}
				})
			})
		})
	})
	return root
}

func assignQueueSinger(store *appstate.Store, entryID string, singer *string) {
	if store == nil {
		return
	}
	updated := false
	items := append([]model.QueueItem(nil), store.Queue.Peek()...)
	for index := range items {
		if items[index].ID == entryID {
			items[index].Singer = singer
			updated = true
			break
		}
	}
	if store.Services != nil && store.Services.Audio != nil && !store.Services.Audio.AssignSinger(entryID, singer) {
		return
	}
	if updated {
		store.Queue.Set(items)
	}
}

// QueueDialogHost is local to the queue/singer feature.
func QueueDialogHost(store *appstate.Store) ui.Element {
	root := ui.Column()
	root.Children(func() {
		ui.DialogFor(removeSingerDialog, func(d *queueConfirm, panel ui.Element) {
			close := func() { removeSingerDialog.Set(nil) }
			stageDialogPanel(panel, tr(store, "rotation.confirmRemoveSinger"), 380, func() {
				ui.Text(store.TD("rotation.confirmRemoveSingerMessage")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			}, func() {
				uikit.PlainButton(store.TD("common.cancel")).OnClick(close)
				uikit.PlainButton(store.TD("rotation.removeSinger")).Style(uikit.Destructive).OnClick(func() { close(); d.onConfirm() })
			})
		})
		ui.DialogFor(singerDialog, func(d *singerRequest, panel ui.Element) {
			close := func() { singerDialog.Set(nil) }
			name := ui.NewSignal(stringOr(d.singer, ""))
			assign := func(singer *string) {
				close()
				assignQueueSinger(store, d.entryID, singer)
			}
			stageDialogPanel(panel, tr(store, "rotation.singer"), 340, func() {
				ui.TextInput(name).Label(tr(store, "rotation.singerName")).Style(style.Width(style.Fill)).Focus()
				ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(s string) string { return s }, func(singer string) {
					uikit.PlainButton(singer).OnClick(func() { assign(&singer) }).Style(style.MinHeight(24))
				})
			}, func() {
				uikit.PlainButton(store.TD("common.cancel")).OnClick(close)
				uikit.PrimaryButton(store.TD("common.save")).OnClick(func() {
					trimmed := strings.TrimSpace(name.Peek())
					if trimmed == "" {
						assign(nil)
					} else {
						assign(&trimmed)
					}
				})
			})
		})
	})
	return root
}
