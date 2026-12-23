package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// resolveKubeconfigSelection normalizes a requested selection and checks it
// against discovery before workspace callers commit or connect it.
func (a *ClusterRuntimeManager) resolveKubeconfigSelection(selection string) (kubeconfigSelection, error) {
	parsed, err := a.normalizeKubeconfigSelection(selection)
	if err != nil {
		return kubeconfigSelection{}, err
	}
	if err := a.validateKubeconfigSelection(parsed); err != nil {
		return kubeconfigSelection{}, err
	}
	return parsed, nil
}

// normalizeKubeconfigSelection ensures a selection has an explicit context when available.
func (a *ClusterRuntimeManager) normalizeKubeconfigSelection(selection string) (kubeconfigSelection, error) {
	parsed, err := parseKubeconfigSelection(selection)
	if err != nil {
		return kubeconfigSelection{}, err
	}
	if parsed.Context != "" {
		return parsed, nil
	}

	a.discoveryMu.RLock()
	defer a.discoveryMu.RUnlock()
	for _, kc := range a.availableKubeconfigs {
		if kc.Path == parsed.Path {
			parsed.Context = kc.Context
			return parsed, nil
		}
	}

	return kubeconfigSelection{}, fmt.Errorf("kubeconfig context not found for path: %s", parsed.Path)
}

// validateKubeconfigSelection ensures the selection matches a discovered kubeconfig context.
func (a *ClusterRuntimeManager) validateKubeconfigSelection(selection kubeconfigSelection) error {
	a.discoveryMu.RLock()
	defer a.discoveryMu.RUnlock()
	for _, kc := range a.availableKubeconfigs {
		if kc.Path == selection.Path && kc.Context == selection.Context {
			return nil
		}
	}
	return fmt.Errorf("kubeconfig context not found: %s in %s", selection.Context, selection.Path)
}

// clusterIDFor identifies a cluster by its kubeconfig file and context. Hashing
// the full path keeps same-named files apart, and depending on nothing else
// keeps the ID the same whichever other files are found. The ID is opaque: text
// people read uses clusterLabelForID.
func clusterIDFor(path, contextName string) string {
	key := newKubeconfigSelectionKey(path, contextName)
	sum := sha256.Sum256([]byte(key.path + "\x00" + key.context))
	return hex.EncodeToString(sum[:16])
}

// clusterMetaForKubeconfig is the identity of a discovered kubeconfig context.
func clusterMetaForKubeconfig(kc KubeconfigInfo) ClusterMeta {
	return clusterMetaForSelection(kubeconfigSelection{Path: kc.Path, Context: kc.Context})
}

// clusterMetaForSelection returns the cluster identity of a selection.
func clusterMetaForSelection(selection kubeconfigSelection) ClusterMeta {
	if selection.Path == "" {
		return ClusterMeta{}
	}
	return ClusterMeta{ID: clusterIDFor(selection.Path, selection.Context), Name: selection.Context}
}

// recordKubeconfigEntries remembers and returns what the clients that are about to be
// built read. It returns nothing for a kubeconfig that cannot be read now.
func (m *ClusterRuntimeManager) recordKubeconfigEntries(selection kubeconfigSelection) string {
	clusterID := clusterMetaForSelection(selection).ID
	entries, err := kubeconfigEntries(selection)
	if err != nil {
		m.forgetKubeconfigEntries(clusterID)
		return ""
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	if m.kubeconfigEntries == nil {
		m.kubeconfigEntries = make(map[string]string)
	}
	m.kubeconfigEntries[clusterID] = entries
	return entries
}

// forgetKubeconfigEntries makes the next change of the kubeconfig count as an edit.
func (m *ClusterRuntimeManager) forgetKubeconfigEntries(clusterID string) {
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	delete(m.kubeconfigEntries, clusterID)
}

// clientsAreOutdated reports whether work has read other kubeconfig entries than these
// clients of the cluster, or could not build clients from them. They may ask a server
// that the user has replaced.
func (m *ClusterRuntimeManager) clientsAreOutdated(clusterID string, clients *clusterClients) bool {
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	latest, read := m.kubeconfigEntries[clusterID]
	return !read || latest != clients.kubeconfigEntries
}

// kubeconfigEntriesUnchanged reports whether the latest clients of the cluster, or the
// ones being built, already use its kubeconfig as it is now.
func (m *ClusterRuntimeManager) kubeconfigEntriesUnchanged(selection kubeconfigSelection) bool {
	entries, err := kubeconfigEntries(selection)
	if err != nil {
		return false
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	return m.kubeconfigEntries[clusterMetaForSelection(selection).ID] == entries
}
