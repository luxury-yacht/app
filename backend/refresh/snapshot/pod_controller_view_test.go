package snapshot

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func controllerTestReplicaSet() *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      "web-7d9c8b6f5",
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Deployment", Name: "web", Controller: ptrBool(true), APIVersion: "apps/v1"},
			},
		},
	}
}

func controllerTestPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "team-a",
			Name:              "web-7d9c8b6f5-abcde",
			UID:               "uid-1",
			CreationTimestamp: metav1.Unix(1700000000, 0),
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "ReplicaSet", Name: "web-7d9c8b6f5", Controller: ptrBool(true), APIVersion: "apps/v1"},
			},
		},
		Spec: corev1.PodSpec{
			NodeName: "node-1",
			Containers: []corev1.Container{
				{Name: "app", Ports: []corev1.ContainerPort{{ContainerPort: 8080}}},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func controllerManager(t *testing.T) *ingest.IngestManager {
	t.Helper()
	meta := ClusterMeta{ClusterID: "c-1"}
	m := ingest.NewIngestManager(meta, fake.NewClientset(), nil, nil)
	t.Cleanup(m.Stop)
	require.True(t, m.RegisterReflector(PodGVR, PodGVK, NewPodIngestProjector(meta), true))
	require.True(t, m.RegisterReflector(JobGVR, JobGVK, NewJobIngestProjector(meta), false))
	require.True(t, m.RegisterReflector(ReplicaSetGVR, ReplicaSetGVK, NewReplicaSetIngestProjector(meta), false))
	require.NoError(t, RegisterPodControllerView(m))
	return m
}

func TestDerivedPodMatchesFreshProjectionAndIgnoresUnrelatedOwners(t *testing.T) {
	pod, rs := controllerTestPod(), controllerTestReplicaSet()
	fresh, late := controllerManager(t), controllerManager(t)
	require.NoError(t, fresh.StoreFor(ReplicaSetGVR).Add(rs))
	require.NoError(t, fresh.StoreFor(PodGVR).Add(pod))
	require.NoError(t, late.StoreFor(PodGVR).Add(pod))
	sets := late.StoreFor(ReplicaSetGVR)
	other := rs.DeepCopy()
	other.Namespace = "team-b"
	require.NoError(t, sets.Add(other))
	other.Namespace, other.Name = rs.Namespace, "unrelated"
	require.NoError(t, sets.Add(other))
	other.Name, other.OwnerReferences = rs.Name, nil
	require.NoError(t, sets.Add(other))
	require.Equal(t, "ReplicaSet", late.StoreFor(PodGVR).TableRows()[0].(PodSummary).OwnerKind)
	require.NoError(t, sets.Update(rs))
	require.Eventually(t, func() bool {
		return late.StoreFor(PodGVR).TableRows()[0].(PodSummary).OwnerKind == "Deployment"
	}, time.Second, time.Millisecond)
	require.Equal(t, fresh.Rows(PodGVR), late.Rows(PodGVR))
	require.Equal(t, uint64(2), late.StoreRevision(PodGVR))
}

func TestRestoredPodDropsRelationshipWhenSourcePermissionIsLost(t *testing.T) {
	m := controllerManager(t)
	require.NoError(t, m.StoreFor(ReplicaSetGVR).Replace([]any{controllerTestReplicaSet()}, "1"))
	require.NoError(t, m.StoreFor(PodGVR).Replace([]any{controllerTestPod()}, "2"))
	require.Equal(t, "Deployment", m.StoreFor(PodGVR).TableRows()[0].(PodSummary).OwnerKind)
	dir := t.TempDir()
	require.NoError(t, m.SpillStores(dir))
	restored := controllerManager(t)
	restored.SetPermissionFilter(func(_ context.Context, group, resource, _ string) ingest.PartitionAccess {
		if group == ReplicaSetGVR.Group && resource == ReplicaSetGVR.Resource {
			return ingest.PartitionDenied
		}
		return ingest.PartitionAllowed
	})
	require.NoError(t, restored.RestoreStores(t.Context(), dir))
	require.Empty(t, restored.Rows(ReplicaSetGVR))
	rows := restored.StoreFor(PodGVR).TableRows()
	require.Len(t, rows, 1)
	require.Equal(t, "ReplicaSet", rows[0].(PodSummary).OwnerKind)
}

func TestListOnlyOverviewRejectsRecreatedReplicaSet(t *testing.T) {
	pod, rs := controllerTestPod(), controllerTestReplicaSet()
	pod.OwnerReferences[0].UID = "original"
	rs.UID = "replacement"
	read := func() string {
		aggregates, _ := projectClusterOverviewPods([]*corev1.Pod{pod}, []*appsv1.ReplicaSet{rs})
		require.Len(t, aggregates, 1)
		return aggregates[0].WorkloadKind
	}
	require.Empty(t, read())
	rs.UID = "original"
	require.Equal(t, "Deployment", read())
}

// Feed the same derivation as production from the static ReplicaSet fixtures
// used in projection benchmarks and tests without a running manager.
func fixturePodProjector(meta ClusterMeta, sources PodOwnerSources) ingest.ProjectFunc {
	project := NewPodIngestProjector(meta)
	return func(obj any) (any, error) {
		value, err := project(obj)
		if err != nil || sources.ReplicaSetOwner == nil {
			return value, err
		}
		bundle := value.(ingest.Bundle)
		row := bundle.Table.(PodSummary)
		if row.DirectOwnerKind != "ReplicaSet" || podControllerKey(bundle) == "" {
			return value, nil
		}
		controller, ok := sources.ReplicaSetOwner(row.Ref.Namespace, row.DirectOwnerName, bundle.Relationships.Controller().UID)
		if !ok || controller.Kind != "Deployment" {
			return value, nil
		}
		out, _ := derivePodController(bundle, podController{sourceUID: row.DirectOwnerUID, ownerUID: controller.UID, apiVersion: controller.APIVersion, kind: controller.Kind, name: controller.Name})
		return out, nil
	}
}
