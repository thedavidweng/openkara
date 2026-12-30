package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	textlanguage "golang.org/x/text/language"
	"golang.org/x/text/message"
)

type confirmRequest struct {
	title, message, confirm string
	danger                  bool
	onConfirm               func()
}

type inputRequest struct {
	title, placeholder, submit string
	initial                    string
	onSubmit                   func(string)
}

type songInfoRequest struct {
	songID   string
	song     *model.Song
	editable bool
}

type importCdgChoiceRequest struct {
	CdgPath         string
	AudioCandidates []string
	Stem            string
	resolve         chan string
}

var (
	confirmDialog         = ui.NewSignal[*confirmRequest](nil)
	inputDialog           = ui.NewSignal[*inputRequest](nil)
	songInfoDialog        = ui.NewSignal[*songInfoRequest](nil)
	importCdgChoiceDialog = ui.NewSignal[*importCdgChoiceRequest](nil)
)

func askConfirm(title, message, confirm string, danger bool, onConfirm func()) {
	confirmDialog.Set(&confirmRequest{title, message, confirm, danger, onConfirm})
}

func askInput(title, placeholder, submit string, onSubmit func(string)) {
	askInputInitial(title, placeholder, submit, "", onSubmit)
}

func askInputInitial(title, placeholder, submit, initial string, onSubmit func(string)) {
	inputDialog.Set(&inputRequest{title: title, placeholder: placeholder, submit: submit, initial: initial, onSubmit: onSubmit})
}

func openSongInfo(songID string, song *model.Song, editable bool) {
	songInfoDialog.Set(&songInfoRequest{songID: songID, song: song, editable: editable})
}

func dialogShell(width float32, panel ui.Element, title string, body, footer func()) {
	panel.Label(title).Style(style.Width(width), style.MaxWidth(width), style.Padding(18), style.Gap(12), uikit.Dialog)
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
				uikit.PlainButton(tr(store, "common.cancel")).OnClick(close)
				button := uikit.PlainButton(d.confirm).OnClick(func() {
					close()
					if d.onConfirm != nil {
						d.onConfirm()
					}
				})
				if d.danger {
					button.Style(uikit.Destructive)
				}
			})
		})
		ui.DialogFor(inputDialog, func(d *inputRequest, panel ui.Element) {
			close := func() { inputDialog.Set(nil) }
			value := ui.NewSignal(d.initial)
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
				uikit.PlainButton(tr(store, "common.cancel")).OnClick(close)
				uikit.PrimaryButton(d.submit).OnClick(submit)
			})
		})
		ui.DialogFor(importCdgChoiceDialog, func(d *importCdgChoiceRequest, panel ui.Element) {
			importCdgChoiceSheet(store, d, panel)
		})
		ui.DialogFor(songInfoDialog, func(d *songInfoRequest, panel ui.Element) {
			songInfoSheet(store, d, panel)
		})
	})
	return root
}

func resolveImportCdgChoice(path string) {
	d := importCdgChoiceDialog.Peek()
	if d == nil {
		return
	}
	importCdgChoiceDialog.Set(nil)
	d.resolve <- path
}

func importCdgChoiceSheet(store *appstate.Store, d *importCdgChoiceRequest, panel ui.Element) {
	close := func() { resolveImportCdgChoice("") }
	details := ui.NewSignalFunc(map[string]model.ImportCandidateDetails{}, nil)
	if store.Services != nil && store.Services.Library != nil {
		candidates := append([]string(nil), d.AudioCandidates...)
		store.RunValue(tr(store, "library.importCdgChoice.title"), func(ctx context.Context) (any, error) {
			return store.Services.Library.GetImportCandidateDetails(ctx, candidates)
		}, func(value any) {
			if list, ok := value.([]model.ImportCandidateDetails); ok {
				byPath := map[string]model.ImportCandidateDetails{}
				for _, detail := range list {
					byPath[detail.Path] = detail
				}
				details.Set(byPath)
			}
		})
	}
	cdgName := filepath.Base(d.CdgPath)
	dialogShell(510, panel, tr(store, "library.importCdgChoice.title"), func() {
		ui.Text(tr(store, "library.importCdgChoice.message", map[string]any{"cdgName": cdgName})).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(5, 0, 0, 0)).Children(func() {
			for _, path := range d.AudioCandidates {
				path := path
				ui.Button("").Label(filepath.Base(path)).OnClick(func() { resolveImportCdgChoice(path) }).Style(style.Width(style.Fill), style.Align(style.Start), style.Padding(8, 10), style.Gap(3), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).Children(func() {
					ui.Text(filepath.Base(path)).Style(style.FontSize(12), style.FontWeight(style.Medium))
					ui.Text(path).Style(style.FontSize(10), style.TextColor(style.Palette.TextMuted), style.Ellipsis("…"))
					ui.Dynamic(func() {
						detail, ok := details.Get()[path]
						if !ok {
							return
						}
						parts := []string{detail.Format, fmtByteCount(detail.FileSizeBytes)}
						if detail.BitRateBps != nil {
							parts = append(parts, fmt.Sprintf("%d kbps", *detail.BitRateBps))
						}
						if detail.DurationMS != nil {
							parts = append(parts, fmtDurationMS(*detail.DurationMS))
						}
						ui.Text(strings.Join(parts, " · ")).Style(style.FontSize(10), style.TextColor(style.Palette.TextMuted))
					})
				})
			}
		})
	}, func() {
		uikit.PlainButton(tr(store, "library.importCdgChoice.skip")).OnClick(close)
	})
}

func separationStatusText(store *appstate.Store, song model.Song, status model.SeparationStatus, ok bool) string {
	if song.IsMediaG() {
		return tr(store, "songProperties.notApplicable")
	}
	if !ok || status.State == model.SeparationIdle {
		return tr(store, "songProperties.notSeparated")
	}
	switch status.State {
	case model.SeparationRunning:
		return tr(store, "songProperties.separating")
	case model.SeparationFailed:
		return tr(store, "songProperties.separationFailed")
	case model.SeparationCompleted:
		if status.StemPaths.Drums != nil {
			return tr(store, "songProperties.fourStem")
		}
		return tr(store, "songProperties.twoStem")
	default:
		return tr(store, "songProperties.notSeparated")
	}
}

func songSeparationPropertiesRow(store *appstate.Store, song *model.Song) {
	if song == nil {
		return
	}
	showReSeparate := ui.NewSignal(false)
	modeIndex := ui.NewSignal(0)
	ui.Dynamic(func() {
		store.Locale.Get()
		status, ok := store.SeparationProgress.Get()[song.Hash]
		ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
			ui.Text(tr(store, "songProperties.separation")).Style(style.Width(105), style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
			ui.Column().Style(style.Grow(1), style.MinWidth(0.01), style.Gap(5)).Children(func() {
				ui.Text(separationStatusText(store, *song, status, ok)).Style(style.FontSize(11))
				if ok && status.State == model.SeparationCompleted && song.IsSeparable() && !song.IsMediaG() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
						if status.StemPaths.Drums == nil {
							uikit.PlainButton(store.TD("songProperties.upgradeToFourStem")).OnClick(func() { upgradeSongToFourStem(store, *song) })
						} else {
							uikit.PlainButton(store.TD("songProperties.downgradeToTwoStem")).OnClick(func() { compressSongToTwoStem(store, *song) })
						}
						ui.Show(func() bool { return !showReSeparate.Get() }, func() {
							uikit.PlainButton(store.TD("songProperties.reSeparate")).OnClick(func() {
								if status.StemPaths.Drums != nil {
									modeIndex.Set(1)
								} else {
									modeIndex.Set(0)
								}
								showReSeparate.Set(true)
							})
						})
					})
					ui.Show(showReSeparate.Get, func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							ui.Text(store.TD("songProperties.reSeparateAs")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
							uikit.Segmented(uikit.AdaptiveTheme(), modeIndex, tr(store, "songProperties.reSeparateAs"), tr(store, "songProperties.twoStem"), tr(store, "songProperties.fourStem"))
							uikit.PrimaryButton(store.TD("songProperties.confirm")).OnClick(func() {
								mode := model.StemModeTwo
								if modeIndex.Peek() == 1 {
									mode = model.StemModeFour
								}
								showReSeparate.Set(false)
								reSeparateSong(store, *song, mode)
							})
						})
					})
				}
			})
		})
	})
}

func channelCountText(store *appstate.Store, count uint16) string {
	switch count {
	case 1:
		return tr(store, "songProperties.channelsMono")
	case 2:
		return tr(store, "songProperties.channelsStereo")
	default:
		return tr(store, "songProperties.channelsOther", map[string]any{"count": count})
	}
}

func truncateHash(hash string) string {
	if len(hash) <= 17 {
		return hash
	}
	return hash[:8] + "…" + hash[len(hash)-8:]
}

func mediaGPropertiesLabel(store *appstate.Store, song model.Song) string {
	if song.MediaGContainer == nil {
		return ""
	}
	if *song.MediaGContainer == model.MediaGZip {
		return tr(store, "songProperties.mediaGZip")
	}
	return tr(store, "songProperties.mediaGPaired")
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
	title, artist := ui.NewSignal(""), ui.NewSignal("")
	languages := ui.NewSignalFunc[[]string](nil, nil)
	instrumental := ui.NewSignal(false)
	if song != nil {
		title = ui.NewSignal(strv(song.Title, ""))
		artist = ui.NewSignal(strv(song.Artist, ""))
		if song.LanguagesChosen {
			languages.Set(song.Languages)
		}
		instrumental = ui.NewSignal(song.Instrumental)
		if !d.editable && songSupportsInstrumentalFlag(*song) {
			ui.Watch(instrumental.Get, func(value, _ bool) { setSongsInstrumental(store, []string{song.Hash}, value) })
		}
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
	dialogShell(480, panel, tr(store, map[bool]string{true: "songEdit.title", false: "songProperties.title"}[d.editable]), func() {
		if d.editable {
			fieldRow(tr(store, "songEdit.titleLabel"), title, tr(store, "songEdit.titlePlaceholder"))
			fieldRow(tr(store, "songEdit.artistLabel"), artist, tr(store, "songEdit.artistPlaceholder"))
			languagesField(store, languages, song)
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				uikit.Switch(uikit.AdaptiveTheme(), instrumental, tr(store, "songProperties.instrumental"), nil)
				ui.Text(store.TD("songProperties.instrumental")).Style(style.FontSize(12))
			})
		} else if song != nil {
			detailRow(tr(store, "songEdit.titleLabel"), strv(song.Title, tr(store, "common.unknownTitle")))
			detailRow(tr(store, "songEdit.artistLabel"), strv(song.Artist, tr(store, "common.unknownArtist")))
			if len(song.Languages) > 0 {
				detailRow(tr(store, "library.language"), songLanguageNames(store, song.Languages))
			}
		}
		if song != nil && song.FilePath != nil {
			detailRow(tr(store, "songInfo.path"), *song.FilePath)
		}
		if song != nil {
			if label := mediaGPropertiesLabel(store, *song); label != "" {
				detailRow(tr(store, "songProperties.graphics"), label)
			}
			if !d.editable && songSupportsInstrumentalFlag(*song) {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Text(tr(store, "songProperties.instrumental")).Style(style.Width(105), style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
					ui.Row().Style(style.Grow(1), style.Justify(style.End)).Children(func() {
						uikit.Switch(uikit.AdaptiveTheme(), instrumental, tr(store, "songProperties.instrumental"), nil)
					})
				})
			}
		}
		songSeparationPropertiesRow(store, song)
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
				detailRow(tr(store, "songProperties.sampleRate"), message.NewPrinter(textlanguage.Make(store.Locale.Get())).Sprintf("%d Hz", *props.SampleRateHz))
			}
			if props.Channels != nil {
				detailRow(tr(store, "songProperties.channels"), channelCountText(store, *props.Channels))
			}
			if props.BitRateBps != nil {
				detailRow(tr(store, "songProperties.bitRate"), fmt.Sprintf("%d kbps", *props.BitRateBps))
			}
			detailRow(tr(store, "songProperties.sha256"), truncateHash(props.Hash))
		})
	}, func() {
		if store.Services != nil && store.Services.Library != nil {
			uikit.PlainButton(store.TD("library.revealSongFile")).OnClick(func() {
				store.Run(tr(store, "songInfo.title"), func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, d.songID) })
			})
		}
		closeLabel := store.TD("common.close")
		if d.editable {
			closeLabel = store.TD("common.cancel")
		}
		closeButton := uikit.PlainButton(closeLabel).OnClick(close)
		if !d.editable {
			closeButton.Focus()
		}
		if d.editable {
			uikit.PrimaryButton(store.TD("common.save")).OnClick(func() {
				close()
				saveSongInfo(store, d.songID, title.Peek(), artist.Peek(), languages.Peek(), instrumental.Peek())
			})
		}
	})
}

func saveSongInfo(store *appstate.Store, songID, title, artist string, languages []string, instrumental bool) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	title, artist = strings.TrimSpace(title), strings.TrimSpace(artist)
	store.Run(tr(store, "songInfo.title"), func(ctx context.Context) error {
		library := store.Services.Library
		if err := library.UpdateSongMetadata(ctx, songID, &title, &artist); err != nil {
			return err
		}
		if err := library.SetSongInstrumental(ctx, songID, instrumental); err != nil {
			return err
		}
		if err := library.SetSongLanguages(ctx, songID, languages); err != nil {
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
