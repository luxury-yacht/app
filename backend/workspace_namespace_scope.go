package backend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/util/validation"
)

// Per-cluster namespace scope ("accessible namespaces",
// docs/architecture/namespace-scope.md). The scope is persisted in the Clusters
// section of settings.json keyed by clusterId and, when non-empty, makes all
// namespaced data paths for that cluster run per-namespace instead of
// cluster-wide.

// GetClusterAllowedNamespaces returns the persisted namespace scope for the
// cluster in the order the user saved it. Empty means no scope.
func (a *WorkspaceCoordinator) GetClusterAllowedNamespaces(clusterID string) ([]string, error) {
	if clusterID == "" {
		return nil, fmt.Errorf("clusterID is required")
	}
	return a.preferences.clusterAllowedNamespaces(clusterID)
}

// SetClusterAllowedNamespaces validates, normalizes, and persists the
// namespace scope for one cluster, then requests a rebuild of that cluster's
// refresh subsystem when the scope's namespace SET changed — reordering
// persists but does not rebuild. It returns the normalized list. An
// empty/nil list clears the scope. The whole batch is rejected on the first
// invalid name: nothing is persisted and no rebuild is requested.
func (a *WorkspaceCoordinator) SetClusterAllowedNamespaces(clusterID string, namespaces []string) ([]string, error) {
	if clusterID == "" {
		return nil, fmt.Errorf("clusterID is required")
	}
	normalized, err := normalizeAllowedNamespaces(namespaces)
	if err != nil {
		return nil, err
	}

	previous, err := a.preferences.saveClusterAllowedNamespaces(clusterID, normalized)
	if err != nil {
		return nil, err
	}
	scopeChanged := !equalStringSets(previous, normalized)

	// Persist BEFORE rebuilding so the rebuilt subsystem reads the new scope.
	if scopeChanged {
		a.requestClusterScopeRebuild(clusterID)
	}
	return normalized, nil
}

func clusterSettingsSectionEmpty(section settingsClusterSection) bool {
	return section.CostProvider == "" && len(section.AllowedNamespaces) == 0 &&
		(section.Attention == nil ||
			(len(section.Attention.ObjectFindings) == 0 && len(section.Attention.FindingTypes) == 0))
}

// requestClusterScopeRebuild rebuilds one cluster's refresh subsystem so a
// changed namespace scope takes effect. It runs in the cluster's operation
// slot, like auth recovery, and rapid successive edits coalesce: while a rebuild is
// QUEUED, further requests are dropped — the queued rebuild reads the latest
// persisted scope; once it STARTS, the next edit queues a fresh one. The
// rebuild recreates the permission checker, so the SSAR cache resets with
// it. A cluster that is not currently connected has nothing to rebuild; its
// persisted scope applies on the next connect.
func (a *WorkspaceCoordinator) requestClusterScopeRebuild(clusterID string) {
	if a.requestClusterScopeRebuildFn != nil {
		a.requestClusterScopeRebuildFn(clusterID)
		return
	}
	if a.clusterRuntime.clusterClientsForID(clusterID) == nil {
		return
	}
	if !a.tryQueueScopeRebuild(clusterID) {
		return
	}
	a.runSelectionWorkInBackground(fmt.Sprintf("cluster-scope-rebuild:%s", a.clusterRuntime.clusterLabelForID(clusterID)), func() error {
		started := sync.OnceFunc(func() { a.markScopeRebuildStarted(clusterID) })
		// Closing the tab can end a rebuild that has not started.
		defer started()
		return a.clusterRuntime.runQueuedClusterOperation(a.CtxOrBackground(), clusterID, func(opCtx context.Context) error {
			// From here on this rebuild may already be reading the previous
			// scope, so a new edit must queue a fresh rebuild.
			started()
			if err := opCtx.Err(); err != nil {
				return err
			}
			a.performClusterScopeRebuild(opCtx, clusterID)
			return opCtx.Err()
		})
	})
}

// tryQueueScopeRebuild reports whether the caller should enqueue a scope
// rebuild for the cluster: false while one is already queued (the pending
// rebuild will read the caller's just-persisted scope anyway).
func (a *WorkspaceCoordinator) tryQueueScopeRebuild(clusterID string) bool {
	_, alreadyQueued := a.scopeRebuildQueued.LoadOrStore(clusterID, struct{}{})
	return !alreadyQueued
}

// markScopeRebuildStarted releases the cluster's queued slot at rebuild
// start, so edits landing mid-rebuild queue a fresh one.
func (a *WorkspaceCoordinator) markScopeRebuildStarted(clusterID string) {
	a.scopeRebuildQueued.Delete(clusterID)
}

// performClusterScopeRebuild tears down and rebuilds the cluster's subsystem
// (the kubeconfig-change pattern), then emits cluster:scope:changed so the
// frontend restarts the cluster's streams and refetches its domains — without
// this event the sidebar would keep serving the pre-rebuild snapshot (the
// namespaces list would never show a newly added scope entry).
func (a *WorkspaceCoordinator) performClusterScopeRebuild(ctx context.Context, clusterID string) {
	a.refresh.teardownClusterSubsystem(clusterID)
	a.refresh.rebuildClusterSubsystem(ctx, clusterID)
	if errors.Is(ctx.Err(), context.Canceled) {
		// The tab was closed, and a revision would outlive it.
		return
	}
	a.clusterWorkspace.incrementClusterScopeRevision(clusterID)
	a.emitEvent(clusterScopeChangedEventName, ClusterScopeChangedEvent{ClusterID: clusterID})
}

// normalizeAllowedNamespaces trims entries, drops empties, dedupes while
// preserving first-seen order, and rejects any name that is not a valid
// DNS-1123 label (the namespace name grammar).
func normalizeAllowedNamespaces(namespaces []string) ([]string, error) {
	normalized := make([]string, 0, len(namespaces))
	seen := make(map[string]struct{}, len(namespaces))
	for _, raw := range namespaces {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
			return nil, fmt.Errorf("invalid namespace name %q: %s", name, strings.Join(errs, "; "))
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		normalized = append(normalized, name)
	}
	return normalized, nil
}

// equalStringSets reports whether two already-deduplicated slices contain the
// same members regardless of order.
func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	members := make(map[string]struct{}, len(a))
	for _, s := range a {
		members[s] = struct{}{}
	}
	for _, s := range b {
		if _, ok := members[s]; !ok {
			return false
		}
	}
	return true
}
