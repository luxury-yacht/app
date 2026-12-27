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

// normalizeKubeconfigSelection resolves a bare path to its first discovered context.
// An unnamed context was also saved as a bare path, so check the whole file before
// choosing a context on the user's behalf.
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
		if kc.Path != parsed.Path {
			continue
		}
		if kc.Context == "" {
			return kubeconfigSelection{}, fmt.Errorf("kubeconfig %s contains an unnamed context, select a context by name", parsed.Path)
		}
		if parsed.Context == "" {
			parsed.Context = kc.Context
		}
	}
	if parsed.Context == "" {
		return kubeconfigSelection{}, fmt.Errorf("kubeconfig context not found for path: %s", parsed.Path)
	}
	return parsed, nil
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

// readKubeconfigForClients reads the kubeconfig that the clients of a cluster are about
// to be built from, and remembers what it says. If it cannot be used, actions wait from
// here on, and the workspace is told once, since the watcher can have missed it.
func (m *ClusterRuntimeManager) readKubeconfigForClients(selection kubeconfigSelection) kubeconfigReading {
	m.kubeconfigReadMu.Lock()
	defer m.kubeconfigReadMu.Unlock()
	reading := readKubeconfig(selection)
	clusterID := clusterMetaForSelection(selection).ID
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	reading.actionsWaited = m.actionsWaitLocked(clusterID) != nil
	if reading.err != nil {
		delete(m.kubeconfigEntries, clusterID)
		if m.clusterClients[clusterID] != nil && m.actionEntries[clusterID] != reading.entries {
			m.setActionEntriesLocked(clusterID, reading.entries)
			m.reportKubeconfigChange([]string{selection.Path})
		}
		return reading
	}
	if m.kubeconfigEntries == nil {
		m.kubeconfigEntries = make(map[string]kubeconfigEntries)
	}
	m.kubeconfigEntries[clusterID] = reading.entries
	m.setActionEntriesLocked(clusterID, reading.entries)
	return reading
}

// forgetKubeconfigEntries makes the next change of the kubeconfig count as an edit.
func (m *ClusterRuntimeManager) forgetKubeconfigEntries(clusterID string) {
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	delete(m.kubeconfigEntries, clusterID)
}

func (m *ClusterRuntimeManager) setActionEntriesLocked(clusterID string, entries kubeconfigEntries) {
	if m.actionEntries == nil {
		m.actionEntries = make(map[string]kubeconfigEntries)
	}
	m.actionEntries[clusterID] = entries
}

// holdActions makes actions on a cluster wait for clients that use its kubeconfig as it
// is now. Older ones could reach another cluster, or use another account, than the user
// means. Work that ends meanwhile can install such clients, so this holds for the
// cluster, whatever clients it has.
func (m *ClusterRuntimeManager) holdActions(selection kubeconfigSelection) {
	m.kubeconfigReadMu.Lock()
	defer m.kubeconfigReadMu.Unlock()
	reading := readKubeconfig(selection)
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	m.setActionEntriesLocked(clusterMetaForSelection(selection).ID, reading.entries)
}

// clusterClientsForAction also returns why actions have to wait for new clients, or nil.
func (m *ClusterRuntimeManager) clusterClientsForAction(clusterID string) (clients *clusterClients, wait error) {
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	return m.clusterClients[clusterID], m.actionsWaitLocked(clusterID)
}

func (m *ClusterRuntimeManager) actionsWaitLocked(clusterID string) error {
	clients := m.clusterClients[clusterID]
	entries, known := m.actionEntries[clusterID]
	switch {
	case clients == nil || !known || entries == clients.kubeconfigEntries:
		return nil
	case entries == kubeconfigEntries{}:
		return errKubeconfigUnusable
	default:
		return errClusterReplaced
	}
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

// kubeconfigChange says what a write of a kubeconfig means for one cluster.
type kubeconfigChange struct {
	// edited is false if its latest clients, or the ones being built, already use the
	// kubeconfig as it is now.
	edited bool
	// replaced is true if the kubeconfig names another server or account than the clients
	// that are in use, or being built.
	replaced bool
	// actionsResumed is true if actions waited and no longer have to.
	actionsResumed bool
}

// compareKubeconfig makes actions wait as soon as the server or account may
// have changed, and releases them on undo. A changed opaque token could be a
// renewal on every connect, so it keeps the ordinary reconnect interval.
func (m *ClusterRuntimeManager) compareKubeconfig(selection kubeconfigSelection) kubeconfigChange {
	m.kubeconfigReadMu.Lock()
	defer m.kubeconfigReadMu.Unlock()
	reading := readKubeconfig(selection)
	clusterID := clusterMetaForSelection(selection).ID
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	waited := m.actionsWaitLocked(clusterID) != nil
	latest, read := m.kubeconfigEntries[clusterID]
	edited := reading.err != nil || !read || latest != reading.entries
	current := m.actionEntries[clusterID]
	if !edited || reading.entries.target != current.target || reading.entries.opaque != current.opaque {
		m.setActionEntriesLocked(clusterID, reading.entries)
	}
	// Actions can wait for renewed credentials of the same account too.
	waiting := m.actionsWaitLocked(clusterID) != nil
	waitsForOther := waiting && m.clusterClients[clusterID].kubeconfigEntries.target != reading.entries.target
	return kubeconfigChange{
		edited:         edited,
		replaced:       waitsForOther || latest.target != reading.entries.target,
		actionsResumed: waited && !waiting,
	}
}
