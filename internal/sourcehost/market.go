package sourcehost

import (
	"context"
	"sort"

	"github.com/thedavidweng/openkara/internal/model"
)

func capabilitiesOf(manifest *model.SourceManifest) model.SourceCapabilities {
	if manifest == nil {
		return model.SourceCapabilities{}
	}
	set := map[string]bool{}
	for _, capability := range manifest.Capabilities {
		set[capability] = true
	}
	return model.SourceCapabilities{
		SignIn:       len(manifest.Authentication) > 0,
		Browse:       set["liked_tracks"] || set["playlists"] || set["track_details"],
		Import:       set["import"] || set["media_resolve"],
		ResolveVideo: set["resolve_video"] || set["video"],
	}
}

func (h *Host) manifestCompatible(manifest *model.SourceManifest) bool {
	return manifest != nil &&
		protocolSupported(manifest.Protocol.Majors) &&
		manifest.Protocol.MinimumMinor <= protocolMinor &&
		manifest.Runtime.Kind == runtimeKind &&
		manifest.Runtime.Major == runtimeMajor &&
		compareVersions(hostVersion, manifest.MinimumHostVersion) >= 0 &&
		h.allCapabilitiesSupported(manifest.Capabilities)
}

func replacementRequired() *model.HostError {
	return &model.HostError{Code: "replacement_required", Message: "This source used the retired Node runtime and was removed. Add a Source Registry, install its replacement, and sign in again."}
}

func (h *Host) streamingSourceLocked(sourceID string, stored storedSource) model.StreamingSource {
	out := model.StreamingSource{SourceID: sourceID, OwnerBinding: stored.OwnerBinding, Enabled: stored.Enabled, PinnedVersion: stored.PinnedVersion, State: model.SourceNotInstalled}
	if stored.RegistryID != "" {
		out.RegistryID = &stored.RegistryID
	}
	if stored.PackageID != "" {
		out.PackageID = &stored.PackageID
	}
	if stored.Active != nil {
		manifest := cloneJSON(stored.Active.Manifest)
		out.Manifest = &manifest
		out.Name = manifest.Name
		out.Description = manifest.Description
		out.License = manifest.License
		out.InstalledVersion = &manifest.Version
		out.Capabilities = capabilitiesOf(&manifest)
		compatible := h.manifestCompatible(&manifest)
		_, entryErr := manifestEntryPath(stored.Active.PackageDir, manifest.Entry)
		out.State = model.SourceReady
		out.Loaded = compatible && entryErr == nil
		out.Running = compatible && h.runtimes[sourceID] != nil
		if !compatible {
			out.State = model.SourceUpdateRequired
			out.Running = false
		}
		if !stored.Enabled {
			out.State = model.SourceDisabled
			out.Running = false
		}
	}
	if stored.Staged != nil {
		version := stored.Staged.Manifest.Version
		out.StagedVersion = &version
		out.State = model.SourceWaitingForIdle
	}
	if entry, pkg := h.findPackageLocked(stored.RegistryID, stored.PackageID); entry != nil && pkg != nil {
		if out.Name == "" {
			out.Name = pkg.Name
			out.Description = pkg.Description
			out.License = pkg.License
		}
		if selected := h.selectVersion(pkg, nil); selected != nil {
			out.AvailableVersion = &selected.Version
		}
	}
	if stored.Retired != nil {
		if out.Name == "" {
			out.Name = stored.Retired.Name
		}
		if stored.PackageID == "" {
			out.State = model.SourceUpdateRequired
			out.Loaded = false
			out.Running = false
			out.LastError = replacementRequired()
		}
	}
	if install, installing := h.installingPackages[sourceID]; installing {
		out.State = model.SourceInstalling
		out.RegistryID = &install.RegistryID
		out.PackageID = &install.Package.PackageID
		out.OwnerBinding = "registry:" + install.RegistryID + "/" + install.Package.PackageID
		if out.Name == "" {
			out.Name = install.Package.Name
			out.Description = install.Package.Description
			out.License = install.Package.License
		}
		if progress, ok := h.installProgress[sourceID]; ok {
			copy := progress
			out.Progress = &copy
		}
	}
	return out
}

func (h *Host) ListSources(ctx context.Context) ([]model.StreamingSource, error) {
	h.mu.RLock()
	builtins := make([]BuiltinSource, 0, len(h.builtins))
	for _, b := range h.builtins {
		builtins = append(builtins, b)
	}
	seen := map[string]bool{}
	for id := range h.state.Sources {
		seen[id] = true
	}
	for id := range h.installingPackages {
		seen[id] = true
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]model.StreamingSource, 0, len(ids)+len(builtins))
	for _, id := range ids {
		out = append(out, h.streamingSourceLocked(id, h.state.Sources[id]))
	}
	h.mu.RUnlock()
	for _, b := range builtins {
		desc := b.Descriptor(ctx)
		if !desc.Enabled {
			continue
		}
		desc.BuiltIn = true
		out = append(out, desc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SourceID < out[j].SourceID })
	return out, nil
}

func (h *Host) MarketEntries(ctx context.Context) ([]model.SourceMarketEntry, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []model.SourceMarketEntry
	for _, entry := range h.state.Registries {
		if entry.Document == nil {
			continue
		}
		for _, pkg := range entry.Document.Packages {
			item := model.SourceMarketEntry{RegistryID: entry.RegistryID, PackageID: pkg.PackageID, SourceID: pkg.SourceID, Name: pkg.Name, Description: pkg.Description, License: pkg.License}
			for _, version := range pkg.Versions {
				item.Versions = append(item.Versions, model.MarketVersion{Version: version.Version, Size: version.Size, ResourceOrigins: append([]string(nil), version.ResourceOrigins...), MediaOrigins: append([]string(nil), version.MediaOrigins...), Capabilities: append([]string(nil), version.Capabilities...), OptionalCapabilities: append([]string(nil), version.OptionalCapabilities...)})
			}
			if selected := h.selectVersion(&pkg, nil); selected != nil {
				item.InstallableVersion = &selected.Version
			} else {
				for _, version := range pkg.Versions {
					if item.RequiredHostVersion == nil || compareVersions(version.MinimumHostVersion, *item.RequiredHostVersion) < 0 {
						v := version.MinimumHostVersion
						item.RequiredHostVersion = &v
					}
				}
			}
			expectedOwner := "registry:" + entry.RegistryID + "/" + pkg.PackageID
			if stored, ok := h.state.Sources[pkg.SourceID]; ok && stored.RegistryID == entry.RegistryID && stored.PackageID == pkg.PackageID && stored.OwnerBinding == expectedOwner && stored.Active != nil {
				item.Installed = &model.MarketInstall{Version: stored.Active.Manifest.Version, PinnedVersion: stored.PinnedVersion}
				if stored.PinnedVersion == nil {
					if selected := h.selectVersion(&pkg, nil); selected != nil && compareVersions(selected.Version, stored.Active.Manifest.Version) > 0 {
						addedOrigins, addedCapabilities := addedDeclarations(&stored.Active.Manifest, selected)
						item.Update = &model.MarketUpdate{Version: selected.Version, AddedOrigins: addedOrigins, AddedCapabilities: addedCapabilities, RequiresConsent: len(addedOrigins) > 0 || len(addedCapabilities) > 0}
					}
				}
			}
			out = append(out, item)
		}
	}
	return out, nil
}

func addedDeclarations(current *model.SourceManifest, candidate *registryVersion) ([]string, []string) {
	held := map[string]bool{}
	for _, origin := range current.ResourceOrigins {
		held[origin] = true
	}
	for _, origin := range current.MediaOrigins {
		held[origin] = true
	}
	seenOrigins := map[string]bool{}
	var origins []string
	for _, origin := range append(append([]string(nil), candidate.ResourceOrigins...), candidate.MediaOrigins...) {
		if !held[origin] && !seenOrigins[origin] {
			seenOrigins[origin] = true
			origins = append(origins, origin)
		}
	}
	heldCaps := map[string]bool{}
	for _, capability := range current.Capabilities {
		heldCaps[capability] = true
	}
	var caps []string
	for _, capability := range candidate.Capabilities {
		if !heldCaps[capability] {
			caps = append(caps, capability)
		}
	}
	return origins, caps
}
