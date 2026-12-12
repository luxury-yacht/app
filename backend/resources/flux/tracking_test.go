package flux

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func labeled(labels map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "api", "namespace": "shop", "labels": labels},
	}}
}

func TestOwnerIsTheDeployerFluxLabelledTheObjectWith(t *testing.T) {
	owner, ok := OwnerOf(labeled(map[string]any{"kustomize.toolkit.fluxcd.io/name": "apps", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"}))
	require.True(t, ok)
	require.Equal(t, Owner{Group: KustomizeGroup, Kind: "Kustomization", Namespace: "flux-system", Name: "apps"}, owner)

	owner, ok = OwnerOf(labeled(map[string]any{"helm.toolkit.fluxcd.io/name": "podinfo", "helm.toolkit.fluxcd.io/namespace": "team-a"}))
	require.True(t, ok)
	require.Equal(t, Owner{Group: HelmGroup, Kind: "HelmRelease", Namespace: "team-a", Name: "podinfo"}, owner)

	// Both labels are required; one alone does not name a deployer.
	_, ok = OwnerOf(labeled(map[string]any{"kustomize.toolkit.fluxcd.io/name": "apps"}))
	require.False(t, ok)
	_, ok = OwnerOf(labeled(nil))
	require.False(t, ok)
}

// A deployer is credited with an object only when it applies to this cluster
// and its own inventory lists that object: a deployer in another cluster may
// share the labels' name and namespace.
func TestCreditsRequireTheOwnersOwnInventory(t *testing.T) {
	deployment := labeled(nil)
	listsAPI := `"inventory":{"entries":[{"id":"shop_api_apps_Deployment","v":"v1"}]}`
	listing := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{`+appliedStatus+listsAPI+`}`)
	require.True(t, Credits(listing, deployment))

	other := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{`+appliedStatus+`"inventory":{"entries":[{"id":"shop_web_apps_Deployment","v":"v1"}]}}`)
	require.False(t, Credits(other, deployment))

	remote := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"kubeConfig":{"secretRef":{"name":"remote"}}}`, `{`+appliedStatus+listsAPI+`}`)
	require.False(t, Credits(remote, deployment))

	// The labels name a deployer by namespace and name only, so a same-named
	// deployer in another cluster that targets this one stamps the same labels.
	// The inventory rules it out only once it is this cluster's: not just after
	// spec.kubeConfig was removed, when it still lists the other target's
	// objects, nor while suspended, when Flux has stopped applying
	// (TestManagedResourcesOpenOnlyOnceFluxHasAppliedTheCurrentSpec).
	retargeted := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{"observedGeneration":1,`+listsAPI+`}`)
	require.False(t, Credits(retargeted, deployment))
	suspended := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"suspend":true}`, `{`+appliedStatus+listsAPI+`}`)
	require.False(t, Credits(suspended, deployment))

	none := object("helm.toolkit.fluxcd.io/v2", "HelmRelease", `{}`, `{}`)
	require.False(t, Credits(none, deployment))
}
