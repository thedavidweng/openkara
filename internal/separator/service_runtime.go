package separator

import (
	"context"
	"os"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) runtimeArtifact() (*VerifiedCatalog, *CatalogRuntime, *CatalogPlugin, error) {
	catalog, err := s.stableCatalog()
	if err != nil {
		return nil, nil, nil, err
	}
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return nil, nil, nil, err
	}
	return catalog, rt, ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple()), nil
}

// CurrentRuntimeStatus derives the runtime state from the active installation
// record and the process-committed library. A newer active installation cannot
// be used by this process once another runtime was committed, so it is a
// restart-required candidate.
func (s *Service) CurrentRuntimeStatus() model.RuntimeStatus {
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil {
		// Another version was installed after the loaded one was deleted.
		if candidate := readCandidateRuntime(s.opts.AppDataDir); candidate != nil && committedRuntimePath() != "" {
			return model.RuntimeStatus{State: model.RuntimeCandidateReadyRestartRequired, CandidateVersion: &candidate.Version, RestartRequired: true, TargetTriple: CurrentTargetTriple()}
		}
		state := model.RuntimeMissing
		if _, err := os.Stat(activeRuntimePath(s.opts.AppDataDir)); err == nil {
			state = model.RuntimeCorrupt
		}
		return model.RuntimeStatus{State: state, TargetTriple: CurrentTargetTriple()}
	}
	status := model.RuntimeStatus{
		State:            model.RuntimeReady,
		RuntimePath:      active.libraryPath(s.opts.AppDataDir),
		Version:          active.Version,
		ActiveArtifactID: &active.ArtifactID,
		TargetTriple:     CurrentTargetTriple(),
	}
	committed := committedRuntimePath()
	if candidate := readCandidateRuntime(s.opts.AppDataDir); candidate != nil && committed != "" && candidate.libraryPath(s.opts.AppDataDir) != committed {
		status.State = model.RuntimeCandidateReadyRestartRequired
		status.CandidateVersion = &candidate.Version
		status.RestartRequired = true
	} else if committed != "" && committed != active.libraryPath(s.opts.AppDataDir) {
		status.State = model.RuntimeCandidateReadyRestartRequired
		status.CandidateVersion = &active.Version
		status.RestartRequired = true
	}
	return status
}

func (s *Service) probeActiveRuntime() error {
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil || committedRuntimePath() != "" {
		return nil
	}
	status := s.CurrentRuntimeStatus()
	status.State = model.RuntimeProbing
	status.DownloadedBytes, status.TotalBytes, status.Error, status.FailurePhase = nil, nil, nil, ""
	s.publishRuntimeStatus(status)
	_, _, provider := s.separationPrefs()
	if err := s.opts.CommitRuntime(active.libraryPath(s.opts.AppDataDir), EffectiveProvider(provider), active.webgpuPath(s.opts.AppDataDir)); err != nil {
		status = s.CurrentRuntimeStatus()
		status.State = model.RuntimeFailed
		status.Error = cmdErr(model.ErrExecutionProviderUnavailable, err)
		status.FailurePhase = model.RuntimeFailureProbe
		s.publishRuntimeStatus(status)
		return err
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

// activatePendingCandidate probes a staged replacement in a fresh process,
// then activates it. If probing fails, the previous active runtime is still
// intact because staging never replaced it.
func (s *Service) activatePendingCandidate() error {
	candidate := readCandidateRuntime(s.opts.AppDataDir)
	if candidate == nil {
		return nil
	}
	if committed := committedRuntimePath(); committed != "" && committed != candidate.libraryPath(s.opts.AppDataDir) {
		return nil
	}
	previous := readActiveRuntime(s.opts.AppDataDir)
	base := s.CurrentRuntimeStatus()
	base.RuntimePath = candidate.libraryPath(s.opts.AppDataDir)
	base.Version = candidate.Version
	base.ActiveArtifactID = &candidate.ArtifactID
	base.TargetTriple = CurrentTargetTriple()
	base.DownloadedBytes, base.TotalBytes, base.Error, base.FailurePhase = nil, nil, nil, ""
	base.State = model.RuntimeProbing
	s.publishRuntimeStatus(base)
	fail := func(err error, phase model.RuntimeBootstrapFailurePhase) error {
		_ = os.Remove(candidateRuntimePath(s.opts.AppDataDir))
		if previous == nil || previous.ArtifactID != candidate.ArtifactID {
			_ = os.RemoveAll(runtimeDir(s.opts.AppDataDir, candidate.ArtifactID))
		}
		status := base
		status.State = model.RuntimeFailed
		if previous != nil {
			status.State = model.RuntimeActivationFailedPreviousRestored
		}
		status.Error = cmdErr(model.ErrExecutionProviderUnavailable, err)
		status.FailurePhase = phase
		s.publishRuntimeStatus(status)
		return err
	}
	_, _, provider := s.separationPrefs()
	if err := s.opts.CommitRuntime(candidate.libraryPath(s.opts.AppDataDir), EffectiveProvider(provider), candidate.webgpuPath(s.opts.AppDataDir)); err != nil {
		return fail(err, model.RuntimeFailureProbe)
	}
	base.State = model.RuntimeActivating
	s.publishRuntimeStatus(base)
	if _, err := activateCandidateRuntime(s.opts.AppDataDir); err != nil {
		return fail(err, model.RuntimeFailureActivate)
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

func (s *Service) installRuntimeWithStatus(ctx context.Context, rt *CatalogRuntime, plugin *CatalogPlugin) error {
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	if s.engineBroken() {
		if err := deleteRuntimeFiles(s.opts.AppDataDir); err != nil {
			return err
		}
	}
	active := readActiveRuntime(s.opts.AppDataDir)
	alreadyInstalled := active.matches(rt)
	state := model.RuntimeDownloading
	if active != nil {
		state = model.RuntimeDownloadingCandidate
	}
	st := model.RuntimeStatus{State: state, TargetTriple: CurrentTargetTriple(), TotalBytes: &rt.ByteSize, Version: rt.Runtime.Version}
	if !alreadyInstalled {
		s.publishRuntimeStatus(st)
	}
	failurePhase := model.RuntimeFailureDownload
	installingPublished := false
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		if total != nil && *total != 0 && done >= *total {
			failurePhase = model.RuntimeFailureInstall
			if !installingPublished && !alreadyInstalled {
				installingPublished = true
				st.State = model.RuntimeInstalling
				st.DownloadedBytes, st.TotalBytes = nil, nil
			}
		}
		s.publishRuntimeStatus(st)
	}
	if _, err := installRuntime(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, plugin, progress); err != nil {
		st.State, st.Error = model.RuntimeFailed, cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		st.FailurePhase = failurePhase
		s.publishRuntimeStatus(st)
		return err
	}
	hadCandidate := readCandidateRuntime(s.opts.AppDataDir) != nil
	if err := s.activatePendingCandidate(); err != nil {
		return err
	}
	if !hadCandidate && readCandidateRuntime(s.opts.AppDataDir) == nil {
		if err := s.probeActiveRuntime(); err != nil {
			return err
		}
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

// engineBroken reports that the installed engine failed to load, so installing
// has to download it again.
func (s *Service) engineBroken() bool {
	s.mu.Lock()
	status := s.runtimeStatus
	s.mu.Unlock()
	return committedRuntimePath() == "" && status.State == model.RuntimeFailed && status.FailurePhase == model.RuntimeFailureProbe
}

// engineInstalled reports a usable engine, loaded or waiting for a restart.
func (s *Service) engineInstalled() bool {
	return !s.engineBroken() && (readActiveRuntime(s.opts.AppDataDir) != nil || readCandidateRuntime(s.opts.AppDataDir) != nil)
}

// PrepareRuntime installs the current separation engine, or updates the
// installed one. Every failure is also published as the runtime status.
func (s *Service) PrepareRuntime(ctx context.Context) error {
	_, rt, plugin, err := s.runtimeArtifact()
	if err != nil {
		status := s.CurrentRuntimeStatus()
		status.State, status.FailurePhase = model.RuntimeFailed, model.RuntimeFailureDownload
		status.Error = cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		s.publishRuntimeStatus(status)
		return err
	}
	return s.installRuntimeWithStatus(ctx, rt, plugin)
}

func (s *Service) RuntimeBootstrapStatus(_ context.Context) (model.RuntimeStatus, error) {
	s.mu.Lock()
	if s.runtimeStatus.State != "" {
		status := s.runtimeStatus
		s.mu.Unlock()
		return status, nil
	}
	s.mu.Unlock()
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil {
		return model.RuntimeStatus{State: model.RuntimeMissing, TargetTriple: CurrentTargetTriple()}, nil
	}
	path := active.libraryPath(s.opts.AppDataDir)
	state := model.RuntimeReady
	if committed := committedRuntimePath(); committed != "" && committed != path {
		state = model.RuntimeCandidateReadyRestartRequired
	}
	return model.RuntimeStatus{State: state, RuntimePath: path, Version: active.Version, ActiveArtifactID: &active.ArtifactID, TargetTriple: CurrentTargetTriple(), RestartRequired: state == model.RuntimeCandidateReadyRestartRequired}, nil
}

func (s *Service) DeleteRuntime(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	err := deleteRuntimeFiles(s.opts.AppDataDir)
	if err == nil {
		s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	}
	return err
}
func (s *Service) RuntimeUpdateReport(context.Context) (model.RuntimeUpdateReport, error) {
	catalog, err := s.fetchCatalog()
	if err != nil {
		return model.RuntimeUpdateReport{}, err
	}
	return s.runtimeUpdateReport(catalog)
}
func (s *Service) runtimeUpdateReport(catalog *VerifiedCatalog) (model.RuntimeUpdateReport, error) {
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return model.RuntimeUpdateReport{}, err
	}
	report := model.RuntimeUpdateReport{Generation: catalog.Generation, ReleaseID: catalog.ReleaseID, TargetTriple: CurrentTargetTriple(), State: model.ModelUpdateNotInstalled, AvailableVersion: rt.Runtime.Version, AvailableBytes: rt.ByteSize}
	if active := readActiveRuntime(s.opts.AppDataDir); active != nil {
		report.State, report.InstalledVersion = model.ModelUpdateAvailable, &active.Version
		report.RestartRequired = true
		if active.upToDate(rt, ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple())) {
			report.State = model.ModelUpdateUpToDate
		}
	}
	if report.State == model.ModelUpdateAvailable || report.State == model.ModelUpdateInstalledWithoutIdentity {
		if status, err := s.RuntimeBootstrapStatus(context.Background()); err == nil && (status.State == model.RuntimeReady || status.State == model.RuntimeActivationFailedPreviousRestored) {
			status.State = model.RuntimeUpdateAvailable
			status.CandidateVersion = &rt.Runtime.Version
			s.publishRuntimeStatus(status)
		}
	}
	return report, nil
}

// applyRuntimeUpdatePolicy performs the one-shot update check main runs
// shortly after startup. Initial runtime installation belongs to bootstrap;
// this worker only handles replacing an existing runtime.
func (s *Service) applyRuntimeUpdatePolicy(ctx context.Context, policy config.UpdatePolicy, catalog *VerifiedCatalog) error {
	if policy == config.UpdateManual {
		return nil
	}
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return err
	}
	plugin := ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple())
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil || active.upToDate(rt, plugin) {
		return nil
	}
	if policy == config.UpdateAutoDownload {
		return s.installRuntimeWithStatus(ctx, rt, plugin)
	}
	status := s.CurrentRuntimeStatus()
	if status.State == model.RuntimeReady {
		status.State = model.RuntimeUpdateAvailable
		status.CandidateVersion = &rt.Runtime.Version
		s.publishRuntimeStatus(status)
	}
	return nil
}

// CheckRuntimeUpdatePolicy fetches the current catalog and applies the
// configured runtime update policy once.
func (s *Service) CheckRuntimeUpdatePolicy(ctx context.Context, policy config.UpdatePolicy) error {
	if policy == config.UpdateManual {
		return nil
	}
	catalog, err := s.stableCatalog()
	if err != nil {
		return err
	}
	return s.applyRuntimeUpdatePolicy(ctx, policy, catalog)
}
