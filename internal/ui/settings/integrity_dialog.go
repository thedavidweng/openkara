package settings

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func integrityReportDialog(store *appstate.Store, signal *ui.Signal[*model.IntegrityReport]) {
	ui.DialogFor(signal, func(report *model.IntegrityReport, panel ui.Element) {
		title := tr(store, "settings.integrity.reportTitle")
		panel.Label(title).Style(style.Width(620), style.MaxWidth(620), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))

		selected := map[string]*ui.Signal[bool]{}
		selectionVersion := ui.NewSignal(0)
		confirming := ui.NewSignal[*confirmRequest](nil)
		selectedHashes := func() []string {
			selectionVersion.Get()
			out := []string{}
			for hash, signal := range selected {
				if signal.Peek() {
					out = append(out, hash)
				}
			}
			return out
		}

		ui.Column().Style(style.Width(style.Fill), style.Gap(9)).Children(func() {
			ui.Text(func() string {
				store.Locale.Get()
				checkedText := tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs})
				if report.CheckedRemoteSongs > 0 {
					checkedText = trCount(store, "settings.integrity.checkedRemote", report.CheckedRemoteSongs)
				}
				return checkedText + " · " + tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs})
			}).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			if integrityIssueCount(report) == 0 {
				ui.Text(store.TD("settings.integrity.allClean")).Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
			} else {
				scroll := ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(320))
				scroll.Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						integrityIssueSection(store, tr(store, "settings.integrity.missingPrimary"), report.MissingPrimaryMedia, true, selected, selectionVersion)
						integrityIssueSection(store, tr(store, "settings.integrity.emptyPrimary"), report.EmptyPrimaryMedia, true, selected, selectionVersion)
						integrityIssueSection(store, tr(store, "settings.integrity.missingOptional"), report.MissingOptionalAssets, false, selected, selectionVersion)
						integrityIssueSection(store, tr(store, "settings.integrity.emptyOptional"), report.EmptyOptionalAssets, false, selected, selectionVersion)
						integrityOrphanSection(store, report.OrphanedManagedFiles)
					})
				})
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
			uikit.PlainButton(store.TD("common.close")).OnClick(func() { signal.Set(nil) })
			uikit.PlainButton(store.TD("settings.integrity.removeSelected")).Disabled(func() bool { return len(selectedHashes()) == 0 }).Style(uikit.Destructive).OnClick(func() {
				hashes := selectedHashes()
				askConfirm(confirming,
					tr(store, "settings.integrity.confirmCleanupTitle"),
					tr(store, "settings.integrity.confirmCleanupMessage", map[string]any{"count": len(hashes)}),
					tr(store, "settings.integrity.confirmCleanupButton"),
					true,
					func() { runIntegrityCleanup(store, signal, report, hashes) })
			})
		})
		localConfirmDialog(store, confirming)
	})
}

func runIntegrityCleanup(store *appstate.Store, signal *ui.Signal[*model.IntegrityReport], report *model.IntegrityReport, hashes []string) {
	if store.Services == nil || store.Services.Library == nil || len(hashes) == 0 || report == nil {
		return
	}
	registry := store.LibraryStatus.Get().Registry
	if registry.ActiveLibraryID == nil || *registry.ActiveLibraryID != report.LibraryID {
		// The report is a snapshot of one library. Never apply its cleanup to a
		// different library that became active after the dialog opened.
		return
	}
	store.RunValue(tr(store, "settings.integrity.confirmCleanupButton"), func(ctx context.Context) (any, error) {
		return store.Services.Library.RemoveMissingLibraryEntries(ctx, hashes)
	}, func(value any) {
		result, _ := value.(model.IntegrityCleanupResult)
		if len(result.DeletedSongHashes) > 0 && store.Services.Audio != nil {
			store.Run(tr(store, "settings.integrity.confirmCleanupButton"), func(ctx context.Context) error {
				return store.Services.Audio.InvalidateDeletedSongs(ctx, result.DeletedSongHashes)
			})
		}
		signal.Set(nil)
		store.IntegrityReport.Set(nil)
		store.RefreshLibrary()
	})
}

func integrityIssueCount(report *model.IntegrityReport) int {
	return len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) + len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
}

func integrityAssetTypeLabel(store *appstate.Store, assetType string) string {
	key := map[string]string{
		"primary_media":   "settings.integrity.assetTypePrimaryMedia",
		"cdg":             "settings.integrity.assetTypeCdg",
		"stem_vocals":     "settings.integrity.assetTypeStemVocals",
		"stem_accomp":     "settings.integrity.assetTypeStemAccomp",
		"stem_drums":      "settings.integrity.assetTypeStemDrums",
		"stem_bass":       "settings.integrity.assetTypeStemBass",
		"stem_other":      "settings.integrity.assetTypeStemOther",
		"artwork_thumb":   "settings.integrity.assetTypeArtworkThumb",
		"artwork_preview": "settings.integrity.assetTypeArtworkPreview",
	}[assetType]
	if key == "" {
		return assetType
	}
	return tr(store, key)
}

func integrityIssueSection(store *appstate.Store, title string, issues []model.ManagedAssetIssue, selectable bool, selected map[string]*ui.Signal[bool], selectionVersion *ui.Signal[int]) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.Text(fmt.Sprintf("%s (%d)", title, len(issues))).Style(style.FontSize(12), style.FontWeight(style.Semibold))
		if len(issues) == 0 {
			ui.Text(store.TD("settings.integrity.noIssues")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			return
		}
		for _, issue := range issues {
			issue := issue
			assetLabel := integrityAssetTypeLabel(store, issue.AssetType)
			shortHash := issue.SongHash
			if len(shortHash) > 8 {
				shortHash = shortHash[:8]
			}
			row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Padding(2, 0)).Children(func() {
				label := assetLabel + " · " + shortHash
				if selectable {
					checked := ui.NewSignal(false)
					selected[issue.SongHash] = checked
					ui.Watch(checked.Get, func(bool, bool) { selectionVersion.Set(selectionVersion.Peek() + 1) })
					ui.Checkbox(checked, label).Label(assetLabel + " " + issue.SongHash).Style(style.NoShrink(true))
				} else {
					ui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				}
				ui.Text(strv(&issue.Path, tr(store, "settings.integrity.emptyPath"))).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(11), style.MaxLines(1))
			})
			_ = row
		}
	})
}

func integrityOrphanSection(store *appstate.Store, paths []string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.Text(fmt.Sprintf("%s (%d)", tr(store, "settings.integrity.orphanedFiles"), len(paths))).Style(style.FontSize(12), style.FontWeight(style.Semibold))
		if len(paths) == 0 {
			ui.Text(store.TD("settings.integrity.noIssues")).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			return
		}
		shown := paths
		if len(shown) > 30 {
			shown = shown[:30]
		}
		ui.Text(strings.Join(shown, "\n")).Style(style.FontSize(11), style.LineHeight(1.3))
	})
}
