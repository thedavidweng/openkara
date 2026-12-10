package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

type confirmRequest struct {
	title, message, confirm string
	danger                  bool
	onConfirm               func()
}

type inputRequest struct {
	title, placeholder, submit string
	onSubmit                   func(string)
}

type songInfoRequest struct {
	songID   string
	song     *model.Song
	editable bool
}

var (
	confirmDialog  = ui.NewSignal[*confirmRequest](nil)
	inputDialog    = ui.NewSignal[*inputRequest](nil)
	songInfoDialog = ui.NewSignal[*songInfoRequest](nil)
)

func askConfirm(title, message, confirm string, danger bool, onConfirm func()) {
	confirmDialog.Set(&confirmRequest{title, message, confirm, danger, onConfirm})
}

func askInput(title, placeholder, submit string, onSubmit func(string)) {
	inputDialog.Set(&inputRequest{title, placeholder, submit, onSubmit})
}

func openSongInfo(songID string, song *model.Song, editable bool) {
	songInfoDialog.Set(&songInfoRequest{songID: songID, song: song, editable: editable})
}

func dialogShell(width float32, panel ui.Element, title string, body, footer func()) {
	panel.Label(title).Style(style.Width(width), style.MaxWidth(width), style.Padding(18), style.Gap(12))
	ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
	if body != nil {
		ui.Column().Style(style.Width(style.Fill), style.Gap(9)).Children(body)
	}
	if footer != nil {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(footer)
	}
}

func detailRow(label, value string) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Text(label).Style(style.Width(105), style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Text(value).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(11))
	})
}

func fieldRow(label string, value *ui.Signal[string], placeholder string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		ui.TextInput(value).Placeholder(placeholder).Label(label).Style(style.Width(style.Fill))
	})
}

// DialogHost renders the dialogs opened by main-window library features. The
// signals above belong to this package rather than an app-wide dispatcher.
func DialogHost(store *appstate.Store) ui.Element {
	root := ui.Column()
	root.Children(func() {
		ui.DialogFor(confirmDialog, func(d *confirmRequest, panel ui.Element) {
			close := func() { confirmDialog.Set(nil) }
			dialogShell(390, panel, d.title, func() {
				ui.Text(d.message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
			}, func() {
				ui.Button(tr(store, "common.cancel")).OnClick(close)
				button := ui.Button(d.confirm).OnClick(func() {
					close()
					if d.onConfirm != nil {
						d.onConfirm()
					}
				})
				if d.danger {
					button.Style(style.TextColor(style.Palette.Danger))
				}
			})
		})
		ui.DialogFor(inputDialog, func(d *inputRequest, panel ui.Element) {
			close := func() { inputDialog.Set(nil) }
			value := ui.NewSignal("")
			submit := func() {
				close()
				if d.onSubmit != nil {
					d.onSubmit(value.Peek())
				}
			}
			dialogShell(380, panel, d.title, func() {
				input := ui.TextInput(value).Placeholder(d.placeholder).OnSubmit(submit)
				input.Label(d.title).Style(style.Width(style.Fill)).Focus()
			}, func() {
				ui.Button(tr(store, "common.cancel")).OnClick(close)
				ui.PrimaryButton(d.submit).OnClick(submit)
			})
		})
		ui.DialogFor(songInfoDialog, func(d *songInfoRequest, panel ui.Element) {
			songInfoSheet(store, d, panel)
		})
	})
	return root
}

func songInfoSheet(store *appstate.Store, d *songInfoRequest, panel ui.Element) {
	close := func() { songInfoDialog.Set(nil) }
	song := d.song
	if song == nil {
		for _, candidate := range store.Songs.Peek() {
			if candidate.Hash == d.songID {
				copy := candidate
				song = &copy
			}
		}
	}
	title, artist, language := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	instrumental := ui.NewSignal(false)
	if song != nil {
		title.Set(strv(song.Title, ""))
		artist.Set(strv(song.Artist, ""))
		language.Set(strv(song.Language, ""))
		instrumental.Set(song.Instrumental)
	}
	properties := ui.NewSignalFunc[*model.SongProperties](nil, nil)
	if store.Services != nil && store.Services.Library != nil {
		store.RunValue(tr(store, "songInfo.title"), func(ctx context.Context) (any, error) {
			props, err := store.Services.Library.SongProperties(ctx, d.songID)
			return &props, err
		}, func(value any) {
			if props, ok := value.(*model.SongProperties); ok {
				properties.Set(props)
			}
		})
	}
	dialogShell(480, panel, tr(store, "songInfo.title"), func() {
		if d.editable {
			fieldRow(tr(store, "songEdit.titleLabel"), title, tr(store, "songEdit.titlePlaceholder"))
			fieldRow(tr(store, "songEdit.artistLabel"), artist, tr(store, "songEdit.artistPlaceholder"))
			fieldRow(tr(store, "settings.language.label"), language, "")
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Switch(instrumental, "").Label(tr(store, "songProperties.instrumental"))
				ui.Text(store.TD("songProperties.instrumental")).Style(style.FontSize(12))
			})
		} else if song != nil {
			detailRow(tr(store, "songEdit.titleLabel"), strv(song.Title, tr(store, "common.unknownTitle")))
			detailRow(tr(store, "songEdit.artistLabel"), strv(song.Artist, tr(store, "common.unknownArtist")))
		}
		if song != nil && song.FilePath != nil {
			detailRow(tr(store, "songInfo.path"), *song.FilePath)
		}
		ui.Dynamic(func() {
			props := properties.Get()
			if props == nil {
				ui.Text(store.TD("common.loading")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				return
			}
			detailRow(tr(store, "songProperties.format"), props.Format)
			detailRow(tr(store, "songProperties.duration"), fmtDurationMS(props.DurationMS))
			detailRow(tr(store, "songProperties.fileSize"), fmtByteCount(props.FileSizeBytes))
			if props.SampleRateHz != nil {
				detailRow(tr(store, "songProperties.sampleRate"), fmt.Sprintf("%d Hz", *props.SampleRateHz))
			}
			if props.BitRateBps != nil {
				detailRow(tr(store, "songProperties.bitRate"), fmt.Sprintf("%d kbps", *props.BitRateBps/1000))
			}
			detailRow(tr(store, "songProperties.sha256"), props.Hash)
		})
	}, func() {
		if store.Services != nil && store.Services.Library != nil {
			ui.Button(store.TD("library.revealSongFile")).OnClick(func() {
				store.Run(tr(store, "songInfo.title"), func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, d.songID) })
			})
		}
		ui.Button(store.TD("common.cancel")).OnClick(close)
		if d.editable {
			ui.PrimaryButton(store.TD("common.save")).OnClick(func() {
				close()
				saveSongInfo(store, d.songID, title.Peek(), artist.Peek(), language.Peek(), instrumental.Peek())
			})
		}
	})
}

func saveSongInfo(store *appstate.Store, songID, title, artist, language string, instrumental bool) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	title, artist, language = strings.TrimSpace(title), strings.TrimSpace(artist), strings.TrimSpace(language)
	store.Run(tr(store, "songInfo.title"), func(ctx context.Context) error {
		library := store.Services.Library
		if err := library.UpdateSongMetadata(ctx, songID, &title, &artist); err != nil {
			return err
		}
		if err := library.SetSongInstrumental(ctx, songID, instrumental); err != nil {
			return err
		}
		var languagePtr *string
		if language != "" {
			languagePtr = &language
		}
		if err := library.SetSongLanguage(ctx, songID, languagePtr); err != nil {
			return err
		}
		store.Post(store.RefreshLibrary)
		return nil
	})
}

func strv(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}

func fmtDurationMS(ms int64) string {
	seconds := ms / 1000
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func fmtByteCount(bytes uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", bytes)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
