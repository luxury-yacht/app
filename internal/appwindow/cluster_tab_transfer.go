package appwindow

import (
	"errors"
	"fmt"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/wailsapp/wails/v3/pkg/application"
	"slices"
)

type clusterViewTransfer struct {
	event         panelwindow.ClusterTabTransferEvent
	createdTarget bool
	revoked       bool
	// release cancels the directory move begun at acceptance. Every cluster
	// transfer ends in removeClusterTransferLocked, so its panels cannot be pinned.
	release func()
}

func (r *Registry) RequestClusterTabTransfer(caller string, request panelwindow.ClusterTabTransferRequest) error {
	r.clusterTransferMu.Lock()
	defer r.clusterTransferMu.Unlock()
	if r.replacingWorkspaceLayout() {
		return panelwindow.ErrWorkspaceSwitching
	}
	r.workspaceMu.Lock()
	defer r.workspaceMu.Unlock()
	if err := r.validateClusterTabRequest(caller, request); err != nil {
		return err
	}
	transfer, err := r.reserveClusterTransferLocked(request)
	if err != nil {
		return err
	}
	r.clusterTransfers.setTimeout(request.TransferID, r.clusterTransferTimeout, func() {
		_ = r.FailClusterTabTransfer(request.SourceWindowName, request.TransferID)
	})
	if !r.emitWindowEvent(request.SourceWindowName, panelwindow.ClusterTabTransferRequestedEventName, transfer.event) {
		r.removeClusterTransferLocked(request.TransferID)
		return fmt.Errorf("cluster transfer source is not available")
	}
	return nil
}

func (r *Registry) reserveClusterTransferLocked(request panelwindow.ClusterTabTransferRequest) (*clusterViewTransfer, error) {
	if r.clusterTransfers.wasUsed(request.TransferID) {
		return nil, fmt.Errorf("cluster transfer ID was already used")
	}
	for _, pending := range r.clusterTransfers.all() {
		previous := pending.event.Request
		if previous.ClusterID == request.ClusterID {
			return nil, fmt.Errorf("cluster already has a pending view transfer")
		}
	}
	transfer := &clusterViewTransfer{event: panelwindow.ClusterTabTransferEvent{Request: request}}
	if err := r.clusterTransfers.begin(request.TransferID, transfer, transferAwaitingSource); err != nil {
		return nil, err
	}
	return transfer, nil
}

func (r *Registry) validateClusterTabRequest(caller string, request panelwindow.ClusterTabTransferRequest) error {
	if request.TransferID == "" || request.ClusterID == "" || request.TargetIndex < 0 || request.SourceWindowName == request.TargetWindowName {
		return fmt.Errorf("invalid cluster tab transfer")
	}
	if !r.lifecycle.Contains(request.SourceWindowName) || !r.windowHasCluster(request.SourceWindowName, request.ClusterID) {
		return fmt.Errorf("cluster transfer source is not live")
	}
	if request.TargetWindowName == "" {
		if caller != request.SourceWindowName {
			return fmt.Errorf("new app window transfer requires its source caller")
		}
	} else if !r.lifecycle.Contains(request.TargetWindowName) || (caller != request.TargetWindowName && caller != request.SourceWindowName) {
		return fmt.Errorf("cluster transfer target or caller is not live")
	}
	return r.validateClusterWindowOpen(request.ClusterID)
}

func (r *Registry) AcceptClusterTabTransfer(source, id string, snapshot panelwindow.ClusterViewSnapshot) error {
	var closeWindows []string
	r.clusterTransferMu.Lock()
	r.workspaceMu.Lock()
	defer r.finishClusterTransferMutation(&closeWindows, "")
	transfer := r.clusterTransfers.get(id)
	if transfer == nil || transfer.revoked || !r.clusterTransfers.awaiting(id, transferAwaitingSource) || transfer.event.Request.SourceWindowName != source {
		return fmt.Errorf("cluster transfer source or state is stale")
	}
	if err := panelwindow.ValidateClusterViewSnapshot(snapshot); err != nil {
		return err
	}
	alreadyOpen, err := r.stageClusterTransferTargetUnlocked(transfer)
	if err != nil {
		return err
	}
	request := transfer.event.Request
	transfer.event = panelwindow.ClusterTabTransferEvent{Request: request, Snapshot: snapshot, TargetAlreadyOpen: alreadyOpen}
	r.clusterTransfers.accept(id)
	if transfer.revoked {
		return errors.Join(panelwindow.ErrStaleWorkspaceEdit, r.cancelClusterTransferLocked(id, &closeWindows))
	}
	if err := r.beginClusterViewPlacementLocked(transfer); err != nil {
		return errors.Join(err, r.cancelClusterTransferLocked(id, &closeWindows))
	}
	if !r.queueWorkspaceEvent(request.TargetWindowName, panelwindow.ClusterTabTransferInsertEventName, transfer.event) {
		return errors.Join(fmt.Errorf("cluster transfer target is unavailable"), r.cancelClusterTransferLocked(id, &closeWindows))
	}
	r.emitWorkspaceChanged(request.ClusterID)
	return nil
}

// The directory, not the source renderer, decides which docked panels travel
// with the view; the insert event names them for the target's acknowledgement.
func (r *Registry) beginClusterViewPlacementLocked(transfer *clusterViewTransfer) error {
	request := transfer.event.Request
	groups, err := r.workspace.BeginViewTransfer(request.TransferID, request.SourceWindowName, request.TargetWindowName, request.ClusterID, transfer.event.TargetAlreadyOpen)
	if err != nil {
		return err
	}
	directory := r.workspace
	transfer.release = func() { directory.CancelGroupTransfer(request.TransferID) }
	transfer.event.Groups = groups
	return nil
}

func (r *Registry) AcknowledgeClusterTabTransfer(target, id string) error {
	var closeWindows []string
	r.clusterTransferMu.Lock()
	r.workspaceMu.Lock()
	defer r.finishClusterTransferMutation(&closeWindows, "")
	transfer := r.clusterTransfers.get(id)
	if transfer == nil || transfer.revoked || !r.clusterTransfers.awaiting(id, transferAwaitingTarget) || transfer.event.Request.TargetWindowName != target {
		return fmt.Errorf("cluster transfer acknowledgement is stale")
	}
	event := transfer.event
	request := event.Request
	r.workspaceMu.Unlock()
	err := r.backend.CommitClusterViewTransfer(request.SourceWindowName, target, request.ClusterID, id)
	r.workspaceMu.Lock()
	if err != nil {
		return err
	}
	r.removeClusterTransferLocked(id)
	r.emitClusterTransfer(event, panelwindow.ClusterTabTransferCommittedEventName)
	r.emitWorkspaceChanged(request.ClusterID)
	closeWindows = append(closeWindows, request.SourceWindowName)
	return nil
}

func (r *Registry) FailClusterTabTransfer(caller, id string) error {
	var closeWindows []string
	r.clusterTransferMu.Lock()
	r.workspaceMu.Lock()
	defer r.finishClusterTransferMutation(&closeWindows, "")
	transfer := r.clusterTransfers.get(id)
	if transfer == nil {
		return fmt.Errorf("cluster transfer is no longer pending")
	}
	request := transfer.event.Request
	if caller != request.SourceWindowName && caller != request.TargetWindowName {
		return fmt.Errorf("caller is not a cluster transfer participant")
	}
	return r.cancelClusterTransferLocked(id, &closeWindows)
}

func (r *Registry) cancelClusterTransferLocked(id string, closeWindows *[]string) error {
	transfer := r.clusterTransfers.get(id)
	if transfer == nil {
		return nil
	}
	event := transfer.event
	if r.clusterTransfers.awaiting(id, transferAwaitingTarget) && !event.TargetAlreadyOpen {
		r.workspaceMu.Unlock()
		err := r.backend.CancelClusterViewTransfer(event.Request.TargetWindowName, event.Request.ClusterID)
		r.workspaceMu.Lock()
		if err != nil {
			return err
		}
	}
	r.discardQueuedClusterInsert(event.Request.TargetWindowName, id)
	r.removeClusterTransferLocked(id)
	r.emitClusterTransfer(event, panelwindow.ClusterTabTransferFailedEventName)
	// A target that already read the move re-reads and drops its copies.
	r.emitWorkspaceChanged(event.Request.ClusterID)
	if transfer.createdTarget {
		*closeWindows = append(*closeWindows, event.Request.TargetWindowName)
	}
	return nil
}

func (r *Registry) removeClusterTransferLocked(id string) {
	if transfer := r.clusterTransfers.finish(id); transfer != nil && transfer.release != nil {
		transfer.release()
	}
}

func (r *Registry) emitClusterTransfer(event panelwindow.ClusterTabTransferEvent, name string) {
	r.emitWindowEvent(event.Request.SourceWindowName, name, event)
	if event.Request.TargetWindowName != "" {
		r.emitWindowEvent(event.Request.TargetWindowName, name, event)
	}
}

// clusterTransferMu keeps this transaction stable while workspaceMu is released.
// Publish the staged copy only after taking the directory lock again, since panel
// publications inspect the pending transfer under that lock.
func (r *Registry) stageClusterTransferTargetUnlocked(transfer *clusterViewTransfer) (bool, error) {
	staged := *transfer
	r.workspaceMu.Unlock()
	alreadyOpen, err := r.stageClusterTransferTarget(&staged)
	r.workspaceMu.Lock()
	// A renderer can withdraw while the backend stages the destination.
	transfer.event, transfer.createdTarget = staged.event, staged.createdTarget
	return alreadyOpen, err
}

// Reserve the destination's cluster view before creating its renderer. Initial
// hydration must never seed a transferred window from the whole process union.
func (r *Registry) stageClusterTransferTarget(transfer *clusterViewTransfer) (bool, error) {
	request := &transfer.event.Request
	if request.TargetWindowName != "" {
		return r.backend.StageClusterViewTransfer(request.SourceWindowName, request.TargetWindowName, request.ClusterID)
	}
	geometrySource := request.SourceWindowName
	if !r.lifecycle.Contains(geometrySource) {
		geometrySource = r.lifecycle.MostRecent()
	}
	var target string
	if err := r.admitWindow(request.ClusterID, func() { target = r.lifecycle.Add() }); err != nil {
		return false, err
	}
	alreadyOpen, err := r.backend.StageClusterViewTransfer(request.SourceWindowName, target, request.ClusterID)
	if err != nil {
		r.lifecycle.BeginClose(target)
		return false, err
	}
	r.workspace.MarkClusterWindowOpen(target, request.ClusterID)
	window := r.newWindow(r.clusterTransferWindowOptions(target, geometrySource, *request))
	if window == nil {
		cleanup := r.backend.CancelClusterViewTransfer(target, request.ClusterID)
		r.lifecycle.BeginClose(target)
		r.backend.ReleaseWorkspaceWindow(target)
		return false, errors.Join(fmt.Errorf("create cluster transfer destination"), cleanup)
	}
	request.TargetWindowName = target
	transfer.createdTarget = true
	r.registerLifecycleHooks(window, target, false)
	return alreadyOpen, nil
}

func (r *Registry) clusterTransferWindowOptions(windowName, geometrySource string, request panelwindow.ClusterTabTransferRequest) application.WebviewWindowOptions {
	options := r.optionsForPeer(windowName, geometrySource, false)
	if request.DropPosition == nil {
		return options
	}
	// Match panel tear-offs: keep the title bar near the pointer and restore a
	// movable window even when the source app window was maximised.
	options.StartState = application.WindowStateNormal
	r.positionWindowAtTransferredBounds(&options, panelwindow.WindowBounds{
		X: request.DropPosition.X - 120, Y: request.DropPosition.Y - 24,
		Width: options.Width, Height: options.Height,
	}, request.DropPosition)
	return options
}

func (r *Registry) discardQueuedClusterInsert(windowName, id string) {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	r.discardQueuedClusterInsertLocked(windowName, id)
}

func (r *Registry) discardQueuedClusterInsertLocked(windowName, id string) {
	if r.queuedWorkspaceEvents == nil {
		return
	}
	r.queuedWorkspaceEvents[windowName] = slices.DeleteFunc(r.queuedWorkspaceEvents[windowName], func(event workspaceWindowEvent) bool {
		transfer, ok := event.payload.(panelwindow.ClusterTabTransferEvent)
		return ok && transfer.Request.TransferID == id
	})
}

func (r *Registry) closeEmptyClusterTransferWindow(windowName string) {
	if len(r.backend.WindowClusterIDs(windowName)) > 0 {
		return
	}
	r.closeAuthorizedWindow(windowName)
}

func (r *Registry) failClusterTransfersForWindow(windowName string) error {
	return r.cancelWindowClusterTransfers(windowName, true)
}

// A transfer is guarded by the renderers that started it. Revoke its
// directory move before admitting another page, even if an acknowledgement
// is already waiting in the selection queue. Hold workspaceMu and closeMu.
func (r *Registry) revokeClusterTransfersLocked(windowName string) bool {
	revoked := false
	for id, transfer := range r.clusterTransfers.all() {
		request := transfer.event.Request
		if request.SourceWindowName != windowName && request.TargetWindowName != windowName {
			continue
		}
		transfer.revoked = true
		if transfer.release != nil {
			transfer.release()
			transfer.release = nil
		}
		r.discardQueuedClusterInsertLocked(request.TargetWindowName, id)
		revoked = true
	}
	return revoked
}

func (r *Registry) cancelWindowClusterTransfers(windowName string, closing bool) error {
	var closeWindows []string
	var closingWindow string
	if closing {
		closingWindow = windowName
	}
	r.clusterTransferMu.Lock()
	r.workspaceMu.Lock()
	defer r.finishClusterTransferMutation(&closeWindows, closingWindow)
	for id, transfer := range r.clusterTransfers.all() {
		if !closing && !transfer.revoked {
			continue
		}
		request := transfer.event.Request
		if request.SourceWindowName != windowName && request.TargetWindowName != windowName {
			continue
		}
		if err := r.cancelClusterTransferLocked(id, &closeWindows); err != nil {
			return err
		}
	}
	return nil
}

// A native app-window close may synchronously enter handleClosing. Release the
// transfer mutex before closing an empty source or a cancelled provisional target.
func (r *Registry) finishClusterTransferMutation(closeWindows *[]string, closingWindow string) {
	r.workspaceMu.Unlock()
	r.clusterTransferMu.Unlock()
	for _, windowName := range *closeWindows {
		if windowName != closingWindow {
			r.closeEmptyClusterTransferWindow(windowName)
		}
	}
}
