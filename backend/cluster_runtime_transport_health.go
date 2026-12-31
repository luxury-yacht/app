package backend

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/logsources"
	"k8s.io/client-go/kubernetes"
)

// Report an exhausted retry against the client that made the request.
func (m *ClusterRuntimeManager) recordClusterTransportFailure(id string, client kubernetes.Interface, reason string, err error) {
	generation := m.intentGeneration.Add(1)
	if !m.sessions.transportFailed(id, client, generation) {
		return
	}
	m.logger.Warn(fmt.Sprintf("Transport connectivity degraded for cluster %s (%s); rebuilding", m.clusterLabelForID(id), reason), logsources.KubernetesClient, id, m.clusterNameForID(id))
	if err != nil {
		reason += ": " + err.Error()
	}
	m.intents.Publish(ClusterRuntimeIntent{
		Kind: ClusterRuntimeIntentTransportRebuild, ClusterID: id,
		Generation: generation, Cause: reason,
	})
}

func (m *ClusterRuntimeManager) ownsTransportRebuild(intent ClusterRuntimeIntent) bool {
	return m.sessions.ownsTransportRebuild(intent)
}

func (m *ClusterRuntimeManager) startTransportRebuild(intent ClusterRuntimeIntent) bool {
	return m.sessions.startTransportRebuild(intent)
}

func (m *ClusterRuntimeManager) finishTransportRebuild(intent ClusterRuntimeIntent, started bool) {
	m.sessions.finishTransportRebuild(intent, started)
}
