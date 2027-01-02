package panelwindow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A workspace edit is the complete change from one gesture. Absent fields
// leave other owners' state alone. Page and sequence fence a replaced writer.
type WorkspaceEdit struct {
	TableRevision uint64            `json:"tableRevision,omitempty"`
	GlobalTables  string            `json:"globalTables,omitempty"`
	Page          int64             `json:"page"`
	Sequence      int64             `json:"sequence"`
	Views         *WorkspaceViews   `json:"views,omitempty"`
	Docked        *[]WorkspaceGroup `json:"docked,omitempty"`
	Order         []string          `json:"order,omitempty"`
	Tables        []WorkspaceTables `json:"tables,omitempty"`
}

// A capture is valid until the same window changes page or publishes a later edit.
// A flush in a different window must not invalidate this window's reply.
type WorkspaceCursor struct {
	TableRevision uint64 `json:"tableRevision,omitempty"`
	Page          int64  `json:"page"`
	Sequence      int64  `json:"sequence"`
}

func (d *WorkspaceDirectory) WorkspaceCursor(name string) WorkspaceCursor {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.windows[name]; w != nil {
		return WorkspaceCursor{Page: w.page, Sequence: w.sequence, TableRevision: d.tableRevision}
	}
	return WorkspaceCursor{}
}

type WorkspaceTables struct {
	ClusterID string `json:"clusterId"`
	// The table codec validates the versioned, cluster-hashed keys on restore.
	Entries string `json:"entries"`
}

type WorkspaceRevision struct {
	TableRevision   uint64            `json:"tableRevision,omitempty"`
	OpenedClusterID string            `json:"openedClusterId,omitempty"`
	GlobalTables    string            `json:"globalTables,omitempty"`
	Revision        uint64            `json:"revision"`
	ClusterIDs      []string          `json:"clusterIds"`
	Views           *WorkspaceViews   `json:"views,omitempty"`
	Panels          []WorkspacePanel  `json:"panels"`
	Tables          []WorkspaceTables `json:"tables,omitempty"`
}

var ErrStaleWorkspaceEdit = errors.New("workspace edit superseded")

type workspaceWindow struct {
	page, sequence  int64
	openedClusterID string
	clusters        []string
	views           *WorkspaceViews
	tables          map[string]string
	globalTables    string
}

// A named switch compares panel placement only (including cluster removal).
// The renderer also observes changes to membership and navigation.
func (d *WorkspaceDirectory) currentRevisionLocked() uint64 { return d.revision + d.viewRevision }

func (d *WorkspaceDirectory) TableRevision() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tableRevision
}

// ResetTableLayouts invalidates prior captures and table writes without retiring
// the page or its routes. Explicit empty layouts also survive a reload after a
// peer saves new shared defaults.
func (d *WorkspaceDirectory) ResetTableLayouts() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tableRevision++
	d.viewRevision++
	for _, w := range d.windows {
		w.globalTables = "{}"
		for _, id := range w.clusters {
			w.tables[id] = "{}"
		}
	}
	return d.tableRevision
}

func (d *WorkspaceDirectory) windowLocked(name string) *workspaceWindow {
	if d.windows == nil {
		d.windows = make(map[string]*workspaceWindow)
	}
	if d.windows[name] == nil {
		d.windows[name] = &workspaceWindow{tables: make(map[string]string)}
	}
	return d.windows[name]
}

// A new window seeded by Open or Move is a foreground visit. Reloading
// that window, like restoring at startup, is passive.
func (d *WorkspaceDirectory) MarkClusterWindowOpen(name, clusterID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.windows[name]; w != nil && w.page == 0 && slices.Contains(w.clusters, clusterID) {
		w.openedClusterID = clusterID
	}
}

func (d *WorkspaceDirectory) BeginWorkspacePage(name string, page int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.windowLocked(name)
	if page > w.page {
		if w.page != 0 {
			w.openedClusterID = ""
		}
		w.page = page
		w.sequence = 0
	}
}

// IsWorkspacePage identifies the currently admitted writer independently of
// readiness. A page can select its initial tabs before its handlers mount.
func (d *WorkspaceDirectory) IsWorkspacePage(name string, page int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.windows[name]
	return w != nil && page > 0 && w.page == page
}

// SelectOnPage rechecks the writer at commit after the selection queue.
func (d *WorkspaceDirectory) SelectOnPage(ctx context.Context, name string, page int64, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.windows[name]
	if ctx.Err() != nil || w == nil || page <= 0 || page != w.page {
		return ErrStaleWorkspaceEdit
	}
	d.setWindowClustersLocked(name, ids)
	return nil
}

// Membership comes only from the selection transaction. A route omitted by
// the renderer cannot drop a member, and a late edit cannot bring one back.
func (d *WorkspaceDirectory) SetWindowClusters(name string, ids []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setWindowClustersLocked(name, ids)
}

func (d *WorkspaceDirectory) setWindowClustersLocked(name string, ids []string) {
	w := d.windowLocked(name)
	next := orderedMembers(w.clusters, ids)
	if slices.Equal(next, w.clusters) {
		return
	}
	for _, id := range w.clusters {
		if !slices.Contains(next, id) {
			d.retainWindowClusterLocked(name, id)
			delete(w.tables, id)
		}
	}
	w.clusters = next
	if !slices.Contains(next, w.openedClusterID) {
		w.openedClusterID = ""
	}
	if w.views != nil {
		w.views.prune(next)
	}
	d.viewRevision++
}

func (v *WorkspaceViews) prune(members []string) {
	v.Clusters = slices.DeleteFunc(v.Clusters, func(c ClusterView) bool { return !slices.Contains(members, c.ClusterID) })
	if !slices.Contains(members, v.ActiveClusterID) {
		v.ActiveClusterID = ""
	}
	if len(members) < 2 {
		v.Workspace = "cluster"
	}
}

func orderedMembers(order, members []string) []string {
	out := make([]string, 0, len(members))
	for _, id := range order {
		if slices.Contains(members, id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, id := range members {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func (d *WorkspaceDirectory) CloseWorkspaceWindow(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.retainWindowClusterLocked(name, "")
	d.forgetWindowLocked(name)
}

// ForgetWorkspacePage retires the writer immediately. During a failed
// workspace switch the registry removes, rather than retains, its panels.
func (d *WorkspaceDirectory) ForgetWorkspacePage(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.forgetWindowLocked(name)
}

// Factory Reset also clears Global layouts in windows with no clusters.
// Retire their writers before reload so a late edit cannot restore them.
func (d *WorkspaceDirectory) ForgetAllWorkspacePages() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.windows)
	d.viewRevision++
}

func (d *WorkspaceDirectory) forgetWindowLocked(name string) {
	if _, ok := d.windows[name]; ok {
		delete(d.windows, name)
		d.viewRevision++
	}
}

// Window recovery reads all the projections under the same directory lock.
// Include peer placements for member clusters so a replacement renderer can
// distinguish a retained panel from one that belongs to another peer.
func (d *WorkspaceDirectory) WorkspaceWindow(name string) WorkspaceRevision {
	d.mu.Lock()
	defer d.mu.Unlock()
	state := WorkspaceRevision{Revision: d.currentRevisionLocked(), TableRevision: d.tableRevision, ClusterIDs: []string{}, Panels: []WorkspacePanel{}}
	w := d.windows[name]
	if w == nil {
		return state
	}
	state.OpenedClusterID = w.openedClusterID
	state.GlobalTables = w.globalTables
	state.ClusterIDs = append(state.ClusterIDs, w.clusters...)
	if w.views != nil {
		v := w.views.Clone()
		state.Views = &v
	}
	for _, id := range w.clusters {
		if entries, ok := w.tables[id]; ok {
			state.Tables = append(state.Tables, WorkspaceTables{ClusterID: id, Entries: entries})
		}
	}
	for key, panel := range d.panels {
		if slices.Contains(w.clusters, key.clusterID) {
			state.Panels = append(state.Panels, panel)
		}
	}
	slices.SortFunc(state.Panels, func(a, b WorkspacePanel) int {
		return cmp.Or(cmp.Compare(a.Tab.ClusterID(), b.Tab.ClusterID()), cmp.Compare(a.Tab.PanelID, b.Tab.PanelID))
	})
	return state
}

func (w *workspaceWindow) validate(edit WorkspaceEdit, tableRevision uint64) error {
	if w == nil || edit.Page <= 0 || edit.Page != w.page || edit.Sequence <= w.sequence {
		return ErrStaleWorkspaceEdit
	}
	if (edit.GlobalTables != "" || len(edit.Tables) != 0) && edit.TableRevision != tableRevision {
		return ErrStaleWorkspaceEdit
	}
	if edit.Views != nil {
		if err := edit.Views.validate(w.clusters); err != nil {
			return err
		}
	}
	if edit.GlobalTables != "" && !validTables(edit.GlobalTables) {
		return fmt.Errorf("invalid global table state")
	}
	if !validOrder(edit.Order, w.clusters) {
		return fmt.Errorf("invalid workspace tab order")
	}
	return w.validateContents(edit)
}

func (w *workspaceWindow) validateContents(edit WorkspaceEdit) error {
	for _, table := range edit.Tables {
		if !slices.Contains(w.clusters, table.ClusterID) || !validTables(table.Entries) {
			return fmt.Errorf("invalid workspace table state")
		}
	}
	if edit.Docked != nil {
		for _, group := range *edit.Docked {
			if !slices.Contains(w.clusters, group.ClusterID) {
				return fmt.Errorf("workspace does not display panel cluster")
			}
		}
	}
	return nil
}

func validTables(entries string) bool {
	return strings.HasPrefix(entries, "{") && json.Valid([]byte(entries))
}

func validOrder(order, members []string) bool {
	seen := make(map[string]bool)
	for _, id := range order {
		if seen[id] || !slices.Contains(members, id) {
			return false
		}
		seen[id] = true
	}
	return true
}

func (v WorkspaceViews) validate(members []string) error {
	if v.SchemaVersion != 1 || v.Revision < 1 || (v.Workspace != "cluster" && v.Workspace != "global") {
		return fmt.Errorf("invalid workspace revision")
	}
	if v.ActiveClusterID != "" && !slices.Contains(members, v.ActiveClusterID) {
		return fmt.Errorf("invalid active cluster in workspace views")
	}
	seen := make(map[string]bool)
	for _, view := range v.Clusters {
		id := view.ClusterID
		if id == "" || seen[id] || !slices.Contains(members, id) {
			return fmt.Errorf("invalid cluster in workspace views")
		}
		seen[id] = true
	}
	return nil
}

func (d *WorkspaceDirectory) ApplyWorkspaceCommand(name string, edit WorkspaceEdit, reservations ...*WorkspaceReservation) (uint64, error) {
	var arranged map[workspacePanelKey]WorkspacePanel
	if edit.Docked != nil {
		var err error
		arranged, err = panelsFromGroups(name, PanelLocationDocked, *edit.Docked)
		if err != nil {
			return 0, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.validateReservationsLocked(reservations); err != nil {
		return 0, err
	}
	w := d.windows[name]
	if err := w.validate(edit, d.tableRevision); err != nil {
		return 0, err
	}
	if edit.Docked != nil {
		d.arrangeLocked(name, PanelLocationDocked, arranged)
		d.revision++
	} else {
		d.viewRevision++
	}
	w.sequence = edit.Sequence
	if edit.GlobalTables != "" {
		w.globalTables = edit.GlobalTables
	}
	if edit.Views != nil {
		v := edit.Views.Clone()
		v.prune(w.clusters)
		w.views = &v
	}
	if len(edit.Order) > 0 {
		w.clusters = orderedMembers(edit.Order, w.clusters)
	}
	for _, table := range edit.Tables {
		w.tables[table.ClusterID] = table.Entries
	}
	return d.currentRevisionLocked(), nil
}

type viewMove struct {
	source, target, clusterID string
	targetAlreadyOpen         bool
}

// CommitViewTransfer moves a cluster and its panels even when there were no
// panels. Keep an existing target route, including one the destination just
// restored while it prepared the transfer.
func (d *WorkspaceDirectory) CommitViewTransfer(id, source, target, clusterID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	from, to := d.windows[source], d.windows[target]
	move, pending := d.viewMoves[id]
	if !pending || move.source != source || move.target != target || move.clusterID != clusterID ||
		from == nil || to == nil || !slices.Contains(from.clusters, clusterID) || !slices.Contains(to.clusters, clusterID) {
		return fmt.Errorf("workspace transfer no longer owns this view")
	}
	if err := d.commitGroupTransferLocked(id); err != nil {
		return err
	}
	// A default route or layout has no entry. Its absence in an existing
	// tab is meaningful, even after the renderer reloads.
	if !move.targetAlreadyOpen {
		to.adopt(from, clusterID)
	}
	d.setWindowClustersLocked(source, slices.DeleteFunc(slices.Clone(from.clusters), func(v string) bool { return v == clusterID }))
	return nil
}

func (w *workspaceWindow) adopt(from *workspaceWindow, id string) {
	if entries, ok := from.tables[id]; ok && w.tables[id] == "" {
		w.tables[id] = entries
	}
	if from.views == nil {
		return
	}
	matches := func(c ClusterView) bool { return c.ClusterID == id }
	if w.views == nil {
		w.views = &WorkspaceViews{SchemaVersion: 1, Revision: 1, Workspace: "cluster", ActiveGlobalView: "fleet", ActiveClusterID: id}
	}
	if !slices.ContainsFunc(w.views.Clusters, matches) {
		if index := slices.IndexFunc(from.views.Clusters, matches); index >= 0 {
			w.views.Clusters = append(w.views.Clusters, from.views.Clone().Clusters[index])
		}
	}
}
