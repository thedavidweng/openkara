package state

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/egoist/mygo"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
)

func AppVersionWithBuild(store *Store) string {
	version := mygo.App.Version()
	if version == "" {
		version = "dev"
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				revision := setting.Value
				if len(revision) > 12 {
					revision = revision[:12]
				}
				return fmt.Sprintf("%s (%s %s)", version, store.T("settings.about.build"), revision)
			}
		}
	}
	return version
}

func CatalogIdentity(store *Store) (uint64, string) {
	if store.Services != nil && store.Services.Separator != nil {
		return store.Services.Separator.CatalogIdentity()
	}
	catalog, err := separator.EmbeddedCatalog()
	if err != nil || catalog == nil {
		return 0, ""
	}
	return catalog.Generation, catalog.ReleaseID
}

func DebugInfoLines(store *Store, statuses map[string]model.ModelStatus) []string {
	version := AppVersionWithBuild(store)
	system := runtime.GOOS + " · " + runtime.GOARCH
	generation, releaseID := CatalogIdentity(store)
	variant := model.ModelVariantHtdemucs
	provider := model.ExecutionProviderCPU
	if store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		variant = cfg.EffectiveModelVariant()
		provider = cfg.EffectiveExecutionProvider()
	}
	modelStatus := store.ModelBootstrap.Peek()
	if modelStatus.State == "" {
		modelStatus.State = model.ModelBootstrapPending
	}
	installedVersion, pinnedVersion := "—", "—"
	if status, ok := statuses[string(variant)]; ok {
		if status.InstalledVersion != nil && *status.InstalledVersion != "" {
			installedVersion = *status.InstalledVersion
		}
		if status.PinnedVersion != "" {
			pinnedVersion = status.PinnedVersion
		}
	}
	runtimeStatus := store.RuntimeStatus.Peek()
	runtimeVersion, runtimeArtifact, runtimeTriple, runtimePath := runtimeStatus.Version, "—", "—", "—"
	if runtimeVersion == "" {
		runtimeVersion = "—"
	}
	if runtimeStatus.ActiveArtifactID != nil && *runtimeStatus.ActiveArtifactID != "" {
		runtimeArtifact = *runtimeStatus.ActiveArtifactID
	}
	if runtimeStatus.TargetTriple != "" {
		runtimeTriple = runtimeStatus.TargetTriple
	}
	if runtimeStatus.RuntimePath != "" {
		runtimePath = runtimeStatus.RuntimePath
	}
	lines := []string{
		fmt.Sprintf("OpenKara · %s", store.T("settings.about.label")),
		fmt.Sprintf("%s: %s", store.T("settings.about.version"), version),
		fmt.Sprintf("%s: %s", store.T("settings.about.system"), system),
		fmt.Sprintf("%s: %d · %s", store.T("settings.about.catalog"), generation, releaseID),
		fmt.Sprintf("%s: %s · %s · %s · %s", store.T("settings.about.model"), variant, modelStatus.State, installedVersion, pinnedVersion),
		"Model file: " + modelStatus.ModelPath,
		fmt.Sprintf("%s: %s · %s · %s · %s", store.T("settings.runtime.runtime"), runtimeStatus.State, runtimeVersion, runtimeArtifact, runtimeTriple),
		"Runtime path: " + runtimePath,
		fmt.Sprintf("%s: %s", store.T("settings.about.executionProvider"), ExecutionProviderSummary(provider)),
		"UI language: " + store.Locale.Peek(),
	}
	if runtimeStatus.Error != nil && runtimeStatus.Error.Message != "" {
		lines = append(lines, "Error: "+runtimeStatus.Error.Message)
	}
	return lines
}

func CopyDebugInfo(store *Store, statuses map[string]model.ModelStatus) {
	CopyDebugInfoWithError(store, statuses, "", "")
}

func CopyDebugInfoWithError(store *Store, statuses map[string]model.ModelStatus, errorTitle, errorMessage string) {
	info := DebugInfoLines(store, statuses)
	write := func(text string) {
		go mygo.Clipboard.WriteText(text)
		store.Notify(ToastSuccess, store.T("settings.about.copyDebugInfo"), store.T("settings.about.copied"))
	}
	if errorTitle != "" {
		info = append(info, "Error: "+errorTitle)
		if strings.TrimSpace(errorMessage) != "" {
			info = append(info, errorMessage)
		}
	}
	base := strings.Join(info, "\n")
	if store.Services == nil || store.Services.Library == nil {
		write(base)
		return
	}
	store.RunValue(store.T("settings.about.copyDebugInfo"), func(ctx context.Context) (any, error) {
		logs, err := store.Services.Library.CopyDebugLogs(ctx)
		if err != nil {
			return base, nil
		}
		return fmt.Sprintf("%s\n%s: %s", base, store.T("settings.about.logFile"), logs), nil
	}, func(value any) {
		if text, ok := value.(string); ok {
			write(text)
		}
	})
}

// ExecutionProviderSummary appends why the last model load fell back, as the
// About page and copied debug info show it.
func ExecutionProviderSummary(provider model.ExecutionProvider) string {
	if reason := separator.ProviderFallbackReason(); reason != "" {
		return string(provider) + " · " + reason
	}
	return string(provider)
}
