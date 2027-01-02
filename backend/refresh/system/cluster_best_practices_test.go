package system

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

// The Best Practices view follows its real stores through the production
// subsystem: a Deployment written to its ingest store rings the view and shows
// in the next read, a status-only update does not ring, and labelling its
// namespace privileged takes its Security finding away.
func TestBestPracticesFollowTheirIngestStores(t *testing.T) {
	h := newIngestHarness(t)
	practices := h.subscribe(t, "cluster-best-practices", "")
	namespaces := h.store(t, namespaceGVR)
	deployments := h.store(t, deploymentGVR)
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "ns-a", ResourceVersion: "1"}}
	require.NoError(t, namespaces.Replace([]interface{}{namespace}, "1"))
	collect(practices, 100*time.Millisecond)

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a", UID: "web-uid", ResourceVersion: "1"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			HostNetwork: true,
			Containers: []corev1.Container{{Name: "app", Image: "app:1.0", Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
			}}},
		}}},
	}
	require.NoError(t, deployments.Add(deployment))
	require.Equal(t, 1, collect(practices, 300*time.Millisecond))
	require.Equal(t, []string{"web"}, h.rowNames(t, "cluster-best-practices", ""))

	scaled := deployment.DeepCopy()
	scaled.ResourceVersion = "2"
	scaled.Status.ReadyReplicas = 1
	require.NoError(t, deployments.Update(scaled))
	require.Equal(t, 0, collect(practices, 200*time.Millisecond))

	privileged := namespace.DeepCopy()
	privileged.ResourceVersion = "2"
	privileged.Labels = map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}
	require.NoError(t, namespaces.Update(privileged))
	require.Equal(t, 1, collect(practices, 300*time.Millisecond))
	require.Empty(t, h.rowNames(t, "cluster-best-practices", ""))
}

var podDisruptionBudgetGVR = policyv1.SchemeGroupVersion.WithResource("poddisruptionbudgets")

func replicatedDeployment(name string, replicas int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a", UID: types.UID("uid-" + name), ResourceVersion: "1"},
		Spec: appsv1.DeploymentSpec{Replicas: ptr.To(replicas), Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1.0", Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
			}}}},
		}},
	}
}

func (h *ingestHarness) bestPractices(t *testing.T) snapshot.ClusterBestPracticesSnapshot {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), "cluster-best-practices", "c1|")
	require.NoError(t, err)
	return snap.Payload.(snapshot.ClusterBestPracticesSnapshot)
}

func bestPracticeChecks(payload snapshot.ClusterBestPracticesSnapshot, name string) []string {
	for _, row := range payload.Rows {
		if row.Ref.Name != name {
			continue
		}
		checks := make([]string, 0, len(row.Causes))
		for _, cause := range row.Causes {
			checks = append(checks, cause.Type)
		}
		return checks
	}
	return nil
}

// The join checks follow the real Service and PodDisruptionBudget stores:
// a Service selecting the pods of a Deployment without a readiness probe adds
// that finding, and a budget covering its replicas takes the budget finding
// away, each with one ring.
func TestBestPracticesJoinTheirServiceAndBudgetStores(t *testing.T) {
	h := newIngestHarness(t)
	practices := h.subscribe(t, "cluster-best-practices", "")
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "ns-a", ResourceVersion: "1"}}
	require.NoError(t, h.store(t, namespaceGVR).Replace([]interface{}{namespace}, "1"))
	services := h.store(t, serviceGVR)
	budgets := h.store(t, podDisruptionBudgetGVR)
	require.NoError(t, services.Replace(nil, "1"))
	require.NoError(t, budgets.Replace(nil, "1"))
	require.NoError(t, h.store(t, deploymentGVR).Add(replicatedDeployment("web", 3)))
	collect(practices, 300*time.Millisecond)
	require.Equal(t, []string{string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeChecks(h.bestPractices(t), "web"))

	require.NoError(t, services.Add(&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a", UID: "svc-web", ResourceVersion: "2"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}))
	require.Equal(t, 1, collect(practices, 300*time.Millisecond))
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe), string(bestpractices.CheckNoDisruptionBudget)},
		bestPracticeChecks(h.bestPractices(t), "web"))

	require.NoError(t, budgets.Add(&policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a", UID: "pdb-web", ResourceVersion: "2"},
		Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	}))
	require.Equal(t, 1, collect(practices, 300*time.Millisecond))
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe)}, bestPracticeChecks(h.bestPractices(t), "web"))
}

// A panel can stay open without the Best Practices table mounted. A change
// outside the object's own store must reach its object-details subscription.
func TestBestPracticesRefreshOpenDetailsWithoutATableSubscription(t *testing.T) {
	h := newIngestHarness(t)
	services := h.store(t, serviceGVR)
	require.NoError(t, services.Replace(nil, "1"))
	details := h.subscribe(t, "object-details", "team-a:apps/v1:Deployment:web")
	other := h.subscribe(t, "object-details", "team-b:apps/v1:Deployment:web")

	require.NoError(t, services.Add(&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a", UID: "svc-web", ResourceVersion: "2"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}))
	require.Equal(t, 1, collect(details, 200*time.Millisecond))
	require.Zero(t, collect(other, 100*time.Millisecond))

	h.subsystem.IgnoreTargets.SetIgnoreRules(snapshot.AttentionIgnoreRules{
		ClusterFindingTypes: []string{string(bestpractices.CheckNoReadinessProbe)},
	})
	require.Equal(t, 1, collect(details, 200*time.Millisecond))
	require.Equal(t, 1, collect(other, 200*time.Millisecond))
}

// A store whose first sync is empty still rings the view, because the check
// it held back now runs: budgets that sync with none in the namespace add the
// budget finding.
func TestBestPracticesRingWhenAStoreFirstSyncsEmpty(t *testing.T) {
	h := newIngestHarness(t)
	practices := h.subscribe(t, "cluster-best-practices", "")
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "ns-a", ResourceVersion: "1"}}
	require.NoError(t, h.store(t, namespaceGVR).Replace([]interface{}{namespace}, "1"))
	require.NoError(t, h.store(t, serviceGVR).Replace(nil, "1"))
	require.NoError(t, h.store(t, deploymentGVR).Add(replicatedDeployment("web", 3)))
	collect(practices, 300*time.Millisecond)

	require.NoError(t, h.store(t, podDisruptionBudgetGVR).Replace(nil, "1"))
	require.Equal(t, 1, collect(practices, 300*time.Millisecond))
	require.Equal(t, []string{string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeChecks(h.bestPractices(t), "web"))
}

// The domain waits for the Service and budget stores before its first read,
// but an identity that can't list Services is not held back: the readiness
// probe check is skipped with a notice and the rest is served.
func TestBestPracticesWaitForServicesUnlessTheyCantBeListed(t *testing.T) {
	readiness := domainReadinessResources(domainRegistrations(context.Background(), registrationDeps{cfg: Config{}}))
	require.Contains(t, readiness["cluster-best-practices"].Blocking, "core/services")
	require.Contains(t, readiness["cluster-best-practices"].Blocking, "policy/poddisruptionbudgets")

	h := newIngestHarnessDenying(t, []string{"services"})
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "ns-a", ResourceVersion: "1"}}
	require.NoError(t, h.store(t, namespaceGVR).Replace([]interface{}{namespace}, "1"))
	require.NoError(t, h.store(t, podDisruptionBudgetGVR).Replace(nil, "1"))
	require.NoError(t, h.store(t, deploymentGVR).Add(replicatedDeployment("web", 3)))

	payload := h.bestPractices(t)
	require.Equal(t, []string{string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeChecks(payload, "web"))
	kinds := make([]string, 0, len(payload.Issues))
	for _, issue := range payload.Issues {
		kinds = append(kinds, issue.Kind)
	}
	require.Contains(t, kinds, "Service")
}

// Findings survive a restart from spill, the join checks included: the
// Service store spills the selector on its selection facts and the restored
// stores seed the index.
func TestBestPracticesSurviveSpillRestore(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}})
	server.Create(t, replicatedDeployment("web", 3))
	server.Create(t, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	})
	want := []string{string(bestpractices.CheckNoReadinessProbe), string(bestpractices.CheckNoDisruptionBudget)}
	before := newReflectorHarness(t, server, "")
	require.Eventually(t, func() bool {
		return slices.Equal(want, bestPracticeChecks(before.ingestHarness().bestPractices(t), "web"))
	}, 5*time.Second, 20*time.Millisecond)

	after := newReflectorHarness(t, server, before.spill(t))
	require.Eventually(t, func() bool {
		return slices.Equal(want, bestPracticeChecks(after.ingestHarness().bestPractices(t), "web"))
	}, 5*time.Second, 20*time.Millisecond)
}

// Details build in another domain, so the Best Practices index runs the
// domain's access check itself, with the checker the snapshot service uses.
// A grant revoked after registration must reach Details even while the old
// generation keeps serving.
func TestBestPracticesDetailsApplyTheServeTimeAccessCheck(t *testing.T) {
	revoked := permissions.NewCheckerWithReview("c1", time.Minute, func(_ context.Context, _, resource, _, _ string) (bool, error) {
		return resource != "namespaces", nil
	})
	manager := ingest.NewIngestManager(streamrows.ClusterMeta{ClusterID: "c1"}, kubefake.NewClientset(), nil, nil)
	require.NoError(t, registerNamespaceReflector(manager, snapshot.ClusterMeta{ClusterID: "c1"}))
	var index *snapshot.ClusterBestPracticesIndex
	deps := registrationDeps{
		registry:               domain.New(),
		runtimePerms:           revoked,
		ingestManager:          manager,
		cfg:                    Config{ClusterID: "c1"},
		noteBestPracticesIndex: func(registered *snapshot.ClusterBestPracticesIndex) { index = registered },
	}
	// Registration found every source readable.
	registered := domainpermissions.AllowedResources{}
	for _, requirement := range domainpermissions.RuntimePoliciesByDomain()["cluster-best-practices"].Runtime {
		registered[permissions.ResourceKey(requirement.Group, requirement.Resource)] = true
	}
	require.NoError(t, clusterBestPracticesRegistration(deps, domainpermissions.NewRuntimeAccess()).list.register(registered))
	require.NotNil(t, index)

	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps", UID: "web-uid"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: true,
			Containers: []corev1.Container{{Name: "app", Image: "app:1.0"}}}}}}
	result, checked := bestpractices.CheckObject(deployment)
	require.True(t, checked)
	ref := resourcemodel.ResourceRef{ClusterID: "c1", Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "apps", Name: "web", UID: "web-uid"}
	details := index.JoinObjectBestPractices(context.Background(), ref, result)
	var namespaceIssue string
	for _, issue := range details.Issues {
		if issue.Kind == "Namespace" {
			namespaceIssue = issue.Message
		}
	}
	require.Contains(t, namespaceIssue, "can't be listed", "the revoked namespace grant, not the unsynced store, decides")
}
