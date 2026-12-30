package sourcehost

import (
	"context"
	"errors"
	"log"
	"time"
)

const (
	registryRefreshInterval = 6 * time.Hour
	maintenanceInterval     = 5 * time.Minute
)

var errSourceInUse = errors.New("source is in use")

// Maintain keeps registries fresh and official sources up to date until ctx
// ends. See ADR 0047 for the updates it may install on its own.
func (h *Host) Maintain(ctx context.Context) {
	ticker := time.NewTicker(maintenanceInterval)
	defer ticker.Stop()
	for {
		h.maintainOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Host) maintainOnce(ctx context.Context) {
	refreshed := false
	if err := h.refreshRegistries(ctx, func(entry registryEntry) bool {
		stale := entry.RefreshedAt == nil || time.Since(time.UnixMilli(int64(*entry.RefreshedAt))) >= registryRefreshInterval
		refreshed = refreshed || stale
		return stale
	}); err != nil && ctx.Err() == nil {
		log.Printf("openkara: source registry refresh failed: %v", err)
	}
	h.installOfficialUpdates(ctx)
	if refreshed {
		h.publishSnapshots(ctx)
	}
}

// publishSnapshots shows newly listed versions of the installed sources.
func (h *Host) publishSnapshots(ctx context.Context) {
	sources, err := h.ListSources(ctx)
	if err != nil || h.onSnapshot == nil {
		return
	}
	for _, source := range sources {
		h.onSnapshot(source)
	}
}

// sourceInUseLocked reports work that replacing the source's engine would
// break: a running request, or a sign-in the user has not finished.
func (h *Host) sourceInUseLocked(sourceID string) bool {
	if p := h.runtimes[sourceID]; p != nil && (p.pendingCount.Load() != 0 || p.inFlightRequests.Load() != 0) {
		return true
	}
	now := time.Now()
	for key, challenge := range h.signInChallenges {
		if key.sourceID == sourceID && challenge.state == signInChallengePending && (!challenge.hasExpiry || now.Before(challenge.expiresAt)) {
			return true
		}
	}
	return false
}

type officialUpdate struct{ sourceID, registryID, packageID, version string }

func (h *Host) officialUpdates() []officialUpdate {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var updates []officialUpdate
	for sourceID, stored := range h.state.Sources {
		if !stored.Enabled || stored.Active == nil || stored.PinnedVersion != nil || h.installCancels[sourceID] != nil || h.sourceInUseLocked(sourceID) {
			continue
		}
		registry, pkg := h.findPackageLocked(stored.RegistryID, stored.PackageID)
		if registry == nil || !registry.Official {
			continue
		}
		next := h.selectVersion(pkg, nil)
		if next == nil || compareVersions(next.Version, stored.Active.Manifest.Version) <= 0 || h.failedInstalls[sourceID] == next.Version {
			continue
		}
		if origins, capabilities := addedDeclarations(&stored.Active.Manifest, next); len(origins) > 0 || len(capabilities) > 0 {
			continue
		}
		updates = append(updates, officialUpdate{sourceID, stored.RegistryID, stored.PackageID, next.Version})
	}
	return updates
}

func (h *Host) installOfficialUpdates(ctx context.Context) {
	for _, update := range h.officialUpdates() {
		err := h.installPackage(ctx, update.registryID, update.packageID, update.version, nil, true)
		if err != nil && ctx.Err() == nil && !errors.Is(err, errSourceInUse) {
			log.Printf("openkara: update of source %s to %s failed: %v", update.sourceID, update.version, err)
		}
	}
}
