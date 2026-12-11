package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func integrityReportDialog(store *appstate.Store, signal *ui.Signal[*model.IntegrityReport]) {
	ui.DialogFor(signal, func(report *model.IntegrityReport, panel ui.Element) {
		title := tr(store, "settings.integrity.reportTitle")
		panel.Label(title).Style(style.Width(560), style.MaxWidth(560), style.Padding(18), style.Gap(12))
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Column().Style(style.Width(style.Fill), style.Gap(9)).Children(func() {
			ui.Text(func() string {
				store.Locale.Get()
				return tr(store, "settings.integrity.checkedLocal", map[string]any{"count": report.CheckedLocalSongs}) + " · " + tr(store, "settings.integrity.skippedRemote", map[string]any{"count": report.SkippedRemoteSongs})
			}).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			lines := integrityIssueLines(store, report)
			if integrityIssueCount(report) == 0 {
				ui.Text(store.TD("settings.integrity.allClean")).Style(style.FontSize(12))
			} else {
				ui.Text(func() string {
					store.Locale.Get()
					lines := lines()
					if len(lines) > 12 {
						lines = lines[:12]
					}
					return strings.Join(lines, "\n")
				}).Style(style.FontSize(11), style.LineHeight(1.3))
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
			ui.Button(store.TD("common.close")).OnClick(func() { signal.Set(nil) })
		})
	})
}

func integrityIssueCount(report *model.IntegrityReport) int {
	return len(report.MissingPrimaryMedia) + len(report.EmptyPrimaryMedia) + len(report.MissingOptionalAssets) + len(report.EmptyOptionalAssets) + len(report.OrphanedManagedFiles)
}

func integrityIssueLines(store *appstate.Store, report *model.IntegrityReport) func() []string {
	return func() []string {
		store.Locale.Get()
		lines := []string{}
		add := func(label string, items []model.ManagedAssetIssue) {
			for _, item := range items {
				lines = append(lines, label+" · "+item.SongHash+" · "+strv(&item.Path, tr(store, "settings.integrity.emptyPath")))
			}
		}
		add(tr(store, "settings.integrity.missingPrimary"), report.MissingPrimaryMedia)
		add(tr(store, "settings.integrity.emptyPrimary"), report.EmptyPrimaryMedia)
		add(tr(store, "settings.integrity.missingOptional"), report.MissingOptionalAssets)
		add(tr(store, "settings.integrity.emptyOptional"), report.EmptyOptionalAssets)
		for _, path := range report.OrphanedManagedFiles {
			lines = append(lines, tr(store, "settings.integrity.orphanedFiles")+" · "+path)
		}
		return lines
	}
}
