package customresource

import (
	"testing"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/flux"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The Flux table and the Flux Overview show the same status, revision and
// source for an object, because both come from one projection.
func TestFluxNamespaceRowsAndDetailsUseTheSameProjection(t *testing.T) {
	ready := `"conditions":[{"type":"Ready","status":"True","reason":"ReconciliationSucceeded"}]`
	for _, test := range []struct {
		apiVersion, kind, resource, spec, status string
		revision, url, sourceKind                string
		reconcile                                flux.ReconcileState
	}{
		{"kustomize.toolkit.fluxcd.io/v1", "Kustomization", "kustomizations", `{"interval":"10m","path":"./apps","sourceRef":{"kind":"GitRepository","name":"platform"}}`, `{` + ready + `,"lastAppliedRevision":"main@sha1:abc"}`, "main@sha1:abc", "", "GitRepository", "Active"},
		{"helm.toolkit.fluxcd.io/v2", "HelmRelease", "helmreleases", `{"interval":"5m","suspend":true,"chart":{"spec":{"chart":"podinfo","sourceRef":{"kind":"HelmRepository","name":"podinfo"}}}}`, `{` + ready + `,"lastAttemptedRevision":"6.7.1"}`, "6.7.1", "", "HelmRepository", "Suspended"},
		{"source.toolkit.fluxcd.io/v1", "GitRepository", "gitrepositories", `{"interval":"1m","url":"https://github.com/example/shop","ref":{"branch":"main"}}`, `{` + ready + `,"artifact":{"revision":"main@sha1:def"}}`, "main@sha1:def", "https://github.com/example/shop", "", "Active"},
		{"source.toolkit.fluxcd.io/v1", "HelmChart", "helmcharts", `{"interval":"1m","chart":"podinfo","sourceRef":{"kind":"HelmRepository","name":"podinfo"}}`, `{` + ready + `,"artifact":{"revision":"6.7.1"}}`, "6.7.1", "", "HelmRepository", "Active"},
		// Flux keeps no reconciler for an OCI HelmRepository and ignores its spec.suspend.
		{"source.toolkit.fluxcd.io/v1", "HelmRepository", "helmrepositories", `{"type":"oci","suspend":true,"url":"oci://ghcr.io/example/charts"}`, `{` + ready + `}`, "", "oci://ghcr.io/example/charts", "", ""},
	} {
		t.Run(test.kind, func(t *testing.T) {
			object := &unstructured.Unstructured{}
			require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"`+test.apiVersion+`","kind":"`+test.kind+`","metadata":{"name":"shop","namespace":"flux-system"},"spec":`+test.spec+`,"status":`+test.status+`}`)))
			group, version := resourcemodel.SplitAPIVersion(test.apiVersion)
			descriptor := NewDescriptor(group, version, test.resource, test.kind, test.resource+"."+group)
			detail := BuildDetails("cluster-a", object, descriptor, resourcemodel.ResourceScopeNamespaced)
			row := BuildNamespaceStreamSummary(streamrows.ClusterMeta{ClusterID: "cluster-a"}, object, descriptor, "flux-system")
			require.Equal(t, "flux", detail.ResourceFamily)
			require.NotNil(t, detail.Flux)
			require.Equal(t, "Ready", row.Status)
			require.Equal(t, detail.Status, row.Status)
			require.Equal(t, detail.StatusPresentation, row.StatusPresentation)
			require.NotNil(t, row.Flux)
			require.Equal(t, test.revision, row.Flux.Revision)
			require.Equal(t, detail.Flux.Revision, row.Flux.Revision)
			require.Equal(t, test.reconcile, row.Flux.Reconcile)
			require.Equal(t, detail.Flux.Reconcile, row.Flux.Reconcile)
			require.Equal(t, detail.Flux.Interval, row.Flux.Interval)
			require.Equal(t, test.url, row.Flux.URL)
			if test.sourceKind == "" {
				require.Nil(t, row.Flux.Source)
			} else {
				require.Equal(t, test.sourceKind, row.Flux.Source.Display.Kind)
				require.Equal(t, "flux-system", row.Flux.Source.Display.Namespace)
			}
		})
	}
}

// Details resolve every reference Flux names through the caller's catalog
// resolver, so each opens the live object when the cluster serves it.
func TestFluxDetailsResolveTheirReferences(t *testing.T) {
	resolved := func(link *resourcemodel.ResourceLink) *resourcemodel.ResourceLink {
		if link == nil || link.Display == nil {
			return link
		}
		ref := resourcemodel.NewResourceRef(resourcemodel.ResourceRef{ClusterID: link.Display.ClusterID, Group: link.Display.Group, Version: "v1", Kind: link.Display.Kind, Resource: "things", Namespace: link.Display.Namespace, Name: link.Display.Name})
		resolvedLink := resourcemodel.NewResourceLink(ref)
		return &resolvedLink
	}
	build := func(apiVersion, kind, spec string) *Details {
		object := &unstructured.Unstructured{}
		require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"`+apiVersion+`","kind":"`+kind+`","metadata":{"name":"shop","namespace":"flux-system"},"spec":`+spec+`}`)))
		group, version := resourcemodel.SplitAPIVersion(apiVersion)
		details := BuildDetails("cluster-a", object, NewDescriptor(group, version, "things", kind, "things."+group), resourcemodel.ResourceScopeNamespaced)
		details.ResolveLinks(resolved)
		return details
	}
	kustomization := build("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"sourceRef":{"kind":"GitRepository","name":"platform"},"dependsOn":[{"name":"infra"}]}`).Flux.Kustomization
	require.NotNil(t, kustomization.Source.Ref)
	require.NotNil(t, kustomization.DependsOn[0].Ref)
	release := build("helm.toolkit.fluxcd.io/v2", "HelmRelease", `{"chartRef":{"kind":"OCIRepository","name":"chart"},"dependsOn":[{"name":"db"}]}`).Flux.HelmRelease
	require.NotNil(t, release.Source.Ref)
	require.NotNil(t, release.DependsOn[0].Ref)
	chart := build("source.toolkit.fluxcd.io/v1", "HelmChart", `{"chart":"podinfo","sourceRef":{"kind":"HelmRepository","name":"podinfo"}}`).Flux.Source
	require.NotNil(t, chart.ChartSource.Ref)
}

// Details and rows offer Reconcile with the one of Suspend and Resume that
// applies.
func TestFluxObjectsOfferReconcileAndSuspendOrResume(t *testing.T) {
	descriptor := NewDescriptor("kustomize.toolkit.fluxcd.io", "v1", "kustomizations", "Kustomization", "kustomizations.kustomize.toolkit.fluxcd.io")
	build := func(spec string) (*Details, streamrows.NamespaceCustomSummary) {
		object := &unstructured.Unstructured{}
		require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"kustomize.toolkit.fluxcd.io/v1","kind":"Kustomization","metadata":{"name":"apps","namespace":"flux-system"},"spec":`+spec+`}`)))
		return BuildDetails("cluster-a", object, descriptor, resourcemodel.ResourceScopeNamespaced),
			BuildNamespaceStreamSummary(streamrows.ClusterMeta{ClusterID: "cluster-a"}, object, descriptor, "flux-system")
	}

	detail, row := build(`{"path":"./apps"}`)
	active := []objectaction.FamilyActionAvailability{{ID: "flux-reconcile"}, {ID: "flux-suspend"}}
	require.Equal(t, active, detail.FamilyActions)
	require.Equal(t, active, row.FamilyActions)

	detail, row = build(`{"path":"./apps","suspend":true}`)
	suspended := []objectaction.FamilyActionAvailability{
		{ID: "flux-reconcile", DisabledReason: "Flux does not reconcile a suspended object."}, {ID: "flux-resume"},
	}
	require.Equal(t, suspended, detail.FamilyActions)
	require.Equal(t, suspended, row.FamilyActions)
}
