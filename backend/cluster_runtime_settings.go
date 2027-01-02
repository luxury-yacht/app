package backend

import "github.com/luxury-yacht/app/backend/internal/preferenceschema"

func (m *ClusterRuntimeManager) SetKubernetesClientRateLimits(qps, burst int) {
	if m != nil {
		m.sessions.setRateLimits(
			repairIntPreference(preferenceschema.KeyKubernetesClientQPS, qps),
			repairIntPreference(preferenceschema.KeyKubernetesClientBurst, burst),
		)
	}
}
