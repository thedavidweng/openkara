package settings

import (
	"context"
	"fmt"
	"net/url"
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
	ui.Watch(open.Get, func(v, _ bool) {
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
				switch {
				case active.Kind == uistate.DialogConfirmation && active.Confirmation != nil:
					confirmationDialog(store, active.Confirmation)
				case active.Kind == uistate.DialogInput && active.Input != nil:
					inputDialog(store, active.Input)
				case active.Kind == uistate.DialogSongEdit && active.SongEdit != nil:
					songEditDialog(store, active.SongEdit)
				case active.Kind == uistate.DialogSongProperties && active.SongProperties != nil:
					songPropertiesDialog(store, active.SongProperties)
				case active.Kind == uistate.DialogLyricsEdit && active.LyricsEdit != nil:
					lyricsEditDialog(store, active.LyricsEdit)
				case active.Kind == uistate.DialogCdgImportChoice && active.CdgImportChoice != nil:
					cdgImportChoiceDialog(store, active.CdgImportChoice)
				case active.Kind == uistate.DialogLibraryDecision && active.LibraryDecision != nil:
					libraryDecisionDialog(store, active.LibraryDecision)
				case active.Kind == uistate.DialogPlayableMatch && active.PlayableMatch != nil:
					playableMatchDialog(store, active.PlayableMatch)
				case active.Kind == uistate.DialogSingerPicker && active.SingerPicker != nil:
					singerPickerDialog(store, active.SingerPicker)
				case active.Kind == uistate.DialogIntegrityReport && active.IntegrityReport != nil:
					integrityReportDialog(store, active.IntegrityReport)
				case active.Kind == uistate.DialogSourceAction && active.SourceAction != nil:
					sourceActionDialog(store, active.SourceAction)
				case active.Kind == uistate.DialogSourceMarket && active.SourceMarket != nil:
					sourceMarketDialog(store, active.SourceMarket)
				case active.Kind == uistate.DialogRemoteWizard && active.RemoteWizard != nil:
					remoteWizardDialog(store, active.RemoteWizard)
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

func confirmationDialog(store *uistate.AppStore, d *uistate.ConfirmationDialog) {
	t := newTh(themeOf(store))
	dlgS(store, d.Title, 312, settingsRadius, 0.6, 19.5, cond(d.Message != "", tx(d.Message, fs13, t.dim, style.LineHeight(1.38))),
		footCancelConfirm(store, t, strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
			store.CloseDialog()
			if d.OnConfirm != nil {
				d.OnConfirm()
			}
		}))
}

func inputDialog(store *uistate.AppStore, d *uistate.InputDialog) {
	t := newTh(themeOf(store))
	value := ui.NewSignal(d.Value)
	submit := func() { submitInputDialog(store, d, value.Peek()) }
	dlgS(store, d.Title, 364, 9.75, 0.6, 16.25, all(cond(d.Message != "", tx(d.Message, fs13, t.dim, style.LineHeight(1.38))), func() {
		field := uikit.CompactTextField(t.Theme, value, d.Placeholder)
		field.Style(fill)
		field.OnSubmit(submit)
	}), footCancelConfirm(store, t, strv(&d.SubmitLabel, tr(store, "common.save")), false, submit))
}

func submitInputDialog(store *uistate.AppStore, d *uistate.InputDialog, value string) {
	store.CloseDialog()
	if d.OnSubmit != nil {
		d.OnSubmit(value)
	}
}

func songEditDialog(store *uistate.AppStore, d *uistate.SongEditDialog) {
	t := newTh(themeOf(store))
	title := ui.NewSignal(strv(d.Song.Title, ""))
	artist := ui.NewSignal(strv(d.Song.Artist, ""))
	language := ui.NewSignal(strv(d.Song.Language, ""))
	instrumental := ui.NewSignal(d.Song.Instrumental)
	dlgS(store, tr(store, "songEdit.title"), 312, settingsRadius, 0.5, 16.25, all(
		field(store, t, "songEdit.titleLabel", title, tr(store, "songEdit.titlePlaceholder")),
		field(store, t, "songEdit.artistLabel", artist, tr(store, "songEdit.artistPlaceholder")), field(store, t, "settings.language.label", language, ""),
		cond(strv(d.Song.Album, "") != "", func() { kvRow(t.Theme, "Album", strv(d.Song.Album, "")) }),
		switchRow(store, t, instrumental, "songProperties.instrumental")), footCancelConfirm(store, t, tr(store, "common.save"), false, func() {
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
	t := newTh(theme)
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
	kv := func(label, value string) kd {
		return func() { kvRow(theme, label, value) }
	}
	dlgS(store, tr(store, "songProperties.title"), 312, settingsRadius, 0.5, 16.25, all(func() {
		if song == nil {
			return
		}
		kv(tr(store, "songEdit.titleLabel"), strv(song.Title, tr(store, "common.unknownTitle")))()
		kv(tr(store, "songEdit.artistLabel"), strv(song.Artist, tr(store, "common.unknownArtist")))()
		if song.FilePath != nil {
			kv("Path", *song.FilePath)()
		}
		graphics := tr(store, "songProperties.notApplicable")
		if song.IsMediaGZip() {
			graphics = tr(store, "songProperties.mediaGZip")
		} else if song.IsMediaG() {
			graphics = tr(store, "songProperties.mediaGPaired")
		}
		kv(tr(store, "songProperties.graphics"), graphics)()
	}, condOr(func() bool { return props.Get() != nil }, func() {
		p := props.Peek()
		kv(tr(store, "songProperties.format"), p.Format)()
		kv(tr(store, "songProperties.duration"), fmtDurationMS(p.DurationMS))()
		if p.SampleRateHz != nil {
			kv(tr(store, "songProperties.sampleRate"), fmt.Sprintf("%d Hz", *p.SampleRateHz))()
		}
		if p.Channels != nil {
			channels := tr(store, "songProperties.channelsOther", map[string]any{"count": int(*p.Channels)})
			if *p.Channels == 1 {
				channels = tr(store, "songProperties.channelsMono")
			} else if *p.Channels == 2 {
				channels = tr(store, "songProperties.channelsStereo")
			}
			kv(tr(store, "songProperties.channels"), channels)()
		}
		if p.BitRateBps != nil {
			kv(tr(store, "songProperties.bitRate"), fmt.Sprintf("%d kbps", *p.BitRateBps/1000))()
		}
		kv(tr(store, "songProperties.fileSize"), fmtBytes(p.FileSizeBytes))()
		kv(tr(store, "songProperties.sha256"), p.Hash)()
	}, hr(ctr, style.Gap(theme.Spacing.SM))(func() { uikit.Spinner(theme) }, tt(store, "common.loading", fs12, t.dim))), tx(func() string {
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
	}, style.FontSize(theme.Type.Small), t.mut)), all(func() {
		uikit.CompactButtonEx(theme, trd(store, "library.revealSongFile"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() {
				if store.Services != nil && store.Services.Library != nil {
					store.Run(tr(store, "songProperties.title"), func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, d.SongID) })
				}
			}})
	}, func() { dlgCloseBtn(store, theme, trd(store, "common.close")) }))
}

func lyricsEditDialog(store *uistate.AppStore, d *uistate.LyricsEditDialog) {
	theme := themeOf(store)
	t := newTh(theme)
	text := ui.NewSignal(d.Text)
	if d.Text == "" && store.Services != nil && store.Services.Lyrics != nil {
		store.RunValue(tr(store, "lyrics.editLyrics"), func(ctx context.Context) (any, error) { return store.Services.Lyrics.Lyrics(ctx, d.SongID, nil) }, func(v any) {
			if doc, ok := v.(model.LyricsDocument); ok && doc.RawLRC != "" {
				text.Set(doc.RawLRC)
			}
		})
	}
	dlgS(store, tr(store, "lyrics.editLyrics"), 832, 9.75, 0.3, 19.5, all(tt(store, "lyrics.supportsFormats", fs12, t.dim), func() {
		area := ui.TextArea(text).Style(fill, style.Height(240), style.Background(theme.SurfaceRaised),
			style.TextColor(theme.Text), style.Radius(theme.Radius.MD), style.Padding(theme.Spacing.SM), style.FontSize(theme.Type.Small))
		area.Label(tr(store, "lyrics.pastePlaceholder"))
	}, hr(style.Gap(theme.Spacing.SM))(gsbtnK(t, "Import .lrc file", uikit.IconFolder, func() {
		go func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "Import .lrc file"})
			if err != nil || len(paths) == 0 || store.Services == nil || store.Services.Lyrics == nil {
				return
			}
			path := paths[0]
			store.Run("Import .lrc file", func(ctx context.Context) error { return store.Services.Lyrics.Import(ctx, d.SongID, path) })
		}()
	}), gsbtnK(t, trd(store, "library.delete"), uikit.IconTrash, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.Lyrics == nil {
			return
		}
		store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Delete(ctx, d.SongID) })
	}))), footCancelConfirm(store, t, tr(store, "common.save"), false, func() {
		store.CloseDialog()
		if store.Services == nil || store.Services.Lyrics == nil {
			return
		}
		raw := text.Peek()
		store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Save(ctx, d.SongID, raw) })
	}))
}

func cdgImportChoiceDialog(store *uistate.AppStore, d *uistate.CdgImportChoiceDialog) {
	theme := themeOf(store)
	t := newTh(theme)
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
	dlgS(store, tr(store, "library.importCdgChoice.title"), 416, 9.75, 0.6, 19.5,
		tx(fmt.Sprintf("%d audio · %d CD+G", len(d.AudioPaths), len(d.CdgPaths)), style.FontSize(theme.Type.Body), t.txt),
		all(func() { dlgCloseBtn(store, theme, trd(store, "common.cancel")) },
			actK(store, t, "library.importCdgChoice.skip", settingsButtonSecondary, func() {
				importWith(model.ImportSongsOptions{SkipCdgForAudioPaths: d.AudioPaths})
			}),
			act(t, func() string { return "Pair matching files" }, settingsButtonPrimary, func() {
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
			})))
}

func decisionMetaText(store *uistate.AppStore, meta model.LibraryDecisionMeta) string {
	parts := []string{
		strv(meta.Title, tr(store, "common.unknownTitle")) + " — " + strv(meta.Artist, tr(store, "common.unknownArtist")), meta.Format}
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
	t := newTh(theme)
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
	metaBox := func(labelKey string, meta model.LibraryDecisionMeta) kd {
		return vc(style.Gap(4), style.Padding(theme.Spacing.MD), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD))(
			tt(store, labelKey, fs12, t.dim), tx(decisionMetaText(store, meta), style.FontSize(theme.Type.Body), t.txt))
	}
	dlgS(store, tr(store, "library.decision.title"), 416, 9.75, 0.6, 19.5, all(
		tt(store, "library.decision.importConflict", style.FontSize(theme.Type.Body), t.txt), metaBox("library.decision.librarySong", d.Conflict.Library),
		metaBox("library.decision.incoming", d.Conflict.Incoming)), all(
		actK(store, t, "library.decision.keep", settingsButtonSecondary, func() { resolve(false) }),
		actK(store, t, "library.decision.replace", settingsButtonDangerOutline, func() { resolve(true) })))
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

func playableMatchDialog(store *uistate.AppStore, d *uistate.PlayableMatchDialog) {
	theme := themeOf(store)
	t := newTh(theme)
	selected := ui.NewSignal(-1)
	dlgS(store, tr(store, "catalog.streaming.playableMatch.title"), 416, 9.75, 0.6, 19.5, func() {
		if d.Match == nil || len(d.Match.Candidates) == 0 {
			ui.Text(trd(store, "catalog.streaming.playableMatch.empty")).Style(style.FontSize(theme.Type.Body), t.txt)
			return
		}
		ui.Text(trd(store, "catalog.streaming.playableMatch.versions")).Style(fs12, t.dim)
		for index, candidate := range d.Match.Candidates {
			index := index
			row := ui.Row().Style(ctr, style.Gap(theme.Spacing.SM), style.Padding(theme.Spacing.SM), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceRaised))
			row.Children(all(vc(grow1)(tx(func() string {
				label := candidate.Title + " — " + candidate.Artist
				if candidate.ISRC != nil {
					label += " · " + tr(store, "catalog.streaming.playableMatch.sameIsrc")
				}
				return label
			}(), style.FontSize(theme.Type.Body), t.txt), tx(candidate.SourceID, fs12, t.dim)), tx(func() string {
				if selected.Get() == index {
					return "●"
				}
				return "○"
			}, t.acc)))
			row.OnClick(func() { selected.Set(index) })
		}
	}, all(func() { dlgCloseBtn(store, theme, trd(store, "common.cancel")) }, func() {
		uikit.CompactButtonEx(theme, trd(store, "catalog.streaming.playableMatch.import"), uikit.ButtonOptions{
			Disabled: func() bool { return selected.Get() < 0 }, OnClick: func() {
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
				store.RememberPlayableMatch(sourceID, remoteTrackID, candidate.SourceID, candidate.RemoteTrackID)
				store.Run(tr(store, "catalog.streaming.playableMatch.import"), func(ctx context.Context) error {
					_, err := store.Services.Catalog.ImportTracks(ctx, candidate.SourceID, []string{candidate.RemoteTrackID})
					return err
				})
			}})
	}))
}

func singerPickerDialog(store *uistate.AppStore, d *uistate.SingerPickerDialog) {
	theme := themeOf(store)
	t := newTh(theme)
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
	dlgS(store, tr(store, "rotation.singer"), 260, settingsRadius, 0.6, 13, all(
		func() { uikit.CompactTextField(theme, name, tr(store, "rotation.singerName")).Style(fill) },
		cond(func() bool { return len(store.Rotation.Get().SingerNames) > 0 }, all(tt(store, "rotation.singer", fs12, t.dim), func() {
			flow := ui.Row().Style(style.Gap(theme.Spacing.XS), wrap)
			flow.Children(func() {
				ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(s string) string { return s }, func(singer string) {
					uikit.CompactButtonEx(theme, singer, uikit.ButtonOptions{
						Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() { assign(&singer) }})
				})
			})
		})),
	), all(func() { dlgCloseBtn(store, theme, trd(store, "common.cancel")) }, func() {
		uikit.CompactButtonEx(theme, trd(store, "common.close"), uikit.ButtonOptions{
			Variant: uikit.ButtonSecondary, OnClick: func() { assign(nil) }})
	}, actK(store, t, "common.save", settingsButtonPrimary, func() {
		trimmed := strings.TrimSpace(name.Peek())
		if trimmed == "" {
			assign(nil)
			return
		}
		assign(&trimmed)
	})))
}

func integrityReportDialog(store *uistate.AppStore, d *uistate.IntegrityReportDialog) {
	theme := themeOf(store)
	report := d.Report
	if report == nil {
		report = store.IntegrityReport.Peek()
	}
	issueSection := func(labelKey string, items []model.ManagedAssetIssue) kd {
		return cond(len(items) > 0, all(
			tx(fmt.Sprintf("%s (%d)", tr(store, labelKey), len(items)), style.FontSize(theme.Type.Small), semibold, style.TextColor(theme.Text)), func() {
				shown := items
				if len(shown) > 5 {
					shown = shown[:5]
				}
				for _, item := range shown {
					ui.Text(item.SongHash+" · "+item.AssetType+" · "+strv(&item.Path, tr(store, "settings.integrity.emptyPath"))).Style(
						style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
				}
			}))
	}
	dlgS(store, tr(store, "settings.integrity.reportTitle"), 546, settingsRadius, 0.5, 16.25, func() {
		if report == nil {
			ui.Text(trd(store, "settings.integrity.noIssues")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
			return
		}
		mutedText(theme, tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs})+" · "+
			tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs}))
		if integrityIssueCount(report) == 0 {
			hr(ctr, style.Gap(theme.Spacing.SM))(ico(uikit.IconCheck, 18, style.TextColor(theme.Success)),
				tt(store, "settings.integrity.allClean", style.FontSize(theme.Type.Body), style.TextColor(theme.Text)))()
			return
		}
		issueSection("settings.integrity.missingPrimary", report.MissingPrimaryMedia)()
		issueSection("settings.integrity.emptyPrimary", report.EmptyPrimaryMedia)()
		issueSection("settings.integrity.missingOptional", report.MissingOptionalAssets)()
		issueSection("settings.integrity.emptyOptional", report.EmptyOptionalAssets)()
		cond(len(report.OrphanedManagedFiles) > 0, all(
			tx(fmt.Sprintf("%s (%d)", tr(store, "settings.integrity.orphanedFiles"), len(report.OrphanedManagedFiles)),
				style.FontSize(theme.Type.Small), semibold, style.TextColor(theme.Text)), func() {
				shown := report.OrphanedManagedFiles
				if len(shown) > 5 {
					shown = shown[:5]
				}
				for _, path := range shown {
					ui.Text(path).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
				}
			}))()
	}, all(func() { dlgCloseBtn(store, theme, trd(store, "common.close")) },
		cond(report != nil && len(report.MissingPrimaryMedia)+len(report.EmptyPrimaryMedia) > 0, func() {
			count := len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia)
			uikit.CompactButtonEx(theme, trd(store, "settings.integrity.removeSelected"), uikit.ButtonOptions{
				Variant: uikit.ButtonDanger, OnClick: func() {
					store.CloseDialog()
					confirm(store, tr(store, "settings.integrity.confirmCleanupTitle"),
						tr(store, "settings.integrity.confirmCleanupMessage", map[string]any{"count": count}),
						tr(store, "settings.integrity.confirmCleanupButton"), true, func() {
							if store.Services == nil || store.Services.Library == nil {
								return
							}
							svcTask(store, "settings.integrity.removeSelected", func(ctx context.Context) error {
								_, err := store.Services.Library.RemoveMissingLibraryEntries(ctx)
								return err
							}, store.RefreshLibrary)
						})
				}})
		})))
}

func integrityIssueCount(report *model.IntegrityReport) int {
	return len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) +
		len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
}

func sourceActionDialog(store *uistate.AppStore, d *uistate.SourceActionDialog) {
	t := newTh(themeOf(store))
	dlgS(store, d.Title, 312, settingsRadius, 0.6, 19.5, cond(d.Message != "", tx(d.Message, style.FontSize(t.Type.Body), t.txt)),
		footCancelConfirm(store, t, strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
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
	t := newTh(theme)
	entry := d.Entry
	if entry == nil {
		return
	}
	dlgS(store, tr(store, "settings.streaming.market.installTitle", map[string]any{"name": entry.Name}), 416, 9.75, 0.5, 16.25, all(
		tt(store, "settings.streaming.market.installBody", style.FontSize(theme.Type.Body), t.txt), kvList(t)(
			kv{tr(store, "settings.streaming.market.packageId"), func() string { return entry.PackageID }},
			kv{tr(store, "settings.streaming.market.registry"), func() string { return entry.RegistryID }},
			kv{tr(store, "settings.streaming.license"), func() string { return entry.License }}), func() {
			if len(entry.Versions) == 0 {
				return
			}
			version := entry.Versions[0]
			kvRow(theme, tr(store, "settings.streaming.market.version"), version.Version+" · "+fmtBytes(version.Size))
			origins := append(append([]string(nil), version.ResourceOrigins...), version.MediaOrigins...)
			if len(origins) == 0 {
				mutedText(theme, trd(store, "settings.streaming.market.noOrigins"))
			} else {
				kvRow(theme, tr(store, "settings.streaming.market.origins"), strings.Join(origins, "\n"))
			}
			if len(version.Capabilities) > 0 {
				kvRow(theme, tr(store, "settings.streaming.market.capabilities"), strings.Join(version.Capabilities, ", "))
			}
		},
		cond(entry.Description != "", tx(entry.Description, style.FontSize(theme.Type.Body), t.txt)),
	), footCancelConfirm(store, t, tr(store, "settings.streaming.market.installConfirm"), false, func() {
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
		svcTask(store, "settings.streaming.market.install", func(ctx context.Context) error {
			return store.Services.SourceHost.InstallSource(ctx, entry.RegistryID, entry.PackageID, version, nil)
		}, store.RefreshStreaming)
	}))
}

func registryConfirmDialog(store *uistate.AppStore, url string) {
	theme := themeOf(store)
	t := newTh(theme)
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, _ bool) {
		if !v {
			store.PendingRegistryURL.Set("")
		}
	})
	uikit.CompactModalShell(theme, open, tr(store, "settings.streaming.registries.addTitle"), all(
		tx(fmt.Sprintf(tr(store, "settings.streaming.registries.addBody"), url), style.FontSize(theme.Type.Body), t.txt),
		func() { kvRow(theme, tr(store, "settings.streaming.registries.urlLabel"), url) }), all(
		actK(store, t, "common.cancel", settingsButtonSecondary, func() { store.PendingRegistryURL.Set("") }),
		actK(store, t, "settings.streaming.registries.addConfirm", settingsButtonPrimary, func() {
			url := store.PendingRegistryURL.Peek()
			store.PendingRegistryURL.Set("")
			if store.Services == nil || store.Services.SourceHost == nil || url == "" {
				return
			}
			store.Run(tr(store, "settings.streaming.registries.add"), func(ctx context.Context) error {
				_, err := store.Services.SourceHost.AddRegistry(ctx, url)
				return err
			})
		})))
}

// ---------- Remote library wizard ----------

func remoteWizardDialog(store *uistate.AppStore, d *uistate.RemoteWizardDialog) {
	theme := themeOf(store)
	t := newTh(theme)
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
			Type: model.RemoteProvider(provider.Peek()), ServerURL: strings.TrimSpace(serverURL.Peek())}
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
		if cfg.Type == model.RemoteProviderWebDAV && cfg.ServerURL == "" {
			status.Set(tr(store, "settings.library.webdavEnterServerUrl"))
			return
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

	dlgS(store, tr(store, "settings.library.addRemoteLibrary"), 468, 9.75, 0.6, 16.25, all(cond(func() bool { return provider.Get() == "" }, func() {
		providers := []struct {
			p    model.RemoteProvider
			name string
		}{
			{model.RemoteProviderGoogleDrive, tr(store, "setup.remoteProvider.googleDrive.title")},
			{model.RemoteProviderDropbox, tr(store, "setup.remoteProvider.dropbox.title")},
			{model.RemoteProviderWebDAV, tr(store, "setup.remoteProvider.webdav.title")}}
		for _, item := range providers {
			item := item
			btn := uikit.CompactButtonEx(theme, item.name, uikit.ButtonOptions{
				Variant: uikit.ButtonSecondary, Icon: uikit.IconCloud, OnClick: func() { provider.Set(string(item.p)) }})
			btn.Style(fill, style.Justify(style.Start))
		}
	}), cond(func() bool { return provider.Get() != "" }, all(condOr(func() bool { return provider.Get() == string(model.RemoteProviderWebDAV) }, all(
		field(store, t, "settings.library.webdavServerUrl", serverURL, "https://"),
		field(store, t, "settings.library.webdavUsername", username, ""), field(store, t, "settings.library.webdavPassword", password, ""),
		field(store, t, "settings.library.webdavLibraryPath", displayName, tr(store, "settings.library.remoteLibraryDisplayName"))), all(
		field(store, t, "settings.library.displayName", displayName, tr(store, "settings.library.remoteLibraryDisplayName")), tx(func() string {
			if provider.Get() == string(model.RemoteProviderGoogleDrive) {
				return tr(store, "settings.library.googleDriveBundledDescription")
			}
			return tr(store, "settings.library.dropboxBundledDescription")
		}, style.FontSize(theme.Type.Small), t.mut))), hr(style.Gap(theme.Spacing.SM), ctr)(func() {
		connectLabels := map[string]string{
			string(model.RemoteProviderGoogleDrive): tr(store, "settings.library.connectGoogleDrive"),
			string(model.RemoteProviderDropbox):     tr(store, "settings.library.connectDropbox"),
			string(model.RemoteProviderWebDAV):      tr(store, "settings.library.connectWebdavLibrary")}
		uikit.CompactButtonEx(theme, connectLabels[provider.Get()], uikit.ButtonOptions{
			Icon: uikit.IconCloud, Disabled: func() bool { return busy.Get() }, Loading: busy, OnClick: connect})
	}, func() {
		uikit.CompactButtonEx(theme, trd(store, "setup.back"), uikit.ButtonOptions{
			Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { provider.Set("") }})
	}),
		tx(status.Get, style.FontSize(theme.Type.Small), t.mut), each(candidates, func(c model.RemoteLibraryCandidate) string { return string(c.Provider) + "/" + c.RemoteRootLocator }, func(candidate model.RemoteLibraryCandidate) kd {
			return hr(ctr, style.Gap(theme.Spacing.SM), style.Padding(theme.Spacing.SM), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD))(
				vc(grow1)(tx(candidate.DisplayName, style.FontSize(theme.Type.Body), t.txt), tx(candidate.RemotePathDisplay, fs12, t.dim)),
				actK(store, t, "settings.library.openRemoteLibrary", settingsButtonSecondary, func() { addCandidate(candidate) }))
		}), cond(func() bool { return len(candidates.Get()) > 0 || !busy.Get() },
			gsbtnK(t, trd(store, "settings.library.createRemoteLibraryAndStartMirror"), uikit.IconPlus, func() {
				name := strings.TrimSpace(displayName.Peek())
				if name == "" {
					name = tr(store, "settings.library.remoteLibraryDisplayName")
				}
				addCandidate(model.RemoteLibraryCandidate{
					Provider: model.RemoteProvider(provider.Get()), DisplayName: name})
			}))))), func() { dlgCloseBtn(store, theme, trd(store, "common.cancel")) })
}

// ---------- Banner host ----------

// BannerHost renders at most one top notification banner, by priority:
// explicit store banners, model bootstrap, runtime state, app updates,
// then streaming sign-in failures.
func BannerHost(store *uistate.AppStore) ui.Element {
	theme := themeOf(store)
	root := ui.Column().Style(fill)
	root.Children(func() {
		ui.Dynamic(func() {
			store.Banner.Get()
			store.ModelBootstrap.Get()
			store.RuntimeStatus.Get()
			store.UpdateAvailable.Get()
			store.StreamingSources.Get()
			ui.Untrack(func() any {
				show := func(opt uikit.BannerOptions) bool {
					uikit.CompactBanner(theme, opt)
					return true
				}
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
					show(uikit.BannerOptions{
						Kind: kind, Title: banner.Title, Message: banner.Message, ActionLabel: banner.ActionLabel, OnAction: banner.OnAction,
						Progress: banner.Progress, Indeterminate: banner.Indeterminate})
					return nil
				}

				bootstrap := store.ModelBootstrap.Peek()
				switch bootstrap.State {
				case model.ModelBootstrapDownloading:
					show(uikit.BannerOptions{Kind: uikit.BannerProgress, Title: tr(store, "bootstrap.downloadingModel"),
						Progress: byteProgress(bootstrap.DownloadedBytes, bootstrap.TotalBytes)})
					return nil
				case model.ModelBootstrapOutdated:
					show(uikit.BannerOptions{
						Kind: uikit.BannerWarning, Title: tr(store, "bootstrap.outdatedModel"), Message: tr(store, "bootstrap.outdatedModelHint"),
						ActionLabel: tr(store, "bootstrap.openSettingsToUpgrade"), OnAction: func() {
							store.SettingsTab.Set(uistate.SettingsTabSeparation)
							store.SettingsOpen.Set(true)
						}})
					return nil
				case model.ModelBootstrapFailed:
					message := tr(store, "bootstrap.unknownError")
					if bootstrap.Error != nil {
						message = bootstrap.Error.Message
					}
					show(uikit.BannerOptions{
						Kind: uikit.BannerError, Title: tr(store, "bootstrap.downloadFailed", map[string]any{"error": message}),
						Message: tr(store, "bootstrap.downloadFailedHint")})
					return nil
				}

				runtimeStatus := store.RuntimeStatus.Peek()
				switch runtimeStatus.State {
				case model.RuntimeCandidateReadyRestartRequired:
					show(uikit.BannerOptions{Kind: uikit.BannerInfo, Title: tr(store, "settings.runtime.banner.updateReady")})
					return nil
				case model.RuntimeActivationFailedPreviousRestored:
					show(uikit.BannerOptions{Kind: uikit.BannerWarning, Title: tr(store, "settings.runtime.banner.activationFailed")})
					return nil
				case model.RuntimeDownloading, model.RuntimeDownloadingCandidate:
					show(uikit.BannerOptions{Kind: uikit.BannerProgress, Title: tr(store, "settings.runtime.banner.downloadingRuntime"),
						Progress: byteProgress(runtimeStatus.DownloadedBytes, runtimeStatus.TotalBytes)})
					return nil
				case model.RuntimeFailed, model.RuntimeCorrupt:
					message := ""
					if runtimeStatus.Error != nil {
						message = runtimeStatus.Error.Message
					}
					show(uikit.BannerOptions{
						Kind: uikit.BannerError, Title: tr(store, "settings.runtime.banner.downloadFailed", map[string]any{"error": message}),
						Message: tr(store, "settings.runtime.banner.downloadFailedHint"), ActionLabel: tr(store, "settings.runtime.banner.retryDownload"),
						OnAction: func() {
							if store.Services != nil && store.Services.Separator != nil {
								store.Run(tr(store, "settings.runtime.banner.retryDownload"), func(ctx context.Context) error { return store.Services.Separator.PrepareRuntime(ctx) })
							}
						}})
					return nil
				}

				if update := store.UpdateAvailable.Peek(); update != nil {
					show(uikit.BannerOptions{
						Kind: uikit.BannerInfo, Title: tr(store, "updater.available", map[string]any{"version": update.Version}),
						ActionLabel: tr(store, "updater.update"), OnAction: func() { checkForAppUpdates() }})
					return nil
				}

				for _, source := range store.StreamingSources.Peek() {
					if source.LastError != nil && strings.Contains(strings.ToLower(source.LastError.Code), "auth") {
						show(uikit.BannerOptions{
							Kind: uikit.BannerError, Title: tr(store, "catalog.streaming.signInFailed", map[string]any{"message": source.LastError.Message}),
							Message: source.Name})
						return nil
					}
				}
				return nil
			})
		})
	})
	return root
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
