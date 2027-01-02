package appwindow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/luxury-yacht/app/internal/panelwindow"
)

const errClusterRendererChanged panelwindow.WorkspaceConflict = "a window changed while closing the cluster. Try again."

type clusterPanelClose struct {
	id, caller, clusterID string
	windows               []string
	// The windows whose renderers can answer. The others have no guard to
	// run, and close with the cluster.
	asked   []string
	waiting map[string]struct{}
	answer  chan bool
	revoke  context.CancelCauseFunc
}

// CloseClusterView runs after the app renderer guards and flushes its
// docked panels. A duplicate app view retains the shared panel workspace.
func (r *Registry) CloseClusterView(ctx context.Context, caller, clusterID string, page int64) (bool, error) {
	if caller == "" {
		return false, fmt.Errorf("cluster close source is missing")
	}
	ctx, revoke := context.WithCancelCause(ctx)
	defer revoke(nil)
	pending, err := r.beginClusterPanelClose(caller, clusterID, revoke)
	if err != nil {
		return false, err
	}
	defer r.finishClusterPanelClose(pending)
	if !r.workspace.IsWorkspacePage(caller, page) {
		return false, panelwindow.ErrStaleWorkspaceEdit
	}
	allowed, err := r.awaitClusterPanelClose(ctx, pending)
	if errors.Is(err, errClusterRendererChanged) {
		return false, nil
	}
	if err != nil || !allowed {
		return false, err
	}
	return r.commitClusterPanelClose(ctx, pending, page)
}

// Search path edits and Factory Reset remove every view of a cluster.
// Include all app windows and floating panels because the caller has
// not checked its own dock yet.
func (r *Registry) guardClusterRemoval(ctx context.Context, clusterID string, revoke context.CancelCauseFunc) (func(), error) {
	pending, err := r.beginClusterPanelClose("", clusterID, revoke)
	if err != nil {
		return nil, err
	}
	release := func() { r.finishClusterPanelClose(pending) }
	allowed, err := r.awaitClusterPanelClose(ctx, pending)
	if err != nil || !allowed {
		release()
		if err == nil {
			err = panelwindow.WorkspaceConflict("save or discard pending edits and finish active panel operations before closing these clusters")
		}
		return nil, err
	}
	return release, nil
}

func (r *Registry) hasOtherClusterAppView(caller, clusterID string) bool {
	for _, name := range r.lifecycle.Names() {
		if name != caller && r.windowHasCluster(name, clusterID) {
			return true
		}
	}
	return false
}

func (r *Registry) validateClusterPanelClose(caller, clusterID string) error {
	if caller != "" && (!r.lifecycle.Contains(caller) || !r.windowHasCluster(caller, clusterID)) {
		return fmt.Errorf("cluster close source is not live")
	}
	for _, transfer := range r.clusterTransfers.all() {
		if transfer.event.Request.ClusterID == clusterID {
			return fmt.Errorf("cluster has a pending view transfer")
		}
	}
	for _, name := range r.panels.Names(clusterID) {
		if r.panels.State(name) != PanelWindowStateLive {
			return fmt.Errorf("cluster panel window is still transferring")
		}
	}
	return nil
}

func (r *Registry) clusterCloseWindows(caller, clusterID string) []string {
	if caller != "" {
		if r.hasOtherClusterAppView(caller, clusterID) {
			return nil
		}
		return r.panels.Names(clusterID)
	}
	windows := r.panels.Names(clusterID)
	for _, name := range r.lifecycle.Names() {
		if r.windowHasCluster(name, clusterID) {
			windows = append(windows, name)
		}
	}
	return windows
}

func (r *Registry) beginClusterPanelClose(caller, clusterID string, revoke context.CancelCauseFunc) (*clusterPanelClose, error) {
	r.workspaceMu.Lock()
	defer r.workspaceMu.Unlock()
	r.admissionMu.Lock()
	defer r.admissionMu.Unlock()
	if err := r.validateClusterPanelClose(caller, clusterID); err != nil {
		return nil, err
	}
	windows := r.clusterCloseWindows(caller, clusterID)
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	// A workspace switch owns the windows and the panel directory while it
	// runs; it checks for a cluster close under this same lock (beginRestore).
	if r.replacingWorkspaceLayout() {
		return nil, panelwindow.ErrWorkspaceSwitching
	}
	for _, pending := range r.clusterPanelCloses {
		if pending.clusterID == clusterID {
			return nil, fmt.Errorf("cluster close is already pending")
		}
	}
	r.nextClusterClose++
	pending := &clusterPanelClose{
		id: fmt.Sprintf("cluster-close-%d", r.nextClusterClose), caller: caller, clusterID: clusterID,
		windows: windows, waiting: make(map[string]struct{}), answer: make(chan bool, 1), revoke: revoke,
	}
	for _, name := range pending.windows {
		if _, ready := r.panelWorkspaceReady[name]; ready {
			pending.asked = append(pending.asked, name)
			pending.waiting[name] = struct{}{}
		}
	}
	if r.clusterPanelCloses == nil {
		r.clusterPanelCloses = make(map[string]*clusterPanelClose)
	}
	r.clusterPanelCloses[pending.id] = pending
	return pending, nil
}

func (r *Registry) awaitClusterPanelClose(ctx context.Context, pending *clusterPanelClose) (bool, error) {
	for _, name := range pending.asked {
		event := panelwindow.ClusterPanelCloseEvent{TransactionID: pending.id, WindowName: name, ClusterID: pending.clusterID}
		if !r.emitWindowEvent(name, panelwindow.ClusterPanelCloseRequestedEventName, event) {
			return false, fmt.Errorf("cluster panel window %q is unavailable", name)
		}
	}
	if len(pending.asked) == 0 {
		return true, context.Cause(ctx)
	}
	var timeout <-chan time.Time
	if r.clusterCloseTimeout > 0 {
		timer := time.NewTimer(r.clusterCloseTimeout)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case allowed := <-pending.answer:
		return allowed, context.Cause(ctx)
	case <-ctx.Done():
		return false, context.Cause(ctx)
	case <-timeout:
		return false, fmt.Errorf("cluster panel close timed out")
	}
}

func (r *Registry) AcknowledgeClusterPanelClose(windowName, transactionID string, allowed bool) error {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	pending := r.clusterPanelCloses[transactionID]
	if pending == nil {
		return fmt.Errorf("cluster close acknowledgement is stale")
	}
	if _, waiting := pending.waiting[windowName]; !waiting {
		return fmt.Errorf("window is not awaiting cluster close")
	}
	delete(pending.waiting, windowName)
	if !allowed || len(pending.waiting) == 0 {
		select {
		case pending.answer <- allowed:
		default:
		}
	}
	return nil
}

// A page's approval holds only while that page keeps its guard mounted.
// Revoke even a queued unanimous answer before exposing replacement readiness.
func (r *Registry) revokeClusterPanelClosesLocked(windowName string) {
	for _, pending := range r.clusterPanelCloses {
		if pending.caller == windowName || slices.Contains(pending.windows, windowName) {
			pending.revoke(errClusterRendererChanged)
		}
	}
}

func (r *Registry) commitClusterPanelClose(ctx context.Context, pending *clusterPanelClose, page int64) (bool, error) {
	// A workspace switch has taken over the windows and the panel directory.
	// Removing the cluster now would delete what the switch placed for it.
	if r.replacingWorkspaceLayout() {
		return false, panelwindow.ErrWorkspaceSwitching
	}
	r.workspaceMu.Lock()
	err := r.validateClusterPanelClose(pending.caller, pending.clusterID)
	shared := r.hasOtherClusterAppView(pending.caller, pending.clusterID)
	current := r.panels.Names(pending.clusterID)
	r.workspaceMu.Unlock()
	if err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, nil
	}
	if !shared && !slices.Equal(current, pending.windows) {
		return false, fmt.Errorf("cluster panel windows changed during close")
	}
	// Join the selection queue before releasing any panel or reference.
	// The queued commit checks this page and the still-mounted approvals.
	request := panelwindow.ClusterViewClose{WindowName: pending.caller, ClusterID: pending.clusterID, Page: page, Shared: shared}
	if err := r.backend.CloseClusterView(ctx, request); err != nil {
		if errors.Is(err, panelwindow.ErrStaleWorkspaceEdit) {
			return false, nil
		}
		return false, err
	}
	if !shared {
		r.closeLastViewPanels(pending)
	}
	return true, nil
}

func (r *Registry) closeLastViewPanels(pending *clusterPanelClose) {
	// Native destruction can synchronously enter lifecycle hooks. Hold neither
	// the workspace mutex nor the acknowledgement mutex while closing windows.
	// A window whose renderer cannot answer can be closed by its own close
	// button meanwhile; it is then one fewer to close, not a failure that
	// leaves the cluster half closed.
	for _, name := range pending.windows {
		_, err := r.closePanelWindow(name)
		r.reportPanelLifecycleError(err, "close panel for removed cluster view")
	}
	r.workspaceMu.Lock()
	r.workspace.RemoveCluster(pending.clusterID)
	r.workspaceMu.Unlock()
	r.releaseUnusedPanelWorkspace(pending.clusterID)
	r.emitWorkspaceChanged(pending.clusterID)
}

func (r *Registry) finishClusterPanelClose(pending *clusterPanelClose) {
	r.closeMu.Lock()
	delete(r.clusterPanelCloses, pending.id)
	r.closeMu.Unlock()
	for _, name := range pending.windows {
		r.emitWindowEvent(name, panelwindow.ClusterPanelCloseSettledEventName, panelwindow.ClusterPanelCloseEvent{
			TransactionID: pending.id, WindowName: name, ClusterID: pending.clusterID,
		})
	}
}
