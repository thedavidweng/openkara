package separator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

// fetchCatalog returns the published catalog. Update checks use it directly,
// so being offline is reported instead of passing for "up to date".
func (s *Service) fetchCatalog() (*VerifiedCatalog, error) {
	catalog, err := FetchStableCatalog(s.opts.HTTPClient)
	if err != nil {
		var unsupported *UnsupportedCatalogFormatError
		if errors.As(err, &unsupported) && s.hooks.CatalogUnsupported != nil {
			s.hooks.CatalogUnsupported(unsupported.Schema)
		}
		return nil, err
	}
	s.catalogMu.Lock()
	s.catalog = catalog
	s.catalogMu.Unlock()
	return catalog, nil
}

// stableCatalog falls back to the newest catalog known offline, so installs
// keep working when only the catalog is unreachable.
func (s *Service) stableCatalog() (*VerifiedCatalog, error) {
	if catalog, err := s.fetchCatalog(); err == nil {
		return catalog, nil
	}
	embedded, embeddedErr := EmbeddedCatalog()
	if embeddedErr != nil {
		return nil, embeddedErr
	}
	s.catalogMu.Lock()
	cached := s.catalog
	if cached == nil || cached.Generation < embedded.Generation {
		s.catalog = embedded
		cached = embedded
	}
	s.catalogMu.Unlock()
	return cached, nil
}

// CatalogIdentity reports the newest verified catalog known to this process.
func (s *Service) CatalogIdentity() (generation uint64, releaseID string) {
	s.catalogMu.Lock()
	catalog := s.catalog
	s.catalogMu.Unlock()
	if catalog == nil {
		catalog, _ = EmbeddedCatalog()
	}
	if catalog == nil {
		return 0, ""
	}
	return catalog.Generation, catalog.ReleaseID
}
func (s *Service) ModelBootstrapStatus(ctx context.Context) (model.ModelBootstrapStatus, error) {
	s.mu.Lock()
	if s.modelBootstrap.State != "" {
		status := s.modelBootstrap
		s.mu.Unlock()
		return status, nil
	}
	s.mu.Unlock()
	status, err := s.ModelStatus(ctx, nil)
	if err != nil {
		return model.ModelBootstrapStatus{}, err
	}
	path := managedModelPath(s.opts.AppDataDir, s.modelVariant())
	state := model.ModelBootstrapPending
	if status.Downloaded {
		state = model.ModelBootstrapReady
	} else if status.LegacyInstallPresent {
		state = model.ModelBootstrapOutdated
	}
	return model.ModelBootstrapStatus{State: state, ModelPath: path}, nil
}

func (s *Service) ModelStatus(_ context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	v := s.modelVariant()
	if variant != nil {
		v = *variant
	}
	d, err := embeddedModelDownload(v)
	if err != nil {
		return model.ModelStatus{}, err
	}
	name := managedModelPath(s.opts.AppDataDir, v)
	meta := readModelMeta(name)
	downloaded := meta != nil && modelFileValid(name, meta)
	_, statErr := os.Stat(name)
	status := model.ModelStatus{Variant: string(v), Downloaded: downloaded, LegacyInstallPresent: statErr == nil && !downloaded, PinnedVersion: d.Tag}
	if meta != nil {
		status.InstalledVersion = &meta.Version
	}
	if st, err := os.Stat(name); err == nil {
		size := uint64(st.Size())
		status.FileSizeBytes = &size
	}
	return status, nil
}

// CurrentModelBootstrapStatus derives the startup model state from the
// verified installation identity on disk. A valid artifact from a newer
// catalog generation is ready; an unidentified file is legacy/outdated.
func (s *Service) CurrentModelBootstrapStatus() model.ModelBootstrapStatus {
	path := managedModelPath(s.opts.AppDataDir, s.modelVariant())
	if meta := readModelMeta(path); meta != nil && modelFileValid(path, meta) {
		return model.ModelBootstrapStatus{State: model.ModelBootstrapReady, ModelPath: path}
	}
	if _, err := os.Stat(path); err == nil {
		return model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated, ModelPath: path}
	}
	return model.ModelBootstrapStatus{State: model.ModelBootstrapPending, ModelPath: path}
}

// BootstrapStartup publishes the on-disk bootstrap states and downloads the
// active model in the background when first-run setup has not completed.
func (s *Service) BootstrapStartup(ctx context.Context) error {
	s.startInstalledRuntime()
	status := s.CurrentModelBootstrapStatus()
	s.publishModelBootstrap(status)
	if status.State != model.ModelBootstrapPending {
		return nil
	}
	return s.EnsureModel(ctx, s.modelVariant())
}

// startInstalledRuntime loads the engine found on disk. It holds the install
// lock so an install started meanwhile cannot activate the same candidate.
func (s *Service) startInstalledRuntime() {
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	if s.bootstrap {
		removeInstallLeftovers(s.opts.AppDataDir)
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	if s.bootstrap {
		_ = s.activatePendingCandidate()
		_ = s.probeActiveRuntime()
	}
}

func (s *Service) DeleteModel(ctx context.Context, variant model.ModelVariant) error {
	if variant != model.ModelVariantHtdemucs && variant != model.ModelVariantHtdemucsFT {
		return fmt.Errorf("invalid model variant: %s", variant)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.modelInstallMu.Lock()
	defer s.modelInstallMu.Unlock()
	path := managedModelPath(s.opts.AppDataDir, variant)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(modelMetaPath(path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(path + ".verified.json"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if variant == s.modelVariant() {
		s.publishModelBootstrap(s.CurrentModelBootstrapStatus())
	}
	return nil
}

// EnsureModel installs the model, and the separation engine when there is none.
// An engine failure is published as the runtime status; the model stays usable.
func (s *Service) EnsureModel(ctx context.Context, variant model.ModelVariant) error {
	s.modelInstallMu.Lock()
	defer s.modelInstallMu.Unlock()
	st := model.ModelBootstrapStatus{ModelPath: managedModelPath(s.opts.AppDataDir, variant)}
	fail := func(err error) error {
		st.State, st.Error = model.ModelBootstrapFailed, cmdErr(model.ErrModelUnavailable, err)
		s.publishModelBootstrap(st)
		return err
	}
	catalog, err := s.stableCatalog()
	if err != nil {
		return fail(err)
	}
	d, err := modelDownloadFromCatalog(catalog, variant)
	if err != nil {
		return fail(err)
	}
	st.State, st.TotalBytes = model.ModelBootstrapDownloading, &d.Size
	s.publishModelBootstrap(st)
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		s.publishModelBootstrap(st)
	}
	if err := installModel(ctx, s.opts.HTTPClient, s.opts.AppDataDir, d, catalog.Generation, progress); err != nil {
		return fail(err)
	}
	st.State = model.ModelBootstrapReady
	s.publishModelBootstrap(st)
	if s.bootstrap && !s.engineInstalled() {
		_ = s.PrepareRuntime(ctx)
	}
	return nil
}

func (s *Service) ModelUpdateReport(context.Context) (model.ModelUpdateReport, error) {
	catalog, err := s.fetchCatalog()
	if err != nil {
		return model.ModelUpdateReport{}, err
	}
	report := model.ModelUpdateReport{Generation: catalog.Generation, ReleaseID: catalog.ReleaseID}
	for _, variant := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
		d, err := modelDownloadFromCatalog(catalog, variant)
		if err != nil {
			continue
		}
		name := managedModelPath(s.opts.AppDataDir, variant)
		meta := readModelMeta(name)
		_, statErr := os.Stat(name)
		check := model.ModelUpdateCheck{Variant: string(variant), State: model.ModelUpdateNotInstalled, AvailableVersion: d.Tag, AvailableBytes: d.Size}
		if meta != nil && modelFileValid(name, meta) {
			check.State, check.InstalledVersion = model.ModelUpdateAvailable, &meta.Version
			if meta.ArtifactID == d.ArtifactID && strings.EqualFold(meta.SHA256, d.SHA256) {
				check.State = model.ModelUpdateUpToDate
			}
		} else if statErr == nil {
			check.State = model.ModelUpdateInstalledWithoutIdentity
		}
		report.Models = append(report.Models, check)
	}
	return report, nil
}
func (s *Service) InstallModelUpdate(ctx context.Context, variant model.ModelVariant) error {
	return s.EnsureModel(ctx, variant)
}
