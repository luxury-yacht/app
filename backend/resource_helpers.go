/*
 * backend/resources_workloads.go
 *
 * App-level workload resource wrappers.
 * - Exposes workload detail handlers.
 */

package backend

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resources/common"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
)

// resourceDependenciesForSelection returns dependencies scoped to a specific cluster selection.
func (m *ClusterRuntimeManager) resourceDependenciesForSelection(selection kubeconfigSelection, clients *clusterClients, clusterID string) common.Dependencies {
	// Ensure nil pointer metrics clients don't get wrapped in non-nil interfaces.
	var metricsClient metricsclient.Interface
	if metrics := clients.metrics(); metrics != nil {
		metricsClient = metrics
	}

	deps := common.Dependencies{
		Logger:                           m.logger,
		KubernetesClient:                 nil,
		MetricsClient:                    metricsClient,
		DynamicClient:                    nil,
		APIExtensionsClient:              nil,
		RestConfig:                       nil,
		ResourceResolver:                 clusterRuntimeResourceResolver{runtime: m, clusterID: clusterID},
		SelectedKubeconfig:               selection.Path,
		SelectedContext:                  selection.Context,
		ClusterID:                        clusterID,
		ContainerLogsPerScopeTargetLimit: m.containerLogsPolicy.Limit(),
	}

	if clients == nil {
		deps.Logger = applog.ClusterScoped(deps.Logger, deps.ClusterID, deps.ClusterName)
		return deps
	}

	// Populate cluster name from clients metadata if available.
	if clients.meta.Name != "" {
		deps.ClusterName = clients.meta.Name
	}
	deps.Logger = applog.ClusterScoped(deps.Logger, deps.ClusterID, deps.ClusterName)

	deps.KubernetesClient = clients.client
	deps.GatewayClient = clients.gatewayClient
	deps.GatewayAPIPresence = clients.gatewayAPIPresence
	deps.DynamicClient = clients.dynamicClient
	deps.APIExtensionsClient = clients.apiextensionsClient
	deps.RestConfig = clients.requestConfig()
	deps.EnsureClient = func(resourceKind string) error {
		if deps.KubernetesClient == nil {
			applog.Error(deps.Logger, fmt.Sprintf("Kubernetes client not initialized for %s fetch", resourceKind), logsources.ResourceLoader)
			return fmt.Errorf("kubernetes client not initialized")
		}
		return nil
	}
	deps.EnsureAPIExtensions = func(resourceKind string) error {
		if deps.APIExtensionsClient == nil {
			applog.Error(deps.Logger, fmt.Sprintf("API extensions client not initialized for %s fetch", resourceKind), logsources.ResourceLoader)
			return fmt.Errorf("apiextensions client not initialized")
		}
		return nil
	}
	deps.SetMetricsClient = clients.setMetrics

	return deps
}
