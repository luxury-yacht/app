package backend

func (m *ClusterRuntimeManager) initializeClusterLifecycle() {
	lifecycle := newClusterLifecycle(func(clusterID string, state, previousState ClusterLifecycleState) {
		kubeconfig := ""
		if selection, known := m.clusterSelectionForID(clusterID); known {
			kubeconfig = selection.String()
		}
		// An empty previousState means "no previous state" (first transition).
		m.emitEvent(clusterLifecycleEventName, ClusterLifecycleEvent{
			ClusterID:     clusterID,
			ClusterName:   m.clusterNameForID(clusterID),
			Kubeconfig:    kubeconfig,
			State:         state,
			PreviousState: string(previousState),
		})
	})
	lifecycle.setSnapshotChangeObserver(m.projection.markClusterWorkspaceChanged)
	m.clusterLifecycle = lifecycle
}
