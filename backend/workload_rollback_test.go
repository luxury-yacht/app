package backend

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	cgofake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"
)

// buildRevisionHistoryGateway creates a focused resource gateway with a fake
// Kubernetes client pre-populated with the given objects.
func buildRevisionHistoryGateway(client *cgofake.Clientset) *ResourceGateway {
	allowSelfSubjectAccessReviews(client)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:ctx", &clusterClients{
		meta:              ClusterMeta{ID: "config:ctx", Name: "ctx"},
		kubeconfigPath:    "/path",
		kubeconfigContext: "ctx",
		client:            client,
	})
	return fixture.gateway
}

func TestGetRevisionHistoryDeployment(t *testing.T) {
	t.Helper()

	deployUID := types.UID("deploy-uid-abc")

	// Deployment at revision 3 (current).
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "myapp",
			Namespace: "default",
			UID:       deployUID,
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "3",
			},
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "myapp"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "myapp"}},
			},
		},
	}

	isController := true

	// ReplicaSet for revision 1 — has a change-cause annotation.
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "myapp-rs1",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
				"kubernetes.io/change-cause":        "initial deploy",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "myapp",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "myapp", "version": "v1"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "myapp:v1"}}},
			},
		},
	}

	// ReplicaSet for revision 2.
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "myapp-rs2",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "myapp",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "myapp", "version": "v2"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "myapp:v2"}}},
			},
		},
	}

	// ReplicaSet for revision 3 (current).
	rs3 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "myapp-rs3",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "3",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "myapp",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "myapp", "version": "v3"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "myapp:v3"}}},
			},
		},
	}

	// Also create a ReplicaSet owned by a different Deployment — must be excluded.
	otherUID := types.UID("other-deploy-uid")
	rsOther := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other-rs",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "other",
					UID:        otherUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "other"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "other", Image: "other:v1"}}},
			},
		},
	}

	client := cgofake.NewClientset(deploy, rs1, rs2, rs3, rsOther)
	app := buildRevisionHistoryGateway(client)

	entries, err := app.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "default", Name: "myapp"})
	require.NoError(t, err)

	// Expect exactly 3 revisions (the unrelated ReplicaSet must be filtered out).
	require.Len(t, entries, 3, "expected 3 revision entries")

	// Results must be sorted descending by revision number.
	require.Equal(t, int64(3), entries[0].Revision, "first entry should be revision 3")
	require.Equal(t, int64(2), entries[1].Revision, "second entry should be revision 2")
	require.Equal(t, int64(1), entries[2].Revision, "third entry should be revision 1")

	// Revision 3 matches the Deployment's own revision annotation → current.
	require.True(t, entries[0].Current, "revision 3 should be current")
	require.False(t, entries[1].Current, "revision 2 should not be current")
	require.False(t, entries[2].Current, "revision 1 should not be current")

	// Revision 1 has a change-cause annotation.
	require.Equal(t, "initial deploy", entries[2].ChangeCause, "revision 1 should carry change-cause")

	// All pod templates must be non-empty YAML strings.
	for i, e := range entries {
		require.NotEmpty(t, e.Content, "pod template for entry %d (revision %d) should not be empty", i, e.Revision)
	}
}

func TestGetRevisionHistoryUnsupportedKind(t *testing.T) {
	t.Helper()

	client := cgofake.NewClientset()
	app := buildRevisionHistoryGateway(client)

	_, err := app.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "ReplicaSet", Namespace: "default", Name: "myapp"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "ReplicaSet")
}

func TestGetRevisionHistoryNilClient(t *testing.T) {
	t.Helper()

	// clusterClients entry exists but has no kubernetes client set.
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:ctx", &clusterClients{
		meta:              ClusterMeta{ID: "config:ctx", Name: "ctx"},
		kubeconfigPath:    "/path",
		kubeconfigContext: "ctx",
		// client intentionally omitted (nil)
	})

	_, err := fixture.gateway.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "default", Name: "myapp"})
	require.EqualError(t, err, "kubernetes client is not initialized")
}

func TestGetRevisionHistoryStatefulSet(t *testing.T) {
	t.Helper()

	stsUID := types.UID("sts-uid-abc")

	// StatefulSet whose rollout to "db-rev3" is complete.
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "db",
			Namespace: "default",
			UID:       stsUID,
		},
		Status: appsv1.StatefulSetStatus{
			CurrentRevision: "db-rev3",
			UpdateRevision:  "db-rev3",
		},
	}

	isController := true

	// ControllerRevision for revision 1.
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "db-rev1",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "db",
					UID:        stsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 1,
		Data: mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{
			Spec: appsv1.StatefulSetSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "db", Image: "postgres:12"}},
					},
				},
			},
		}),
	}

	// ControllerRevision for revision 2.
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "db-rev2",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "db",
					UID:        stsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 2,
		Data: mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{
			Spec: appsv1.StatefulSetSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "db", Image: "postgres:13"}},
					},
				},
			},
		}),
	}

	// ControllerRevision for revision 3 — matches updateRevision.
	cr3 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "db-rev3",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "db",
					UID:        stsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 3,
		Data: mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{
			Spec: appsv1.StatefulSetSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "db", Image: "postgres:14"}},
					},
				},
			},
		}),
	}

	client := cgofake.NewClientset(sts, cr1, cr2, cr3)
	app := buildRevisionHistoryGateway(client)

	entries, err := app.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "StatefulSet", Namespace: "default", Name: "db"})
	require.NoError(t, err)

	// Expect exactly 3 revisions.
	require.Len(t, entries, 3, "expected 3 revision entries")

	// Results must be sorted descending by revision number.
	require.Equal(t, int64(3), entries[0].Revision, "first entry should be revision 3")
	require.Equal(t, int64(2), entries[1].Revision, "second entry should be revision 2")
	require.Equal(t, int64(1), entries[2].Revision, "third entry should be revision 1")

	// Only revision 3 (name "db-rev3") should be marked as current.
	require.True(t, entries[0].Current, "revision 3 should be current (matches updateRevision)")
	require.False(t, entries[1].Current, "revision 2 should not be current")
	require.False(t, entries[2].Current, "revision 1 should not be current")

	// All pod templates must be non-empty YAML strings.
	for i, e := range entries {
		require.NotEmpty(t, e.Content, "pod template for entry %d (revision %d) should not be empty", i, e.Revision)
	}
}

// A stuck rollout leaves status.currentRevision on the old revision while the
// spec already holds the new one. The revision to roll back to is the old one.
func TestStatefulSetRollbackDuringARolloutOffersTheRevisionBeforeIt(t *testing.T) {
	template := func(image string) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: image}}}}
	}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: "sts-uid"},
		Spec:       appsv1.StatefulSetSpec{Template: template("postgres:broken")},
		Status:     appsv1.StatefulSetStatus{CurrentRevision: "db-good", UpdateRevision: "db-broken"},
	}
	isController := true
	revision := func(name string, number int64, image string) *appsv1.ControllerRevision {
		return &appsv1.ControllerRevision{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "db", UID: "sts-uid", Controller: &isController},
			}},
			Revision: number,
			Data:     mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{Template: template(image)}}),
		}
	}
	client := cgofake.NewClientset(sts, revision("db-good", 1, "postgres:14"), revision("db-broken", 2, "postgres:broken"))
	app := buildRevisionHistoryGateway(client)

	entries, err := app.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "StatefulSet", Namespace: "default", Name: "db"})
	require.NoError(t, err)
	current := map[int64]bool{}
	for _, entry := range entries {
		current[entry.Revision] = entry.Current
	}
	require.Equal(t, map[int64]bool{1: false, 2: true}, current)
}

func TestGetRevisionHistoryDaemonSet(t *testing.T) {
	t.Helper()

	dsUID := types.UID("ds-uid-xyz")

	// DaemonSet — no currentRevision exposed in status.
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "logging-agent",
			Namespace: "kube-system",
			UID:       dsUID,
		},
	}

	isController := true

	// ControllerRevision for revision 1.
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "logging-agent-rev1",
			Namespace: "kube-system",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "DaemonSet",
					Name:       "logging-agent",
					UID:        dsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 1,
		Data: mustMarshalControllerRevisionData(t, &appsv1.DaemonSet{
			Spec: appsv1.DaemonSetSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: "fluent/fluent-bit:1.9"}},
					},
				},
			},
		}),
	}

	// ControllerRevision for revision 2 — highest, so must be current.
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "logging-agent-rev2",
			Namespace: "kube-system",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "DaemonSet",
					Name:       "logging-agent",
					UID:        dsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 2,
		Data: mustMarshalControllerRevisionData(t, &appsv1.DaemonSet{
			Spec: appsv1.DaemonSetSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: "fluent/fluent-bit:2.0"}},
					},
				},
			},
		}),
	}

	client := cgofake.NewClientset(ds, cr1, cr2)
	app := buildRevisionHistoryGateway(client)

	entries, err := app.GetRevisionHistory(resourcemodel.ResourceRef{ClusterID: "config:ctx", Group: "apps", Version: "v1", Kind: "DaemonSet", Namespace: "kube-system", Name: "logging-agent"})
	require.NoError(t, err)

	// Expect exactly 2 revisions.
	require.Len(t, entries, 2, "expected 2 revision entries")

	// Results must be sorted descending by revision number.
	require.Equal(t, int64(2), entries[0].Revision, "first entry should be revision 2")
	require.Equal(t, int64(1), entries[1].Revision, "second entry should be revision 1")

	// Highest revision (2) must be marked as current since DaemonSet has no currentRevision name.
	require.True(t, entries[0].Current, "revision 2 (highest) should be current")
	require.False(t, entries[1].Current, "revision 1 should not be current")

	// All pod templates must be non-empty YAML strings.
	for i, e := range entries {
		require.NotEmpty(t, e.Content, "pod template for entry %d (revision %d) should not be empty", i, e.Revision)
	}
}

// mustMarshalControllerRevisionData JSON-marshals obj into a runtime.RawExtension.
// It fails the test immediately if marshalling fails.
func mustMarshalControllerRevisionData(t *testing.T, obj interface{}) runtime.RawExtension {
	t.Helper()
	raw, err := json.Marshal(obj)
	require.NoError(t, err, "failed to marshal controller revision data")
	return runtime.RawExtension{Raw: raw}
}

// TestRollbackWorkloadDeployment verifies that rolling back a Deployment to a previous
// revision replaces its pod template with the one from the target ReplicaSet.
// rollbackDeploymentObjects is a Deployment at revision 2 (nginx:1.25) with the
// ReplicaSets for revision 1 (nginx:1.23, the rollback target) and revision 2.
func rollbackDeploymentObjects() []runtime.Object {
	deployUID := types.UID("rollback-deploy-uid")
	isController := true

	// Deployment currently at revision 2 (nginx:1.25).
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "webapp",
			Namespace: "default",
			UID:       deployUID,
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "webapp"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "webapp"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.25"}}},
			},
		},
	}

	// ReplicaSet for revision 1 (nginx:1.23) — the rollback target.
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "webapp-rs1",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "webapp",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "webapp"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.23"}}},
			},
		},
	}

	// ReplicaSet for revision 2 (current, nginx:1.25).
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "webapp-rs2",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "webapp",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "webapp"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.25"}}},
			},
		},
	}

	return []runtime.Object{deploy, rs1, rs2}
}

func TestRollbackWorkloadDeployment(t *testing.T) {
	t.Helper()

	client := cgofake.NewClientset(rollbackDeploymentObjects()...)
	app := buildRevisionHistoryGateway(client)
	app.responseCache = newResponseCache(time.Minute, 10)
	detailKey := liveDetailCacheKey("Deployment", "default", "webapp")
	app.seedResponseCache("config:ctx", detailKey, "stale")

	err := app.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: "webapp"}, 1)
	require.NoError(t, err)
	_, cached := app.responseCacheLookup("config:ctx", detailKey)
	require.False(t, cached, "expected workload detail cache to be evicted after rollback")

	// Read the deployment back from the fake client and verify the container image was rolled back.
	updated, err := client.AppsV1().Deployments("default").Get(t.Context(), "webapp", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, updated.Spec.Template.Spec.Containers, 1)
	require.Equal(t, "nginx:1.23", updated.Spec.Template.Spec.Containers[0].Image,
		"deployment container image should be rolled back to nginx:1.23")
}

// A ReplicaSet's template carries the controller's pod-template-hash label, which
// differs on every revision and is not part of the Deployment's own template. It
// must not appear as a change in the history or be written back by a rollback.
func TestDeploymentRevisionsOmitReplicaSetHashLabel(t *testing.T) {
	objects := rollbackDeploymentObjects()
	for _, object := range objects {
		if replicaSet, ok := object.(*appsv1.ReplicaSet); ok {
			replicaSet.Spec.Template.Labels[appsv1.DefaultDeploymentUniqueLabelKey] = replicaSet.Name + "-hash"
		}
	}
	client := cgofake.NewClientset(objects...)
	app := buildRevisionHistoryGateway(client)
	target := resourcemodel.ResourceRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: "webapp"}

	entries, err := app.GetRevisionHistory(target)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	for _, entry := range entries {
		require.NotContains(t, entry.Content, appsv1.DefaultDeploymentUniqueLabelKey)
		require.Contains(t, entry.Content, "app: webapp")
	}

	require.NoError(t, app.rollbackWorkloadAction(target, 1))
	updated, err := client.AppsV1().Deployments("default").Get(t.Context(), "webapp", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"app": "webapp"}, updated.Spec.Template.Labels)
}

// TestRollbackWorkloadStatefulSet verifies that rolling back a StatefulSet to a previous
// revision replaces its pod template using the stored ControllerRevision data.
// A user who may not update the workload must not be able to roll it back, and
// the refusal must come before anything is written.
func TestRollbackWorkloadRequiresWorkloadUpdatePermission(t *testing.T) {
	client := cgofake.NewClientset(rollbackDeploymentObjects()...)
	app := buildRevisionHistoryGateway(client)
	// Deny only update on this Deployment; every other access review stays allowed.
	client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attrs := review.Spec.ResourceAttributes
		denied := attrs != nil && attrs.Verb == "update" && attrs.Group == "apps" && attrs.Resource == "deployments" &&
			attrs.Namespace == "default" && attrs.Name == "webapp"
		review.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: !denied}
		if denied {
			review.Status.Reason = "deployment update denied"
		}
		return true, review, nil
	})
	client.ClearActions()

	err := app.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: "webapp"}, 1)
	require.ErrorContains(t, err, "deployment update denied")

	for _, action := range client.Actions() {
		if action.GetResource().Resource == "deployments" {
			require.NotContains(t, []string{"update", "patch"}, action.GetVerb(), "denied rollback wrote to the deployment")
		}
	}
	current, err := client.AppsV1().Deployments("default").Get(t.Context(), "webapp", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "nginx:1.25", current.Spec.Template.Spec.Containers[0].Image)
}

func TestRollbackWorkloadStatefulSet(t *testing.T) {
	t.Helper()

	stsUID := types.UID("rollback-sts-uid")
	isController := true

	// StatefulSet currently at revision 2 (redis:7).
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cache",
			Namespace: "default",
			UID:       stsUID,
		},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "cache"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cache"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "cache", Image: "redis:7"}}},
			},
		},
		Status: appsv1.StatefulSetStatus{
			CurrentRevision: "cache-rev2",
			UpdateRevision:  "cache-rev2",
		},
	}

	// ControllerRevision for revision 1 (postgres:14) — the rollback target.
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cache-rev1",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "cache",
					UID:        stsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 1,
		Data: mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{
			Spec: appsv1.StatefulSetSpec{
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cache"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "cache", Image: "postgres:14"}}},
				},
			},
		}),
	}

	// ControllerRevision for revision 2 (current, redis:7).
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cache-rev2",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "cache",
					UID:        stsUID,
					Controller: &isController,
				},
			},
		},
		Revision: 2,
		Data: mustMarshalControllerRevisionData(t, &appsv1.StatefulSet{
			Spec: appsv1.StatefulSetSpec{
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cache"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "cache", Image: "redis:7"}}},
				},
			},
		}),
	}

	client := cgofake.NewClientset(sts, cr1, cr2)
	app := buildRevisionHistoryGateway(client)

	err := app.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "StatefulSet", Name: "cache"}, 1)
	require.NoError(t, err)

	// Read the statefulset back and verify the container image changed.
	updated, err := client.AppsV1().StatefulSets("default").Get(t.Context(), "cache", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, updated.Spec.Template.Spec.Containers, 1)
	require.Equal(t, "postgres:14", updated.Spec.Template.Spec.Containers[0].Image,
		"statefulset container image should be rolled back to postgres:14")
}

// TestRollbackWorkloadRevisionNotFound verifies that requesting a non-existent revision
// returns an error without modifying the workload.
func TestRollbackWorkloadRevisionNotFound(t *testing.T) {
	t.Helper()

	deployUID := types.UID("notfound-deploy-uid")
	isController := true

	// Deployment at revision 1 only.
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api",
			Namespace: "default",
			UID:       deployUID,
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
			},
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "api"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "myapi:v1"}}},
			},
		},
	}

	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-rs1",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "api",
					UID:        deployUID,
					Controller: &isController,
				},
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "api"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "myapi:v1"}}},
			},
		},
	}

	client := cgofake.NewClientset(deploy, rs1)
	app := buildRevisionHistoryGateway(client)

	// Revision 99 does not exist — expect an error.
	err := app.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: "api"}, 99)
	require.Error(t, err)
	require.Contains(t, err.Error(), "revision 99 not found")
}

// TestRollbackWorkloadUnsupportedKind verifies that attempting to roll back an unsupported
// workload kind (e.g. ReplicaSet) returns an error immediately.
func TestRollbackWorkloadUnsupportedKind(t *testing.T) {
	t.Helper()

	client := cgofake.NewClientset()
	app := buildRevisionHistoryGateway(client)

	err := app.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "ReplicaSet", Name: "myset"}, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ReplicaSet")
}

func TestRollbackWorkloadRequiresNamespacedObjectIdentity(t *testing.T) {
	gateway := newResourceGatewayFixture().gateway

	require.EqualError(t,
		gateway.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "", Group: "apps", Version: "v1", Kind: "Deployment", Name: "webapp"}, 1),
		"namespace is required",
	)
	require.EqualError(t,
		gateway.rollbackWorkloadAction(ObjectActionTargetRef{ClusterID: "config:ctx", Namespace: "default", Group: "apps", Version: "v1", Kind: "Deployment", Name: ""}, 1),
		"name is required",
	)
}
