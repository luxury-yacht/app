package snapshot

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/cronjob"
	"github.com/luxury-yacht/app/backend/resources/daemonset"
	"github.com/luxury-yacht/app/backend/resources/deployment"
	"github.com/luxury-yacht/app/backend/resources/job"
	"github.com/luxury-yacht/app/backend/resources/pods"
	"github.com/luxury-yacht/app/backend/resources/statefulset"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNamespaceWorkloadsBuilderDoesNotPublishUnsyncedPodsAsAuthoritativelyEmpty(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}
	builder := &NamespaceWorkloadsBuilder{
		includePods:         true,
		includeDeployments:  true,
		workloadsMaintained: newTypedMaintainedStore(meta, workloadsQuerypageSchema(), workloadTableQueryAdapter()),
		perBuild:            &perBuildStoreCache[WorkloadSummary]{},
	}
	ctx := WithClusterMeta(context.Background(), meta)
	ctx = withResourceReadiness(ctx, map[string]refresh.ResourceReadiness{
		"core/pods": refresh.ResourceReadinessDegraded,
	})

	snapshot, err := builder.Build(ctx, refresh.JoinClusterScope(meta.ClusterID, "namespace:default?limit=50"))
	require.NoError(t, err)
	payload := snapshot.Payload.(NamespaceWorkloadsSnapshot)
	require.Empty(t, payload.Rows)
	require.Equal(t, ResourceQueryPartial, payload.Completeness)
	require.False(t, payload.TotalIsExact)
	require.Contains(t, issueKinds(payload.Issues), "Pod")
}

// A page is cached until its rows change, but losing access to a kind, or to the
// pods joined onto each row, changes what the next read may show.
func TestNamespaceWorkloadsPageDropsWhatAccessNoLongerAllows(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	source := ingest.NewProjectingStore(NewDeploymentIngestProjector(meta))
	source.SetRetainTable(true)
	maintained := newTypedMaintainedStore(meta, workloadsQuerypageSchema(), workloadTableQueryAdapter())
	source.AddSink(unpublishedSink(maintained, "Deployment"))
	require.NoError(t, source.Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "web"}}))
	builder := &NamespaceWorkloadsBuilder{
		workloadsMaintained: maintained, perBuild: &perBuildStoreCache[WorkloadSummary]{},
		includeDeployments: true, includeStatefulSets: true, includePods: true,
		podIngest: newFakePodWorkloadsIngestSource(meta, nil, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "batch-pod", ResourceVersion: "1"},
		}),
	}
	names := func(resources ...string) []string {
		allowed := domainpermissions.AllowedResources{}
		for _, resource := range resources {
			allowed[resource] = true
		}
		ctx := domainpermissions.WithAllowedResources(WithClusterMeta(t.Context(), meta), namespaceWorkloadsDomainName, allowed)
		snapshot, err := builder.Build(ctx, "cluster-a|namespace:team-a?limit=10&sort=name&sortDirection=asc")
		require.NoError(t, err)
		found := []string{}
		for _, row := range snapshot.Payload.(NamespaceWorkloadsSnapshot).Rows {
			found = append(found, row.Ref.Name)
		}
		return found
	}

	require.Equal(t, []string{"batch-pod", "web"}, names("apps/deployments", "apps/statefulsets", "core/pods"))
	require.Equal(t, []string{"web"}, names("apps/deployments", "apps/statefulsets"))
	require.Empty(t, names("apps/statefulsets"))
}

func TestBuildDeploymentSummaryCarriesCanonicalResourceRef(t *testing.T) {
	object := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name:      "api",
		Namespace: "team-a",
		UID:       "deployment-uid",
	}}

	row := buildDeploymentOwnSummary(
		"cluster-a",
		object,
	)

	require.Equal(t, deployment.BuildResourceModel("cluster-a", object).Ref, row.Ref)
}

func TestRemainingWorkloadSummariesCarryCanonicalResourceRefs(t *testing.T) {
	meta := metav1.ObjectMeta{Name: "worker", Namespace: "team-a", UID: "object-uid"}

	t.Run("StatefulSet", func(t *testing.T) {
		object := &appsv1.StatefulSet{ObjectMeta: meta}
		row := buildStatefulSetOwnSummary("cluster-a", object)
		require.Equal(t, statefulset.BuildResourceModel("cluster-a", object).Ref, row.Ref)
	})

	t.Run("DaemonSet", func(t *testing.T) {
		object := &appsv1.DaemonSet{ObjectMeta: meta}
		row := buildDaemonSetOwnSummary("cluster-a", object)
		require.Equal(t, daemonset.BuildResourceModel("cluster-a", object).Ref, row.Ref)
	})

	t.Run("Job", func(t *testing.T) {
		object := &batchv1.Job{ObjectMeta: meta}
		row := buildJobOwnSummary("cluster-a", object)
		require.Equal(t, job.BuildResourceModel("cluster-a", object).Ref, row.Ref)
	})

	t.Run("CronJob", func(t *testing.T) {
		object := &batchv1.CronJob{ObjectMeta: meta}
		row := buildCronJobOwnSummary("cluster-a", object)
		require.Equal(t, cronjob.BuildResourceModel("cluster-a", object).Ref, row.Ref)
	})

	t.Run("Pod", func(t *testing.T) {
		object := &corev1.Pod{ObjectMeta: meta}
		podRow := pods.BuildStreamSummaryFromRSMap(
			ClusterMeta{ClusterID: "cluster-a"}, object, nil,
		)
		row := buildStandalonePodSummaryFromRows(
			podRow,
			projectPodAggregate(object, nil),
			nil,
		)
		require.Equal(t, pods.BuildResourceModel("cluster-a", object).Ref, row.Ref)
	})
}

func TestSortWorkloadSummariesUsesNamespaceTieBreaker(t *testing.T) {
	items := []WorkloadSummary{
		{Ref: resourcemodel.ResourceRef{Kind: "Deployment", Namespace: "beta", Name: "api"}},
		{Ref: resourcemodel.ResourceRef{Kind: "Deployment", Namespace: "alpha", Name: "api"}},
		{Ref: resourcemodel.ResourceRef{Kind: "DaemonSet", Namespace: "ops", Name: "agent"}},
		{Ref: resourcemodel.ResourceRef{Kind: "StatefulSet", Namespace: "alpha", Name: "db"}},
	}

	sortWorkloadSummaries(items)

	expected := []WorkloadSummary{
		{Ref: resourcemodel.ResourceRef{Kind: "DaemonSet", Namespace: "ops", Name: "agent"}},
		{Ref: resourcemodel.ResourceRef{Kind: "Deployment", Namespace: "alpha", Name: "api"}},
		{Ref: resourcemodel.ResourceRef{Kind: "Deployment", Namespace: "beta", Name: "api"}},
		{Ref: resourcemodel.ResourceRef{Kind: "StatefulSet", Namespace: "alpha", Name: "db"}},
	}

	for idx := range expected {
		got := items[idx]
		want := expected[idx]
		if got.Ref.Kind != want.Ref.Kind || got.Ref.Name != want.Ref.Name || got.Ref.Namespace != want.Ref.Namespace {
			t.Fatalf("unexpected order at index %d: got %s/%s in %s, want %s/%s in %s",
				idx, got.Ref.Kind, got.Ref.Name, got.Ref.Namespace, want.Ref.Kind, want.Ref.Name, want.Ref.Namespace)
		}
	}
}

// The envelope-published kind vocabulary narrows to the kinds whose backing
// listers exist: a builder with no listers can produce no rows, so it offers
// no kinds. (The static family vocabulary stays full — conformance pins it.)
func TestNamespaceWorkloadsCapabilitiesNarrowToAvailableSources(t *testing.T) {
	builder := &NamespaceWorkloadsBuilder{}
	page, err := builder.Build(WithClusterMeta(t.Context(), testClusterMeta()), "namespace:default?limit=50")
	require.NoError(t, err)
	capabilities := page.Payload.(NamespaceWorkloadsSnapshot).Capabilities
	if len(capabilities.KindVocabulary) != 0 {
		t.Errorf("expected an empty kind vocabulary with no listers, got %v", capabilities.KindVocabulary)
	}
}
