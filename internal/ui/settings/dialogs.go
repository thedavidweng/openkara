package settings

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// dialogOpen builds the open signal for one modal: when the dialog chrome
// closes it (Escape, backdrop), the store's active dialog resets too.
func dialogOpen(store *uistate.AppStore) *ui.Signal[bool] {
	open := ui.NewSignal(true)
	ui.Watch(func() bool { return open.Get() }, func(v, _ bool) {
		if !v {
			store.CloseDialog()
		}
	})
	return open
}

// DialogHost renders whichever dialog store.ActiveDialog names, plus the
// deep-link registry confirmation when PendingRegistryURL is set.
func DialogHost(store *uistate.AppStore) ui.Element {
	root := ui.Column()
	root.Children(func() {
		ui.Dynamic(func() {
			active := store.ActiveDialog.Get()
			ui.Untrack(func() any {
				switch active.Kind {
				case uistate.DialogConfirmation:
					if active.Confirmation != nil {
						confirmationDialog(store, active.Confirmation)
					}
				case uistate.DialogInput:
					if active.Input != nil {
						inputDialog(store, active.Input)
					}
				case uistate.DialogSongEdit:
					if active.SongEdit != nil {
						songEditDialog(store, active.SongEdit)
					}
				case uistate.DialogSongProperties:
					if active.SongProperties != nil {
						songPropertiesDialog(store, active.SongProperties)
					}
				case uistate.DialogLyricsEdit:
					if active.LyricsEdit != nil {
						lyricsEditDialog(store, active.LyricsEdit)
					}
				case uistate.DialogCdgImportChoice:
					if active.CdgImportChoice != nil {
						cdgImportChoiceDialog(store, active.CdgImportChoice)
					}
				case uistate.DialogLibraryDecision:
					if active.LibraryDecision != nil {
						libraryDecisionDialog(store, active.LibraryDecision)
					}
				case uistate.DialogPlayableMatch:
					if active.PlayableMatch != nil {
						playableMatchDialog(store, active.PlayableMatch)
					}
				case uistate.DialogSingerPicker:
					if active.SingerPicker != nil {
						singerPickerDialog(store, active.SingerPicker)
					}
				case uistate.DialogIntegrityReport:
					if active.IntegrityReport != nil {
						integrityReportDialog(store, active.IntegrityReport)
					}
				case uistate.DialogSourceAction:
					if active.SourceAction != nil {
						sourceActionDialog(store, active.SourceAction)
					}
				case uistate.DialogSourceMarket:
					if active.SourceMarket != nil {
						sourceMarketDialog(store, active.SourceMarket)
					}
				case uistate.DialogRemoteWizard:
					if active.RemoteWizard != nil {
						remoteWizardDialog(store, active.RemoteWizard)
					}
				case uistate.DialogYoutubeLink:
					if active.YoutubeLink != nil {
						youtubeLinkDialog(store, active.YoutubeLink)
					}
				}
				return nil
			})
		})
		ui.Show(func() bool {
			return store.ActiveDialog.Get().Kind == uistate.DialogNone && store.PendingRegistryURL.Get() != ""
		}, func() {
			registryConfirmDialog(store, store.PendingRegistryURL.Peek())
		})
	})
	return root
}

func dialogFooter(store *uistate.AppStore, theme uikit.Theme, confirmLabel string, danger bool, onConfirm func()) func(ui.Element) {
	return func(row ui.Element) {
		settingsButton(theme, trd(store, "common.cancel"), settingsButtonSecondary, func() { store.CloseDialog() }).Style(style.Padding(6.5, 13), style.MinHeight(29.25), style.FontSize(13))
		if onConfirm != nil {
			variant := settingsButtonPrimary
			if danger {
				variant = settingsButtonDangerSolid
			}
			settingsButton(theme, confirmLabel, variant, onConfirm)
		}
	}
}

func confirmationDialog(store *uistate.AppStore, d *uistate.ConfirmationDialog) {
	theme := themeOf(store)
	settingsModalShellExact(theme, dialogOpen(store), d.Title, 312, settingsRadius, 0.6, 19.5, func(panel ui.Element) {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(13), style.TextColor(theme.TextDim), style.LineHeight(1.38))
		}
	}, dialogFooter(store, theme, strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
		store.CloseDialog()
		if d.OnConfirm != nil {
			d.OnConfirm()
		}
	}))
}

func inputDialog(store *uistate.AppStore, d *uistate.InputDialog) {
	theme := themeOf(store)
	value := ui.NewSignal(d.Value)
	settingsModalShellExact(theme, dialogOpen(store), d.Title, 364, 9.75, 0.6, 16.25, func(panel ui.Element) {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(13), style.TextColor(theme.TextDim), style.LineHeight(1.38))
		}
		field := settingsTextField(theme, value, d.Placeholder)
		field.Style(style.Width(style.Fill))
		field.OnSubmit(func() {
			submitInputDialog(store, d, value.Peek())
		})
	}, dialogFooter(store, theme, strv(&d.SubmitLabel, tr(store, "common.save")), false, func() {
		submitInputDialog(store, d, value.Peek())
	}))
}

func submitInputDialog(store *uistate.AppStore, d *uistate.InputDialog, value string) {
	store.CloseDialog()
	if d.OnSubmit != nil {
		d.OnSubmit(value)
	}
}

func songEditDialog(store *uistate.AppStore, d *uistate.SongEditDialog) {
	theme := themeOf(store)
	title := ui.NewSignal(strv(d.Song.Title, ""))
	artist := ui.NewSignal(strv(d.Song.Artist, ""))
	language := ui.NewSignal(strv(d.Song.Language, ""))
	instrumental := ui.NewSignal(d.Song.Instrumental)
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "songEdit.title"), 312, settingsRadius, 0.5, 16.25, func(panel ui.Element) {
		mutedText(theme, trd(store, "songEdit.titleLabel"))
		settingsTextField(theme, title, tr(store, "songEdit.titlePlaceholder")).Style(style.Width(style.Fill))
		mutedText(theme, trd(store, "songEdit.artistLabel"))
		settingsTextField(theme, artist, tr(store, "songEdit.artistPlaceholder")).Style(style.Width(style.Fill))
		mutedText(theme, trd(store, "settings.language.label"))
		settingsTextField(theme, language, "").Style(style.Width(style.Fill))
		if album := strv(d.Song.Album, ""); album != "" {
			kvRow(theme, "Album", album)
		}
		ui.Row().Style(style.Align(style.Center), style.Gap(9.75)).Children(func() {
			settingsSwitch(instrumental, tr(store, "songProperties.instrumental"), theme)
			ui.Text(trd(store, "songProperties.instrumental")).Style(style.FontSize(13), style.TextColor(theme.Text))
		})
	}, dialogFooter(store, theme, tr(store, "common.save"), false, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		songID := d.Song.Hash
		titleV := strings.TrimSpace(title.Peek())
		artistV := strings.TrimSpace(artist.Peek())
		langV := strings.TrimSpace(language.Peek())
		instrV := instrumental.Peek()
		store.Run(tr(store, "songEdit.title"), func(ctx context.Context) error {
			library := store.Services.Library
			if err := library.UpdateSongMetadata(ctx, songID, &titleV, &artistV); err != nil {
				return err
			}
			if err := library.SetSongInstrumental(ctx, songID, instrV); err != nil {
				return err
			}
			var lang *string
			if langV != "" {
				lang = &langV
			}
			if err := library.SetSongLanguage(ctx, songID, lang); err != nil {
				return err
			}
			store.RefreshLibrary()
			return nil
		})
	}))
}

func songPropertiesDialog(store *uistate.AppStore, d *uistate.SongPropertiesDialog) {
	theme := themeOf(store)
	props := ui.NewSignalFunc[*model.SongProperties](nil, nil)
	if store.Services != nil && store.Services.Library != nil {
		store.RunValue(tr(store, "songProperties.title"), func(ctx context.Context) (any, error) {
			p, err := store.Services.Library.SongProperties(ctx, d.SongID)
			return &p, err
		}, func(v any) {
			if p, ok := v.(*model.SongProperties); ok {
				props.Set(p)
			}
		})
	}
	var song *model.Song
	for _, candidate := range store.Songs.Peek() {
		if candidate.Hash == d.SongID {
			song = &candidate
		}
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "songProperties.title"), 312, settingsRadius, 0.5, 16.25, func(panel ui.Element) {
		if song != nil {
			kvRow(theme, tr(store, "songEdit.titleLabel"), strv(song.Title, tr(store, "common.unknownTitle")))
			kvRow(theme, tr(store, "songEdit.artistLabel"), strv(song.Artist, tr(store, "common.unknownArtist")))
			if song.FilePath != nil {
				kvRow(theme, "Path", *song.FilePath)
			}
			graphics := tr(store, "songProperties.notApplicable")
			if song.IsMediaGZip() {
				graphics = tr(store, "songProperties.mediaGZip")
			} else if song.IsMediaG() {
				graphics = tr(store, "songProperties.mediaGPaired")
			}
			kvRow(theme, tr(store, "songProperties.graphics"), graphics)
		}
		ui.Show(func() bool { return props.Get() != nil }, func() {
			p := props.Peek()
			kvRow(theme, tr(store, "songProperties.format"), p.Format)
			kvRow(theme, tr(store, "songProperties.duration"), fmtDurationMS(p.DurationMS))
			if p.SampleRateHz != nil {
				kvRow(theme, tr(store, "songProperties.sampleRate"), fmt.Sprintf("%d Hz", *p.SampleRateHz))
			}
			if p.Channels != nil {
				channels := tr(store, "songProperties.channelsOther", map[string]any{"count": int(*p.Channels)})
				if *p.Channels == 1 {
					channels = tr(store, "songProperties.channelsMono")
				} else if *p.Channels == 2 {
					channels = tr(store, "songProperties.channelsStereo")
				}
				kvRow(theme, tr(store, "songProperties.channels"), channels)
			}
			if p.BitRateBps != nil {
				kvRow(theme, tr(store, "songProperties.bitRate"), fmt.Sprintf("%d kbps", *p.BitRateBps/1000))
			}
			kvRow(theme, tr(store, "songProperties.fileSize"), fmtBytes(p.FileSizeBytes))
			kvRow(theme, tr(store, "songProperties.sha256"), p.Hash)
		}, func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM)).Children(func() {
				uikit.Spinner(theme)
				mutedText(theme, trd(store, "common.loading"))
			})
		})
		ui.Text(func() string {
			status, ok := store.SeparationProgress.Get()[d.SongID]
			if !ok {
				return tr(store, "songProperties.separation") + ": " + tr(store, "songProperties.notSeparated")
			}
			state := string(status.State)
			switch status.State {
			case model.SeparationCompleted:
				if status.StemPaths.Drums != nil {
					state = tr(store, "songProperties.fourStem")
				} else {
					state = tr(store, "songProperties.twoStem")
				}
			case model.SeparationRunning:
				state = tr(store, "songProperties.separating")
			case model.SeparationFailed:
				state = tr(store, "songProperties.separationFailed")
			}
			return tr(store, "songProperties.separation") + ": " + state
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "library.revealSongFile"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary,
			OnClick: func() {
				if store.Services != nil && store.Services.Library != nil {
					store.Run(tr(store, "songProperties.title"), func(ctx context.Context) error {
						return store.Services.Library.RevealSong(ctx, d.SongID)
					})
				}
			},
		})
		settingsWrappedButton(theme, trd(store, "common.close"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
	})
}

func lyricsEditDialog(store *uistate.AppStore, d *uistate.LyricsEditDialog) {
	theme := themeOf(store)
	text := ui.NewSignal(d.Text)
	if d.Text == "" && store.Services != nil && store.Services.Lyrics != nil {
		store.RunValue(tr(store, "lyrics.editLyrics"), func(ctx context.Context) (any, error) {
			return store.Services.Lyrics.Lyrics(ctx, d.SongID, nil)
		}, func(v any) {
			if doc, ok := v.(model.LyricsDocument); ok && doc.RawLRC != "" {
				text.Set(doc.RawLRC)
			}
		})
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "lyrics.editLyrics"), 832, 9.75, 0.3, 19.5, func(panel ui.Element) {
		mutedText(theme, trd(store, "lyrics.supportsFormats"))
		area := ui.TextArea(text).Style(
			style.Width(style.Fill), style.Height(240), style.Background(theme.SurfaceRaised),
			style.TextColor(theme.Text), style.Radius(theme.Radius.MD), style.Padding(theme.Spacing.SM),
			style.FontSize(theme.Type.Small),
		)
		area.Label(tr(store, "lyrics.pastePlaceholder"))
		ui.Row().Style(style.Gap(theme.Spacing.SM)).Children(func() {
			settingsWrappedButton(theme, "Import .lrc file", uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconFolder,
				OnClick: func() {
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "Import .lrc file"})
						if err != nil || len(paths) == 0 || store.Services == nil || store.Services.Lyrics == nil {
							return
						}
						path := paths[0]
						store.Run("Import .lrc file", func(ctx context.Context) error {
							return store.Services.Lyrics.Import(ctx, d.SongID, path)
						})
					}()
				},
			})
			settingsWrappedButton(theme, trd(store, "library.delete"), uikit.ButtonOptions{
				Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconTrash,
				OnClick: func() {
					store.CloseDialog()
					if store.Services == nil || store.Services.Lyrics == nil {
						return
					}
					store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error {
						return store.Services.Lyrics.Delete(ctx, d.SongID)
					})
				},
			})
		})
	}, dialogFooter(store, theme, tr(store, "common.save"), false, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.Lyrics == nil {
			return
		}
		raw := text.Peek()
		store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error {
			return store.Services.Lyrics.Save(ctx, d.SongID, raw)
		})
	}))
}

func cdgImportChoiceDialog(store *uistate.AppStore, d *uistate.CdgImportChoiceDialog) {
	theme := themeOf(store)
	importWith := func(options model.ImportSongsOptions) {
		store.CloseDialog()
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		paths := append(append([]string(nil), d.AudioPaths...), d.CdgPaths...)
		store.Run(tr(store, "library.importMusic"), func(ctx context.Context) error {
			_, err := store.Services.Library.ImportSongs(ctx, paths, options)
			if err == nil {
				store.RefreshLibrary()
			}
			return err
		})
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "library.importCdgChoice.title"), 416, 9.75, 0.6, 19.5, func(panel ui.Element) {
		bodyText(theme, fmt.Sprintf("%d audio · %d CD+G", len(d.AudioPaths), len(d.CdgPaths)))
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.cancel"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
		settingsWrappedButton(theme, trd(store, "library.importCdgChoice.skip"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary,
			OnClick: func() {
				importWith(model.ImportSongsOptions{SkipCdgForAudioPaths: d.AudioPaths})
			},
		})
		settingsWrappedButton(theme, "Pair matching files", uikit.ButtonOptions{
			OnClick: func() {
				explicit := map[string]string{}
				cdgByBase := map[string]string{}
				for _, cdg := range d.CdgPaths {
					base := strings.ToLower(strings.TrimSuffix(filepath.Base(cdg), filepath.Ext(cdg)))
					cdgByBase[base] = cdg
				}
				for _, audio := range d.AudioPaths {
					base := strings.ToLower(strings.TrimSuffix(filepath.Base(audio), filepath.Ext(audio)))
					if cdg, ok := cdgByBase[base]; ok {
						explicit[audio] = cdg
					}
				}
				importWith(model.ImportSongsOptions{ExplicitCdgByAudioPath: explicit})
			},
		})
	})
}

func decisionMetaText(store *uistate.AppStore, meta model.LibraryDecisionMeta) string {
	parts := []string{
		strv(meta.Title, tr(store, "common.unknownTitle")) + " — " + strv(meta.Artist, tr(store, "common.unknownArtist")),
		meta.Format,
	}
	if meta.DurationMS != nil {
		parts = append(parts, fmtDurationMS(int64(*meta.DurationMS)))
	}
	if meta.BitRateBps != nil {
		parts = append(parts, fmt.Sprintf("%d kbps", *meta.BitRateBps/1000))
	}
	if meta.FileSizeBytes > 0 {
		parts = append(parts, fmtBytes(meta.FileSizeBytes))
	}
	return strings.Join(parts, " · ")
}

func libraryDecisionDialog(store *uistate.AppStore, d *uistate.LibraryDecisionDialog) {
	theme := themeOf(store)
	resolve := func(overwrite bool) {
		store.CloseDialog()
		if store.Services == nil || store.Services.Catalog == nil {
			return
		}
		jobID := ""
		if state := store.StreamingImport.Peek(); state != nil {
			jobID = state.JobID
		}
		store.Run(tr(store, "library.decision.title"), func(ctx context.Context) error {
			_, err := store.Services.Catalog.ResolveImportConflict(ctx, d.Conflict.SourceID, jobID, overwrite)
			return err
		})
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "library.decision.title"), 416, 9.75, 0.6, 19.5, func(panel ui.Element) {
		bodyText(theme, trd(store, "library.decision.importConflict"))
		ui.Column().Style(style.Gap(4), style.Padding(theme.Spacing.MD), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD)).Children(func() {
			mutedText(theme, trd(store, "library.decision.librarySong"))
			bodyText(theme, decisionMetaText(store, d.Conflict.Library))
		})
		ui.Column().Style(style.Gap(4), style.Padding(theme.Spacing.MD), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD)).Children(func() {
			mutedText(theme, trd(store, "library.decision.incoming"))
			bodyText(theme, decisionMetaText(store, d.Conflict.Incoming))
		})
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "library.decision.keep"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { resolve(false) },
		})
		settingsWrappedButton(theme, trd(store, "library.decision.replace"), uikit.ButtonOptions{
			Variant: uikit.ButtonDanger, OnClick: func() { resolve(true) },
		})
	})
}

func playableMatchDialog(store *uistate.AppStore, d *uistate.PlayableMatchDialog) {
	theme := themeOf(store)
	selected := ui.NewSignal(-1)
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "catalog.streaming.playableMatch.title"), 416, 9.75, 0.6, 19.5, func(panel ui.Element) {
		if d.Match == nil || len(d.Match.Candidates) == 0 {
			bodyText(theme, trd(store, "catalog.streaming.playableMatch.empty"))
			return
		}
		mutedText(theme, trd(store, "catalog.streaming.playableMatch.versions"))
		for index, candidate := range d.Match.Candidates {
			index := index
			row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM), style.Padding(theme.Spacing.SM), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceRaised))
			row.Children(func() {
				ui.Column().Style(style.Grow(1)).Children(func() {
					label := candidate.Title + " — " + candidate.Artist
					if candidate.ISRC != nil {
						label += " · " + tr(store, "catalog.streaming.playableMatch.sameIsrc")
					}
					bodyText(theme, label)
					mutedText(theme, candidate.SourceID)
				})
				ui.Text(func() string {
					if selected.Get() == index {
						return "●"
					}
					return "○"
				}).Style(style.TextColor(theme.Accent))
			})
			row.OnClick(func() { selected.Set(index) })
		}
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.cancel"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
		settingsWrappedButton(theme, trd(store, "catalog.streaming.playableMatch.import"), uikit.ButtonOptions{
			Disabled: func() bool { return selected.Get() < 0 },
			OnClick: func() {
				// shortcut: the remember-match contract does not exist yet; importing the
				// chosen candidate is the actionable half. Upgrade when CatalogService grows it.
				index := selected.Peek()
				if d.Match == nil || index < 0 || index >= len(d.Match.Candidates) {
					return
				}
				candidate := d.Match.Candidates[index]
				store.CloseDialog()
				if store.Services == nil || store.Services.Catalog == nil {
					return
				}
				store.Run(tr(store, "catalog.streaming.playableMatch.import"), func(ctx context.Context) error {
					_, err := store.Services.Catalog.ImportTracks(ctx, candidate.SourceID, []string{candidate.RemoteTrackID})
					return err
				})
			},
		})
	})
}

func singerPickerDialog(store *uistate.AppStore, d *uistate.SingerPickerDialog) {
	theme := themeOf(store)
	name := ui.NewSignal(strv(d.Singer, ""))
	assign := func(singer *string) {
		store.CloseDialog()
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		store.Run(tr(store, "rotation.singer"), func(ctx context.Context) error {
			return store.Services.Library.AssignSingerToQueueEntry(ctx, d.QueueEntryID, singer)
		})
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "rotation.singer"), 260, settingsRadius, 0.6, 13, func(panel ui.Element) {
		field := settingsTextField(theme, name, tr(store, "rotation.singerName"))
		field.Style(style.Width(style.Fill))
		ui.Show(func() bool { return len(store.Rotation.Get().SingerNames) > 0 }, func() {
			mutedText(theme, trd(store, "rotation.singer"))
			flow := ui.Row().Style(style.Gap(theme.Spacing.XS), style.Wrap(true))
			flow.Children(func() {
				ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(s string) string { return s }, func(singer string) {
					settingsWrappedButton(theme, singer, uikit.ButtonOptions{
						Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall,
						OnClick: func() { assign(&singer) },
					})
				})
			})
		})
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.cancel"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
		settingsWrappedButton(theme, trd(store, "common.close"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary,
			OnClick: func() { assign(nil) },
		})
		settingsWrappedButton(theme, trd(store, "common.save"), uikit.ButtonOptions{
			OnClick: func() {
				trimmed := strings.TrimSpace(name.Peek())
				if trimmed == "" {
					assign(nil)
					return
				}
				assign(&trimmed)
			},
		})
	})
}

func integrityReportDialog(store *uistate.AppStore, d *uistate.IntegrityReportDialog) {
	theme := themeOf(store)
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "settings.integrity.reportTitle"), 546, settingsRadius, 0.5, 16.25, func(panel ui.Element) {
		report := d.Report
		if report == nil {
			report = store.IntegrityReport.Peek()
		}
		if report == nil {
			bodyText(theme, trd(store, "settings.integrity.noIssues"))
			return
		}
		mutedText(theme, tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs})+" · "+
			tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs}))
		issues := integrityIssueCount(report)
		if issues == 0 {
			ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM)).Children(func() {
				uikit.Icon(uikit.IconCheck, 18).Style(style.TextColor(theme.Success))
				bodyText(theme, trd(store, "settings.integrity.allClean"))
			})
			return
		}
		issueSection := func(labelKey string, items []model.ManagedAssetIssue) {
			if len(items) == 0 {
				return
			}
			ui.Text(func() string {
				return fmt.Sprintf("%s (%d)", tr(store, labelKey), len(items))
			}).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			shown := items
			if len(shown) > 5 {
				shown = shown[:5]
			}
			for _, item := range shown {
				ui.Text(item.SongHash+" · "+item.AssetType+" · "+strv(&item.Path, tr(store, "settings.integrity.emptyPath"))).Style(
					style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
			}
		}
		issueSection("settings.integrity.missingPrimary", report.MissingPrimaryMedia)
		issueSection("settings.integrity.emptyPrimary", report.EmptyPrimaryMedia)
		issueSection("settings.integrity.missingOptional", report.MissingOptionalAssets)
		issueSection("settings.integrity.emptyOptional", report.EmptyOptionalAssets)
		if len(report.OrphanedManagedFiles) > 0 {
			ui.Text(fmt.Sprintf("%s (%d)", tr(store, "settings.integrity.orphanedFiles"), len(report.OrphanedManagedFiles))).Style(
				style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			shown := report.OrphanedManagedFiles
			if len(shown) > 5 {
				shown = shown[:5]
			}
			for _, path := range shown {
				ui.Text(path).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
			}
		}
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.close"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
		report := d.Report
		if report == nil {
			report = store.IntegrityReport.Peek()
		}
		if report != nil && len(report.MissingPrimaryMedia)+len(report.EmptyPrimaryMedia) > 0 {
			count := len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia)
			settingsWrappedButton(theme, trd(store, "settings.integrity.removeSelected"), uikit.ButtonOptions{
				Variant: uikit.ButtonDanger,
				OnClick: func() {
					store.CloseDialog()
					confirm(store, tr(store, "settings.integrity.confirmCleanupTitle"),
						tr(store, "settings.integrity.confirmCleanupMessage", map[string]any{"count": count}),
						tr(store, "settings.integrity.confirmCleanupButton"), true, func() {
							if store.Services == nil || store.Services.Library == nil {
								return
							}
							store.Run(tr(store, "settings.integrity.removeSelected"), func(ctx context.Context) error {
								_, err := store.Services.Library.RemoveMissingLibraryEntries(ctx)
								if err == nil {
									store.RefreshLibrary()
								}
								return err
							})
						})
				},
			})
		}
	})
}

func integrityIssueCount(report *model.IntegrityReport) int {
	return len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) +
		len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
}

func sourceActionDialog(store *uistate.AppStore, d *uistate.SourceActionDialog) {
	theme := themeOf(store)
	settingsModalShell(theme, dialogOpen(store), d.Title, func(panel ui.Element) {
		if d.Message != "" {
			bodyText(theme, d.Message)
		}
	}, dialogFooter(store, theme, strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		store.Run(d.Title, func(ctx context.Context) error {
			var err error
			switch d.Action {
			case "uninstall":
				err = store.Services.SourceHost.RemoveSource(ctx, d.SourceID)
			case "disable":
				err = store.Services.SourceHost.SetSourceEnabled(ctx, d.SourceID, false)
			}
			if err == nil {
				store.RefreshStreaming()
			}
			return err
		})
	}))
}

func sourceMarketDialog(store *uistate.AppStore, d *uistate.SourceMarketDialog) {
	theme := themeOf(store)
	entry := d.Entry
	if entry == nil {
		return
	}
	settingsModalShellExact(theme, dialogOpen(store), tr(store, "settings.streaming.market.installTitle", map[string]any{"name": entry.Name}), 416, 9.75, 0.5, 16.25, func(panel ui.Element) {
		bodyText(theme, trd(store, "settings.streaming.market.installBody"))
		kvRow(theme, tr(store, "settings.streaming.market.packageId"), entry.PackageID)
		kvRow(theme, tr(store, "settings.streaming.market.registry"), entry.RegistryID)
		kvRow(theme, tr(store, "settings.streaming.license"), entry.License)
		if len(entry.Versions) > 0 {
			version := entry.Versions[0]
			kvRow(theme, tr(store, "settings.streaming.market.version"), version.Version+" · "+fmtBytes(version.Size))
			origins := version.ResourceOrigins
			origins = append(append([]string(nil), origins...), version.MediaOrigins...)
			if len(origins) == 0 {
				mutedText(theme, trd(store, "settings.streaming.market.noOrigins"))
			} else {
				kvRow(theme, tr(store, "settings.streaming.market.origins"), strings.Join(origins, "\n"))
			}
			if len(version.Capabilities) > 0 {
				kvRow(theme, tr(store, "settings.streaming.market.capabilities"), strings.Join(version.Capabilities, ", "))
			}
		}
		if entry.Description != "" {
			bodyText(theme, entry.Description)
		}
	}, dialogFooter(store, theme, tr(store, "settings.streaming.market.installConfirm"), false, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.SourceHost == nil {
			return
		}
		version := ""
		if entry.InstallableVersion != nil {
			version = *entry.InstallableVersion
		} else if len(entry.Versions) > 0 {
			version = entry.Versions[0].Version
		}
		store.Run(tr(store, "settings.streaming.market.install"), func(ctx context.Context) error {
			err := store.Services.SourceHost.InstallSource(ctx, entry.RegistryID, entry.PackageID, version, nil)
			if err == nil {
				store.RefreshStreaming()
			}
			return err
		})
	}))
}

func youtubeLinkDialog(store *uistate.AppStore, d *uistate.YoutubeLinkDialog) {
	theme := themeOf(store)
	url := ui.NewSignal(d.URL)
	settingsModalShell(theme, dialogOpen(store), tr(store, "sidebar.youtubeLink"), func(panel ui.Element) {
		settingsTextField(theme, url, "https://www.youtube.com/watch?v=…").Style(style.Width(style.Fill))
	}, dialogFooter(store, theme, tr(store, "common.confirm"), false, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.Catalog == nil {
			return
		}
		raw := strings.TrimSpace(url.Peek())
		if raw == "" {
			return
		}
		store.RunValue(tr(store, "sidebar.youtubeLink"), func(ctx context.Context) (any, error) {
			return store.Services.Catalog.ResolveYouTube(ctx, raw)
		}, func(v any) {
			store.ActiveYoutubeURL.Set(raw)
		})
	}))
}

func registryConfirmDialog(store *uistate.AppStore, url string) {
	theme := themeOf(store)
	open := ui.NewSignal(true)
	ui.Watch(func() bool { return open.Get() }, func(v, _ bool) {
		if !v {
			store.PendingRegistryURL.Set("")
		}
	})
	settingsModalShell(theme, open, tr(store, "settings.streaming.registries.addTitle"), func(panel ui.Element) {
		bodyText(theme, fmt.Sprintf(tr(store, "settings.streaming.registries.addBody"), url))
		kvRow(theme, tr(store, "settings.streaming.registries.urlLabel"), url)
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.cancel"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.PendingRegistryURL.Set("") },
		})
		settingsWrappedButton(theme, trd(store, "settings.streaming.registries.addConfirm"), uikit.ButtonOptions{
			OnClick: func() {
				url := store.PendingRegistryURL.Peek()
				store.PendingRegistryURL.Set("")
				if store.Services == nil || store.Services.SourceHost == nil || url == "" {
					return
				}
				store.Run(tr(store, "settings.streaming.registries.add"), func(ctx context.Context) error {
					_, err := store.Services.SourceHost.AddRegistry(ctx, url)
					return err
				})
			},
		})
	})
}

// ---------- Remote library wizard ----------

func remoteWizardDialog(store *uistate.AppStore, d *uistate.RemoteWizardDialog) {
	theme := themeOf(store)
	provider := ui.NewSignal(string(d.Provider))
	displayName := ui.NewSignal(d.DisplayName)
	serverURL := ui.NewSignal(d.ServerURL)
	username := ui.NewSignal("")
	password := ui.NewSignal("")
	status := ui.NewSignal("")
	candidates := ui.NewSignalFunc[[]model.RemoteLibraryCandidate](nil, nil)
	busy := ui.NewSignal(false)

	connectionConfig := func() model.RemoteConnectionConfig {
		cfg := model.RemoteConnectionConfig{
			Type:      model.RemoteProvider(provider.Peek()),
			ServerURL: strings.TrimSpace(serverURL.Peek()),
		}
		if cfg.Type == model.RemoteProviderWebDAV {
			cfg.OAuthClientID = strings.TrimSpace(username.Peek())
			cfg.WebDAVPassword = password.Peek()
		}
		return cfg
	}

	connect := func() {
		if store.Services == nil || store.Services.Remote == nil || busy.Peek() {
			return
		}
		cfg := connectionConfig()
		if cfg.Type == "" {
			status.Set(tr(store, "setup.openRemoteLibrary"))
			return
		}
		if cfg.Type == model.RemoteProviderWebDAV {
			if cfg.ServerURL == "" {
				status.Set(tr(store, "settings.library.webdavEnterServerUrl"))
				return
			}
		}
		busy.Set(true)
		status.Set(tr(store, "settings.library.connecting"))
		remote := store.Services.Remote
		store.RunValue(tr(store, "settings.library.addRemoteLibrary"), func(ctx context.Context) (any, error) {
			roots, err := awaitRemoteAuth(ctx, store, remote, cfg)
			return remoteConnectResult{roots: roots, err: err}, nil
		}, func(v any) {
			result, _ := v.(remoteConnectResult)
			busy.Set(false)
			if result.err != nil {
				status.Set(result.err.Error())
				store.ReportError(tr(store, "settings.library.addRemoteLibrary"), result.err)
				return
			}
			candidates.Set(result.roots)
			if len(result.roots) == 0 {
				status.Set("")
			} else {
				status.Set(tr(store, "settings.library.existingRemoteLibraries"))
			}
		})
	}

	addCandidate := func(candidate model.RemoteLibraryCandidate) {
		if store.Services == nil || store.Services.Remote == nil {
			return
		}
		cfg := connectionConfig()
		busy.Set(true)
		store.RunValue(tr(store, "settings.library.addRemoteLibrary"), func(ctx context.Context) (any, error) {
			_, err := store.Services.Remote.AddRemoteLibrary(ctx, candidate, cfg)
			return err, nil
		}, func(v any) {
			busy.Set(false)
			if err, _ := v.(error); err != nil {
				store.ReportError(tr(store, "settings.library.addRemoteLibrary"), err)
				return
			}
			store.CloseDialog()
			store.Notify(uistate.ToastSuccess, tr(store, "settings.library.addRemoteLibrary"), tr(store, "settings.library.remoteLibraryConnected"))
			store.RefreshLibrary()
		})
	}

	settingsModalShellExact(theme, dialogOpen(store), tr(store, "settings.library.addRemoteLibrary"), 468, 9.75, 0.6, 16.25, func(panel ui.Element) {
		ui.Show(func() bool { return provider.Get() == "" }, func() {
			providers := []struct {
				p    model.RemoteProvider
				name string
			}{
				{model.RemoteProviderGoogleDrive, tr(store, "setup.remoteProvider.googleDrive.title")},
				{model.RemoteProviderDropbox, tr(store, "setup.remoteProvider.dropbox.title")},
				{model.RemoteProviderWebDAV, tr(store, "setup.remoteProvider.webdav.title")},
			}
			for _, item := range providers {
				item := item
				btn := settingsWrappedButton(theme, item.name, uikit.ButtonOptions{
					Variant: uikit.ButtonSecondary, Icon: uikit.IconCloud,
					OnClick: func() { provider.Set(string(item.p)) },
				})
				btn.Style(style.Width(style.Fill), style.Justify(style.Start))
			}
		})

		ui.Show(func() bool { return provider.Get() != "" }, func() {
			ui.Show(func() bool { return provider.Get() == string(model.RemoteProviderWebDAV) }, func() {
				mutedText(theme, trd(store, "settings.library.webdavServerUrl"))
				settingsTextField(theme, serverURL, "https://").Style(style.Width(style.Fill))
				mutedText(theme, trd(store, "settings.library.webdavUsername"))
				settingsTextField(theme, username, "").Style(style.Width(style.Fill))
				mutedText(theme, trd(store, "settings.library.webdavPassword"))
				settingsTextField(theme, password, "").Style(style.Width(style.Fill))
				mutedText(theme, trd(store, "settings.library.webdavLibraryPath"))
				settingsTextField(theme, displayName, tr(store, "settings.library.remoteLibraryDisplayName")).Style(style.Width(style.Fill))
			}, func() {
				mutedText(theme, trd(store, "settings.library.displayName"))
				settingsTextField(theme, displayName, tr(store, "settings.library.remoteLibraryDisplayName")).Style(style.Width(style.Fill))
				ui.Text(func() string {
					if provider.Get() == string(model.RemoteProviderGoogleDrive) {
						return tr(store, "settings.library.googleDriveBundledDescription")
					}
					return tr(store, "settings.library.dropboxBundledDescription")
				}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			})

			ui.Row().Style(style.Gap(theme.Spacing.SM), style.Align(style.Center)).Children(func() {
				connectLabels := map[string]string{
					string(model.RemoteProviderGoogleDrive): tr(store, "settings.library.connectGoogleDrive"),
					string(model.RemoteProviderDropbox):     tr(store, "settings.library.connectDropbox"),
					string(model.RemoteProviderWebDAV):      tr(store, "settings.library.connectWebdavLibrary"),
				}
				settingsWrappedButton(theme, connectLabels[provider.Get()], uikit.ButtonOptions{
					Icon: uikit.IconCloud, Disabled: func() bool { return busy.Get() }, Loading: busy,
					OnClick: connect,
				})
				settingsWrappedButton(theme, trd(store, "setup.back"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall,
					OnClick: func() { provider.Set("") },
				})
			})
			ui.Text(status).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))

			ui.For(candidates, func(c model.RemoteLibraryCandidate) string {
				return string(c.Provider) + "/" + c.RemoteRootLocator
			}, func(candidate model.RemoteLibraryCandidate) {
				row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.SM), style.Padding(theme.Spacing.SM), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD))
				row.Children(func() {
					ui.Column().Style(style.Grow(1)).Children(func() {
						bodyText(theme, candidate.DisplayName)
						mutedText(theme, candidate.RemotePathDisplay)
					})
					settingsWrappedButton(theme, trd(store, "settings.library.openRemoteLibrary"), uikit.ButtonOptions{
						Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall,
						OnClick: func() { addCandidate(candidate) },
					})
				})
			})

			ui.Show(func() bool { return len(candidates.Get()) > 0 || busy.Get() == false }, func() {
				settingsWrappedButton(theme, trd(store, "settings.library.createRemoteLibraryAndStartMirror"), uikit.ButtonOptions{
					Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Icon: uikit.IconPlus,
					OnClick: func() {
						name := strings.TrimSpace(displayName.Peek())
						if name == "" {
							name = tr(store, "settings.library.remoteLibraryDisplayName")
						}
						addCandidate(model.RemoteLibraryCandidate{
							Provider:    model.RemoteProvider(provider.Get()),
							DisplayName: name,
						})
					},
				})
			})
		})
	}, func(row ui.Element) {
		settingsWrappedButton(theme, trd(store, "common.cancel"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { store.CloseDialog() },
		})
	})
}

// ---------- Banner host ----------

// BannerHost renders at most one top notification banner, by priority:
// explicit store banners, model bootstrap, runtime state, app updates,
// then streaming sign-in failures.
func BannerHost(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(style.Width(style.Fill))
	root.Children(func() {
		ui.Dynamic(func() {
			store.Banner.Get()
			store.ModelBootstrap.Get()
			store.RuntimeStatus.Get()
			store.UpdateAvailable.Get()
			store.StreamingSources.Get()
			ui.Untrack(func() any {
				if banner := store.Banner.Peek(); banner != nil {
					kind := uikit.BannerInfo
					switch banner.Kind {
					case uistate.BannerWarning:
						kind = uikit.BannerWarning
					case uistate.BannerError:
						kind = uikit.BannerError
					case uistate.BannerProgress:
						kind = uikit.BannerProgress
					}
					settingsBanner(theme, uikit.BannerOptions{
						Kind:          kind,
						Title:         banner.Title,
						Message:       banner.Message,
						ActionLabel:   banner.ActionLabel,
						OnAction:      banner.OnAction,
						Progress:      banner.Progress,
						Indeterminate: banner.Indeterminate,
					})
					return nil
				}

				bootstrap := store.ModelBootstrap.Peek()
				switch bootstrap.State {
				case model.ModelBootstrapDownloading:
					settingsBanner(theme, uikit.BannerOptions{
						Kind:     uikit.BannerProgress,
						Title:    tr(store, "bootstrap.downloadingModel"),
						Progress: bootstrapProgress(bootstrap),
					})
					return nil
				case model.ModelBootstrapOutdated:
					settingsBanner(theme, uikit.BannerOptions{
						Kind:        uikit.BannerWarning,
						Title:       tr(store, "bootstrap.outdatedModel"),
						Message:     tr(store, "bootstrap.outdatedModelHint"),
						ActionLabel: tr(store, "bootstrap.openSettingsToUpgrade"),
						OnAction: func() {
							store.SettingsTab.Set(uistate.SettingsTabSeparation)
							store.SettingsOpen.Set(true)
						},
					})
					return nil
				case model.ModelBootstrapFailed:
					message := tr(store, "bootstrap.unknownError")
					if bootstrap.Error != nil {
						message = bootstrap.Error.Message
					}
					settingsBanner(theme, uikit.BannerOptions{
						Kind:    uikit.BannerError,
						Title:   tr(store, "bootstrap.downloadFailed", map[string]any{"error": message}),
						Message: tr(store, "bootstrap.downloadFailedHint"),
					})
					return nil
				}

				runtimeStatus := store.RuntimeStatus.Peek()
				switch runtimeStatus.State {
				case model.RuntimeCandidateReadyRestartRequired:
					settingsBanner(theme, uikit.BannerOptions{
						Kind:  uikit.BannerInfo,
						Title: tr(store, "settings.runtime.banner.updateReady"),
					})
					return nil
				case model.RuntimeActivationFailedPreviousRestored:
					settingsBanner(theme, uikit.BannerOptions{
						Kind:  uikit.BannerWarning,
						Title: tr(store, "settings.runtime.banner.activationFailed"),
					})
					return nil
				case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
					settingsBanner(theme, uikit.BannerOptions{
						Kind:     uikit.BannerProgress,
						Title:    tr(store, "settings.runtime.banner.downloadingRuntime"),
						Progress: runtimeProgress(runtimeStatus),
					})
					return nil
				case model.RuntimeFailed, model.RuntimeCorrupt:
					message := ""
					if runtimeStatus.Error != nil {
						message = runtimeStatus.Error.Message
					}
					settingsBanner(theme, uikit.BannerOptions{
						Kind:        uikit.BannerError,
						Title:       tr(store, "settings.runtime.banner.downloadFailed", map[string]any{"error": message}),
						Message:     tr(store, "settings.runtime.banner.downloadFailedHint"),
						ActionLabel: tr(store, "settings.runtime.banner.retryDownload"),
						OnAction: func() {
							if store.Services != nil && store.Services.Separator != nil {
								store.Run(tr(store, "settings.runtime.banner.retryDownload"), func(ctx context.Context) error {
									return store.Services.Separator.PrepareRuntime(ctx)
								})
							}
						},
					})
					return nil
				}

				if update := store.UpdateAvailable.Peek(); update != nil {
					settingsBanner(theme, uikit.BannerOptions{
						Kind:        uikit.BannerInfo,
						Title:       tr(store, "updater.available", map[string]any{"version": update.Version}),
						ActionLabel: tr(store, "updater.update"),
						OnAction:    func() { checkForAppUpdates() },
					})
					return nil
				}

				for _, source := range store.StreamingSources.Peek() {
					if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
						settingsBanner(theme, uikit.BannerOptions{
							Kind:    uikit.BannerError,
							Title:   tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}),
							Message: source.Name,
						})
						return nil
					}
				}
				return nil
			})
		})
	})
	return root
}

func bootstrapProgress(status model.ModelBootstrapStatus) any {
	if status.DownloadedBytes != nil && status.TotalBytes != nil && *status.TotalBytes > 0 {
		downloaded, total := *status.DownloadedBytes, *status.TotalBytes
		return func() float64 { return float64(downloaded) / float64(total) }
	}
	return nil
}

func runtimeProgress(status model.RuntimeStatus) any {
	if status.DownloadedBytes != nil && status.TotalBytes != nil && *status.TotalBytes > 0 {
		downloaded, total := *status.DownloadedBytes, *status.TotalBytes
		return func() float64 { return float64(downloaded) / float64(total) }
	}
	return nil
}

type remoteConnectResult struct {
	roots []model.RemoteLibraryCandidate
	err   error
}

// awaitRemoteAuth runs the provider auth flow to completion: begin, open the
// browser consent page when there is one, poll until ready, then list roots.
func awaitRemoteAuth(ctx context.Context, store *uistate.AppStore, remote interface {
	BeginAuth(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) (model.RemoteAuthStart, error)
	PollAuth(context.Context, string) (model.RemoteAuthStatus, error)
	CancelAuth(context.Context, string) error
	OpenAuthorizationURL(context.Context, string) error
	ListRemoteRoots(context.Context, model.RemoteProvider, model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error)
}, cfg model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	start, err := remote.BeginAuth(ctx, cfg.Type, cfg)
	if err != nil {
		return nil, err
	}
	if start.AuthorizationURL != nil {
		if err := remote.OpenAuthorizationURL(ctx, *start.AuthorizationURL); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(5 * time.Minute)
	for {
		auth, err := remote.PollAuth(ctx, start.SessionID)
		if err != nil {
			return nil, err
		}
		switch auth.State {
		case model.RemoteAuthReady:
			return remote.ListRemoteRoots(ctx, cfg.Type, cfg)
		case model.RemoteAuthFailed:
			if auth.Error != nil {
				return nil, fmt.Errorf("%s", auth.Error.Message)
			}
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInFailedUnexpectedly"))
		}
		if time.Now().After(deadline) {
			_ = remote.CancelAuth(ctx, start.SessionID)
			return nil, fmt.Errorf("%s", tr(store, "settings.library.remoteSignInTimedOut"))
		}
		time.Sleep(500 * time.Millisecond)
	}
}
