package snapshot

import (
	"context"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/livequery"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/testsupport"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodOwnerQueriesDoNotReportExactZeroWhenTheControllerCannotBeRead(t *testing.T) {
	meta := testClusterMeta()
	reg := domain.New()
	builder := newTestPodBuilder(t, meta, testsupport.NewPodLister(t, controllerTestPod()), testsupport.NewReplicaSetLister(t, controllerTestReplicaSet()), nil)
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: podDomainName, BuildSnapshot: builder.Build}))
	checker := permissions.NewCheckerWithReview(meta.ClusterID, time.Minute, func(_ context.Context, _, resource, verb, namespace string) (bool, error) {
		return namespace == "team-b" || verb != "watch" || (resource != "replicasets" && resource != "jobs"), nil
	})
	checker.SetScope([]string{"team-a", "team-b"}, func(_, _ string) bool { return true })
	service := NewServiceWithPermissions(reg, nil, meta, checker)
	read := func(scope string) PodSnapshot {
		page, err := service.Build(t.Context(), podDomainName, refresh.JoinClusterScope(meta.ClusterID, scope))
		require.NoError(t, err)
		return page.Payload.(PodSnapshot)
	}
	attached := func(group, kind, namespace string) string {
		value := encodePodOwnerFacetValue("owner", kind, "web", meta.ClusterID, group, "v1", namespace)
		return "namespace:all?limit=50&facet.owners=" + url.QueryEscape(value)
	}

	for _, scope := range []string{"workload:team-a:apps:v1:Deployment:web?limit=50", attached("apps", "Deployment", "team-a")} {
		page := read(scope)
		require.Empty(t, page.Rows)
		require.Equal(t, []string{"ReplicaSet"}, issueKinds(page.Issues))
		require.False(t, page.TotalIsExact)
	}
	require.Equal(t, []string{"Job"}, issueKinds(read(attached("batch", "CronJob", "team-a")).Issues))
	require.Empty(t, read(attached("apps", "Deployment", "team-b")).Issues)
	require.Empty(t, read(attached("custom.io", "Deployment", "team-a")).Issues)
	for _, scope := range []string{"namespace:team-a?limit=50", "workload:team-a:apps:v1:ReplicaSet:web-7d9c8b6f5?limit=50"} {
		page := read(scope)
		require.Empty(t, page.Issues)
		require.Len(t, page.Rows, 1)
		require.Equal(t, "ReplicaSet", page.Rows[0].OwnerKind)
	}
}

func TestWorkloadsReportMissingReplicaSetWatchOnlyForDeploymentFigures(t *testing.T) {
	reg := domain.New()
	builder := hpaWorkloadsBuilder(t, nil)
	builder.includePods = true
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: namespaceWorkloadsDomainName, BuildSnapshot: builder.Build}))
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, group, resource, verb, _ string) (bool, error) {
		return !(group == "apps" && resource == "replicasets" && verb == "watch"), nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)
	read := func(kind string) NamespaceWorkloadsSnapshot {
		page, err := service.Build(t.Context(), namespaceWorkloadsDomainName, "cluster-a|namespace:default?limit=50&kinds="+kind)
		require.NoError(t, err)
		return page.Payload.(NamespaceWorkloadsSnapshot)
	}
	deployments := read("Deployment")
	require.Len(t, deployments.Rows, 1)
	require.Equal(t, "web", deployments.Rows[0].Ref.Name)
	require.Equal(t, ResourceQueryPartial, deployments.Completeness)
	require.Equal(t, []string{"ReplicaSet"}, issueKinds(deployments.Issues))
	require.Empty(t, read("Pod").Issues)
}

func TestWorkloadsBoundSlowOptionalReviewsAndRetryUnknownAutoscalerOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := domain.New()
		builder := hpaWorkloadsBuilder(t, fakeHPASource{parts: readyEverywhere()})
		builder.includePods = true
		const name = namespaceWorkloadsDomainName
		const scope = "cluster-a|namespace:default?kinds=Deployment&limit=50"
		require.NoError(t, reg.Register(refresh.DomainConfig{Name: name, BuildSnapshot: builder.Build}))
		var slow atomic.Bool
		slow.Store(true)
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(ctx context.Context, _, resource, verb, _ string) (bool, error) {
			if resource == DeploymentGVR.Resource && verb == "list" {
				time.Sleep(time.Second)
			}
			if slow.Load() && (resource == HPAGVR.Resource || resource == ReplicaSetGVR.Resource) {
				// Each verb can finish within its individual timeout, but the pair
				// must not hold up a readable deployment for two review periods.
				select {
				case <-ctx.Done():
					return false, ctx.Err()
				case <-time.After(config.PermissionCheckTimeout - time.Second):
				}
			}
			return true, nil
		})
		service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)
		key := (livequery.Request{Domain: name, Scope: scope}).SelectorKey()
		var generation doorbell.Generation
		defer generation.Stop()
		updates := make(chan livequery.Key, 1)
		service.Queries.Observe(key, livequery.Delivery{
			After: generation.AfterFunc, Publish: func(o *livequery.Observation) { updates <- o.Key },
		})
		defer service.Queries.Release(key)
		read := func() NamespaceWorkloadsSnapshot {
			page, err := service.Build(livequery.WithReadTimeout(t.Context(), name), name, scope)
			require.NoError(t, err)
			result := page.Payload.(NamespaceWorkloadsSnapshot)
			require.Len(t, result.Rows, 1)
			return result
		}
		start := time.Now()
		partial := read()
		require.LessOrEqual(t, time.Since(start), config.PermissionCheckTimeout)
		require.Nil(t, partial.Rows[0].HPAManaged)
		require.Equal(t, []string{"ReplicaSet"}, issueKinds(partial.Issues))
		slow.Store(false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.Len(t, updates, 1)
		require.Equal(t, key, <-updates)
		recovered := read()
		require.Empty(t, recovered.Issues)
		require.Equal(t, ptrTo(false), recovered.Rows[0].HPAManaged)
	})
}

func TestWorkloadsRetryAnUnansweredReviewWithoutServingRetainedRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := domain.New()
		builder := hpaWorkloadsBuilder(t, nil)
		builder.includePods = true
		require.NoError(t, reg.Register(refresh.DomainConfig{Name: namespaceWorkloadsDomainName, BuildSnapshot: builder.Build}))
		var failures atomic.Int32
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, verb, _ string) (bool, error) {
			if resource == "deployments" && verb == "watch" && failures.Add(1) <= 2 {
				return false, context.DeadlineExceeded
			}
			return true, nil
		})
		service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)
		const scope = "cluster-a|namespace:default?kinds=Deployment&limit=50"
		key := (livequery.Request{Domain: namespaceWorkloadsDomainName, Scope: scope}).SelectorKey()
		var generation doorbell.Generation
		defer generation.Stop()
		updates := make(chan livequery.Key, 4)
		service.Queries.Observe(key, livequery.Delivery{
			After:   generation.AfterFunc,
			Publish: func(o *livequery.Observation) { updates <- o.Key },
		})
		defer service.Queries.Release(key)
		read := func() NamespaceWorkloadsSnapshot {
			page, err := service.Build(t.Context(), namespaceWorkloadsDomainName, scope)
			require.NoError(t, err)
			return page.Payload.(NamespaceWorkloadsSnapshot)
		}
		for _, delay := range []time.Duration{time.Second, 2 * time.Second} {
			partial := read()
			require.Empty(t, partial.Rows)
			require.Contains(t, partial.Capabilities.KindVocabulary, "Deployment")
			require.Len(t, partial.Issues, 1)
			require.Contains(t, partial.Issues[0].Summary, "loading")
			time.Sleep(delay)
			synctest.Wait()
			require.Len(t, updates, 1)
			require.Equal(t, key, <-updates)
		}
		recovered := read()
		require.Empty(t, recovered.Issues)
		require.Len(t, recovered.Rows, 1)
		require.Equal(t, "web", recovered.Rows[0].Ref.Name)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Empty(t, updates)
	})
}

func TestNetworkDistinguishesADeniedNamespaceFromAnUnansweredOne(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, _, namespace string) (bool, error) {
		if resource != "endpointslices" {
			return true, nil
		}
		if namespace == "prod" {
			return false, context.DeadlineExceeded
		}
		return false, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, _ string) bool { return true })
	reg := domain.New()
	builder := &NamespaceNetworkBuilder{includeServices: true, includeEndpointSlices: true}
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: namespaceNetworkDomainName, BuildSnapshot: builder.Build}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)
	for _, namespace := range []string{"prod", "dev"} {
		page, err := service.Build(t.Context(), namespaceNetworkDomainName, "cluster-a|namespace:"+namespace+"?kinds=Service")
		require.NoError(t, err)
		payload := page.Payload.(NamespaceNetworkSnapshot)
		require.Len(t, payload.Issues, 1)
		require.Equal(t, "EndpointSlice", payload.Issues[0].Kind)
		if namespace == "prod" {
			require.Contains(t, payload.Issues[0].Summary, "loading")
		} else {
			require.NotContains(t, payload.Issues[0].Summary, "loading")
		}
	}
}

func TestObjectMapDoesNotExposeARevokedPartitionThroughTheCatalogOrIngest(t *testing.T) {
	builder := newObjectMapTestBuilder(t, fake.NewSimpleClientset(
		podFixture("prod", "api", "prod-uid", "", nil),
		podFixture("dev", "api", "dev-uid", "", nil),
	))
	reg := domain.New()
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: objectMapDomain, BuildSnapshot: builder.Build}))
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, verb, namespace string) (bool, error) {
		if resource == "pods" && namespace == "prod" && verb == "watch" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource == "pods" })
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)
	read := func(scope string) ObjectMapSnapshotPayload {
		page, err := service.Build(t.Context(), objectMapDomain, "cluster-a|"+scope)
		require.NoError(t, err)
		return page.Payload.(ObjectMapSnapshotPayload)
	}
	prod := read("namespace:prod")
	require.Empty(t, prod.Nodes)
	require.NotEmpty(t, prod.Warnings)
	dev := read("namespace:dev")
	require.Len(t, dev.Nodes, 1)
	require.Equal(t, "dev-uid", dev.Nodes[0].Ref.UID)
	_, err := service.Build(t.Context(), objectMapDomain, "cluster-a|prod:/v1:Pod:api")
	require.Error(t, err)
}
