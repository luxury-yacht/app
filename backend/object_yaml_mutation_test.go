package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsfake "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/fake"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/apimachinery/pkg/util/validation/field"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clientfake "k8s.io/client-go/kubernetes/fake"
	kubescheme "k8s.io/client-go/kubernetes/scheme"
	cgotesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/resources/common"
)

func setupYAMLTestApp(t *testing.T) (*ResourceGateway, *dynamicfake.FakeDynamicClient, string) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to register apps scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to register core scheme: %v", err)
	}

	initialDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "demo",
			Namespace:       "default",
			UID:             types.UID("demo-uid"),
			ResourceVersion: "42",
			Labels:          map[string]string{"app": "demo"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To[int32](1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "demo"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "app", Image: "nginx:1.25"}},
				},
			},
		},
		Status: appsv1.DeploymentStatus{
			Replicas: 1,
		},
	}

	client := clientfake.NewClientset(initialDeployment.DeepCopy())
	allowSelfSubjectAccessReviews(client)
	discovery := client.Discovery().(*fakediscovery.FakeDiscovery)
	discovery.Resources = []*metav1.APIResourceList{
		{
			GroupVersion: "apps/v1",
			APIResources: []metav1.APIResource{
				{
					Name:         "deployments",
					SingularName: "deployment",
					Namespaced:   true,
					Kind:         "Deployment",
				},
			},
		},
	}

	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme, initialDeployment.DeepCopyObject())
	dynamicClient.Fake.PrependReactor("patch", "*", func(action cgotesting.Action) (bool, runtime.Object, error) {
		patchAction := action.(cgotesting.PatchActionImpl)
		current, err := dynamicClient.Tracker().Get(
			patchAction.GetResource(),
			patchAction.GetNamespace(),
			patchAction.GetName(),
		)
		if err != nil {
			return true, nil, err
		}

		currentObj := current.(*unstructured.Unstructured)
		currentJSON, err := json.Marshal(currentObj.Object)
		if err != nil {
			return true, nil, err
		}

		var patchedJSON []byte
		switch patchAction.GetPatchType() {
		case types.MergePatchType:
			patchedJSON, err = jsonpatch.MergePatch(currentJSON, patchAction.GetPatch())
		case types.StrategicMergePatchType:
			patchedJSON, err = strategicpatch.StrategicMergePatch(currentJSON, patchAction.GetPatch(), &appsv1.Deployment{})
		default:
			return true, nil, fmt.Errorf("unexpected patch type %s", patchAction.GetPatchType())
		}
		if err != nil {
			return true, nil, err
		}

		patchedObj := &unstructured.Unstructured{}
		if err := patchedObj.UnmarshalJSON(patchedJSON); err != nil {
			return true, nil, err
		}

		if len(patchAction.GetPatchOptions().DryRun) > 0 {
			patchedObj.SetResourceVersion(currentObj.GetResourceVersion())
			return true, patchedObj, nil
		}

		patchedObj.SetResourceVersion(nextResourceVersion(currentObj.GetResourceVersion()))
		if err := dynamicClient.Tracker().Update(patchAction.GetResource(), patchedObj, patchAction.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, patchedObj, nil
	})
	apiExtClient := apiextensionsfake.NewClientset()
	clusterID := "config:ctx"
	fixture := newResourceGatewayFixture()
	fixture.setCluster(clusterID, &clusterClients{
		meta:                ClusterMeta{ID: clusterID, Name: "ctx"},
		kubeconfigPath:      "/path",
		kubeconfigContext:   "ctx",
		client:              client,
		dynamicClient:       dynamicClient,
		apiextensionsClient: apiExtClient,
	})

	// discovery.Resources above advertises apps/v1 Deployment so the injected
	// resource resolver can resolve the GVR without needing a GVR cache to seed.

	return fixture.gateway, dynamicClient, clusterID
}

func nextResourceVersion(current string) string {
	value, err := strconv.Atoi(current)
	if err != nil {
		return current
	}
	return strconv.Itoa(value + 1)
}

func TestObjectMutationContextRequiresOperationContext(t *testing.T) {
	deps := common.Dependencies{
		KubernetesClient: clientfake.NewClientset(),
		DynamicClient:    dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}

	//lint:ignore SA1012 This test deliberately exercises the rejected nil-context boundary.
	ctx, err := objectMutationContext(nil, deps)
	if err == nil {
		t.Fatal("expected missing operation context to fail")
	}
	if ctx != nil {
		t.Fatalf("expected no context on failure, got %T", ctx)
	}
	if !strings.Contains(err.Error(), "operation context is required") {
		t.Fatalf("expected operation-context error, got %q", err)
	}
}

func TestObjectMutationContextUsesAvailableContext(t *testing.T) {
	callerContext, cancelCallerContext := context.WithCancel(context.Background())
	defer cancelCallerContext()
	baseDependencies := common.Dependencies{
		KubernetesClient: clientfake.NewClientset(),
		DynamicClient:    dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}

	tests := []struct {
		name     string
		ctx      context.Context
		deps     common.Dependencies
		expected context.Context
	}{
		{name: "caller context", ctx: callerContext, deps: baseDependencies, expected: callerContext},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, err := objectMutationContext(test.ctx, test.deps)
			if err != nil {
				t.Fatalf("expected available context to be accepted: %v", err)
			}
			if ctx != test.expected {
				t.Fatal("expected available context to be preserved")
			}
		})
	}
}

func TestApplyObjectYamlSuccess(t *testing.T) {
	app, _, clusterID := setupYAMLTestApp(t)
	app.responseCache = newResponseCache(time.Minute, 10)

	request := ObjectYAMLMutationRequest{
		BaseYAML: baseYAML(),
		YAML: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: default
  uid: demo-uid
  resourceVersion: "42"
spec:
  replicas: 4
  selector:
    matchLabels:
      app: demo
  template:
    metadata:
      labels:
        app: demo
    spec:
      containers:
        - name: app
          image: nginx:1.27
`,
		Kind:            "Deployment",
		APIVersion:      "apps/v1",
		Namespace:       "default",
		Name:            "demo",
		UID:             "demo-uid",
		ResourceVersion: "42",
	}
	gvk := schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}
	gvkKey := objectDetailCacheKeyForGVK(gvk, "default", "demo")
	headerKey := objectHeaderMetadataCacheKey(gvk, "default", "demo")
	app.seedResponseCache(clusterID, gvkKey, "stale-gvk")
	app.seedResponseCache(clusterID, headerKey, "stale-header")

	response, err := app.ApplyObjectYaml(clusterID, request)
	if err != nil {
		t.Fatalf("apply failed: %v", err)
	}
	if response.ResourceVersion != "43" {
		t.Fatalf("expected new resourceVersion 43 in apply response, got %q", response.ResourceVersion)
	}
	if _, ok := app.responseCacheLookup(clusterID, gvkKey); ok {
		t.Fatalf("expected GVK detail cache to be evicted after apply")
	}
	if _, ok := app.responseCacheLookup(clusterID, headerKey); ok {
		t.Fatalf("expected header metadata cache to be evicted after apply")
	}
}

// Past 2^53 a float64 rounds whole numbers, so a save would silently store
// another value, even for a number the user never touched: a custom resource's
// list is sent whole.
func TestSavingYAMLKeepsLargeNumbersExact(t *testing.T) {
	widget := func(id string, count int) string {
		return fmt.Sprintf(`"apiVersion": example.com/v1
"kind": Widget
"metadata": {"name": demo}
"spec":
  id: %s
  items:
    - {serial: 1234567890123456789, count: %d}
`, id, count)
	}
	base, desired, err := parseMutationObjects(ObjectYAMLMutationRequest{
		BaseYAML: widget("5", 1), YAML: widget("9007199254740993", 2),
		Kind: "Widget", APIVersion: "example.com/v1", Name: "demo",
	})
	if err != nil {
		t.Fatalf("failed to parse the edit: %v", err)
	}

	patch, _, err := buildKubectlEditPatch(
		schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}, base, desired, base)
	if err != nil {
		t.Fatalf("failed to build the patch: %v", err)
	}

	want := `{"spec":{"id":9007199254740993,"items":[{"count":2,"serial":1234567890123456789}]}}`
	if string(patch) != want {
		t.Fatalf("patch sent to the server:\n got %s\nwant %s", patch, want)
	}
}

// A strategic merge patch sends a PodDisruptionBudget's selector whole with every
// edit, which would undo a change someone else made to it.
func TestSavingAPodDisruptionBudgetSendsOnlyTheEditedLabels(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "policy", Version: "v1", Kind: "PodDisruptionBudget"}
	for _, tc := range []struct{ name, desired, want string }{
		{
			"another field edited",
			disruptionBudgetYAML(2, "{matchLabels: {app: web}}"),
			`{"spec":{"minAvailable":2}}`,
		},
		{
			"selector edited",
			disruptionBudgetYAML(1, "{matchLabels: {app: web, tier: a}}"),
			`{"spec":{"selector":{"matchLabels":{"tier":"a"}}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := parseYAMLToUnstructured(disruptionBudgetYAML(1, "{matchLabels: {app: web}}"))
			if err != nil {
				t.Fatalf("failed to parse the baseline: %v", err)
			}
			desired, err := parseYAMLToUnstructured(tc.desired)
			if err != nil {
				t.Fatalf("failed to parse the edit: %v", err)
			}

			patch, _, err := buildKubectlEditPatch(gvk, base, desired, base)
			if err != nil {
				t.Fatalf("failed to build the patch: %v", err)
			}

			if string(patch) != tc.want {
				t.Fatalf("patch sent to the server:\n got %s\nwant %s", patch, tc.want)
			}
		})
	}
}

// A new Kubernetes release may mark more fields to be sent whole.
func TestKindsWithFieldsAStrategicPatchSendsWholeUseAMergePatch(t *testing.T) {
	for gvk, kind := range kubescheme.Scheme.AllKnownTypes() {
		if strings.HasSuffix(gvk.Kind, "List") {
			continue
		}
		if sendsAFieldWhole(kind, map[reflect.Type]bool{}) && !usesJSONMergePatch(gvk) {
			t.Errorf("%s has a field a strategic patch sends whole even when unchanged", gvk)
		}
	}
}

func sendsAFieldWhole(kind reflect.Type, seen map[reflect.Type]bool) bool {
	for kind.Kind() == reflect.Pointer || kind.Kind() == reflect.Slice || kind.Kind() == reflect.Map {
		kind = kind.Elem()
	}
	if kind.Kind() != reflect.Struct || seen[kind] {
		return false
	}
	seen[kind] = true
	for i := range kind.NumField() {
		field := kind.Field(i)
		if strings.Contains(field.Tag.Get("patchStrategy"), "replace") || sendsAFieldWhole(field.Type, seen) {
			return true
		}
	}
	return false
}

func disruptionBudgetYAML(minAvailable int, selector string) string {
	return fmt.Sprintf(`apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: demo, namespace: default}
spec:
  minAvailable: %d
  selector: %s
`, minAvailable, selector)
}

// Deleting the last label often leaves an empty "labels:" line, or none. Saving
// that must remove only the labels the edit removed: another tool may have
// added one since the edit began.
func TestApplyObjectYamlKeepsLabelsSomeoneElseAdded(t *testing.T) {
	withLabels := func(labels string) string {
		return strings.Replace(baseYAML(), "  uid: demo-uid\n", labels+"  uid: demo-uid\n", 1)
	}
	for _, tc := range []struct {
		name, base, draft string
		want              map[string]string
	}{
		{"last label deleted, key left empty", "  labels: {app: demo}\n", "  labels:\n", map[string]string{"team": "x"}},
		{"labels block deleted", "  labels: {app: demo}\n", "", map[string]string{"team": "x"}},
		{"empty key typed where there were none", "", "  labels:\n", map[string]string{"app": "demo", "team": "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, dynamicClient, clusterID := setupYAMLTestApp(t)
			resource := dynamicClient.Resource(appsv1.SchemeGroupVersion.WithResource("deployments")).Namespace("default")
			live, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
			if err != nil {
				t.Fatalf("failed to get live deployment: %v", err)
			}
			live.SetLabels(map[string]string{"app": "demo", "team": "x"})
			if err := dynamicClient.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), live, "default"); err != nil {
				t.Fatalf("failed to update live deployment: %v", err)
			}

			_, err = app.ApplyObjectYaml(clusterID, ObjectYAMLMutationRequest{
				BaseYAML: withLabels(tc.base), YAML: withLabels(tc.draft),
				Kind: "Deployment", APIVersion: "apps/v1", Namespace: "default", Name: "demo",
				UID: "demo-uid", ResourceVersion: "42",
			})
			if err != nil {
				t.Fatalf("apply failed: %v", err)
			}

			stored, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
			if err != nil {
				t.Fatalf("failed to fetch stored deployment: %v", err)
			}
			if got := stored.GetLabels(); !maps.Equal(got, tc.want) {
				t.Fatalf("stored labels: got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApplyObjectYamlPatchesAgainstLatestObject(t *testing.T) {
	app, dynamicClient, clusterID := setupYAMLTestApp(t)

	resource := dynamicClient.Resource(appsv1.SchemeGroupVersion.WithResource("deployments")).Namespace("default")
	live, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get live deployment: %v", err)
	}
	live.SetResourceVersion("99")
	live.SetAnnotations(map[string]string{"syncedAt": "now"})
	if err := dynamicClient.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), live, "default"); err != nil {
		t.Fatalf("failed to update live deployment: %v", err)
	}

	request := ObjectYAMLMutationRequest{
		BaseYAML:        baseYAML(),
		YAML:            strings.Replace(baseYAML(), "nginx:1.26", "nginx:1.27", 1),
		Kind:            "Deployment",
		APIVersion:      "apps/v1",
		Namespace:       "default",
		Name:            "demo",
		UID:             "demo-uid",
		ResourceVersion: "42",
	}

	response, err := app.ApplyObjectYaml(clusterID, request)
	if err != nil {
		t.Fatalf("expected apply to succeed despite live drift: %v", err)
	}
	if response.ResourceVersion != "100" {
		t.Fatalf("expected apply to increment live resourceVersion to 100, got %q", response.ResourceVersion)
	}

	updated, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to fetch updated deployment: %v", err)
	}
	if updated.GetAnnotations()["syncedAt"] != "now" {
		t.Fatalf("expected live annotations to be preserved, got %#v", updated.GetAnnotations())
	}
	containers, _, err := unstructured.NestedSlice(updated.Object, "spec", "template", "spec", "containers")
	if err != nil || len(containers) == 0 {
		t.Fatalf("expected updated containers, got %#v err=%v", containers, err)
	}
	first, ok := containers[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected first container map, got %#v", containers[0])
	}
	if first["image"] != "nginx:1.27" {
		t.Fatalf("expected image nginx:1.27, got %#v", first["image"])
	}
}

func TestBuildKubectlEditPatchRejectsMetadataManagedFieldsChanges(t *testing.T) {
	for _, tc := range []struct {
		name string
		gvk  schema.GroupVersionKind
	}{
		{
			name: "strategic built-in",
			gvk:  schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"},
		},
		{
			name: "json merge custom resource",
			gvk:  schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": tc.gvk.GroupVersion().String(),
				"kind":       tc.gvk.Kind,
				"metadata": map[string]interface{}{
					"name":      "demo",
					"namespace": "default",
				},
			}}
			desired := base.DeepCopy()
			if err := unstructured.SetNestedSlice(
				desired.Object,
				[]interface{}{
					map[string]interface{}{
						"manager":   "other-controller",
						"operation": "Update",
					},
				},
				"metadata",
				"managedFields",
			); err != nil {
				t.Fatalf("failed to set managedFields: %v", err)
			}

			_, _, err := buildKubectlEditPatch(tc.gvk, base, desired, base)
			if err == nil {
				t.Fatalf("expected managedFields precondition error")
			}
			if !strings.Contains(err.Error(), "managedFields") {
				t.Fatalf("expected managedFields error, got %v", err)
			}
		})
	}
}

func TestApplyObjectYamlRejectsProtectedFieldBypassAttempts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		editedYAML  string
		expectedErr string
	}{
		{
			name: "status",
			editedYAML: baseYAML() + `status:
  replicas: 99
`,
			expectedErr: "status",
		},
		{
			name: "generated annotation",
			editedYAML: strings.Replace(
				baseYAML(),
				"metadata:\n  name: demo\n",
				"metadata:\n  name: demo\n  annotations:\n    deployment.kubernetes.io/revision: \"9\"\n",
				1,
			),
			expectedErr: "deployment.kubernetes.io/revision",
		},
		{
			name: "generation",
			editedYAML: strings.Replace(
				baseYAML(),
				"  resourceVersion: \"42\"\n",
				"  resourceVersion: \"42\"\n  generation: 7\n",
				1,
			),
			expectedErr: "generation",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, clusterID := setupYAMLTestApp(t)
			request := ObjectYAMLMutationRequest{
				BaseYAML:        baseYAML(),
				YAML:            tc.editedYAML,
				Kind:            "Deployment",
				APIVersion:      "apps/v1",
				Namespace:       "default",
				Name:            "demo",
				UID:             "demo-uid",
				ResourceVersion: "42",
			}

			_, err := app.ApplyObjectYaml(clusterID, request)
			if err == nil {
				t.Fatalf("expected protected field validation error")
			}
			if !strings.Contains(err.Error(), tc.expectedErr) {
				t.Fatalf("expected error to mention %q, got %v", tc.expectedErr, err)
			}
		})
	}
}

func TestApplyObjectYamlPreservesAuthoritativeResourceVersion(t *testing.T) {
	app, _, clusterID := setupYAMLTestApp(t)

	request := ObjectYAMLMutationRequest{
		BaseYAML: baseYAML(),
		YAML: strings.Replace(
			baseYAML(),
			"  resourceVersion: \"42\"\n",
			"  resourceVersion: \"999\"\n",
			1,
		),
		Kind:            "Deployment",
		APIVersion:      "apps/v1",
		Namespace:       "default",
		Name:            "demo",
		UID:             "demo-uid",
		ResourceVersion: "42",
	}

	response, err := app.ApplyObjectYaml(clusterID, request)
	if err != nil {
		t.Fatalf("expected edited resourceVersion to be preserved, got error: %v", err)
	}
	if response.ResourceVersion != "43" {
		t.Fatalf("expected live resourceVersion to advance from 42 to 43, got %q", response.ResourceVersion)
	}
}

func TestMergeObjectYamlWithLatestStrategicMergesBuiltInLists(t *testing.T) {
	app, dynamicClient, clusterID := setupYAMLTestApp(t)
	resource := dynamicClient.Resource(appsv1.SchemeGroupVersion.WithResource("deployments")).Namespace("default")
	liveDeployment, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to fetch deployment: %v", err)
	}
	liveDeployment.SetResourceVersion("99")
	liveDeployment.SetAnnotations(map[string]string{"syncedAt": "now"})
	if err := unstructured.SetNestedSlice(liveDeployment.Object, []interface{}{
		map[string]interface{}{
			"name":  "app",
			"image": "nginx:1.25",
			"resources": map[string]interface{}{
				"limits": map[string]interface{}{
					"cpu": "1",
				},
			},
		},
	}, "spec", "template", "spec", "containers"); err != nil {
		t.Fatalf("failed to set containers: %v", err)
	}
	if err := dynamicClient.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), liveDeployment, "default"); err != nil {
		t.Fatalf("failed to seed live deployment: %v", err)
	}

	response, err := app.MergeObjectYamlWithLatest(clusterID, ObjectYAMLReloadMergeRequest{
		BaseYAML:   deploymentYAML("42", "nginx:1.25"),
		DraftYAML:  deploymentYAML("42", "nginx:1.26"),
		Kind:       "Deployment",
		APIVersion: "apps/v1",
		Namespace:  "default",
		Name:       "demo",
		UID:        "demo-uid",
	})
	if err != nil {
		t.Fatalf("MergeObjectYamlWithLatest returned error: %v", err)
	}
	if response.ResourceVersion != "99" {
		t.Fatalf("expected merged response to use live resourceVersion 99, got %q", response.ResourceVersion)
	}
	if !strings.Contains(response.CurrentYAML, "syncedAt: now") {
		t.Fatalf("expected current YAML to include latest annotations, got %q", response.CurrentYAML)
	}
	if !strings.Contains(response.MergedYAML, "image: nginx:1.26") {
		t.Fatalf("expected merged YAML to keep local image edit, got %q", response.MergedYAML)
	}
	if !strings.Contains(response.MergedYAML, "cpu: \"1\"") {
		t.Fatalf("expected merged YAML to keep live container resources, got %q", response.MergedYAML)
	}
	if !strings.Contains(response.MergedYAML, "resourceVersion: \"99\"") {
		t.Fatalf("expected merged YAML to use live resourceVersion, got %q", response.MergedYAML)
	}
}

func TestMergeObjectYamlWithLatestRejectsConflictingBuiltInListEdits(t *testing.T) {
	app, dynamicClient, clusterID := setupYAMLTestApp(t)
	resource := dynamicClient.Resource(appsv1.SchemeGroupVersion.WithResource("deployments")).Namespace("default")
	liveDeployment, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to fetch deployment: %v", err)
	}
	liveDeployment.SetResourceVersion("99")
	if err := unstructured.SetNestedSlice(liveDeployment.Object, []interface{}{
		map[string]interface{}{
			"name":  "app",
			"image": "nginx:1.27",
		},
	}, "spec", "template", "spec", "containers"); err != nil {
		t.Fatalf("failed to set containers: %v", err)
	}
	if err := dynamicClient.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), liveDeployment, "default"); err != nil {
		t.Fatalf("failed to seed live deployment: %v", err)
	}

	response, err := app.MergeObjectYamlWithLatest(clusterID, ObjectYAMLReloadMergeRequest{
		BaseYAML:   deploymentYAML("42", "nginx:1.25"),
		DraftYAML:  deploymentYAML("42", "nginx:1.26"),
		Kind:       "Deployment",
		APIVersion: "apps/v1",
		Namespace:  "default",
		Name:       "demo",
		UID:        "demo-uid",
	})
	if err != nil {
		t.Fatalf("expected the merge conflict as a result, got error %v", err)
	}
	objErr := response.YAMLConflict
	if objErr == nil {
		t.Fatalf("expected reload merge conflict")
	}
	if objErr.Code != objectYAMLMergeConflictCode {
		t.Fatalf("expected merge conflict code %q, got %q", objectYAMLMergeConflictCode, objErr.Code)
	}
	if objErr.CurrentResourceVersion != "99" {
		t.Fatalf("expected live resourceVersion 99, got %q", objErr.CurrentResourceVersion)
	}
	if !strings.Contains(objErr.CurrentYAML, "image: nginx:1.27") {
		t.Fatalf("expected conflict payload to include live YAML, got %q", objErr.CurrentYAML)
	}
}

func TestMergeObjectYamlWithLatestDetectsUIDMismatch(t *testing.T) {
	app, dynamicClient, clusterID := setupYAMLTestApp(t)
	resource := dynamicClient.Resource(appsv1.SchemeGroupVersion.WithResource("deployments")).Namespace("default")
	liveDeployment, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to fetch deployment: %v", err)
	}
	liveDeployment.SetUID(types.UID("replacement-uid"))
	liveDeployment.SetResourceVersion("99")
	if err := dynamicClient.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), liveDeployment, "default"); err != nil {
		t.Fatalf("failed to seed replacement deployment: %v", err)
	}

	response, err := app.MergeObjectYamlWithLatest(clusterID, ObjectYAMLReloadMergeRequest{
		BaseYAML:   deploymentYAML("42", "nginx:1.25"),
		DraftYAML:  deploymentYAML("42", "nginx:1.26"),
		Kind:       "Deployment",
		APIVersion: "apps/v1",
		Namespace:  "default",
		Name:       "demo",
		UID:        "demo-uid",
	})
	if err != nil {
		t.Fatalf("expected the uid mismatch as a result, got error %v", err)
	}
	objErr := response.YAMLConflict
	if objErr == nil {
		t.Fatalf("expected reload merge uid mismatch")
	}
	if objErr.Code != "ObjectUIDMismatch" {
		t.Fatalf("expected ObjectUIDMismatch code, got %q", objErr.Code)
	}
	if !strings.Contains(objErr.Message, "current uid is replacement-uid") {
		t.Fatalf("unexpected uid mismatch message: %q", objErr.Message)
	}
}

func TestNamespaceLabel(t *testing.T) {
	if got := namespaceLabel(""); got != "<cluster-scoped>" {
		t.Fatalf("expected cluster scoped label, got %q", got)
	}
	if got := namespaceLabel("ns"); got != "ns" {
		t.Fatalf("expected namespace passthrough, got %q", got)
	}
}

func TestNormalizeObjectYAMLStripsMetadata(t *testing.T) {
	obj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"kind":       "ConfigMap",
			"apiVersion": "v1",
			"metadata": map[string]interface{}{
				"name":                       "cfg",
				"managedFields":              "x",
				"selfLink":                   "link",
				"uid":                        "uid",
				"creationTimestamp":          "now",
				"deletionTimestamp":          "soon",
				"deletionGracePeriodSeconds": int64(5),
				"generation":                 int64(2),
			},
			"status": map[string]interface{}{"state": "ignore"},
			"data":   map[string]interface{}{"a": "b"},
		},
	}

	normalized, err := normalizeObjectYAML(obj)
	if err != nil {
		t.Fatalf("normalize error: %v", err)
	}
	for _, field := range []string{"managedFields", "selfLink", "uid", "creationTimestamp", "deletionTimestamp", "status"} {
		if strings.Contains(normalized, field) {
			t.Fatalf("expected %s to be stripped, got %s", field, normalized)
		}
	}
	if !strings.Contains(normalized, "data:\n  a: b") {
		t.Fatalf("expected data to remain, got %s", normalized)
	}
}

func TestSanitizeForUpdateStripsServerManagedMetadata(t *testing.T) {
	obj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"kind":       "ConfigMap",
			"apiVersion": "v1",
			"metadata": map[string]interface{}{
				"name":                       "cfg",
				"uid":                        "uid",
				"managedFields":              "x",
				"selfLink":                   "link",
				"creationTimestamp":          "now",
				"deletionTimestamp":          "soon",
				"deletionGracePeriodSeconds": int64(5),
				"generation":                 int64(2),
			},
			"status": map[string]interface{}{"state": "ignore"},
			"data":   map[string]interface{}{"a": "b"},
		},
	}

	sanitized := sanitizeForUpdate(obj, "77")
	metadata, _, err := unstructured.NestedMap(sanitized.Object, "metadata")
	if err != nil {
		t.Fatalf("failed to read metadata: %v", err)
	}
	for _, key := range []string{
		"uid",
		"managedFields",
		"selfLink",
		"creationTimestamp",
		"deletionTimestamp",
		"deletionGracePeriodSeconds",
		"generation",
	} {
		if _, exists := metadata[key]; exists {
			t.Fatalf("expected %s to be stripped, got %#v", key, metadata)
		}
	}
	if sanitized.GetResourceVersion() != "77" {
		t.Fatalf("expected resourceVersion 77, got %q", sanitized.GetResourceVersion())
	}
}

func TestWrapKubernetesErrorKeepsStatusErrors(t *testing.T) {
	statusErr := apierrors.NewInvalid(
		schema.GroupKind{Group: "apps", Kind: "Deployment"},
		"demo",
		field.ErrorList{
			field.Required(field.NewPath("spec", "replicas"), "field required"),
		},
	)

	if wrapped := wrapKubernetesError(statusErr, "apply failed"); wrapped != error(statusErr) {
		t.Fatalf("expected the Kubernetes error unchanged, got %T: %v", wrapped, wrapped)
	}
	plain := errors.New("connection reset")
	if wrapped := wrapKubernetesError(plain, "apply failed"); !errors.Is(wrapped, plain) || wrapped.Error() != "apply failed: connection reset" {
		t.Fatalf("expected a wrapped non-API error, got %v", wrapped)
	}
}

func TestWrapKubernetesErrorUsesDefaultMessage(t *testing.T) {
	err := errors.New("boom")
	wrapped := wrapKubernetesError(err, "apply failed")
	if wrapped == nil || !strings.Contains(wrapped.Error(), "apply failed") {
		t.Fatalf("expected wrapped error to include default message")
	}
}

func TestGetGVRForGVKFallsBackToCache(t *testing.T) {
	app, _, clusterID := setupYAMLTestApp(t)

	dependencies, _, err := app.resolveClusterDependencies(clusterID)
	if err != nil {
		t.Fatalf("resolve cluster dependencies: %v", err)
	}
	gvr, namespaced, err := resolveObjectYAMLGVR(context.Background(), dependencies, schema.GroupVersionKind{
		Group:   "apps",
		Version: "v1",
		Kind:    "Deployment",
	}, objectYAMLResolverMutationFallback)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gvr.Resource != "deployments" || gvr.Group != "apps" || gvr.Version != "v1" {
		t.Fatalf("unexpected GVR: %#v", gvr)
	}
	if !namespaced {
		t.Fatalf("expected namespaced resource")
	}
}

func TestGetGVRForGVKWithoutClientFails(t *testing.T) {
	app := newResourceGatewayFixture().gateway
	dependencies, _, err := app.resolveClusterDependencies("missing")
	if err == nil {
		_, _, err = resolveObjectYAMLGVR(context.Background(), dependencies, schema.GroupVersionKind{Kind: "Deployment"}, objectYAMLResolverMutationFallback)
	}
	if err == nil {
		t.Fatalf("expected error for missing client")
	}
}

func baseYAML() string {
	return "apiVersion: apps/v1\n" +
		"kind: Deployment\n" +
		"metadata:\n" +
		"  name: demo\n" +
		"  namespace: default\n" +
		"  uid: demo-uid\n" +
		"  resourceVersion: \"42\"\n" +
		"spec:\n" +
		"  replicas: 2\n" +
		"  selector:\n" +
		"    matchLabels:\n" +
		"      app: demo\n" +
		"  template:\n" +
		"    metadata:\n" +
		"      labels:\n" +
		"        app: demo\n" +
		"    spec:\n" +
		"      containers:\n" +
		"        - name: app\n" +
		"          image: nginx:1.26\n"
}

func deploymentYAML(resourceVersion, image string) string {
	return "apiVersion: apps/v1\n" +
		"kind: Deployment\n" +
		"metadata:\n" +
		"  name: demo\n" +
		"  namespace: default\n" +
		fmt.Sprintf("  resourceVersion: %q\n", resourceVersion) +
		"spec:\n" +
		"  replicas: 1\n" +
		"  selector:\n" +
		"    matchLabels:\n" +
		"      app: demo\n" +
		"  template:\n" +
		"    metadata:\n" +
		"      labels:\n" +
		"        app: demo\n" +
		"    spec:\n" +
		"      containers:\n" +
		"        - name: app\n" +
		fmt.Sprintf("          image: %s\n", image)
}
