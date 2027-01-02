package snapshot

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/stretchr/testify/require"
)

func TestAttentionPageCannotAdmitDeniedFindingArrivingDuringBuild(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, time.Now)
	t.Cleanup(index.stopForTest)
	addPod := func(namespace string) {
		index.UpsertSource("pods", attentionSourceRecord{
			Ref: attentionTestRef("Pod", namespace, "restarting"), Source: attentionSourcePod,
			Status: "Running", StatusPresentation: "ready", Restarts: 1,
			AgeTimestamp: time.Now().Add(-time.Hour).UnixMilli(),
		})
	}
	addPod("dev")
	builder := &ClusterAttentionBuilder{
		index:   index,
		sources: []typedTableResourceSource{{Kind: "Pod", Resource: "pods"}},
		// A reflector can publish a finding while the builder checks catalog health.
		catalogService: func() *objectcatalog.Service {
			addPod("prod")
			return nil
		},
	}
	ctx := domainpermissions.WithAllowedResources(WithClusterMeta(t.Context(), meta), clusterAttentionDomainName,
		domainpermissions.AllowedResources{"core/pods": true, "core/pods@": true, "core/pods@dev": true, "core/pods@prod": false})
	result, err := builder.Build(ctx, refresh.JoinClusterScope(meta.ClusterID, "?limit=10"))
	require.NoError(t, err)
	require.Len(t, index.Snapshot(), 2)
	page := result.Payload.(ClusterAttentionSnapshot)
	require.Len(t, page.Rows, 1)
	require.Equal(t, "dev", page.Rows[0].Ref.Namespace)
	require.Equal(t, []string{"dev"}, page.Namespaces)
	require.Equal(t, 1, page.Total)
	require.Equal(t, 1, page.UnfilteredTotal)
}

func TestClusterAttentionRuntimeRevocationFiltersRetainedRowsAndCounts(t *testing.T) {
	for _, query := range []string{"", "?limit=10", "?limit=10&search=allowed"} {
		t.Run(query, func(t *testing.T) {
			meta := ClusterMeta{ClusterID: "cluster-a"}
			index := newTestAttentionIndex(meta, time.Now)
			t.Cleanup(index.stopForTest)
			pod := attentionTestRef("Pod", "denied-namespace", "denied-pod")
			node := attentionTestRef("Node", "", "allowed-node")
			custom := attentionTestRef("Pod", "allowed-namespace", "allowed-custom")
			custom.Group = "example.com"
			for _, row := range []AttentionFinding{
				{Ref: pod, Namespace: pod.Namespace, Severity: AttentionSeverityError},
				{Ref: node, Severity: AttentionSeverityInfo},
				{Ref: custom, Namespace: custom.Namespace, Severity: AttentionSeverityWarning},
			} {
				row.Causes = []AttentionCause{{Type: "test-health", Severity: row.Severity}}
				index.maintained.store.Upsert(row)
			}

			// Cold restoration must apply the current grants to retained rows.
			path := t.TempDir() + "/attention.spill"
			require.NoError(t, index.SpillTo(path))
			restored := newTestAttentionIndex(meta, time.Now)
			t.Cleanup(restored.stopForTest)
			require.NoError(t, restored.RestoreFrom(path))
			index = restored
			builder := &ClusterAttentionBuilder{index: index, sources: []typedTableResourceSource{
				{Kind: "Pod", Resource: "pods"}, {Kind: "Node", Resource: "nodes"},
			}}
			base := WithClusterMeta(context.Background(), meta)
			denied := domainpermissions.WithAllowedResources(base, clusterAttentionDomainName,
				domainpermissions.AllowedResources{"core/pods": false, "core/nodes": true})
			result, err := builder.Build(denied, refresh.JoinClusterScope(meta.ClusterID, query))
			require.NoError(t, err)
			payload := result.Payload.(ClusterAttentionSnapshot)
			require.Len(t, payload.Rows, 2)
			for _, row := range payload.Rows {
				require.NotEqual(t, pod, row.Ref)
			}
			require.Equal(t, 2, payload.Total)
			require.Equal(t, 2, payload.UnfilteredTotal)
			require.Equal(t, AttentionSeverityCounts{Info: 1, Warning: 1}, payload.SeverityCounts)
			require.NotContains(t, payload.Namespaces, pod.Namespace)
			require.Contains(t, payload.Kinds, "Pod", "catalog-owned Pod kind remains visible")
			require.Contains(t, payload.Capabilities.KindVocabulary, "Pod")
			require.NotEmpty(t, payload.Issues)

			// Filtering a request must not erase retained state needed after recovery.
			recovered := domainpermissions.WithAllowedResources(base, clusterAttentionDomainName,
				domainpermissions.AllowedResources{"core/pods": true, "core/nodes": true})
			result, err = builder.Build(recovered, refresh.JoinClusterScope(meta.ClusterID, "?limit=10"))
			require.NoError(t, err)
			require.Len(t, result.Payload.(ClusterAttentionSnapshot).Rows, 3)
		})
	}
}

func TestClusterAttentionReadinessFiltersUnavailableSourcesAndRecovers(t *testing.T) {
	for _, query := range []string{"", "?limit=10"} {
		t.Run(query, func(t *testing.T) {
			meta := ClusterMeta{ClusterID: "cluster-a"}
			index := newTestAttentionIndex(meta, time.Now)
			t.Cleanup(index.stopForTest)
			pod := attentionTestRef("Pod", "denied-namespace", "denied-pod")
			index.maintained.store.Upsert(AttentionFinding{Ref: pod, Namespace: pod.Namespace, Severity: AttentionSeverityError})
			builder := &ClusterAttentionBuilder{index: index, sources: []typedTableResourceSource{{Kind: "Pod", Resource: "pods"}}}
			base := WithClusterMeta(context.Background(), meta)
			for _, state := range []refresh.ResourceReadiness{refresh.ResourceReadinessUnavailable, refresh.ResourceReadinessPending, refresh.ResourceReadinessDegraded, refresh.ResourceReadinessReady} {
				ctx := withResourceReadiness(base, map[string]refresh.ResourceReadiness{"core/pods": state})
				result, err := builder.Build(ctx, refresh.JoinClusterScope(meta.ClusterID, query))
				require.NoError(t, err)
				payload := result.Payload.(ClusterAttentionSnapshot)
				if state == refresh.ResourceReadinessUnavailable {
					require.Empty(t, payload.Rows)
					require.Zero(t, payload.Total)
					require.Zero(t, payload.UnfilteredTotal)
					require.Empty(t, payload.Kinds)
					require.Empty(t, payload.Capabilities.KindVocabulary)
					require.Equal(t, AttentionSeverityCounts{}, payload.SeverityCounts)
				} else {
					require.Len(t, payload.Rows, 1, "retained rows remain usable while an allowed source syncs")
				}
			}
			denied := domainpermissions.WithAllowedResources(base, clusterAttentionDomainName, domainpermissions.AllowedResources{"core/pods": false})
			result, err := builder.Build(denied, refresh.JoinClusterScope(meta.ClusterID, query))
			require.NoError(t, err)
			require.Empty(t, result.Payload.(ClusterAttentionSnapshot).Rows)
		})
	}
}

func TestAttentionRechecksServiceAndEndpointSliceGrantsPerNamespace(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, time.Now)
	t.Cleanup(index.stopForTest)
	for _, namespace := range []string{"dev", "prod"} {
		index.maintained.store.Upsert(AttentionFinding{
			Ref: attentionTestRef("Service", namespace, "web"), Namespace: namespace, Severity: AttentionSeverityWarning,
			Causes: []AttentionCause{{Type: string(attentionSignalServiceNoReadyEndpoints), Severity: AttentionSeverityWarning}},
		})
	}
	builder := &ClusterAttentionBuilder{index: index, sources: clusterAttentionSources(ClusterAttentionPermissions{
		IncludeServices: true, IncludeEndpointSlices: true,
	})}
	read := func(services, endpoints bool) ClusterAttentionSnapshot {
		grants := domainpermissions.AllowedResources{
			"core/services": true, "core/services@": true, "core/services@dev": true, "core/services@prod": services,
			"discovery.k8s.io/endpointslices": true, "discovery.k8s.io/endpointslices@": true,
			"discovery.k8s.io/endpointslices@dev": true, "discovery.k8s.io/endpointslices@prod": endpoints,
		}
		ctx := domainpermissions.WithAllowedResources(WithClusterMeta(t.Context(), meta), clusterAttentionDomainName, grants)
		page, err := builder.Build(ctx, refresh.JoinClusterScope(meta.ClusterID, "?limit=10"))
		require.NoError(t, err)
		return page.Payload.(ClusterAttentionSnapshot)
	}
	for _, page := range []ClusterAttentionSnapshot{read(true, false), read(false, true)} {
		require.Len(t, page.Rows, 1)
		require.Equal(t, "dev", page.Rows[0].Ref.Namespace)
		require.Equal(t, 1, page.Total)
		require.Equal(t, 1, page.SeverityCounts.Warning)
	}
	require.Len(t, read(true, true).Rows, 2)
}

func TestAttentionRemovesOnlyFindingsWhoseSupportingReadWasRevoked(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, time.Now)
	t.Cleanup(index.stopForTest)
	pod := attentionTestRef("Pod", "default", "blocked")
	index.maintained.store.Upsert(AttentionFinding{
		Ref: pod, Namespace: pod.Namespace, Severity: AttentionSeverityError,
		Causes: []AttentionCause{
			{Type: "pod-volume-setup-failed", Severity: AttentionSeverityError, Message: "attach failed"},
			{Type: "pod-not-ready", Severity: AttentionSeverityWarning, Message: "0/1 ready"},
		},
	})
	builder := &ClusterAttentionBuilder{index: index, sources: []typedTableResourceSource{
		{Kind: "Pod", Resource: "pods"}, {Kind: "Event", Resource: "events"},
	}}
	base := WithClusterMeta(context.Background(), meta)
	for _, eventsAllowed := range []bool{false, true} {
		ctx := domainpermissions.WithAllowedResources(base, clusterAttentionDomainName,
			domainpermissions.AllowedResources{"core/pods": true, "core/events": eventsAllowed})
		result, err := builder.Build(ctx, refresh.JoinClusterScope(meta.ClusterID, "?limit=10"))
		require.NoError(t, err)
		payload := result.Payload.(ClusterAttentionSnapshot)
		require.Len(t, payload.Rows, 1)
		if eventsAllowed {
			require.Equal(t, []string{"pod-volume-setup-failed", "pod-not-ready"}, attentionCauseTypes(payload.Rows[0].Causes))
			require.Equal(t, AttentionSeverityCounts{Error: 1}, payload.SeverityCounts)
		} else {
			require.Equal(t, []string{"pod-not-ready"}, attentionCauseTypes(payload.Rows[0].Causes))
			require.Equal(t, AttentionSeverityCounts{Warning: 1}, payload.SeverityCounts)
		}
	}
}
