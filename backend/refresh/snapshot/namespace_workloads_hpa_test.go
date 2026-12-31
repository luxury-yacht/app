package snapshot

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	hpapkg "github.com/luxury-yacht/app/backend/resources/hpa"
)

// fakeHPASource is the HPA ingest store's projected scale targets and the
// availability of each of its partitions.
type fakeHPASource struct {
	targets  []hpapkg.ScaleTarget
	parts    []ingest.PartitionReadiness
	revision uint64
}

func (s fakeHPASource) Snapshot(namespace string) ingest.Counts {
	out := ingest.Counts{}
	for _, target := range s.targets {
		if namespace != "" && target.Namespace != namespace {
			continue
		}
		if out[target.Namespace] == nil {
			out[target.Namespace] = map[string]int{}
		}
		key, n := scaleTarget(target)
		out[target.Namespace][key] += n
	}
	return out
}

func (s fakeHPASource) PartitionReadinessFor(gvr schema.GroupVersionResource) []ingest.PartitionReadiness {
	if gvr != HPAGVR {
		return nil
	}
	return s.parts
}

func (s fakeHPASource) StoreRevision(gvr schema.GroupVersionResource) uint64 {
	if gvr != HPAGVR {
		return 0
	}
	return s.revision
}

func readyEverywhere() []ingest.PartitionReadiness {
	return []ingest.PartitionReadiness{{State: refresh.ResourceReadinessReady}}
}

func hpaWorkloadsBuilder(t *testing.T, source hpaTargetSource) *NamespaceWorkloadsBuilder {
	t.Helper()
	replicas := int32(1)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", ResourceVersion: "10", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
	}
	builder := &NamespaceWorkloadsBuilder{
		workloadIngest:     newFakeWorkloadIngestSource(ClusterMeta{}, deployment),
		includeDeployments: true,
		hpaSource:          source,
		perBuild:           &perBuildStoreCache[WorkloadSummary]{},
	}
	seedWorkloadsFromBuilderSource(builder, ClusterMeta{})
	return builder
}

func webHPAManaged(t *testing.T, builder *NamespaceWorkloadsBuilder, scope string) *bool {
	t.Helper()
	snapshot, err := builder.Build(context.Background(), scope)
	require.NoError(t, err)
	payload := snapshot.Payload.(NamespaceWorkloadsSnapshot)
	require.Len(t, payload.Rows, 1)
	return payload.Rows[0].HPAManaged
}

var appsWebTarget = hpapkg.ScaleTarget{Namespace: "default", APIVersion: "apps/v1", Kind: "Deployment", Name: "web"}

// "Not HPA-managed" offers the ordinary Scale action, so it is reported only
// when the HPA data is actually complete. Settlement after a deadline degrade,
// a permission skip, or a still-loading store leaves it unknown.
func TestWorkloadHPAManagedNeedsCompleteHPAData(t *testing.T) {
	customTarget := hpapkg.ScaleTarget{Namespace: "default", APIVersion: "example.com/v1", Kind: "Deployment", Name: "web"}
	for _, tc := range []struct {
		name   string
		source hpaTargetSource
		want   *bool
	}{
		{"ready, other target", fakeHPASource{targets: []hpapkg.ScaleTarget{customTarget}, parts: readyEverywhere()}, ptrTo(false)},
		{"ready, matching target", fakeHPASource{targets: []hpapkg.ScaleTarget{customTarget, appsWebTarget}, parts: readyEverywhere()}, ptrTo(true)},
		{"loading", fakeHPASource{parts: []ingest.PartitionReadiness{{State: refresh.ResourceReadinessPending}}}, nil},
		{"deadline degraded", fakeHPASource{parts: []ingest.PartitionReadiness{{State: refresh.ResourceReadinessDegraded}}}, nil},
		{"permission skipped, including a restored baseline", fakeHPASource{targets: []hpapkg.ScaleTarget{customTarget}, parts: []ingest.PartitionReadiness{{State: refresh.ResourceReadinessUnavailable}}}, nil},
		{"no HPA source", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := webHPAManaged(t, hpaWorkloadsBuilder(t, tc.source), "namespace:default")
			require.Equal(t, tc.want, got)
		})
	}
}

// Under a namespace scope each namespace has its own HPA partition: a denied
// namespace makes only requests that cover it unknown.
func TestWorkloadHPAKnowledgeFollowsTheRequestedPartition(t *testing.T) {
	source := fakeHPASource{parts: []ingest.PartitionReadiness{
		{Namespace: "default", State: refresh.ResourceReadinessReady},
		{Namespace: "other", State: refresh.ResourceReadinessUnavailable},
	}}
	builder := hpaWorkloadsBuilder(t, source)
	require.Equal(t, ptrTo(false), webHPAManaged(t, builder, "namespace:default"))
	require.Nil(t, webHPAManaged(t, builder, "namespace:all"))
}

// A query-backed workloads page reuses its per-build store while the snapshot
// version is unchanged, so an HPA change must advance the version or the page
// keeps the old "HPA managed" flag.
func TestWorkloadQueryPageShowsHPAChange(t *testing.T) {
	builder := hpaWorkloadsBuilder(t, fakeHPASource{parts: readyEverywhere(), revision: 20})
	scope := "namespace:default?limit=50"
	require.Equal(t, ptrTo(false), webHPAManaged(t, builder, scope))

	builder.hpaSource = fakeHPASource{targets: []hpapkg.ScaleTarget{appsWebTarget}, parts: readyEverywhere(), revision: 21}
	require.Equal(t, ptrTo(true), webHPAManaged(t, builder, scope))
}

func ptrTo[T any](value T) *T { return &value }

// Both grants and the HPA marker can change without advancing a store revision.
func TestWorkloadPageRechecksRetainedRowsAndTheirAutoscalersInTheSameNamespace(t *testing.T) {
	builder := hpaWorkloadsBuilder(t, fakeHPASource{targets: []hpapkg.ScaleTarget{appsWebTarget}, parts: []ingest.PartitionReadiness{
		{Namespace: "default", State: refresh.ResourceReadinessReady},
		{Namespace: "other", State: refresh.ResourceReadinessReady},
	}, revision: 11})
	deploy := permissions.ResourceKey("apps", "deployments")
	hpa := permissions.ResourceKey(HPAGVR.Group, HPAGVR.Resource)
	read := func(own, source bool) []WorkloadSummary {
		resources := domainpermissions.AllowedResources{
			deploy: true, deploy + "@": true, deploy + "@other": true, deploy + "@default": own,
			hpa: true, hpa + "@": true, hpa + "@other": true, hpa + "@default": source,
		}
		ctx := domainpermissions.WithAllowedResources(t.Context(), namespaceWorkloadsDomainName, resources)
		page, err := builder.Build(ctx, "namespace:default?limit=50")
		require.NoError(t, err)
		return page.Payload.(NamespaceWorkloadsSnapshot).Rows
	}
	require.Equal(t, ptrTo(true), read(true, true)[0].HPAManaged)
	weakened := read(true, false)
	require.Len(t, weakened, 1)
	require.Nil(t, weakened[0].HPAManaged)
	require.Empty(t, read(false, true))
	require.Equal(t, ptrTo(true), read(true, true)[0].HPAManaged)
}

func TestWorkloadsDropRevokedKindsFromFiltersAlongsideTheirRows(t *testing.T) {
	builder := hpaWorkloadsBuilder(t, nil)
	builder.includeJobs = true
	ctx := domainpermissions.WithAllowedResources(WithClusterMeta(t.Context(), testClusterMeta()), namespaceWorkloadsDomainName, domainpermissions.AllowedResources{
		"batch/jobs": true, "apps/deployments": false,
	})
	page, err := builder.Build(ctx, "namespace:default?limit=50")
	require.NoError(t, err)
	payload := page.Payload.(NamespaceWorkloadsSnapshot)
	require.Empty(t, payload.Rows)
	require.Equal(t, []string{"Job"}, payload.Capabilities.KindVocabulary)
}
