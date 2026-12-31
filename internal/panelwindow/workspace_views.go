package panelwindow

import "slices"

// WorkspaceViews is the route projection of a window. Its local revision tracks
// navigation changes. The directory assigns the revision of the whole window,
// including membership, layouts and panel placements.
type WorkspaceViews struct {
	SchemaVersion    int           `json:"schemaVersion"`
	Revision         int64         `json:"revision"`
	Workspace        string        `json:"workspace"`
	ActiveClusterID  string        `json:"activeClusterId,omitempty"`
	ActiveGlobalView string        `json:"activeGlobalView"`
	Clusters         []ClusterView `json:"clusters"`
}

type ClusterView struct {
	ClusterID  string         `json:"clusterId"`
	Namespace  string         `json:"namespace,omitempty"`
	Navigation TabNavigation  `json:"navigation"`
	Sidebar    *ViewSelection `json:"sidebar"`
}

type TabNavigation struct {
	ViewType            string  `json:"viewType"`
	PreviousView        string  `json:"previousView"`
	ActiveNamespaceView string  `json:"activeNamespaceView"`
	ActiveClusterView   *string `json:"activeClusterView"`
}

type ViewSelection struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (v WorkspaceViews) Clone() WorkspaceViews {
	v.Clusters = slices.Clone(v.Clusters)
	for i, cluster := range v.Clusters {
		if cluster.Sidebar != nil {
			selection := *cluster.Sidebar
			v.Clusters[i].Sidebar = &selection
		}
		if cluster.Navigation.ActiveClusterView != nil {
			view := *cluster.Navigation.ActiveClusterView
			v.Clusters[i].Navigation.ActiveClusterView = &view
		}
	}
	return v
}
