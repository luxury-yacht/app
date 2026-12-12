package flux

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func action(t *testing.T, id string) objectaction.FamilyActionDefinition {
	t.Helper()
	for _, definition := range Actions {
		if definition.ID == id {
			return definition
		}
	}
	t.Fatalf("no Flux action %q", id)
	return objectaction.FamilyActionDefinition{}
}

func reconcileRequested(object *unstructured.Unstructured, requestedAt, handledAt string) *unstructured.Unstructured {
	object.SetAnnotations(map[string]string{"reconcile.fluxcd.io/requestedAt": requestedAt})
	if handledAt != "" {
		_ = unstructured.SetNestedField(object.Object, handledAt, "status", "lastHandledReconcileAt")
	}
	return object
}

func TestReconcileIsDeclaredForEveryFluxKind(t *testing.T) {
	require.ElementsMatch(t,
		[]string{"Kustomization", "HelmRelease", "GitRepository", "OCIRepository", "HelmRepository", "HelmChart", "Bucket"},
		action(t, "flux-reconcile").Kinds)
}

// Reconcile asks the controller to reconcile now, as `flux reconcile` does, and
// holds off while the controller cannot or has not yet taken a request.
func TestReconcileIsUnavailableUntilFluxCanTakeIt(t *testing.T) {
	reconcile := action(t, "flux-reconcile")
	ready := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{}`)
	require.Empty(t, reconcile.DisabledReason(ready))

	suspended := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"suspend":true}`, `{}`)
	require.Equal(t, "Flux does not reconcile a suspended object.", reconcile.DisabledReason(suspended))

	for _, spec := range []string{`{"type":"oci"}`, `{"type":"oci","suspend":true}`} {
		static := object("source.toolkit.fluxcd.io/v1", "HelmRepository", spec, `{}`)
		require.Equal(t, "Flux does not reconcile an OCI HelmRepository.", reconcile.DisabledReason(static), spec)
	}

	pending := reconcileRequested(object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{}`), "2026-12-11T12:00:01Z", "2026-12-11T12:00:00Z")
	require.Equal(t, "A reconcile is already pending.", reconcile.DisabledReason(pending))
	never := reconcileRequested(object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{}`), "2026-12-11T12:00:01Z", "")
	require.Equal(t, "A reconcile is already pending.", reconcile.DisabledReason(never))

	handled := reconcileRequested(object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{}`), "2026-12-11T12:00:01Z", "2026-12-11T12:00:01Z")
	require.Empty(t, reconcile.DisabledReason(handled))

	patch := reconcile.Patch(ready)
	requestedAt := patch["metadata"].(map[string]any)["annotations"].(map[string]any)["reconcile.fluxcd.io/requestedAt"].(string)
	_, err := time.Parse(time.RFC3339Nano, requestedAt)
	require.NoError(t, err)
}

// An object offers only the one of Suspend and Resume that changes it.
func TestSuspendAndResumeAreOfferedByState(t *testing.T) {
	suspend, resume := action(t, "flux-suspend"), action(t, "flux-resume")
	active := object("helm.toolkit.fluxcd.io/v2", "HelmRelease", `{}`, `{}`)
	suspended := object("helm.toolkit.fluxcd.io/v2", "HelmRelease", `{"suspend":true}`, `{}`)

	require.True(t, suspend.Offered(active))
	require.False(t, resume.Offered(active))
	require.False(t, suspend.Offered(suspended))
	require.True(t, resume.Offered(suspended))
	require.Equal(t, map[string]any{"spec": map[string]any{"suspend": true}}, suspend.Patch(active))
	require.Equal(t, map[string]any{"spec": map[string]any{"suspend": false}}, resume.Patch(suspended))

	// Flux ignores spec.suspend on an OCI HelmRepository, so neither changes it.
	for _, spec := range []string{`{"type":"oci"}`, `{"type":"oci","suspend":true}`} {
		static := object("source.toolkit.fluxcd.io/v1", "HelmRepository", spec, `{}`)
		require.False(t, suspend.Offered(static), spec)
		require.False(t, resume.Offered(static), spec)
	}
}
