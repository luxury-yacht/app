package appwindow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type namedWorkspaceCapture struct {
	id      string
	pages   map[string]int64
	waiting map[string]bool
	replies chan namedWorkspaceCaptureReply
}

type namedWorkspaceCaptureReply struct {
	window string
	view   panelwindow.NamedWorkspaceAppView
	cursor panelwindow.WorkspaceCursor
	err    error
}

func (r *Registry) CaptureNamedWorkspace(ctx context.Context, source string) (panelwindow.NamedWorkspace, error) {
	if !r.namedWorkspaceOperation.TryLock() {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("another workspace operation is in progress")
	}
	defer r.namedWorkspaceOperation.Unlock()
	if !r.rendererReady(source) {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("source window is still opening")
	}
	apps, panels := r.lifecycle.Names(), r.panels.Names("")
	participants := append(slices.Clone(apps), panels...)
	if !slices.Equal(participants, r.readyWorkspaceNames()) || r.clusterViewMoving() {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("wait for all windows to finish opening or moving before saving")
	}
	if _, err := r.workspace.LogicalCaptureRevision(); err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	capture, err := r.beginNamedWorkspaceCapture(participants)
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	defer r.endNamedWorkspaceCapture()
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	views, err := r.requestNamedWorkspaceCapture(deadline, capture, participants)
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	// A move that began while the windows were answering has the view in both.
	if r.clusterViewMoving() {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("a cluster view moved while the workspace was being saved")
	}
	return r.assembleNamedWorkspace(capture, apps, panels, views)
}

func (r *Registry) beginNamedWorkspaceCapture(windows []string) (*namedWorkspaceCapture, error) {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	if r.workspaceCapture != nil {
		return nil, panelwindow.WorkspaceConflict("a workspace capture is already in progress")
	}
	capture := &namedWorkspaceCapture{
		id: uuid.NewString(), pages: make(map[string]int64, len(windows)),
		waiting: make(map[string]bool), replies: make(chan namedWorkspaceCaptureReply, len(windows)),
	}
	for _, window := range windows {
		if _, ready := r.panelWorkspaceReady[window]; !ready {
			return nil, panelwindow.WorkspaceConflict("a window stopped responding before capture")
		}
		capture.pages[window] = r.rendererPage[window]
		capture.waiting[window] = true
	}
	r.workspaceCapture = capture
	return capture, nil
}

func (r *Registry) endNamedWorkspaceCapture() {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	r.workspaceCapture = nil
}

func (r *Registry) requestNamedWorkspaceCapture(ctx context.Context, capture *namedWorkspaceCapture, windows []string) (map[string]namedWorkspaceCaptureReply, error) {
	for _, window := range windows {
		request := panelwindow.NamedWorkspaceCaptureRequest{ID: capture.id, WindowName: window}
		if !r.emitWindowEvent(window, panelwindow.NamedWorkspaceCaptureRequested, request) {
			return nil, fmt.Errorf("could not capture window %q", window)
		}
	}
	views := make(map[string]namedWorkspaceCaptureReply, len(windows))
	for range windows {
		select {
		case reply := <-capture.replies:
			if reply.err != nil {
				return nil, fmt.Errorf("capture window %q: %w", reply.window, reply.err)
			}
			views[reply.window] = reply
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for windows to capture workspace: %w", ctx.Err())
		}
	}
	return views, nil
}

// clusterViewMoving reports whether a cluster view is on its way between two
// windows. Until the move settles the view belongs to neither, so the windows
// cannot be saved or replaced.
func (r *Registry) clusterViewMoving() bool {
	r.clusterTransferMu.Lock()
	defer r.clusterTransferMu.Unlock()
	for range r.clusterTransfers.all() {
		return true
	}
	return false
}

// failCaptureOfClosedWindow ends a capture that is waiting on a window that can
// no longer answer: the registry is closing it (closeAuthorizedWindow, which
// covers every close of a participant), or its renderer is gone (rendererLost).
func (r *Registry) failCaptureOfClosedWindow(name string) {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	capture := r.workspaceCapture
	if capture == nil || !capture.waiting[name] {
		return
	}
	delete(capture.waiting, name)
	capture.replies <- namedWorkspaceCaptureReply{window: name, err: panelwindow.WorkspaceConflict("the window closed or stopped responding before it could report its view")}
}

// SubmitNamedWorkspaceCapture is a window's one reply to a capture request: its
// view, or the reason it could not report one.
func (r *Registry) SubmitNamedWorkspaceCapture(window, id string, view panelwindow.NamedWorkspaceAppView, failure string, cursor panelwindow.WorkspaceCursor) error {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	capture := r.workspaceCapture
	if capture == nil || capture.id != id || !capture.waiting[window] {
		return fmt.Errorf("window %q has no matching capture request", window)
	}
	delete(capture.waiting, window)
	reply := namedWorkspaceCaptureReply{window: window, view: view, cursor: cursor}
	if failure != "" {
		reply.err = errors.New(failure)
	}
	capture.replies <- reply
	return nil
}

// A page can reload after its reply was checked while another window's
// geometry is read. Reload leaves the directory contents unchanged.
func (r *Registry) captureRenderersReady(capture *namedWorkspaceCapture) bool {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	for name, page := range capture.pages {
		if _, ready := r.panelWorkspaceReady[name]; !ready || r.rendererPage[name] != page {
			return false
		}
	}
	return true
}

func (r *Registry) assembleNamedWorkspace(capture *namedWorkspaceCapture, apps, panels []string, views map[string]namedWorkspaceCaptureReply) (panelwindow.NamedWorkspace, error) {
	revision, err := r.workspace.LogicalCaptureRevision()
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	workspace, err := r.readNamedWorkspaceWindows(apps, panels, views)
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	if !slices.Equal(apps, r.lifecycle.Names()) || !slices.Equal(panels, r.panels.Names("")) {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("windows changed during workspace capture")
	}
	finalRevision, err := r.workspace.LogicalCaptureRevision()
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	if revision != finalRevision || !r.captureRenderersReady(capture) {
		return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict("workspace changed during capture")
	}
	workspace.ClusterLabels = r.savedClusterLabels(workspace)
	return workspace, nil
}

func (r *Registry) savedClusterLabels(workspace panelwindow.NamedWorkspace) map[string]string {
	labels := make(map[string]string)
	for _, window := range workspace.AppWindows {
		for _, tab := range window.ClusterTabs {
			labels[tab.ClusterID] = r.backend.ClusterLabel(tab.ClusterID)
		}
	}
	for _, panel := range workspace.PanelWindows {
		labels[panel.Group.ClusterID] = r.backend.ClusterLabel(panel.Group.ClusterID)
	}
	return labels
}

func (r *Registry) readNamedWorkspaceWindows(apps, panels []string, views map[string]namedWorkspaceCaptureReply) (panelwindow.NamedWorkspace, error) {
	workspace := panelwindow.NamedWorkspace{SchemaVersion: panelwindow.NamedWorkspaceSchemaVersion}
	for _, name := range apps {
		geometry, err := r.namedWorkspaceGeometry(name, appWindowMinWidth, appWindowMinHeight)
		if err != nil {
			return panelwindow.NamedWorkspace{}, err
		}
		reply := views[name]
		if reply.cursor != r.workspace.WorkspaceCursor(name) {
			return panelwindow.NamedWorkspace{}, panelwindow.WorkspaceConflict(fmt.Sprintf("view changed in window %q during capture", name))
		}
		if err := r.checkNamedWorkspaceAppView(name, reply.view); err != nil {
			return panelwindow.NamedWorkspace{}, err
		}
		workspace.AppWindows = append(workspace.AppWindows, panelwindow.NamedWorkspaceAppWindow{Geometry: geometry, NamedWorkspaceAppView: reply.view})
	}
	for _, name := range panels {
		window, err := r.captureNamedPanelWindow(name)
		if err != nil {
			return panelwindow.NamedWorkspace{}, err
		}
		workspace.PanelWindows = append(workspace.PanelWindows, window)
	}
	return workspace, nil
}

func (r *Registry) checkNamedWorkspaceAppView(name string, state panelwindow.NamedWorkspaceAppView) error {
	clusters := r.backend.WindowClusterIDs(name)
	saved := make([]string, 0, len(state.ClusterTabs))
	for _, tab := range state.ClusterTabs {
		saved = append(saved, tab.ClusterID)
	}
	if !slices.Equal(slices.Sorted(slices.Values(clusters)), slices.Sorted(slices.Values(saved))) {
		return panelwindow.WorkspaceConflict(fmt.Sprintf("cluster tabs changed in window %q during capture", name))
	}
	for _, clusterID := range clusters {
		if !sameNamedWorkspaceDockedGroups(clusterID, state.DockedGroups, r.workspace.DockedGroups(clusterID, name)) {
			return panelwindow.WorkspaceConflict(fmt.Sprintf("docked panels changed in window %q during capture", name))
		}
	}
	return nil
}

func sameNamedWorkspaceDockedGroups(clusterID string, captured []panelwindow.NamedWorkspaceDockedGroup, groups []panelwindow.WorkspaceGroup) bool {
	count := 0
	for _, dock := range captured {
		if dock.Group.ClusterID != clusterID {
			continue
		}
		count++
		if !slices.ContainsFunc(groups, func(group panelwindow.WorkspaceGroup) bool {
			return dock.Group.GroupID == group.GroupID && dock.Group.ActivePanelID == group.ActivePanelID && slices.Equal(dock.Group.Tabs, group.Tabs)
		}) {
			return false
		}
	}
	return count == len(groups)
}

func (r *Registry) captureNamedPanelWindow(name string) (panelwindow.NamedWorkspacePanelWindow, error) {
	descriptor, err := r.PanelDescriptor(name)
	if err != nil || descriptor.State != PanelWindowStateLive {
		return panelwindow.NamedWorkspacePanelWindow{}, panelwindow.WorkspaceConflict(fmt.Sprintf("panel window %q changed during capture", name))
	}
	geometry, err := r.namedWorkspaceGeometry(name, panelWindowMinWidth, panelWindowMinHeight)
	if err != nil {
		return panelwindow.NamedWorkspacePanelWindow{}, err
	}
	return panelwindow.NamedWorkspacePanelWindow{Geometry: geometry, Group: descriptor.Group}, nil
}

// namedWorkspaceGeometry reads the bounds a window returns to and the state it
// is in. minWidth and minHeight are the smallest size that kind of window can have.
func (r *Registry) namedWorkspaceGeometry(name string, minWidth, minHeight int) (panelwindow.NamedWorkspaceGeometry, error) {
	bounds, ok := r.windowGeometry(name)
	if !ok {
		return panelwindow.NamedWorkspaceGeometry{}, fmt.Errorf("window %q has no usable geometry", name)
	}
	normal := panelwindow.WindowBounds{X: bounds.AbsoluteX, Y: bounds.AbsoluteY, Width: bounds.Width, Height: bounds.Height}
	// Out of its normal state a window reports that state's bounds, so the
	// bounds it returns to come from the last time it was normal.
	if !bounds.normal() {
		if previous, found := r.normalWorkspaceBounds.Load(name); found {
			normal = previous.(panelwindow.WindowBounds)
		}
	}
	// A window that was never seen in its normal state has only what it reports
	// now, and a minimized window can report a sliver. Reopening at that size
	// would also lower the window's own minimum.
	normal.Width, normal.Height = max(normal.Width, minWidth), max(normal.Height, minHeight)
	return panelwindow.NamedWorkspaceGeometry{
		WindowBounds: normal,
		// A fullscreen window is not also saved as maximized: macOS reports it as
		// both, and reopening it maximized first would leave fullscreen onto a
		// maximized window instead of the bounds above.
		Maximized:  bounds.Maximised && !bounds.Fullscreen,
		Fullscreen: bounds.Fullscreen,
		Minimized:  bounds.Minimised,
	}, nil
}

// trackNamedWorkspaceBounds follows an app or panel window's moves and resizes.
func (r *Registry) trackNamedWorkspaceBounds(window *application.WebviewWindow, name string) {
	record := func(*application.WindowEvent) { r.rememberNamedWorkspaceBounds(name) }
	window.OnWindowEvent(events.Common.WindowDidMove, record)
	window.OnWindowEvent(events.Common.WindowDidResize, record)
}

// rememberNamedWorkspaceBounds records where a window sits while it is in its
// normal state, read from the same geometry a capture saves.
func (r *Registry) rememberNamedWorkspaceBounds(name string) {
	bounds, ok := r.windowGeometry(name)
	if !ok || !bounds.normal() {
		return
	}
	r.normalWorkspaceBounds.Store(name, panelwindow.WindowBounds{X: bounds.AbsoluteX, Y: bounds.AbsoluteY, Width: bounds.Width, Height: bounds.Height})
}
