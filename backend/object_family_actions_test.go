/*
 * backend/object_family_actions_test.go
 *
 * Add-on families declare their own object actions, which run through
 * RunObjectAction as one generic action. Before writing, the backend checks that
 * the declaration fits the object, that the caller may patch it, and that the
 * action is still available on the live object; the write is held to the UID the
 * user saw and the version the backend read. The fake clients do not evaluate
 * those guards, so the tests assert what is sent to the API server, which is
 * what enforces them, or emulate it.
 */

package backend

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	cgofake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

const (
	familyActionCluster   = "config:ctx"
	argoRefreshAnnotation = "argocd.argoproj.io/refresh"
)

type familyActionFixture struct {
	app     *resourceGatewayFixture
	kube    *cgofake.Clientset
	dynamic *dynamicfake.FakeDynamicClient
}

func newFamilyActionFixture(t *testing.T, objects ...runtime.Object) familyActionFixture {
	t.Helper()
	kube := cgofake.NewClientset()
	verbs := metav1.Verbs{"get", "list", "patch"}
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "argoproj.io/v1alpha1", APIResources: []metav1.APIResource{
			{Name: "applications", Kind: "Application", Namespaced: true, Verbs: verbs},
			{Name: "appprojects", Kind: "AppProject", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "cert-manager.io/v1", APIResources: []metav1.APIResource{
			{Name: "certificates", Kind: "Certificate", Namespaced: true, Verbs: verbs},
		}},
		{GroupVersion: "kustomize.toolkit.fluxcd.io/v1", APIResources: []metav1.APIResource{
			{Name: "kustomizations", Kind: "Kustomization", Namespaced: true, Verbs: verbs},
		}},
	}
	dynamic := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), objects...)
	app := newResourceGatewayFixture()
	app.setCluster(familyActionCluster, &clusterClients{
		meta:              ClusterMeta{ID: familyActionCluster, Name: "ctx"},
		kubeconfigPath:    "/path",
		kubeconfigContext: "ctx",
		client:            kube,
		dynamicClient:     dynamic,
	})
	return familyActionFixture{app: app, kube: kube, dynamic: dynamic}
}

func familyActionObject(apiVersion, kind, name, uid string, annotations map[string]any) *unstructured.Unstructured {
	metadata := map[string]any{"name": name, "namespace": "argocd", "uid": uid, "resourceVersion": "1"}
	if annotations != nil {
		metadata["annotations"] = annotations
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": metadata}}
}

func argoApplication(annotations map[string]any) *unstructured.Unstructured {
	return familyActionObject("argoproj.io/v1alpha1", "Application", "shop", "uid-shop", annotations)
}

func familyActionRequest(group, version, kind, name, uid, familyActionID string) ObjectActionRequest {
	target := objectActionTarget(familyActionCluster, group, version, kind, "argocd", name)
	target.UID = uid
	return ObjectActionRequest{Action: ObjectActionFamilyAction, Target: target, FamilyActionID: familyActionID}
}

// mergePatchesSent decodes every merge patch sent to the dynamic client.
func mergePatchesSent(t *testing.T, actions []clienttesting.Action) []map[string]any {
	t.Helper()
	bodies := []map[string]any{}
	for _, action := range actions {
		patch, ok := action.(clienttesting.PatchAction)
		if !ok {
			continue
		}
		require.Equal(t, types.MergePatchType, patch.GetPatchType())
		var body map[string]any
		require.NoError(t, json.Unmarshal(patch.GetPatch(), &body))
		bodies = append(bodies, body)
	}
	return bodies
}

func TestFamilyActionPatchesTheObjectTheUserSelected(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		uid      string
		expected map[string]any
	}{
		{"refresh asks Argo CD to compare again", "argocd-refresh", "uid-shop", map[string]any{
			"uid": "uid-shop", "resourceVersion": "1", "annotations": map[string]any{argoRefreshAnnotation: "normal"},
		}},
		{"hard refresh also asks it to render the manifests again", "argocd-hard-refresh", "uid-shop", map[string]any{
			"uid": "uid-shop", "resourceVersion": "1", "annotations": map[string]any{argoRefreshAnnotation: "hard"},
		}},
		{"without a UID it goes by name", "argocd-refresh", "", map[string]any{
			"resourceVersion": "1", "annotations": map[string]any{argoRefreshAnnotation: "normal"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newFamilyActionFixture(t, argoApplication(nil))
			allowSelfSubjectAccessReviews(fixture.kube)

			_, err := fixture.app.gateway.RunObjectAction(familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", tc.uid, tc.id))

			require.NoError(t, err)
			require.Equal(t, []map[string]any{{"metadata": tc.expected}}, mergePatchesSent(t, fixture.dynamic.Actions()))
		})
	}
}

func TestFamilyActionRefusesBeforeWriting(t *testing.T) {
	pending := map[string]any{argoRefreshAnnotation: "normal"}
	cases := []struct {
		name    string
		object  *unstructured.Unstructured
		request ObjectActionRequest
		deny    bool
		reason  errorstatus.Reason
	}{
		{"an action no family declares", argoApplication(nil),
			familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "", "argocd-delete-everything"), false, errorstatus.ReasonBadRequest},
		{"a request that names no action", argoApplication(nil),
			familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "", ""), false, errorstatus.ReasonBadRequest},
		{"an Application action on another Argo CD kind",
			familyActionObject("argoproj.io/v1alpha1", "AppProject", "default", "uid-project", nil),
			familyActionRequest("argoproj.io", "v1alpha1", "AppProject", "default", "", "argocd-refresh"), false, errorstatus.ReasonBadRequest},
		{"an Argo CD action on another family's object",
			familyActionObject("cert-manager.io/v1", "Certificate", "shop-tls", "uid-cert", nil),
			familyActionRequest("cert-manager.io", "v1", "Certificate", "shop-tls", "", "argocd-refresh"), false, errorstatus.ReasonBadRequest},
		{"a caller who may not patch the object", argoApplication(nil),
			familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "", "argocd-refresh"), true, errorstatus.ReasonForbidden},
		{"an action the live object no longer offers", argoApplication(pending),
			familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "", "argocd-hard-refresh"), false, errorstatus.ReasonConflict},
		{"an object replaced since the user selected it", argoApplication(nil),
			familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "uid-the-user-saw", "argocd-refresh"), false, errorstatus.ReasonConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newFamilyActionFixture(t, tc.object)
			if tc.deny {
				denySelfSubjectAccessReviews(fixture.kube, "not allowed")
			} else {
				allowSelfSubjectAccessReviews(fixture.kube)
			}

			_, err := fixture.app.gateway.RunObjectAction(tc.request)

			require.Error(t, err)
			require.Equal(t, tc.reason, errorstatus.Classify(err).Reason, "got %v", err)
			require.Empty(t, mergePatchesSent(t, fixture.dynamic.Actions()), "nothing may be written")
		})
	}
}

// Another write can land between reading the live object and patching it. The
// patch carries the version it was judged on, as the API server enforces, so a
// concurrent refresh is never replaced: the action re-reads the object, finds
// that refresh pending, and refuses. A change that leaves the action available,
// such as Argo CD updating the Application's status, only makes it try again.
func TestFamilyActionNeverOverwritesAConcurrentChange(t *testing.T) {
	applications := schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}
	cases := []struct {
		name       string
		concurrent func(*unstructured.Unstructured)
		refuses    bool
		refresh    string
	}{
		{"a hard refresh that lands first", func(application *unstructured.Unstructured) {
			application.SetAnnotations(map[string]string{argoRefreshAnnotation: "hard"})
		}, true, "hard"},
		{"a status update from Argo CD", func(application *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedField(application.Object, "OutOfSync", "status", "sync", "status"))
		}, false, "normal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newFamilyActionFixture(t, argoApplication(nil))
			allowSelfSubjectAccessReviews(fixture.kube)
			tracker := fixture.dynamic.Tracker()
			// The first read returns the Application, then the concurrent write lands.
			read := false
			fixture.dynamic.PrependReactor("get", "applications", func(clienttesting.Action) (bool, runtime.Object, error) {
				if read {
					return false, nil, nil
				}
				read = true
				current, err := tracker.Get(applications, "argocd", "shop")
				require.NoError(t, err)
				changed := current.(*unstructured.Unstructured).DeepCopy()
				tc.concurrent(changed)
				changed.SetResourceVersion("2")
				require.NoError(t, tracker.Update(applications, changed, "argocd"))
				return true, current, nil
			})
			// Like the API server, refuse a patch whose resourceVersion is stale.
			fixture.dynamic.PrependReactor("patch", "applications", func(action clienttesting.Action) (bool, runtime.Object, error) {
				var body struct {
					Metadata struct {
						ResourceVersion string `json:"resourceVersion"`
					} `json:"metadata"`
				}
				require.NoError(t, json.Unmarshal(action.(clienttesting.PatchAction).GetPatch(), &body))
				current, err := tracker.Get(applications, "argocd", "shop")
				require.NoError(t, err)
				if version := body.Metadata.ResourceVersion; version != "" && version != current.(*unstructured.Unstructured).GetResourceVersion() {
					return true, nil, apierrors.NewConflict(applications.GroupResource(), "shop", errors.New("the object has been modified"))
				}
				return false, nil, nil
			})

			_, err := fixture.app.gateway.RunObjectAction(familyActionRequest("argoproj.io", "v1alpha1", "Application", "shop", "uid-shop", "argocd-refresh"))

			if tc.refuses {
				require.Equal(t, errorstatus.ReasonConflict, errorstatus.Classify(err).Reason, "got %v", err)
			} else {
				require.NoError(t, err)
			}
			stored, err := tracker.Get(applications, "argocd", "shop")
			require.NoError(t, err)
			require.Equal(t, tc.refresh, stored.(*unstructured.Unstructured).GetAnnotations()[argoRefreshAnnotation])
		})
	}
}

func fluxKustomization(suspended bool) *unstructured.Unstructured {
	object := familyActionObject("kustomize.toolkit.fluxcd.io/v1", "Kustomization", "apps", "uid-apps", nil)
	object.Object["spec"] = map[string]any{"path": "./apps", "suspend": suspended}
	return object
}

// Suspend and Resume write spec.suspend as `flux suspend` and `flux resume` do,
// and only to an object they would change: a second click on a stale menu, after
// someone else already suspended the object, is refused rather than repeated.
func TestFluxSuspendAndResumeChangeOnlyAnObjectInTheOtherState(t *testing.T) {
	for _, tc := range []struct {
		name      string
		suspended bool
		id        string
		expected  map[string]any
	}{
		{"suspend an active Kustomization", false, "flux-suspend", map[string]any{"suspend": true}},
		{"resume a suspended Kustomization", true, "flux-resume", map[string]any{"suspend": false}},
		{"suspend one already suspended", true, "flux-suspend", nil},
		{"resume one that is not suspended", false, "flux-resume", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newFamilyActionFixture(t, fluxKustomization(tc.suspended))
			allowSelfSubjectAccessReviews(fixture.kube)

			_, err := fixture.app.gateway.RunObjectAction(familyActionRequest("kustomize.toolkit.fluxcd.io", "v1", "Kustomization", "apps", "uid-apps", tc.id))

			if tc.expected == nil {
				require.Error(t, err)
				require.Equal(t, errorstatus.ReasonConflict, errorstatus.Classify(err).Reason, "got %v", err)
				require.Empty(t, mergePatchesSent(t, fixture.dynamic.Actions()))
				return
			}
			require.NoError(t, err)
			require.Equal(t, []map[string]any{{
				"metadata": map[string]any{"uid": "uid-apps", "resourceVersion": "1"},
				"spec":     tc.expected,
			}}, mergePatchesSent(t, fixture.dynamic.Actions()))
		})
	}
}
