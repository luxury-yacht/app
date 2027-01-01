package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// refresh_spill.go wires the querypage maintained-store spill into the governor's
// Cold/re-warm lifecycle: a Cold cluster's stores are flushed to disk before its heap is
// reclaimed (spillClusterStores, from teardownClusterSubsystem), and a re-warm re-paints
// the freshly-built stores from disk before the reflectors feed (restoreClusterSpill, from
// buildRefreshSubsystemForSelection), then reconciles them once the subsystem syncs. The spill is
// transient cache (re-warm speed only, never user data). It is kept across restarts while
// its format matches this build (resetSpillRootForFormat), so a changed projection must
// bump spillProjectionSchema.

// spillRootDir is the directory under which each cluster's spill files live. It sits under
// the user cache dir (transient data). Tests override the coordinator spillRoot.
func (a *RefreshCoordinator) spillRootDir() (string, error) {
	if a.spillRoot != "" {
		return a.spillRoot, nil
	}
	base, err := a.preferences.cacheDirPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "spill"), nil
}

// apiServerIdentity names the API server a client reads. A cluster ID is only the
// kubeconfig path and context, so it does not change when that context is pointed at
// another server or the cluster behind it is recreated (a new certificate authority).
func apiServerIdentity(config *rest.Config) string {
	if config == nil {
		return ""
	}
	authority := config.CAData
	if len(authority) == 0 && config.CAFile != "" {
		authority, _ = os.ReadFile(config.CAFile)
	}
	return config.Host + "\n" + string(authority)
}

// clusterSpillDir is the spill directory for what one API server supplied to a cluster.
// Both names are hashed so an arbitrary identifier is filesystem-safe and one cluster's
// files never collide with another's.
func (a *RefreshCoordinator) clusterSpillDir(clusterID, apiServer string) (string, error) {
	root, err := a.spillRootDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, hashDirName(clusterID), hashDirName(apiServer)), nil
}

// discardOtherServersSpill deletes what the cluster saved from any other API server, so
// that a kubeconfig whose server keeps changing does not fill the disk. Best-effort.
func (a *RefreshCoordinator) discardOtherServersSpill(clusterID, apiServer string) {
	current, err := a.clusterSpillDir(clusterID, apiServer)
	if err != nil {
		return
	}
	saved, _ := os.ReadDir(filepath.Dir(current))
	for _, entry := range saved {
		if entry.Name() != filepath.Base(current) {
			_ = os.RemoveAll(filepath.Join(filepath.Dir(current), entry.Name()))
		}
	}
}

// clusterIngestSpillDir is the per-cluster directory for the ingest stores' Bundle spill — a
// subdir of clusterSpillDir, so the stage-2 format-version guard (which clears the whole spill
// root on an app upgrade) covers it too, keeping the maintained and ingest spills in lockstep.
func (a *RefreshCoordinator) clusterIngestSpillDir(clusterID, apiServer string) (string, error) {
	dir, err := a.clusterSpillDir(clusterID, apiServer)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ingest"), nil
}

// hashDirName renders a stable, filesystem-safe directory name for an identifier.
func hashDirName(identifier string) string {
	sum := sha256.Sum256([]byte(identifier))
	return hex.EncodeToString(sum[:8])
}

// spillFormatMarkerFile names the file at the spill root that records the spill format the
// existing spill files were written with, so an app upgrade that changes a row struct does
// not restore incompatible rows.
const spillFormatMarkerFile = "format-version"

// resetSpillRoot unconditionally clears the spill root. It is the discard primitive
// resetSpillRootForFormat uses; best-effort, since the spill is transient cache.
func (a *RefreshCoordinator) resetSpillRoot() {
	if a == nil {
		return
	}
	root, err := a.spillRootDir()
	if err != nil || root == "" {
		return
	}
	_ = os.RemoveAll(root)
}

// Bump when retained projections change, even if old bundles can still
// decode. A resumed watch will not replace unchanged objects.
const spillProjectionSchema = "8"

func (a *RefreshCoordinator) spillFormatVersion() string {
	version := a.spillFormat
	if version == "" {
		version = Version
	}
	return version + "/projections-" + spillProjectionSchema
}

// resetSpillRootForFormat is the session-start spill policy (Tier 2.5 stage 2): if the spill
// root's recorded format matches this build's, the previous session's spill is KEPT so the
// initial cluster build can re-paint from disk before any network call (cross-restart
// warm-paint); otherwise — a missing marker (first run) or a format change (upgrade) — the
// spill is discarded and the current format stamped, so incompatible rows are never restored.
// Any residual decode mismatch within a version is still skipped per-store on restore, so
// this guard is the proactive layer, not the only safety. Best-effort.
func (a *RefreshCoordinator) resetSpillRootForFormat() {
	if a == nil {
		return
	}
	root, err := a.spillRootDir()
	if err != nil || root == "" {
		return
	}
	marker := filepath.Join(root, spillFormatMarkerFile)
	current := a.spillFormatVersion()
	if existing, rerr := os.ReadFile(marker); rerr == nil && string(existing) == current {
		return // compatible spill from a previous session — keep it for cross-restart warm-paint
	}
	a.resetSpillRoot()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(marker, []byte(current), 0o644)
}

// spillClusterStores flushes a cluster's maintained stores to its spill directory before
// its heap is reclaimed on Cold, so a re-warm can re-paint them fast. Best-effort: a spill
// failure must not block teardown (the cluster simply re-syncs from scratch on re-warm).
func (a *RefreshCoordinator) spillClusterStores(clusterID string, subsystem *system.Subsystem) {
	if a == nil || subsystem == nil || subsystem.Registry == nil {
		return
	}
	dir, err := a.clusterSpillDir(clusterID, subsystem.APIServer)
	if err != nil {
		return
	}
	if err := subsystem.Registry.SpillMaintainedStores(dir); err != nil && a.logger != nil {
		a.logger.Warn(fmt.Sprintf("spill maintained stores for cluster %s: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
}

// errSavedDataReset reports a factory reset that came while a cluster was moved to its files.
var errSavedDataReset = errors.New("the saved data was reset")

// spillUnlessReset writes data of a cluster that is being stopped or cooled. A factory reset
// since the epoch was read has deleted all saved data, and this must not come back.
func (a *RefreshCoordinator) spillUnlessReset(epoch uint64, spill func()) {
	a.spillMu.RLock()
	defer a.spillMu.RUnlock()
	if a.spillEpoch.Load() == epoch {
		spill()
	}
}

// restoreClusterSpill re-paints a freshly built subsystem from its cluster's last spill,
// BEFORE the manager starts feeding, so the views are instant. The maintained stores restore
// first; the ingest stores follow, restoring only partitions whose access is confirmed and
// setting each kind's resume RV so Start resumes its watch with a delta instead of a full
// re-LIST. The ingest restore also tells every sink that restored state of its own which
// namespaces it may keep, and a published generation can serve before Start, so the two run
// together or not at all. Restored rows may be stale; they are reconciled after the
// subsystem syncs (ReconcileMaintainedStores) and by the reflectors' first lists.
// Best-effort: a missing or corrupt spill just means a cold (blank-until-synced) start.
func (a *RefreshCoordinator) restoreClusterSpill(ctx context.Context, clusterID string, subsystem *system.Subsystem) error {
	if a == nil || subsystem == nil || subsystem.Registry == nil || subsystem.IngestManager == nil {
		return ctx.Err()
	}
	dir, err := a.clusterSpillDir(clusterID, subsystem.APIServer)
	if err != nil {
		return ctx.Err()
	}
	ingestDir, err := a.clusterIngestSpillDir(clusterID, subsystem.APIServer)
	if err != nil {
		return ctx.Err()
	}
	if err := subsystem.Registry.RestoreMaintainedStores(ctx, dir); err != nil && ctx.Err() == nil && a.logger != nil {
		a.logger.Warn(fmt.Sprintf("restore maintained stores for cluster %s: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
	return subsystem.IngestManager.RestoreStores(ctx, ingestDir)
}

// spillClusterIngestStores flushes a cluster's ingest stores (the projected Bundles + their
// per-GVR resourceVersion) on Cold, so a re-warm can resume each watch from the persisted RV
// (delta) instead of a full re-LIST. Best-effort: a failure just means that kind full-syncs.
func (a *RefreshCoordinator) spillClusterIngestStores(clusterID string, subsystem *system.Subsystem) {
	if a == nil || subsystem == nil || subsystem.IngestManager == nil {
		return
	}
	dir, err := a.clusterIngestSpillDir(clusterID, subsystem.APIServer)
	if err != nil {
		return
	}
	if err := subsystem.IngestManager.SpillStores(dir); err != nil && a.logger != nil {
		a.logger.Warn(fmt.Sprintf("spill ingest stores for cluster %s: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
}

// clusterCooledMmapDir is the per-cluster directory the cooled maintained stores' mmap column
// files live in. It is a subdir of clusterSpillDir, so the stage-2 format-version guard (which
// clears the whole spill root on app upgrade) covers it too, and it never collides with the
// columnar warm-paint spill files in the parent directory.
func (a *RefreshCoordinator) clusterCooledMmapDir(clusterID, apiServer string) (string, error) {
	dir, err := a.clusterSpillDir(clusterID, apiServer)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cooled"), nil
}

// setCooledClosers records the mmap closers for the current generation so the re-warm/teardown path
// can release the mappings exactly once. Guarded by cooledMu.
func (a *RefreshCoordinator) setCooledClosers(subsystem *system.Subsystem, closers []func() error) {
	if a == nil || subsystem == nil {
		return
	}
	a.cooledMu.Lock()
	defer a.cooledMu.Unlock()
	if a.cooledMmapClosers == nil {
		a.cooledMmapClosers = make(map[*system.Subsystem][]func() error)
	}
	a.cooledMmapClosers[subsystem] = append(a.cooledMmapClosers[subsystem], closers...)
}

// takeCooledClosers removes and returns a cooled cluster's mmap closers, returning nil after
// the first call — so a re-warm followed by a teardown (or vice versa) closes each mapping
// exactly once and never double-unmaps. Guarded by cooledMu.
func (a *RefreshCoordinator) takeCooledClosers(subsystem *system.Subsystem) []func() error {
	if a == nil || subsystem == nil {
		return nil
	}
	a.cooledMu.Lock()
	defer a.cooledMu.Unlock()
	closers := a.cooledMmapClosers[subsystem]
	delete(a.cooledMmapClosers, subsystem)
	return closers
}

// closeCooledClosers takes and runs a generation's mmap closers (a no-op if it was never
// cooled or already re-warmed). Each store-level closer waits for any in-flight Query and
// unmaps once, so this is safe to call only AFTER the cooled subsystem is unrouted (no new
// Build can reach the mmap stores). Best-effort: a closer error is logged, not propagated.
func (a *RefreshCoordinator) closeCooledClosers(clusterID string, subsystem *system.Subsystem) {
	for _, closer := range a.takeCooledClosers(subsystem) {
		if closer == nil {
			continue
		}
		if err := closer(); err != nil && a.logger != nil {
			a.logger.Warn(fmt.Sprintf("close cooled mmap for cluster %s: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		}
	}
}
