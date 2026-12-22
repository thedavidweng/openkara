package windows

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

func importDecisionDialog(store *appstate.Store, signal *ui.Signal[*model.ImportConflictPrompt]) {
	ui.DialogFor(signal, func(conflict *model.ImportConflictPrompt, panel ui.Element) {
		close := func() { signal.Set(nil) }
		applyRemaining := ui.NewSignal(false)
		resolve := func(overwrite bool) {
			// The service API does not yet forward apply-to-remaining.
			_ = applyRemaining.Peek()
			close()
			if store.Services == nil || store.Services.Catalog == nil {
				return
			}
			jobID := ""
			if state := store.StreamingImport.Peek(); state != nil {
				jobID = state.JobID
			}
			runValue(store, tr(store, "library.decision.title"), func(ctx context.Context) (model.StreamingImportProgress, error) {
				return store.Services.Catalog.ResolveImportConflict(ctx, conflict.SourceID, jobID, overwrite)
			}, func(progress model.StreamingImportProgress) { applyImportProgress(store, progress) })
		}
		title := tr(store, "library.decision.title")
		panel.Label(title).Style(style.Width(470), style.MaxWidth(470), style.Padding(18), style.Gap(12), uikit.Dialog)
		ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold))
		ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
			ui.Text(store.TD("library.decision.importConflict")).Style(style.FontSize(12), style.LineHeight(1.3))
			decisionRow(tr(store, "library.decision.librarySong"), decisionMeta(store, conflict.Library))
			decisionRow(tr(store, "library.decision.incoming"), decisionMeta(store, conflict.Incoming))
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				uikit.Switch(uikit.AdaptiveTheme(), applyRemaining, tr(store, "library.decision.applyToRemaining"), nil)
				ui.Text(store.TD("library.decision.applyToRemaining")).Style(style.FontSize(12))
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
			uikit.PlainButton(store.TD("library.decision.keep")).OnClick(func() { resolve(false) })
			uikit.PrimaryButton(store.TD("library.decision.replace")).OnClick(func() { resolve(true) })
		})
	})
}

func decisionRow(label string, value func() string) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Text(label).Style(style.Width(110), style.FontSize(11), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Text(value).Style(style.Grow(1), style.MinWidth(0.01), style.FontSize(11))
	})
}

func decisionMeta(store *appstate.Store, meta model.LibraryDecisionMeta) func() string {
	return func() string {
		store.Locale.Get()
		strv := func(v *string, fallback string) string {
			if v != nil && *v != "" {
				return *v
			}
			return fallback
		}
		parts := []string{strv(meta.Title, tr(store, "common.unknownTitle")) + " — " + strv(meta.Artist, tr(store, "common.unknownArtist")), meta.Format}
		if meta.DurationMS != nil {
			seconds := *meta.DurationMS / 1000
			parts = append(parts, fmtDuration(seconds))
		}
		if meta.FileSizeBytes > 0 {
			parts = append(parts, fmtBytes(meta.FileSizeBytes))
		}
		return strings.Join(parts, " · ")
	}
}

func fmtDuration(seconds uint64) string {
	if seconds/3600 != 0 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds%3600/60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func fmtBytes(bytes uint64) string {
	units := []string{"B", "KB", "MB", "GB"}
	value, unit := float64(bytes), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", bytes)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
