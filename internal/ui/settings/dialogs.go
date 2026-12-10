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
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// DialogHost renders the active store dialog, plus the deep-link registry confirmation.
func DialogHost(store *appstate.Store) ui.Element {
	root := ui.Column()
	root.Children(func() {
		ui.Dynamic(func() {
			active := store.ActiveDialog.Get()
			ui.Untrack(func() any {
				switch {
				case active.Kind == appstate.DialogConfirmation && active.Confirmation != nil:
					confirmationDialog(store, active.Confirmation)
				case active.Kind == appstate.DialogInput && active.Input != nil:
					inputDialog(store, active.Input)
				case active.Kind == appstate.DialogSongEdit && active.SongEdit != nil:
					songEditDialog(store, active.SongEdit)
				case active.Kind == appstate.DialogSongProperties && active.SongProperties != nil:
					songPropertiesDialog(store, active.SongProperties)
				case active.Kind == appstate.DialogLyricsEdit && active.LyricsEdit != nil:
					lyricsEditDialog(store, active.LyricsEdit)
				case active.Kind == appstate.DialogCdgImportChoice && active.CdgImportChoice != nil:
					cdgImportChoiceDialog(store, active.CdgImportChoice)
				case active.Kind == appstate.DialogLibraryDecision && active.LibraryDecision != nil:
					libraryDecisionDialog(store, active.LibraryDecision)
				case active.Kind == appstate.DialogPlayableMatch && active.PlayableMatch != nil:
					playableMatchDialog(store, active.PlayableMatch)
				case active.Kind == appstate.DialogSingerPicker && active.SingerPicker != nil:
					singerPickerDialog(store, active.SingerPicker)
				case active.Kind == appstate.DialogIntegrityReport && active.IntegrityReport != nil:
					integrityReportDialog(store, active.IntegrityReport)
				case active.Kind == appstate.DialogSourceAction && active.SourceAction != nil:
					sourceActionDialog(store, active.SourceAction)
				case active.Kind == appstate.DialogSourceMarket && active.SourceMarket != nil:
					sourceMarketDialog(store, active.SourceMarket)
				case active.Kind == appstate.DialogRemoteWizard && active.RemoteWizard != nil:
					remoteWizardDialog(store, active.RemoteWizard)
				case active.Kind == appstate.DialogICloudChoice:
					icloudChoiceDialog(store)
				}
				return nil
			})
		})
		ui.Show(func() bool {
			return store.ActiveDialog.Get().Kind == appstate.DialogNone && store.PendingRegistryURL.Get() != ""
		}, func() {
			registryConfirmDialog(store, store.PendingRegistryURL.Peek())
		})
	})
	return root
}

func icloudChoiceDialog(store *appstate.Store) {
	theme := themeOf(store)
	modal(store, tr(store, "settings.library.icloudDrive"), 390, func() {
		ui.Text(trd(store, "settings.library.icloudChoiceMessage")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim), style.LineHeight(1.35))
	}, func() {
		closeDialogButton(store, theme, trd(store, "common.cancel"))
		uikit.Button(theme, trd(store, "settings.library.icloudMoveActive"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() {
			store.CloseDialog()
			setICloudDriveEnabled(store, true, true)
		}})
		uikit.Button(theme, trd(store, "settings.library.icloudCreate"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
			store.CloseDialog()
			setICloudDriveEnabled(store, true, false)
		}})
	})
}

func confirmationDialog(store *appstate.Store, d *appstate.ConfirmationDialog) {
	modal(store, d.Title, 340, func() {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(themeOf(store).Type.Body), style.TextColor(themeOf(store).TextDim), style.LineHeight(1.35))
		}
	}, func() {
		cancelConfirmButtons(store, themeOf(store), strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
			store.CloseDialog()
			if d.OnConfirm != nil {
				d.OnConfirm()
			}
		})
	})
}

func inputDialog(store *appstate.Store, d *appstate.InputDialog) {
	theme := themeOf(store)
	value := ui.NewSignal(d.Value)
	submit := func() {
		store.CloseDialog()
		if d.OnSubmit != nil {
			d.OnSubmit(value.Peek())
		}
	}
	modal(store, d.Title, 380, func() {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextDim), style.LineHeight(1.35))
		}
		field := uikit.TextField(theme, value, d.Placeholder)
		field.Style(style.Width(style.Fill))
		field.OnSubmit(submit)
	}, func() {
		cancelConfirmButtons(store, theme, strv(&d.SubmitLabel, tr(store, "common.save")), false, submit)
	})
}

func songEditDialog(store *appstate.Store, d *appstate.SongEditDialog) {
	theme := themeOf(store)
	title := ui.NewSignal(strv(d.Song.Title, ""))
	artist := ui.NewSignal(strv(d.Song.Artist, ""))
	language := ui.NewSignal(strv(d.Song.Language, ""))
	instrumental := ui.NewSignal(d.Song.Instrumental)
	modal(store, tr(store, "songEdit.title"), 380, func() {
		labeledField(store, theme, "songEdit.titleLabel", title, tr(store, "songEdit.titlePlaceholder"))
		labeledField(store, theme, "songEdit.artistLabel", artist, tr(store, "songEdit.artistPlaceholder"))
		labeledField(store, theme, "settings.language.label", language, "")
		if album := strv(d.Song.Album, ""); album != "" {
			detailRow(theme, "Album", album)
		}
		uikit.Row(theme.Spacing.SM,
			func() { ui.Switch(instrumental, "").Label(tr(store, "songProperties.instrumental")) },
			func() {
				ui.Text(trd(store, "songProperties.instrumental")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
			},
		).Style(style.Align(style.Center))
	}, func() {
		cancelConfirmButtons(store, theme, tr(store, "common.save"), false, func() {
			store.CloseDialog()
			if store.Services == nil || store.Services.Library == nil {
				return
			}
			songID := d.Song.Hash
			titleValue := strings.TrimSpace(title.Peek())
			artistValue := strings.TrimSpace(artist.Peek())
			languageValue := strings.TrimSpace(language.Peek())
			instrumentalValue := instrumental.Peek()
			store.Run(tr(store, "songEdit.title"), func(ctx context.Context) error {
				library := store.Services.Library
				if err := library.UpdateSongMetadata(ctx, songID, &titleValue, &artistValue); err != nil {
					return err
				}
				if err := library.SetSongInstrumental(ctx, songID, instrumentalValue); err != nil {
					return err
				}
				var languagePtr *string
				if languageValue != "" {
					languagePtr = &languageValue
				}
				if err := library.SetSongLanguage(ctx, songID, languagePtr); err != nil {
					return err
				}
				store.RefreshLibrary()
				return nil
			})
		})
	})
}

func songPropertiesDialog(store *appstate.Store, d *appstate.SongPropertiesDialog) {
	theme := themeOf(store)
	properties := ui.NewSignalFunc[*model.SongProperties](nil, nil)
	if store.Services != nil && store.Services.Library != nil {
		store.RunValue(tr(store, "songProperties.title"), func(ctx context.Context) (any, error) {
			props, err := store.Services.Library.SongProperties(ctx, d.SongID)
			return &props, err
		}, func(value any) {
			if props, ok := value.(*model.SongProperties); ok {
				properties.Set(props)
			}
		})
	}
	var song *model.Song
	for _, candidate := range store.Songs.Peek() {
		if candidate.Hash == d.SongID {
			song = &candidate
		}
	}
	modal(store, tr(store, "songProperties.title"), 430, func() {
		ui.Text(func() string {
			store.Locale.Get()
			lines := []string{}
			if song != nil {
				lines = append(lines,
					tr(store, "songEdit.titleLabel")+": "+strv(song.Title, tr(store, "common.unknownTitle")),
					tr(store, "songEdit.artistLabel")+": "+strv(song.Artist, tr(store, "common.unknownArtist")),
				)
				if song.FilePath != nil {
					lines = append(lines, "Path: "+*song.FilePath)
				}
				graphics := tr(store, "songProperties.notApplicable")
				if song.IsMediaGZip() {
					graphics = tr(store, "songProperties.mediaGZip")
				} else if song.IsMediaG() {
					graphics = tr(store, "songProperties.mediaGPaired")
				}
				lines = append(lines, tr(store, "songProperties.graphics")+": "+graphics)
			}
			if props := properties.Get(); props != nil {
				lines = append(lines,
					tr(store, "songProperties.format")+": "+props.Format,
					tr(store, "songProperties.duration")+": "+fmtDurationMS(props.DurationMS),
				)
				if props.SampleRateHz != nil {
					lines = append(lines, fmt.Sprintf("%s: %d Hz", tr(store, "songProperties.sampleRate"), *props.SampleRateHz))
				}
				if props.Channels != nil {
					channels := tr(store, "songProperties.channelsOther", map[string]any{"count": int(*props.Channels)})
					if *props.Channels == 1 {
						channels = tr(store, "songProperties.channelsMono")
					} else if *props.Channels == 2 {
						channels = tr(store, "songProperties.channelsStereo")
					}
					lines = append(lines, tr(store, "songProperties.channels")+": "+channels)
				}
				if props.BitRateBps != nil {
					lines = append(lines, fmt.Sprintf("%s: %d kbps", tr(store, "songProperties.bitRate"), *props.BitRateBps/1000))
				}
				lines = append(lines,
					tr(store, "songProperties.fileSize")+": "+fmtBytes(props.FileSizeBytes),
					tr(store, "songProperties.sha256")+": "+props.Hash,
				)
			} else {
				lines = append(lines, tr(store, "common.loading"))
			}
			state := tr(store, "songProperties.notSeparated")
			if status, ok := store.SeparationProgress.Get()[d.SongID]; ok {
				state = string(status.State)
				switch status.State {
				case model.SeparationCompleted:
					state = tr(store, "songProperties.twoStem")
					if status.StemPaths.Drums != nil {
						state = tr(store, "songProperties.fourStem")
					}
				case model.SeparationRunning:
					state = tr(store, "songProperties.separating")
				case model.SeparationFailed:
					state = tr(store, "songProperties.separationFailed")
				}
			}
			return strings.Join(append(lines, tr(store, "songProperties.separation")+": "+state), "\n")
		}).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text))
	}, func() {
		uikit.Button(theme, trd(store, "library.revealSongFile"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() {
			if store.Services != nil && store.Services.Library != nil {
				store.Run(tr(store, "songProperties.title"), func(ctx context.Context) error { return store.Services.Library.RevealSong(ctx, d.SongID) })
			}
		}})
		closeDialogButton(store, theme, trd(store, "common.close"))
	})
}

func lyricsEditDialog(store *appstate.Store, d *appstate.LyricsEditDialog) {
	theme := themeOf(store)
	text := ui.NewSignal(d.Text)
	if d.Text == "" && store.Services != nil && store.Services.Lyrics != nil {
		store.RunValue(tr(store, "lyrics.editLyrics"), func(ctx context.Context) (any, error) { return store.Services.Lyrics.Lyrics(ctx, d.SongID, nil) }, func(value any) {
			if doc, ok := value.(model.LyricsDocument); ok && doc.RawLRC != "" {
				text.Set(doc.RawLRC)
			}
		})
	}
	modal(store, tr(store, "lyrics.editLyrics"), 720, func() {
		ui.Text(trd(store, "lyrics.supportsFormats")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		area := ui.TextArea(text).Style(style.Width(style.Fill), style.Height(240), style.Background(theme.SurfaceRaised), style.TextColor(theme.Text), style.Radius(theme.Radius.MD), style.Padding(theme.Spacing.SM), style.FontSize(theme.Type.Small))
		area.Label(tr(store, "lyrics.pastePlaceholder"))
		uikit.Row(theme.Spacing.SM,
			func() {
				smallButton(theme, "Import .lrc file", uikit.IconFolder, func() {
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "Import .lrc file"})
						if err != nil || len(paths) == 0 || store.Services == nil || store.Services.Lyrics == nil {
							return
						}
						path := paths[0]
						store.Run("Import .lrc file", func(ctx context.Context) error { return store.Services.Lyrics.Import(ctx, d.SongID, path) })
					}()
				})
			},
			func() {
				smallButton(theme, trd(store, "library.delete"), uikit.IconTrash, func() {
					store.CloseDialog()
					if store.Services != nil && store.Services.Lyrics != nil {
						store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Delete(ctx, d.SongID) })
					}
				})
			},
		)
	}, func() {
		cancelConfirmButtons(store, theme, tr(store, "common.save"), false, func() {
			store.CloseDialog()
			if store.Services != nil && store.Services.Lyrics != nil {
				raw := text.Peek()
				store.Run(tr(store, "lyrics.editLyrics"), func(ctx context.Context) error { return store.Services.Lyrics.Save(ctx, d.SongID, raw) })
			}
		})
	})
}

func cdgImportChoiceDialog(store *appstate.Store, d *appstate.CdgImportChoiceDialog) {
	theme := themeOf(store)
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
	modal(store, tr(store, "library.importCdgChoice.title"), 430, func() {
		ui.Text(fmt.Sprintf("%d audio · %d CD+G", len(d.AudioPaths), len(d.CdgPaths))).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
	}, func() {
		closeDialogButton(store, theme, trd(store, "common.cancel"))
		uikit.Button(theme, trd(store, "library.importCdgChoice.skip"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() {
			importWith(model.ImportSongsOptions{SkipCdgForAudioPaths: d.AudioPaths})
		}})
		uikit.Button(theme, "Pair matching files", uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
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
		}})
	})
}

func decisionMetaText(store *appstate.Store, meta model.LibraryDecisionMeta) string {
	parts := []string{strv(meta.Title, tr(store, "common.unknownTitle")) + " — " + strv(meta.Artist, tr(store, "common.unknownArtist")), meta.Format}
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

func libraryDecisionDialog(store *appstate.Store, d *appstate.LibraryDecisionDialog) {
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
	modal(store, tr(store, "library.decision.title"), 430, func() {
		ui.Text(trd(store, "library.decision.importConflict")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		for _, item := range []struct {
			key  string
			meta model.LibraryDecisionMeta
		}{{"library.decision.librarySong", d.Conflict.Library}, {"library.decision.incoming", d.Conflict.Incoming}} {
			uikit.Col(2,
				func() {
					ui.Text(trd(store, item.key)).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
				},
				func() {
					ui.Text(decisionMetaText(store, item.meta)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				},
			).Style(style.Padding(theme.Spacing.SM), style.Background(theme.SurfaceRaised), style.Radius(theme.Radius.MD))
		}
	}, func() {
		uikit.Button(theme, trd(store, "library.decision.keep"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { resolve(false) }})
		uikit.Button(theme, trd(store, "library.decision.replace"), uikit.ButtonOptions{Variant: uikit.ButtonDanger, OnClick: func() { resolve(true) }})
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
	theme := themeOf(store)
	selected := ui.NewSignal(-1)
	modal(store, tr(store, "catalog.streaming.playableMatch.title"), 460, func() {
		if d.Match == nil || len(d.Match.Candidates) == 0 {
			ui.Text(trd(store, "catalog.streaming.playableMatch.empty")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
			return
		}
		ui.Text(trd(store, "catalog.streaming.playableMatch.versions")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		for index, candidate := range d.Match.Candidates {
			index, candidate := index, candidate
			title := func() string {
				label := candidate.Title + " — " + candidate.Artist
				if candidate.ISRC != nil {
					label += " · " + tr(store, "catalog.streaming.playableMatch.sameIsrc")
				}
				return label
			}
			uikit.CompactChoiceButton(theme, title, func() string { return candidate.SourceID }, nil, func() bool { return selected.Get() == index }, func() { selected.Set(index) }).Style(style.Width(style.Fill))
		}
	}, func() {
		closeDialogButton(store, theme, trd(store, "common.cancel"))
		uikit.Button(theme, trd(store, "catalog.streaming.playableMatch.import"), uikit.ButtonOptions{
			Disabled: func() bool { return selected.Get() < 0 },
			OnClick: func() {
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
				store.Run(tr(store, "catalog.streaming.playableMatch.remember"), func(ctx context.Context) error {
					return store.Services.Catalog.RememberPlayableMatch(ctx, sourceID, remoteTrackID, candidate.SourceID, candidate.RemoteTrackID)
				})
				store.Run(tr(store, "catalog.streaming.playableMatch.import"), func(ctx context.Context) error {
					_, err := store.Services.Catalog.ImportTracks(ctx, candidate.SourceID, []string{candidate.RemoteTrackID})
					return err
				})
			},
		})
	})
}

func singerPickerDialog(store *appstate.Store, d *appstate.SingerPickerDialog) {
	theme := themeOf(store)
	name := ui.NewSignal(strv(d.Singer, ""))
	assign := func(singer *string) {
		store.CloseDialog()
		if store.Services != nil && store.Services.Library != nil {
			store.Run(tr(store, "rotation.singer"), func(ctx context.Context) error {
				return store.Services.Library.AssignSingerToQueueEntry(ctx, d.QueueEntryID, singer)
			})
		}
	}
	modal(store, tr(store, "rotation.singer"), 320, func() {
		uikit.TextField(theme, name, tr(store, "rotation.singerName")).Style(style.Width(style.Fill))
		ui.Show(func() bool { return len(store.Rotation.Get().SingerNames) > 0 }, func() {
			ui.Text(trd(store, "rotation.singer")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
			flow := ui.Row().Style(style.Gap(theme.Spacing.XS), style.Wrap(true))
			flow.Children(func() {
				ui.For(func() []string { return store.Rotation.Get().SingerNames }, func(name string) string { return name }, func(singer string) {
					uikit.Button(theme, singer, uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, OnClick: func() { assign(&singer) }})
				})
			})
		})
	}, func() {
		closeDialogButton(store, theme, trd(store, "common.cancel"))
		uikit.Button(theme, trd(store, "common.close"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { assign(nil) }})
		uikit.Button(theme, trd(store, "common.save"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
			trimmed := strings.TrimSpace(name.Peek())
			if trimmed == "" {
				assign(nil)
				return
			}
			assign(&trimmed)
		}})
	})
}

func integrityReportDialog(store *appstate.Store, d *appstate.IntegrityReportDialog) {
	theme := themeOf(store)
	report := d.Report
	if report == nil {
		report = store.IntegrityReport.Peek()
	}
	issueCount := func() int {
		if report == nil {
			return 0
		}
		return len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) + len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
	}
	issueSection := func(labelKey string, items []model.ManagedAssetIssue) {
		if len(items) == 0 {
			return
		}
		ui.Text(fmt.Sprintf("%s (%d)", tr(store, labelKey), len(items))).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
		if len(items) > 5 {
			items = items[:5]
		}
		for _, item := range items {
			ui.Text(item.SongHash+" · "+item.AssetType+" · "+strv(&item.Path, tr(store, "settings.integrity.emptyPath"))).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
		}
	}
	modal(store, tr(store, "settings.integrity.reportTitle"), 560, func() {
		if report == nil {
			ui.Text(trd(store, "settings.integrity.noIssues")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
			return
		}
		ui.Text(tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs})+" · "+tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs})).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
		if issueCount() == 0 {
			uikit.Row(theme.Spacing.SM,
				func() { uikit.Icon(uikit.IconCheck, 18).Style(style.TextColor(theme.Success)) },
				func() {
					ui.Text(trd(store, "settings.integrity.allClean")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
				},
			)
			return
		}
		issueSection("settings.integrity.missingPrimary", report.MissingPrimaryMedia)
		issueSection("settings.integrity.emptyPrimary", report.EmptyPrimaryMedia)
		issueSection("settings.integrity.missingOptional", report.MissingOptionalAssets)
		issueSection("settings.integrity.emptyOptional", report.EmptyOptionalAssets)
		if len(report.OrphanedManagedFiles) > 0 {
			ui.Text(fmt.Sprintf("%s (%d)", tr(store, "settings.integrity.orphanedFiles"), len(report.OrphanedManagedFiles))).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			shown := report.OrphanedManagedFiles
			if len(shown) > 5 {
				shown = shown[:5]
			}
			for _, path := range shown {
				ui.Text(path).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextMuted))
			}
		}
	}, func() {
		closeDialogButton(store, theme, trd(store, "common.close"))
		if report != nil && len(report.MissingPrimaryMedia)+len(report.EmptyPrimaryMedia) > 0 {
			count := len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia)
			uikit.Button(theme, trd(store, "settings.integrity.removeSelected"), uikit.ButtonOptions{Variant: uikit.ButtonDanger, OnClick: func() {
				store.CloseDialog()
				confirm(store, tr(store, "settings.integrity.confirmCleanupTitle"), tr(store, "settings.integrity.confirmCleanupMessage", map[string]any{"count": count}), tr(store, "settings.integrity.confirmCleanupButton"), true, func() {
					if store.Services != nil && store.Services.Library != nil {
						svcTask(store, "settings.integrity.removeSelected", func(ctx context.Context) error {
							_, err := store.Services.Library.RemoveMissingLibraryEntries(ctx)
							return err
						}, store.RefreshLibrary)
					}
				})
			}})
		}
	})
}

func sourceActionDialog(store *appstate.Store, d *appstate.SourceActionDialog) {
	theme := themeOf(store)
	modal(store, d.Title, 360, func() {
		if d.Message != "" {
			ui.Text(d.Message).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		}
	}, func() {
		cancelConfirmButtons(store, theme, strv(&d.ConfirmLabel, tr(store, "common.confirm")), d.Danger, func() {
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
		})
	})
}

func sourceMarketDialog(store *appstate.Store, d *appstate.SourceMarketDialog) {
	entry := d.Entry
	if entry == nil {
		return
	}
	theme := themeOf(store)
	modal(store, tr(store, "settings.streaming.market.installTitle", map[string]any{"name": entry.Name}), 450, func() {
		ui.Text(trd(store, "settings.streaming.market.installBody")).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		detailRow(theme, tr(store, "settings.streaming.market.packageId"), entry.PackageID)
		detailRow(theme, tr(store, "settings.streaming.market.registry"), entry.RegistryID)
		detailRow(theme, tr(store, "settings.streaming.license"), entry.License)
		if len(entry.Versions) > 0 {
			version := entry.Versions[0]
			detailRow(theme, tr(store, "settings.streaming.market.version"), version.Version+" · "+fmtBytes(version.Size))
			origins := append(append([]string(nil), version.ResourceOrigins...), version.MediaOrigins...)
			if len(origins) == 0 {
				ui.Text(trd(store, "settings.streaming.market.noOrigins")).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
			} else {
				detailRow(theme, tr(store, "settings.streaming.market.origins"), strings.Join(origins, "\n"))
			}
			if len(version.Capabilities) > 0 {
				detailRow(theme, tr(store, "settings.streaming.market.capabilities"), strings.Join(version.Capabilities, ", "))
			}
		}
		if entry.Description != "" {
			ui.Text(entry.Description).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		}
	}, func() {
		cancelConfirmButtons(store, theme, tr(store, "settings.streaming.market.installConfirm"), false, func() {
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
		})
	})
}

func registryConfirmDialog(store *appstate.Store, registryURL string) {
	theme := themeOf(store)
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(value, _ bool) {
		if !value {
			store.PendingRegistryURL.Set("")
		}
	})
	uikit.Modal(theme, open, tr(store, "settings.streaming.registries.addTitle"), 420, func() {
		ui.Text(fmt.Sprintf(tr(store, "settings.streaming.registries.addBody"), registryURL)).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
		detailRow(theme, tr(store, "settings.streaming.registries.urlLabel"), registryURL)
	}, func() {
		uikit.Button(theme, trd(store, "common.cancel"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { store.PendingRegistryURL.Set("") }})
		uikit.Button(theme, trd(store, "settings.streaming.registries.addConfirm"), uikit.ButtonOptions{Variant: uikit.ButtonPrimary, OnClick: func() {
			registryURL := store.PendingRegistryURL.Peek()
			store.PendingRegistryURL.Set("")
			if store.Services == nil || store.Services.SourceHost == nil || registryURL == "" {
				return
			}
			store.Run(tr(store, "settings.streaming.registries.add"), func(ctx context.Context) error {
				_, err := store.Services.SourceHost.AddRegistry(ctx, registryURL)
				return err
			})
		}})
	})
}
