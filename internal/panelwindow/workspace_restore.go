package panelwindow

import (
	"encoding/json"
	"fmt"
)

// RestoreWindow installs the saved projection before the native window is
// created. Only geometry and panel mounts need acknowledgement by a renderer.
func (d *WorkspaceDirectory) RestoreWindow(name string, saved NamedWorkspaceAppView) error {
	v := WorkspaceViews{SchemaVersion: 1, Revision: 1, Workspace: "cluster", ActiveClusterID: saved.SelectedClusterID, ActiveGlobalView: "fleet"}
	tables := make(map[string]string)
	order := make([]string, 0, len(saved.ClusterTabs))
	for _, tab := range saved.ClusterTabs {
		route, entries, err := savedRoute(tab)
		if err != nil {
			return err
		}
		v.Clusters = append(v.Clusters, route)
		order = append(order, tab.ClusterID)
		tables[tab.ClusterID] = entries
	}
	global := ""
	if saved.GlobalView != nil {
		v.Workspace = "global"
		v.ActiveGlobalView = saved.GlobalView.View
		encoded, err := json.Marshal(saved.GlobalView.Tables)
		if err != nil {
			return err
		}
		global = string(encoded)
		if global == "null" {
			global = "{}"
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.windowLocked(name)
	if w.page != 0 || len(order) != len(w.clusters) {
		return ErrStaleWorkspaceEdit
	}
	if err := v.validate(w.clusters); err != nil {
		return err
	}
	v.prune(w.clusters)
	w.clusters, w.views, w.tables, w.globalTables = order, &v, tables, global
	d.viewRevision++
	return nil
}

func savedRoute(tab NamedWorkspaceClusterTab) (ClusterView, string, error) {
	var state struct {
		ClusterView
		Tables json.RawMessage `json:"tables"`
	}
	state.ClusterID = tab.ClusterID
	if len(tab.ViewState) != 0 {
		if err := json.Unmarshal(tab.ViewState, &state); err != nil {
			return ClusterView{}, "", err
		}
	}
	if state.ClusterID != tab.ClusterID {
		return ClusterView{}, "", fmt.Errorf("saved route belongs to another cluster")
	}
	tables := string(state.Tables)
	if !validTables(tables) {
		tables = "{}"
	}
	return state.ClusterView, tables, nil
}
