package backend

import (
	"context"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	cgofake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/stretchr/testify/require"
)

func newResourcePermissionFixture(clusterID string, client *cgofake.Clientset, dynamicClient *dynamicfake.FakeDynamicClient) *resourceGatewayFixture {
	fixture := newResourceGatewayFixture()
	fixture.setCluster(clusterID, &clusterClients{
		meta: ClusterMeta{ID: clusterID, Name: clusterID}, client: client, dynamicClient: dynamicClient,
	})
	return fixture
}

func TestRestartWorkloadRequiresPatchPermission(t *testing.T) {
	client := cgofake.NewClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "demo"}},
			},
		},
	})
	denySelfSubjectAccessReviews(client, "no patch deployments")

	gateway := newResourcePermissionFixture("cluster-a", client, nil).gateway

	err := gateway.restartWorkloadAction(context.Background(), ObjectActionTargetRef{ClusterID: "cluster-a", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: "demo"})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denial, got %v", err)
	}
	for _, action := range client.Actions() {
		if action.Matches("patch", "deployments") {
			t.Fatalf("deployment patch should not run after permission denial: %#v", action)
		}
	}
}

func TestDeleteResourceByGVKRequiresDeletePermission(t *testing.T) {
	client := cgofake.NewClientset()
	denySelfSubjectAccessReviews(client, "no delete pods")
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())

	gateway := newResourcePermissionFixture("cluster-a", client, dynamicClient).gateway

	_, err := gateway.RunObjectAction(ObjectActionRequest{
		Action: ObjectActionDelete,
		Target: objectActionTarget("cluster-a", "", "v1", "Pod", "default", "demo"),
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denial, got %v", err)
	}
	if actions := dynamicClient.Actions(); len(actions) != 0 {
		t.Fatalf("dynamic client should not be called after permission denial: %#v", actions)
	}
}

func TestTriggerCronJobRequiresJobCreatePermission(t *testing.T) {
	client := cgofake.NewClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default"},
		Spec: batchv1.CronJobSpec{
			Schedule: "0 * * * *",
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers:    []corev1.Container{{Name: "backup", Image: "busybox"}},
							RestartPolicy: corev1.RestartPolicyNever,
						},
					},
				},
			},
		},
	})
	denySelfSubjectAccessReviews(client, "no create jobs")

	gateway := newResourcePermissionFixture("cluster-a", client, nil).gateway

	_, err := gateway.triggerCronJobAction(ObjectActionTargetRef{ClusterID: "cluster-a", Namespace: "default", Group: "batch", Version: "v1", Kind: "CronJob", Name: "backup"})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denial, got %v", err)
	}
	for _, action := range client.Actions() {
		if action.Matches("create", "jobs") {
			t.Fatalf("job create should not run after permission denial: %#v", action)
		}
	}
}

func TestSuspendCronJobRequiresPatchPermission(t *testing.T) {
	client := cgofake.NewClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default"},
	})
	denySelfSubjectAccessReviews(client, "no patch cronjobs")

	gateway := newResourcePermissionFixture("cluster-a", client, nil).gateway

	err := gateway.suspendCronJobAction(context.Background(), ObjectActionTargetRef{ClusterID: "cluster-a", Namespace: "default", Group: "batch", Version: "v1", Kind: "CronJob", Name: "backup"}, true)
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denial, got %v", err)
	}
	for _, action := range client.Actions() {
		if action.Matches("patch", "cronjobs") {
			t.Fatalf("cronjob patch should not run after permission denial: %#v", action)
		}
	}
}

func TestDrainPodPermissionFollowsEvictionSupport(t *testing.T) {
	tests := []struct {
		name             string
		seedEviction     bool
		disableEviction  bool
		expectedVerb     string
		expectedResource string
		expectedSub      string
	}{
		{
			name:             "uses eviction create when supported",
			seedEviction:     true,
			expectedVerb:     "create",
			expectedResource: "pods",
			expectedSub:      "eviction",
		},
		{
			name:             "uses delete when eviction unsupported",
			expectedVerb:     "delete",
			expectedResource: "pods",
		},
		{
			name:             "uses delete when eviction disabled",
			seedEviction:     true,
			disableEviction:  true,
			expectedVerb:     "delete",
			expectedResource: "pods",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := cgofake.NewClientset()
			seedDrainEvictionDiscovery(t, client, tc.seedEviction)
			var attrs *authorizationv1.ResourceAttributes
			client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
				review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
				copied := *review.Spec.ResourceAttributes
				attrs = &copied
				review.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: true}
				return true, review, nil
			})

			gateway := newResourceGatewayFixture().gateway
			deps := common.Dependencies{
				KubernetesClient: client,
				ClusterID:        "cluster-a",
			}
			deps.ResourceResolver = objectcatalog.NewResourceResolver(deps, nil)
			err := gateway.requireDrainPodPermission(context.Background(), deps, DrainNodeOptions{DisableEviction: tc.disableEviction})
			if err != nil {
				t.Fatalf("requireDrainPodPermission: %v", err)
			}
			if attrs == nil {
				t.Fatal("expected self subject access review")
			}
			if attrs.Verb != tc.expectedVerb || attrs.Resource != tc.expectedResource || attrs.Subresource != tc.expectedSub {
				t.Fatalf("unexpected attrs: verb=%q resource=%q subresource=%q", attrs.Verb, attrs.Resource, attrs.Subresource)
			}
		})
	}
}

// The account can have lost its permissions since the drain began, or the kubeconfig can
// name another server by now. Pods must not be evicted on because of that.
func TestRunningDrainCanBeCancelledWithoutPermission(t *testing.T) {
	const clusterID = "cluster-cancel-denied"
	const nodeName = "worker-cancel-denied"
	client := cgofake.NewClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: nodeName},
	})
	denySelfSubjectAccessReviews(client, "no node maintenance")
	fixture := newResourcePermissionFixture(clusterID, client, nil)
	job := fixture.nodeMaintenance.StartDrainForCluster(nodeName, DrainNodeOptions{}, clusterID, clusterID)
	stopped := false
	fixture.nodeMaintenance.RegisterCancel(job.ID, func() { stopped = true })

	require.Error(t, fixture.gateway.operations.CancelDrainNodeJob("another-cluster", job.ID))
	require.False(t, stopped)
	require.NoError(t, fixture.gateway.operations.CancelDrainNodeJob(clusterID, job.ID))
	require.True(t, stopped)
}

// The app keeps its drains itself, so they can be read whatever their cluster answers. A
// window reads them again whenever the running operations are published.
func TestNodeDrainsAreReadFromTheAppAfterEachChange(t *testing.T) {
	const clusterID, nodeName = "cluster-drains", "worker-a"
	store := nodemaintenance.NewStore(5)
	var published []string
	var operations *OperationsCoordinator
	operations = NewOperationsCoordinator(OperationsCoordinatorDependencies{
		DrainStore: store,
		EmitEvent: func(name string, _ ...interface{}) {
			if name == runtimeOperationsListEventName {
				published = append(published, string(operations.ListNodeDrains(clusterID, nodeName).Drains[0].Status))
			}
		},
	})
	older := store.StartDrainForCluster(nodeName, DrainNodeOptions{}, clusterID, clusterID)
	older.Complete(nodemaintenance.DrainStatusSucceeded, "")
	store.StartDrainForCluster(nodeName, DrainNodeOptions{}, "another-cluster", "")
	store.StartDrainForCluster("worker-b", DrainNodeOptions{}, clusterID, clusterID)

	job := store.StartDrainForCluster(nodeName, DrainNodeOptions{}, clusterID, clusterID)
	require.True(t, operations.registerDrainOperation(job, operations.clusterOperationEpoch(clusterID)))
	require.NoError(t, operations.CancelDrainNodeJob(clusterID, job.ID))
	job.Complete(nodemaintenance.DrainStatusCancelled, "")
	operations.unregisterRuntimeOperation(job.ID)

	require.Equal(t, []string{"running", "canceling", "cancelled"}, published)
	listed := operations.ListNodeDrains(clusterID, "Worker-A")
	require.Len(t, listed.Drains, 2)
	require.ElementsMatch(t, []string{older.ID, job.ID}, []string{listed.Drains[0].ID, listed.Drains[1].ID})
	_, version := store.Snapshot(clusterID, nodeName)
	require.Equal(t, version, listed.Version, "a snapshot of the cluster must be comparable")
}

func seedDrainEvictionDiscovery(t *testing.T, client *cgofake.Clientset, supported bool) {
	t.Helper()

	discoveryClient, ok := client.Discovery().(*fakediscovery.FakeDiscovery)
	if !ok {
		t.Fatalf("expected fake discovery client, got %T", client.Discovery())
	}
	resources := []metav1.APIResource{}
	if supported {
		resources = append(resources, metav1.APIResource{
			Name:    "pods/eviction",
			Kind:    "Eviction",
			Group:   "policy",
			Version: "v1",
		})
	}
	discoveryClient.Resources = []*metav1.APIResourceList{{
		GroupVersion: "v1",
		APIResources: resources,
	}}
}
