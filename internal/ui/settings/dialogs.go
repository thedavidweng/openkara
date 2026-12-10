package settings

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// DialogHost only routes the app-wide dialog state to the small feature-local
// implementations in this package.
func DialogHost(store *appstate.Store) ui.Element {
	root := ui.Column()
	root.Children(func() {
		libraryFlowGuard(store)
		ui.Dynamic(func() {
			active := store.ActiveDialog.Get()
			switch active.Kind {
			case appstate.DialogConfirmation:
				if active.Confirmation != nil {
					confirmationDialog(store, active.Confirmation)
				}
			case appstate.DialogInput:
				if active.Input != nil {
					inputDialog(store, active.Input)
				}
			case appstate.DialogSongEdit:
				if active.SongEdit != nil {
					songInfoDialog(store, active.SongEdit.Song.Hash, &active.SongEdit.Song, true)
				}
			case appstate.DialogSongProperties:
				if active.SongProperties != nil {
					songInfoDialog(store, active.SongProperties.SongID, nil, false)
				}
			case appstate.DialogLyricsEdit:
				if active.LyricsEdit != nil {
					lyricsEditDialog(store, active.LyricsEdit)
				}
			case appstate.DialogSingerPicker:
				if active.SingerPicker != nil {
					singerPickerDialog(store, active.SingerPicker)
				}
			case appstate.DialogPlayableMatch:
				if active.PlayableMatch != nil {
					playableMatchDialog(store, active.PlayableMatch)
				}
			case appstate.DialogLibraryDecision:
				if active.LibraryDecision != nil {
					libraryDecisionDialog(store, active.LibraryDecision)
				}
			case appstate.DialogCdgImportChoice:
				if active.CdgImportChoice != nil {
					cdgImportChoiceDialog(store, active.CdgImportChoice)
				}
			case appstate.DialogIntegrityReport:
				if active.IntegrityReport != nil {
					integrityReportDialog(store, active.IntegrityReport)
				}
			case appstate.DialogSourceAction:
				if active.SourceAction != nil {
					sourceActionDialog(store, active.SourceAction)
				}
			case appstate.DialogSourceMarket:
				if active.SourceMarket != nil {
					sourceMarketDialog(store, active.SourceMarket)
				}
			case appstate.DialogICloudChoice:
				choice := ui.NewSignal(true)
				ui.Watch(choice.Get, func(open, _ bool) {
					if !open {
						store.CloseDialog()
					}
				})
				iCloudChoiceDialog(store, choice, func(move bool) {
					setICloudDriveEnabled(store, true, move)
					store.CloseDialog()
				}, store.CloseDialog)
			}
		})

		ui.Dynamic(func() {
			if raw := strings.TrimSpace(store.PendingRegistryURL.Get()); raw != "" {
				open := ui.NewSignal(true)
				ui.Watch(open.Get, func(value, _ bool) {
					if !value {
						store.PendingRegistryURL.Set("")
					}
				})
				ui.AlertDialog(open, tr(store, "settings.streaming.registries.addTitle"), tr(store, "settings.streaming.registries.addBody", map[string]any{"url": raw}),
					ui.AlertButton{Label: tr(store, "common.cancel"), OnClick: func() { store.PendingRegistryURL.Set("") }},
					ui.AlertButton{Label: tr(store, "settings.streaming.registries.addConfirm"), OnClick: func() {
						store.PendingRegistryURL.Set("")
						runSourceTask(store, func(ctx context.Context) error {
							_, err := store.Services.SourceHost.AddRegistry(ctx, raw)
							return err
						})
					}},
				)
			}
		})
	})
	return root
}

// libraryFlowGuard is the small composition glue for the two full-screen
// states owned by this package. Store.ActiveView already names them, but no
// other package may set them.
func libraryFlowGuard(store *appstate.Store) {
	type flowState struct{ ready, loading, missing, noActive bool }
	ui.Watch(func() flowState {
		status := store.LibraryStatus.Get()
		return flowState{status.Ready, status.Loading, status.Registry.ActiveLibraryUnavailable != nil, status.Registry.ActiveLibraryID == nil}
	}, func(state, _ flowState) {
		if !state.ready || state.loading {
			return
		}
		current := store.ActiveView.Peek()
		switch {
		case state.missing:
			if current != appstate.ViewMissingLibrary {
				store.ActiveView.Set(appstate.ViewMissingLibrary)
			}
		case state.noActive:
			if current == appstate.ViewLibrary {
				store.ActiveView.Set(appstate.ViewOnboarding)
			}
		case current == appstate.ViewMissingLibrary:
			store.ActiveView.Set(appstate.ViewLibrary)
		}
	})
}

func confirmationDialog(store *appstate.Store, d *appstate.ConfirmationDialog) {
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(value, _ bool) {
		if !value {
			store.CloseDialog()
		}
	})
	ui.AlertDialog(open, d.Title, d.Message,
		ui.AlertButton{Label: strv(&d.CancelLabel, tr(store, "common.cancel")), OnClick: store.CloseDialog},
		ui.AlertButton{Label: d.ConfirmLabel, Destructive: d.Danger, OnClick: func() {
			store.CloseDialog()
			if d.OnConfirm != nil {
				d.OnConfirm()
			}
		}},
	)
}

func inputDialog(store *appstate.Store, d *appstate.InputDialog) {
	value := ui.NewSignal(d.Value)
	submit := func() {
		store.CloseDialog()
		if d.OnSubmit != nil {
			d.OnSubmit(value.Peek())
		}
	}
	modal(store, d.Title, 380, func() {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.LineHeight(1.3))
		}
		ui.TextInput(value).Placeholder(d.Placeholder).OnSubmit(submit).Label(d.Title).Style(style.Width(style.Fill)).Focus()
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.PrimaryButton(strv(&d.SubmitLabel, tr(store, "common.save"))).OnClick(submit)
	})
}

// songInfoDialog is the merged Edit Info/Properties sheet. Editable metadata is
// first; read-only file details stay below it, so the two old sheets no longer
// duplicate the same identity information.
func songInfoDialog(store *appstate.Store, songID string, editSong *model.Song, editable bool) {
	var song *model.Song
	if editSong != nil {
		song = editSong
	} else {
		for _, candidate := range store.Songs.Peek() {
			if candidate.Hash == songID {
				copy := candidate
				song = &copy
			}
		}
	}
	title := ui.NewSignal("")
	artist := ui.NewSignal("")
	language := ui.NewSignal("")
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
			props, err := store.Services.Library.SongProperties(ctx, songID)
			return &props, err
		}, func(value any) {
			if props, ok := value.(*model.SongProperties); ok {
				properties.Set(props)
			}
		})
	}
	modal(store, tr(store, "songInfo.title"), 480, func() {
		if editable {
			field(store, "songEdit.titleLabel", title, tr(store, "songEdit.titlePlaceholder"))
			field(store, "songEdit.artistLabel", artist, tr(store, "songEdit.artistPlaceholder"))
			field(store, "settings.language.label", language, "")
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				ui.Switch(instrumental, "").Label(tr(store, "songProperties.instrumental"))
				ui.Text(trd(store, "songProperties.instrumental")).Style(style.FontSize(12))
			})
		} else if song != nil {
			detailLine(tr(store, "songEdit.titleLabel"), strv(song.Title, tr(store, "common.unknownTitle")))
			detailLine(tr(store, "songEdit.artistLabel"), strv(song.Artist, tr(store, "common.unknownArtist")))
		}
		if song != nil && song.FilePath != nil {
			detailLine(tr(store, "songInfo.path"), *song.FilePath)
		}
		ui.Dynamic(func() {
			props := properties.Get()
			if props == nil {
				ui.Text(trd(store, "common.loading")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				return
			}
			detailLine(tr(store, "songProperties.format"), props.Format)
			detailLine(tr(store, "songProperties.duration"), fmtDurationMS(props.DurationMS))
			detailLine(tr(store, "songProperties.fileSize"), fmtBytes(props.FileSizeBytes))
			if props.SampleRateHz != nil {
				detailLine(tr(store, "songProperties.sampleRate"), fmt.Sprintf("%d Hz", *props.SampleRateHz))
			}
			if props.BitRateBps != nil {
				detailLine(tr(store, "songProperties.bitRate"), fmt.Sprintf("%d kbps", *props.BitRateBps/1000))
			}
			detailLine(tr(store, "songProperties.sha256"), props.Hash)
		})
	}, func() {
		if store.Services != nil && store.Services.Library != nil {
			ui.Button(trd(store, "library.revealSongFile")).OnClick(func() {
				store.Run(tr(store, "songInfo.title"), func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, songID) })
			})
		}
		closeDialogButton(store, trd(store, "common.cancel"))
		if editable {
			ui.PrimaryButton(trd(store, "common.save")).OnClick(func() {
				store.CloseDialog()
				saveSongInfo(store, songID, title.Peek(), artist.Peek(), language.Peek(), instrumental.Peek())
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

func lyricsEditDialog(store *appstate.Store, d *appstate.LyricsEditDialog) {
	text := ui.NewSignal(d.Text)
	if d.Text == "" && store.Services != nil && store.Services.Lyrics != nil {
		store.RunValue(tr(store, "lyrics.editLyrics"), func(ctx context.Context) (any, error) { return store.Services.Lyrics.Lyrics(ctx, d.SongID, nil) }, func(value any) {
			if doc, ok := value.(model.LyricsDocument); ok && doc.RawLRC != "" {
				text.Set(doc.RawLRC)
			}
		})
	}
	modal(store, tr(store, "lyrics.editLyrics"), 680, func() {
		ui.Text(trd(store, "lyrics.supportsFormats")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		ui.TextArea(text).Label(tr(store, "lyrics.editLyrics")).Style(style.Width(style.Fill), style.Height(260))
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Button(trd(store, "lyrics.importFile")).OnClick(func() {
				go func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: tr(store, "lyrics.importFile")})
					if err == nil && len(paths) > 0 && store.Services != nil && store.Services.Lyrics != nil {
						path := paths[0]
						store.Run(tr(store, "lyrics.importFile"), func(ctx context.Context) error { return store.Services.Lyrics.Import(ctx, d.SongID, path) })
					}
				}()
			})
			destructiveButton(trd(store, "library.delete"), func() {
				store.CloseDialog()
				if store.Services != nil && store.Services.Lyrics != nil {
					store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Delete(ctx, d.SongID) })
				}
			})
		})
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.PrimaryButton(trd(store, "common.save")).OnClick(func() {
			store.CloseDialog()
			if store.Services != nil && store.Services.Lyrics != nil {
				raw := text.Peek()
				store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Save(ctx, d.SongID, raw) })
			}
		})
	})
}

func singerPickerDialog(store *appstate.Store, d *appstate.SingerPickerDialog) {
	name := ui.NewSignal(strv(d.Singer, ""))
	assign := func(singer *string) {
		store.CloseDialog()
		if store.Services != nil && store.Services.Library != nil {
			store.Run(tr(store, "rotation.singer"), func(ctx context.Context) error {
				return store.Services.Library.AssignSingerToQueueEntry(ctx, d.QueueEntryID, singer)
			})
		}
	}
	modal(store, tr(store, "rotation.singer"), 340, func() {
		ui.TextInput(name).Label(tr(store, "rotation.singerName")).Style(style.Width(style.Fill)).Focus()
		ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(s string) string { return s }, func(singer string) {
			ui.Button(singer).OnClick(func() { assign(&singer) }).Style(style.MinHeight(24))
		})
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.PrimaryButton(trd(store, "common.save")).OnClick(func() {
			trimmed := strings.TrimSpace(name.Peek())
			if trimmed == "" {
				assign(nil)
			} else {
				assign(&trimmed)
			}
		})
	})
}

func cdgImportChoiceDialog(store *appstate.Store, d *appstate.CdgImportChoiceDialog) {
	importWith := func(options model.ImportSongsOptions) {
		store.CloseDialog()
		if store.Services == nil || store.Services.Library == nil {
			return
		}
		paths := append(append([]string(nil), d.AudioPaths...), d.CdgPaths...)
		svcTask(store, "library.importMusic", func(ctx context.Context) error {
			_, err := store.Services.Library.ImportSongs(ctx, paths, options)
			return err
		}, store.RefreshLibrary)
	}
	modal(store, tr(store, "library.importCdgChoice.title"), 440, func() {
		ui.Text(trd(store, "library.importCdgChoice.message", map[string]any{"cdgName": filepath.Base(first_nonempty(d.CdgPaths...))})).Style(style.FontSize(12), style.LineHeight(1.3))
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.Button(trd(store, "library.importCdgChoice.skip")).OnClick(func() { importWith(model.ImportSongsOptions{SkipCdgForAudioPaths: d.AudioPaths}) })
		ui.PrimaryButton(trd(store, "library.importCdgChoice.pair")).OnClick(func() {
			explicit := map[string]string{}
			cdgByBase := map[string]string{}
			base := func(path string) string {
				return strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
			}
			for _, cdg := range d.CdgPaths {
				cdgByBase[base(cdg)] = cdg
			}
			for _, audio := range d.AudioPaths {
				if cdg, ok := cdgByBase[base(audio)]; ok {
					explicit[audio] = cdg
				}
			}
			importWith(model.ImportSongsOptions{ExplicitCdgByAudioPath: explicit})
		})
	})
}

func decisionMetaText(store *appstate.Store, meta model.LibraryDecisionMeta) string {
	parts := []string{strv(meta.Title, tr(store, "common.unknownTitle")) + " — " + strv(meta.Artist, tr(store, "common.unknownArtist")), meta.Format}
	if meta.DurationMS != nil {
		parts = append(parts, fmtDurationMS(int64(*meta.DurationMS)))
	}
	if meta.FileSizeBytes > 0 {
		parts = append(parts, fmtBytes(meta.FileSizeBytes))
	}
	return strings.Join(parts, " · ")
}

func libraryDecisionDialog(store *appstate.Store, d *appstate.LibraryDecisionDialog) {
	applyRemaining := ui.NewSignal(false)
	resolve := func(overwrite bool) {
		// The catalog service currently resumes with nil after the first decision;
		// the checkbox is shown for the file-manager pattern but cannot yet be
		// forwarded by the service API.
		_ = applyRemaining.Peek()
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
	modal(store, tr(store, "library.decision.title"), 470, func() {
		ui.Text(trd(store, "library.decision.importConflict")).Style(style.FontSize(12), style.LineHeight(1.3))
		detailLine(tr(store, "library.decision.librarySong"), decisionMetaText(store, d.Conflict.Library))
		detailLine(tr(store, "library.decision.incoming"), decisionMetaText(store, d.Conflict.Incoming))
		ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Switch(applyRemaining, "").Label(tr(store, "library.decision.applyToRemaining"))
			ui.Text(trd(store, "library.decision.applyToRemaining")).Style(style.FontSize(12))
		})
	}, func() {
		ui.Button(trd(store, "library.decision.keep")).OnClick(func() { resolve(false) })
		ui.PrimaryButton(trd(store, "library.decision.replace")).OnClick(func() { resolve(true) })
	})
}

func parseStreamTrackKey(key string) (sourceID, remoteTrackID string, ok bool) {
	if !strings.HasPrefix(key, "stream:") {
		return "", "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(key, "stream:"), ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if unescaped, err := url.QueryUnescape(parts[1]); err == nil {
		parts[1] = unescaped
	}
	return parts[0], parts[1], true
}

func playableMatchDialog(store *appstate.Store, d *appstate.PlayableMatchDialog) {
	selected := ui.NewSignal(-1)
	if d.Match != nil {
		for i, candidate := range d.Match.Candidates {
			if candidate.ISRC != nil {
				selected.Set(i)
				break
			}
		}
	}
	modal(store, tr(store, "catalog.streaming.playableMatch.title"), 500, func() {
		if d.Match == nil || len(d.Match.Candidates) == 0 {
			ui.Text(trd(store, "catalog.streaming.playableMatch.empty")).Style(style.FontSize(12))
			return
		}
		ui.Text(trd(store, "catalog.streaming.playableMatch.versions")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		for i, candidate := range d.Match.Candidates {
			i, candidate := i, candidate
			row := ui.Row().Role(ui.RoleButton).Label(candidate.Title).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(6, 8), style.Radius(7)).OnClick(func() { selected.Set(i) })
			row.Style(style.Background(func() style.Color {
				if selected.Get() == i {
					return style.Palette.SurfaceHover
				}
				return style.Color{}
			}))
			row.Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0.01)).Children(func() {
					ui.Text(candidate.Title+" — "+candidate.Artist).Style(style.FontSize(12), style.MaxLines(1))
					ui.Text(candidate.SourceID).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				})
				ui.Text(func() string {
					if selected.Get() == i {
						return "✓"
					}
					return ""
				}).Style(style.Width(14), style.TextColor(style.Palette.Accent))
			})
		}
	}, func() {
		closeDialogButton(store, trd(store, "common.cancel"))
		ui.PrimaryButton(trd(store, "catalog.streaming.playableMatch.import")).Disabled(func() bool { return selected.Get() < 0 }).OnClick(func() {
			index := selected.Peek()
			if d.Match == nil || index < 0 || index >= len(d.Match.Candidates) {
				return
			}
			candidate := d.Match.Candidates[index]
			store.CloseDialog()
			if store.Services == nil || store.Services.Catalog == nil {
				return
			}
			sourceID, remoteTrackID := "library", d.SongID
			if parsedSource, parsedRemote, ok := parseStreamTrackKey(d.SongID); ok {
				sourceID, remoteTrackID = parsedSource, parsedRemote
			}
			store.Run(tr(store, "catalog.streaming.playableMatch.import"), func(ctx context.Context) error {
				if err := store.Services.Catalog.RememberPlayableMatch(ctx, sourceID, remoteTrackID, candidate.SourceID, candidate.RemoteTrackID); err != nil {
					return err
				}
				_, err := store.Services.Catalog.ImportTracks(ctx, candidate.SourceID, []string{candidate.RemoteTrackID})
				return err
			})
		})
	})
}

func integrityReportDialog(store *appstate.Store, d *appstate.IntegrityReportDialog) {
	report := d.Report
	if report == nil {
		report = store.IntegrityReport.Peek()
	}
	modal(store, tr(store, "settings.integrity.reportTitle"), 560, func() {
		if report == nil {
			ui.Text(trd(store, "settings.integrity.noIssues")).Style(style.FontSize(12))
			return
		}
		ui.Text(tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs})+" · "+tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs})).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		issueCount := len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) + len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
		if issueCount == 0 {
			ui.Text(trd(store, "settings.integrity.allClean")).Style(style.FontSize(12))
			return
		}
		issueLines := []string{}
		add := func(label string, items []model.ManagedAssetIssue) {
			for _, item := range items {
				issueLines = append(issueLines, label+" · "+item.SongHash+" · "+strv(&item.Path, tr(store, "settings.integrity.emptyPath")))
			}
		}
		add(tr(store, "settings.integrity.missingPrimary"), report.MissingPrimaryMedia)
		add(tr(store, "settings.integrity.emptyPrimary"), report.EmptyPrimaryMedia)
		add(tr(store, "settings.integrity.missingOptional"), report.MissingOptionalAssets)
		add(tr(store, "settings.integrity.emptyOptional"), report.EmptyOptionalAssets)
		for _, path := range report.OrphanedManagedFiles {
			issueLines = append(issueLines, tr(store, "settings.integrity.orphanedFiles")+" · "+path)
		}
		if len(issueLines) > 12 {
			issueLines = issueLines[:12]
		}
		ui.Text(strings.Join(issueLines, "\n")).Style(style.FontSize(11), style.LineHeight(1.3))
	}, func() {
		closeDialogButton(store, trd(store, "common.close"))
	})
}
