package flux

import (
	"testing"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// inventory is a deployer's status.inventory as kustomize-controller and
// helm-controller record it: "<namespace>_<name>_<group>_<kind>" plus version.
const inventoryStatus = `"inventory":{"entries":[
	{"id":"shop_api__Service","v":"v1"},
	{"id":"shop_api_apps_Deployment","v":"v1"},
	{"id":"_shop-reader_rbac.authorization.k8s.io_ClusterRole","v":"v1"},
	{"id":"_system__shop-reader_rbac.authorization.k8s.io_ClusterRoleBinding","v":"v1"},
	{"id":"malformed"}
]}`

// clusterHolds finds only the objects listed, as the catalog would.
func clusterHolds(held ...resourcemodel.ResourceRef) resourcemodel.ObjectFinder {
	return func(group, kind, namespace, name string) (resourcemodel.ResourceRef, bool) {
		for _, ref := range held {
			if ref.Group == group && ref.Kind == kind && ref.Namespace == namespace && ref.Name == name {
				return ref, true
			}
		}
		return resourcemodel.ResourceRef{}, false
	}
}

func managed(t *testing.T, apiVersion, kind, spec string, find resourcemodel.ObjectFinder) []resourcemodel.ResourceLink {
	t.Helper()
	item := object(apiVersion, kind, spec, `{`+inventoryStatus+`}`)
	facts := BuildFacts("cluster-a", item)
	EnrichManagedResources("cluster-a", item, facts, find)
	return facts.ManagedResources
}

func TestManagedResourcesListTheInventoryAndOpenOnlyObjectsTheClusterHolds(t *testing.T) {
	deployment := resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "shop", Name: "api", UID: "api-uid"}
	role := resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole", Resource: "clusterroles", Name: "shop-reader"}
	links := managed(t, "kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, clusterHolds(deployment, role))

	require.Len(t, links, 4, "a malformed entry is skipped")
	// The core-group Service is listed but the cluster does not hold it.
	require.Nil(t, links[0].Ref)
	require.Equal(t, &resourcemodel.DisplayRef{ClusterID: "cluster-a", Group: "", Version: "v1", Kind: "Service", Namespace: "shop", Name: "api"}, links[0].Display)
	require.Equal(t, &deployment, links[1].Ref)
	// Cluster-scoped objects have no namespace.
	require.Equal(t, &role, links[2].Ref)
	// Flux writes ":" in a name as "__".
	require.Equal(t, "system:shop-reader", links[3].Display.Name)
	require.Empty(t, links[3].Display.Namespace)
}

func TestHelmReleaseInventoryIsListedToo(t *testing.T) {
	links := managed(t, "helm.toolkit.fluxcd.io/v2", "HelmRelease", `{}`, clusterHolds())
	require.Len(t, links, 4)
}

// A deployer with spec.kubeConfig applies to another cluster, so none of its
// inventory is in this one, even when an object of the same name is.
func TestRemoteDeployersNeverOpenTheirInventory(t *testing.T) {
	deployment := resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "shop", Name: "api"}
	links := managed(t, "kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"kubeConfig":{"secretRef":{"name":"remote"}}}`, clusterHolds(deployment))
	require.Len(t, links, 4)
	for _, link := range links {
		require.Nil(t, link.Ref)
	}
}

func TestSourcesAndOtherObjectsHaveNoManagedResources(t *testing.T) {
	require.Empty(t, managed(t, "source.toolkit.fluxcd.io/v1", "GitRepository", `{}`, clusterHolds()))
	EnrichManagedResources("cluster-a", &unstructured.Unstructured{}, nil, clusterHolds())
}
