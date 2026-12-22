package backend

import (
	"path/filepath"
	"slices"
)

// ClusterMeta captures stable cluster identifiers for cache and payload scoping.
type ClusterMeta struct {
	ID   string
	Name string
}

func discoveredWorkspaceSelections(runtime interface {
	GetKubeconfigs() (KubeconfigDiscoveryResult, error)
}) (map[string]string, error) {
	discovered, err := runtime.GetKubeconfigs()
	if err != nil {
		return nil, err
	}
	selections := make(map[string]string, len(discovered.Kubeconfigs))
	for _, config := range discovered.Kubeconfigs {
		if !config.Invalid {
			selections[clusterMetaForKubeconfig(config).ID] = (kubeconfigSelection{Path: config.Path, Context: config.Context}).String()
		}
	}
	return selections, nil
}

// clusterSelectionForID finds the kubeconfig context a cluster ID stands for.
func (m *ClusterRuntimeManager) clusterSelectionForID(clusterID string) (kubeconfigSelection, bool) {
	if m == nil || clusterID == "" {
		return kubeconfigSelection{}, false
	}
	if clients := m.clusterClientsForID(clusterID); clients != nil && clients.kubeconfigPath != "" {
		return kubeconfigSelection{Path: clients.kubeconfigPath, Context: clients.kubeconfigContext}, true
	}
	m.discoveryMu.RLock()
	defer m.discoveryMu.RUnlock()
	for _, kc := range m.availableKubeconfigs {
		if clusterMetaForKubeconfig(kc).ID == clusterID {
			return kubeconfigSelection{Path: kc.Path, Context: kc.Context}, true
		}
	}
	return kubeconfigSelection{}, false
}

// clusterLabelForID names a cluster in text people read: its kubeconfig file and
// context, or the ID when neither is known. The file is named by its full path
// when another file shares its name and context.
func (m *ClusterRuntimeManager) clusterLabelForID(clusterID string) string {
	if selection, known := m.clusterSelectionForID(clusterID); known {
		if m.sharesFileLabel(selection) {
			return selection.String()
		}
		return selection.fileLabel()
	}
	if name := m.clusterNameForID(clusterID); name != "" {
		return name
	}
	return clusterID
}

func (s kubeconfigSelection) fileLabel() string {
	return filepath.Base(s.Path) + ":" + s.Context
}

func (m *ClusterRuntimeManager) sharesFileLabel(selection kubeconfigSelection) bool {
	m.discoveryMu.RLock()
	defer m.discoveryMu.RUnlock()
	return slices.ContainsFunc(m.availableKubeconfigs, func(kc KubeconfigInfo) bool {
		other := kubeconfigSelection{Path: kc.Path, Context: kc.Context}
		return other.fileLabel() == selection.fileLabel() &&
			clusterMetaForSelection(other).ID != clusterMetaForSelection(selection).ID
	})
}

func (m *ClusterRuntimeManager) clusterNameForID(clusterID string) string {
	if m == nil || clusterID == "" {
		return ""
	}
	if clients := m.clusterClientsForID(clusterID); clients != nil {
		return clients.meta.Name
	}
	// A cluster can be logged about before its clients exist (or after they are
	// removed); its kubeconfig discovery entry still names it.
	m.discoveryMu.RLock()
	defer m.discoveryMu.RUnlock()
	for _, kc := range m.availableKubeconfigs {
		if meta := clusterMetaForKubeconfig(kc); meta.ID == clusterID {
			return meta.Name
		}
	}
	return ""
}
