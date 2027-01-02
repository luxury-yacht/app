package snapshot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/metrics"
	"github.com/luxury-yacht/app/backend/testsupport"
)

type fakeClusterMetrics struct {
	pods map[string]metrics.PodUsage
	meta metrics.Metadata
}

func (f fakeClusterMetrics) LatestNodeUsage() map[string]metrics.NodeUsage {
	return map[string]metrics.NodeUsage{}
}

func (f fakeClusterMetrics) LatestPodUsage() map[string]metrics.PodUsage {
	out := make(map[string]metrics.PodUsage, len(f.pods))
	for k, v := range f.pods {
		out[k] = v
	}
	return out
}

func (f fakeClusterMetrics) Metadata() metrics.Metadata {
	return f.meta
}

func (f fakeClusterMetrics) Sample() metrics.Sample {
	return metrics.Sample{
		NodeUsage: f.LatestNodeUsage(),
		PodUsage:  f.LatestPodUsage(),
		Metadata:  f.Metadata(),
	}
}

func TestClusterOverviewBuilder(t *testing.T) {
	now := time.Now()

	nodeFargate := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "fargate-node",
			ResourceVersion:   "10",
			CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
			Labels: map[string]string{
				"eks.amazonaws.com/compute-type": "fargate",
				"eks.amazonaws.com/nodegroup":    "ng-1",
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
		},
	}

	nodeEC2 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ec2-node",
			ResourceVersion:   "12",
			CreationTimestamp: metav1.NewTime(now.Add(-4 * time.Hour)),
			Labels: map[string]string{
				"eks.amazonaws.com/nodegroup": "ng-2",
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2000m"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		},
	}

	podRunning := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "run-a",
			Namespace:       "default",
			ResourceVersion: "20",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "c1",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("250m"),
						corev1.ResourceMemory: resource.MustParse("256Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
				},
			}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "c1",
				Ready:        true,
				RestartCount: 1,
			}},
		},
	}

	podPending := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "pending-b",
			Namespace:       "kube-system",
			ResourceVersion: "22",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "app"}},
			InitContainers: []corev1.Container{{
				Name: "init",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("64Mi"),
					},
				},
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}

	podCompleted := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "completed-c",
			Namespace:       "default",
			ResourceVersion: "23",
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "done"}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "done",
				Ready: false,
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"},
				},
			}},
		},
	}

	nsA := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "default",
			ResourceVersion: "30",
		},
	}
	nsB := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "kube-system",
			ResourceVersion: "31",
		},
	}
	builder := &ClusterOverviewBuilder{
		client:     nil,
		ingest:     newFakePodAggregateSource(nil, podRunning, podPending, podCompleted).withNodes(ClusterMeta{}, "", nodeFargate, nodeEC2),
		namespaces: staticNamespaces{nsA, nsB},
		metrics: fakeClusterMetrics{
			pods: map[string]metrics.PodUsage{
				"default/run-a": {
					CPUUsageMilli:    150,
					MemoryUsageBytes: 200 * 1024 * 1024,
				},
			},
			meta: metrics.Metadata{
				CollectedAt:         now.Add(-5 * time.Second),
				SuccessCount:        3,
				FailureCount:        1,
				ConsecutiveFailures: 0,
			},
		},
		cachedVersion:  "v1.29.3-eks-a1b2c3",
		versionFetched: now,
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, clusterOverviewDomainName, snapshot.Domain)
	require.Equal(t, uint64(31), snapshot.Version)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)

	overview := payload.Overview
	require.Equal(t, "EKS", overview.ClusterType)
	require.Equal(t, "v1.29.3-eks-a1b2c3", overview.ClusterVersion)
	require.Equal(t, 2, overview.TotalNodes)
	require.Equal(t, 1, overview.FargateNodes)
	require.Equal(t, 1, overview.EC2Nodes)
	require.Equal(t, 0, overview.RegularNodes)
	require.Equal(t, 0, overview.VirtualNodes)
	require.Equal(t, 0, overview.VMNodes)
	require.Equal(t, 3, overview.TotalPods)
	require.Equal(t, 1, overview.RunningPods)
	require.Equal(t, 1, overview.SucceededPods)
	require.Equal(t, 1, overview.PendingPods)
	require.Equal(t, 0, overview.FailedPods)
	require.Equal(t, 2, overview.ReadyPods)
	require.Equal(t, 1, overview.StartingPods)
	require.Equal(t, 0, overview.FailingPods)
	require.Equal(t, 0, overview.TerminatingPods)
	require.Equal(t, 1, overview.RestartedPods)
	require.Equal(t, 1, overview.NotReadyPods)
	require.Equal(t, 2, overview.TotalNamespaces)
	require.Equal(t, int64(150), overview.CPUUsageMilli)
	require.Equal(t, int64(350), overview.CPURequestsMilli)
	require.Equal(t, int64(500), overview.CPULimitsMilli)
	require.Equal(t, int64(2500), overview.CPUAllocatableMilli)
	require.Equal(t, int64(200<<20), overview.MemoryUsageBytes)
	require.Equal(t, int64(320<<20), overview.MemoryRequestsBytes)
	require.Equal(t, int64(512<<20), overview.MemoryLimitsBytes)
	require.Equal(t, int64(9<<30), overview.MemoryAllocatableBytes)

	metricsMeta := payload.Metrics
	require.False(t, metricsMeta.Stale)
	require.Greater(t, metricsMeta.CollectedAt, int64(0))
	require.Equal(t, uint64(3), metricsMeta.SuccessCount)
	require.Equal(t, uint64(1), metricsMeta.FailureCount)

	require.Equal(t, overview.TotalNodes, snapshot.Stats.ItemCount)
}

// The pristine first-collection window (poller started, nothing collected
// yet) must serve CollectedAt as ZERO — not Go's zero time as a Unix stamp
// (-62135596800), which reads as truthy/present downstream and killed the
// frontend's "Collecting metrics…" indication (observed live: the payload
// carried collectedAt:-62135596800 while the utilization card showed hard
// zeros with no banner).
func TestClusterOverviewMetricsOmitsZeroCollectedAt(t *testing.T) {
	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, ""),
		namespaces: staticNamespaces{},
		metrics:    fakeClusterMetrics{},
	}

	snapshot, err := builder.Build(context.Background(), "cluster-a|")
	require.NoError(t, err)
	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, int64(0), payload.Metrics.CollectedAt,
		"zero collection time must serialize as 0/omitted, never as the epoch of Go's zero time")
	require.Equal(t, uint64(0), payload.Metrics.SuccessCount)
	require.Empty(t, payload.Metrics.LastError)
}

func TestClusterOverviewBuilderPreservesScopeAndClusterMeta(t *testing.T) {
	ctx := WithClusterMeta(context.Background(), ClusterMeta{
		ClusterID:   "cluster-a",
		ClusterName: "prod",
	})
	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, ""),
		namespaces: staticNamespaces{},
		metrics:    fakeClusterMetrics{},
	}

	snapshot, err := builder.Build(ctx, "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, clusterOverviewDomainName, snapshot.Domain)
	require.Equal(t, "cluster-a|", snapshot.Scope)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, "cluster-a", payload.ClusterID)
	require.Equal(t, "prod", payload.ClusterName)
}

func TestClusterOverviewBuilderAggregatesWorkloadResourceUsage(t *testing.T) {
	now := time.Now()
	controller := true

	replicaSet := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-7c8d9",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Name:       "api",
				Controller: &controller,
			}},
		},
	}
	pods := []*corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "api-7c8d9-a",
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "ReplicaSet",
					Name:       "api-7c8d9",
					Controller: &controller,
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "agent-a",
				Namespace: "kube-system",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "DaemonSet",
					Name:       "agent",
					Controller: &controller,
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "db-0",
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "StatefulSet",
					Name:       "db",
					Controller: &controller,
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "batch-a",
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "batch/v1",
					Kind:       "Job",
					Name:       "batch",
					Controller: &controller,
				}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "standalone",
				Namespace: "default",
			},
		},
	}

	builder := &ClusterOverviewBuilder{
		ingest:         newFakePodAggregateSource(testsupport.NewReplicaSetLister(t, replicaSet), pods...),
		namespaces:     staticNamespaces{},
		cachedVersion:  "v1.30.0",
		versionFetched: now,
		metrics: fakeClusterMetrics{
			pods: map[string]metrics.PodUsage{
				"default/api-7c8d9-a": {
					CPUUsageMilli:    250,
					MemoryUsageBytes: 300 * 1024 * 1024,
				},
				"kube-system/agent-a": {
					CPUUsageMilli:    50,
					MemoryUsageBytes: 100 * 1024 * 1024,
				},
				"default/db-0": {
					CPUUsageMilli:    75,
					MemoryUsageBytes: 120 * 1024 * 1024,
				},
				"default/batch-a": {
					CPUUsageMilli:    125,
					MemoryUsageBytes: 256 * 1024 * 1024,
				},
				"default/standalone": {
					CPUUsageMilli:    900,
					MemoryUsageBytes: 900 * 1024 * 1024,
				},
			},
		},
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)
	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)

	usage := payload.Overview.WorkloadResourceUsage
	require.Equal(t, WorkloadTypeResourceUsage{CPUUsageMilli: 250, MemoryUsageBytes: 300 << 20}, usage.Deployments)
	require.Equal(t, WorkloadTypeResourceUsage{CPUUsageMilli: 50, MemoryUsageBytes: 100 << 20}, usage.DaemonSets)
	require.Equal(t, WorkloadTypeResourceUsage{CPUUsageMilli: 75, MemoryUsageBytes: 120 << 20}, usage.StatefulSets)
	require.Equal(t, WorkloadTypeResourceUsage{CPUUsageMilli: 125, MemoryUsageBytes: 256 << 20}, usage.Jobs)

	ctx := domainpermissions.WithAllowedResources(t.Context(), clusterOverviewDomainName, domainpermissions.AllowedResources{
		"core/pods": true, "apps/replicasets": false,
	})
	restricted, err := builder.Build(ctx, "")
	require.NoError(t, err)
	after := restricted.Payload.(ClusterOverviewSnapshot).Overview
	require.Equal(t, payload.Overview.TotalPods, after.TotalPods)
	require.Zero(t, after.WorkloadResourceUsage.Deployments)
	require.Equal(t, usage.Jobs, after.WorkloadResourceUsage.Jobs)
}

func TestClusterOverviewBuilderUsesCatalog(t *testing.T) {
	now := time.Now()

	nodes := []*corev1.Node{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "node-a",
				ResourceVersion:   "5",
				CreationTimestamp: metav1.NewTime(now.Add(-3 * time.Hour)),
			},
			Status: corev1.NodeStatus{
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1000m"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
			},
		},
	}
	pods := []*corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "pod-a",
				Namespace:       "default",
				ResourceVersion: "9",
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name: "c1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("200m"),
							corev1.ResourceMemory: resource.MustParse("256Mi"),
						},
					},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "c1",
				}},
			},
		},
	}
	namespaces := []*corev1.Namespace{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "default",
				ResourceVersion:   "2",
				CreationTimestamp: metav1.NewTime(now.Add(-24 * time.Hour)),
			},
		},
	}

	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil, pods...).withNodes(ClusterMeta{}, "", nodes...),
		namespaces: staticNamespaces(namespaces),
		metrics: fakeClusterMetrics{
			pods: map[string]metrics.PodUsage{
				"default/pod-a": {
					CPUUsageMilli:    100,
					MemoryUsageBytes: 128 * 1024 * 1024,
				},
			},
		},
		cachedVersion:  "v1.28.1",
		versionFetched: now,
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, clusterOverviewDomainName, snapshot.Domain)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)

	require.Equal(t, 1, payload.Overview.TotalNodes)
	require.Equal(t, 1, payload.Overview.TotalPods)
	require.Equal(t, 1, payload.Overview.TotalNamespaces)
	require.Equal(t, "v1.28.1", payload.Overview.ClusterVersion)
	require.Equal(t, int64(100), payload.Overview.CPUUsageMilli)
	require.Equal(t, int64(200), payload.Overview.CPURequestsMilli)
	require.Equal(t, int64(256<<20), payload.Overview.MemoryRequestsBytes)
	require.Equal(t, int64(128<<20), payload.Overview.MemoryUsageBytes)
}

func TestClusterOverviewBuilderSkipsOptionalCachesUntilSynced(t *testing.T) {
	now := time.Now()

	builder := &ClusterOverviewBuilder{
		ingest: newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, "", &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}}).withEvents(false, eventBundleOf(t, ClusterMeta{}, &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "warn-a", Namespace: "default", UID: "event-1"},
			Type:       corev1.EventTypeWarning,
			LastTimestamp: metav1.Time{
				Time: now,
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:       "Pod",
				Name:       "api-a",
				Namespace:  "default",
				APIVersion: "v1",
				UID:        "pod-uid-1",
			},
		})),
		namespaces:     staticNamespaces{},
		cachedVersion:  "v1.29.0",
		versionFetched: now,
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	// The cut workload kinds' ingest stores are not synced in the fake source (default
	// false), so the workload counts are zero.
	require.Zero(t, payload.Overview.TotalDeployments)
	require.Zero(t, payload.Overview.TotalStatefulSets)
	require.Zero(t, payload.Overview.TotalDaemonSets)
	require.Zero(t, payload.Overview.TotalCronJobs)
	require.Empty(t, payload.Overview.RecentEvents)
	require.NotNil(t, payload.Overview.RecentEvents)
}

func TestClusterOverviewBuilderWaitsForRequiredIngestStores(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default", ResourceVersion: "20"}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", ResourceVersion: "10"}}
	source := newFakePodAggregateSource(nil, pod).withNodes(ClusterMeta{}, "", node).withPodSynced(false)

	builder := &ClusterOverviewBuilder{
		ingest:             source,
		namespaces:         staticNamespaces{},
		requiredIngestGVRs: []schema.GroupVersionResource{PodGVR, NodeGVR},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := builder.Build(ctx, "")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestClusterOverviewBuilderProceedsWhenRequiredIngestStoresSynced(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default", ResourceVersion: "20"}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", ResourceVersion: "10"}}

	builder := &ClusterOverviewBuilder{
		ingest:             newFakePodAggregateSource(nil, pod).withNodes(ClusterMeta{}, "", node),
		namespaces:         staticNamespaces{},
		requiredIngestGVRs: []schema.GroupVersionResource{PodGVR, NodeGVR},
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, 1, payload.Overview.TotalNodes)
	require.Equal(t, 1, payload.Overview.TotalPods)
}

func TestClusterOverviewListBuilderIncludesOptionalCountsAndRecentEvents(t *testing.T) {
	now := time.Now()

	client := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "deploy-a", Namespace: "default"}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "stateful-a", Namespace: "default"}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "daemon-a", Namespace: "default"}},
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "cron-a", Namespace: "default"}},
		&corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "warn-a", Namespace: "default", UID: types.UID("event-1")},
			Type:       corev1.EventTypeWarning,
			LastTimestamp: metav1.Time{
				Time: now,
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:       "Pod",
				Name:       "pod-a",
				Namespace:  "default",
				APIVersion: "v1",
				UID:        types.UID("pod-uid-1"),
			},
			Message: "Back-off restarting failed container",
			Reason:  "BackOff",
		},
	)

	builder := &ClusterOverviewListBuilder{
		client:     client,
		metrics:    fakeClusterMetrics{},
		versionFn:  func(context.Context) string { return "v1.30.0" },
		serverHost: "https://cluster.example.com",
	}

	ctx := WithClusterMeta(context.Background(), ClusterMeta{
		ClusterID:   "cluster-a",
		ClusterName: "prod",
	})
	snapshot, err := builder.Build(ctx, "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, "cluster-a|", snapshot.Scope)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, "cluster-a", payload.ClusterID)
	require.Equal(t, 1, payload.Overview.TotalDeployments)
	require.Equal(t, 1, payload.Overview.TotalStatefulSets)
	require.Equal(t, 1, payload.Overview.TotalDaemonSets)
	require.Equal(t, 1, payload.Overview.TotalCronJobs)
	require.Len(t, payload.Overview.RecentEvents, 1)
	event := payload.Overview.RecentEvents[0]
	require.Equal(t, "cluster-a", event.ClusterID)
	require.Equal(t, "prod", event.ClusterName)
	require.Equal(t, "event-1", event.EventUID)
	require.Equal(t, "pod-uid-1", event.ObjectUID)
	require.NotNil(t, event.InvolvedObject)
	require.NotNil(t, event.InvolvedObject.Ref)
	require.Equal(t, "cluster-a", event.InvolvedObject.Ref.ClusterID)
	require.Equal(t, "", event.InvolvedObject.Ref.Group)
	require.Equal(t, "v1", event.InvolvedObject.Ref.Version)
	require.Equal(t, "Pod", event.InvolvedObject.Ref.Kind)
	require.Equal(t, "default", event.InvolvedObject.Ref.Namespace)
	require.Equal(t, "pod-a", event.InvolvedObject.Ref.Name)
	require.Equal(t, "pod-uid-1", event.InvolvedObject.Ref.UID)
}

// An identity without node access (issue #244) still gets an overview: the
// feed path drops the node contribution and records the denied source so
// the frontend can mark the affected cards instead of rendering zeros.
func TestClusterOverviewBuilderMarksRuntimeDeniedNodes(t *testing.T) {
	now := time.Now()
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-a", ResourceVersion: "5"},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1000m"),
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default", ResourceVersion: "9"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", ResourceVersion: "2"}}

	builder := &ClusterOverviewBuilder{
		ingest:         newFakePodAggregateSource(nil, pod).withNodes(ClusterMeta{}, "", node),
		namespaces:     staticNamespaces{namespace},
		metrics:        fakeClusterMetrics{},
		cachedVersion:  "v1.28.1",
		versionFetched: now,
	}

	ctx := domainpermissions.WithAllowedResources(context.Background(), clusterOverviewDomainName, domainpermissions.AllowedResources{
		"core/nodes":      false,
		"core/pods":       true,
		"core/namespaces": true,
	})
	snapshot, err := builder.Build(ctx, "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Zero(t, payload.Overview.TotalNodes, "denied nodes must not be counted")
	require.Zero(t, payload.Overview.CPUAllocatableMilli, "allocatable derives from nodes")
	require.Equal(t, 1, payload.Overview.TotalPods)
	require.Equal(t, 1, payload.Overview.TotalNamespaces)
	require.Equal(t, []string{"core/nodes"}, payload.Overview.UnavailableResources)
}

// Runtime-denied pods and namespaces degrade the same way on the feed path.
func TestClusterOverviewBuilderMarksRuntimeDeniedPodsAndNamespaces(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", ResourceVersion: "5"}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default", ResourceVersion: "9"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", ResourceVersion: "2"}}

	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil, pod).withNodes(ClusterMeta{}, "", node),
		namespaces: staticNamespaces{namespace},
		metrics:    fakeClusterMetrics{},
	}

	ctx := domainpermissions.WithAllowedResources(context.Background(), clusterOverviewDomainName, domainpermissions.AllowedResources{
		"core/nodes":      true,
		"core/pods":       false,
		"core/namespaces": false,
	})
	snapshot, err := builder.Build(ctx, "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, 1, payload.Overview.TotalNodes)
	require.Zero(t, payload.Overview.TotalPods)
	require.Zero(t, payload.Overview.TotalNamespaces)
	require.ElementsMatch(t, []string{"core/pods", "core/namespaces"}, payload.Overview.UnavailableResources)
}

// A kind whose ingest reflector was permission-skipped must be marked
// unavailable even when the runtime list SSAR passes (an identity with list
// but not watch): its store is settled but permanently empty for this
// identity, and silent zeros would misread as an empty cluster.
func TestClusterOverviewBuilderMarksPermissionSkippedIngestKinds(t *testing.T) {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", ResourceVersion: "2"}}

	builder := &ClusterOverviewBuilder{
		ingest: newFakePodAggregateSource(nil).
			withPermissionSkipped(NodeGVR).
			withPermissionSkipped(PodGVR),
		namespaces: staticNamespaces{namespace},
		metrics:    fakeClusterMetrics{},
	}

	ctx := domainpermissions.WithAllowedResources(context.Background(), clusterOverviewDomainName, domainpermissions.AllowedResources{
		"core/nodes":      true,
		"core/pods":       true,
		"core/namespaces": true,
	})
	snapshot, err := builder.Build(ctx, "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Zero(t, payload.Overview.TotalNodes)
	require.Zero(t, payload.Overview.TotalPods)
	require.Equal(t, 1, payload.Overview.TotalNamespaces)
	require.ElementsMatch(t, []string{"core/nodes", "core/pods"}, payload.Overview.UnavailableResources)
}

// The list fallback tolerates a forbidden nodes LIST (issue #244): a
// namespaces- or pods-only identity gets a partial overview with the denied
// source marked, instead of the whole domain failing.
func TestClusterOverviewListBuilderToleratesForbiddenNodesAndMarksUnavailable(t *testing.T) {
	client := kubefake.NewSimpleClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
	)
	client.PrependReactor("list", "nodes", func(cgotesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Group: "", Resource: "nodes"},
			"nodes",
			errors.New("forbidden"),
		)
	})

	builder := &ClusterOverviewListBuilder{
		client:     client,
		metrics:    fakeClusterMetrics{},
		versionFn:  func(context.Context) string { return "v1.30.0" },
		serverHost: "https://cluster.example.com",
	}

	snapshot, err := builder.Build(context.Background(), "cluster-a|")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Zero(t, payload.Overview.TotalNodes)
	require.Equal(t, 1, payload.Overview.TotalPods)
	require.Equal(t, 1, payload.Overview.TotalNamespaces)
	require.Equal(t, []string{"core/nodes"}, payload.Overview.UnavailableResources)
}

func TestClusterOverviewListBuilderKeepsRequiredFallbackPartialWhenPodsAndNamespacesForbidden(t *testing.T) {
	client := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
	)
	for _, resource := range []struct {
		group    string
		resource string
	}{
		{group: "", resource: "pods"},
		{group: "", resource: "namespaces"},
	} {
		resource := resource
		client.PrependReactor("list", resource.resource, func(cgotesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(
				schema.GroupResource{Group: resource.group, Resource: resource.resource},
				resource.resource,
				errors.New("forbidden"),
			)
		})
	}

	builder := &ClusterOverviewListBuilder{
		client:     client,
		metrics:    fakeClusterMetrics{},
		versionFn:  func(context.Context) string { return "v1.30.0" },
		serverHost: "https://cluster.example.com",
	}

	snapshot, err := builder.Build(context.Background(), "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, "cluster-a|", snapshot.Scope)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, 1, payload.Overview.TotalNodes)
	require.Zero(t, payload.Overview.TotalPods)
	require.Zero(t, payload.Overview.TotalNamespaces)
	require.ElementsMatch(t, []string{"core/pods", "core/namespaces"}, payload.Overview.UnavailableResources)
}

func TestClusterOverviewListBuilderIgnoresForbiddenOptionalResources(t *testing.T) {
	client := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
	)
	for _, resource := range []struct {
		group    string
		resource string
	}{
		{group: "apps", resource: "deployments"},
		{group: "apps", resource: "replicasets"},
		{group: "apps", resource: "statefulsets"},
		{group: "apps", resource: "daemonsets"},
		{group: "batch", resource: "cronjobs"},
		{group: "", resource: "events"},
	} {
		resource := resource
		client.PrependReactor("list", resource.resource, func(cgotesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(
				schema.GroupResource{Group: resource.group, Resource: resource.resource},
				resource.resource,
				errors.New("forbidden"),
			)
		})
	}

	builder := &ClusterOverviewListBuilder{
		client:     client,
		metrics:    fakeClusterMetrics{},
		versionFn:  func(context.Context) string { return "v1.30.0" },
		serverHost: "https://cluster.example.com",
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Zero(t, payload.Overview.TotalDeployments)
	require.Zero(t, payload.Overview.TotalStatefulSets)
	require.Zero(t, payload.Overview.TotalDaemonSets)
	require.Zero(t, payload.Overview.TotalCronJobs)
	require.Empty(t, payload.Overview.RecentEvents)
}

func TestDetectClusterTypeFallsBackToServerHostForAKS(t *testing.T) {
	require.Equal(t, "AKS", detectClusterType("Unknown", "https://mycluster.azmk8s.io"))
	require.Equal(t, "AKS", detectClusterType("", "https://FOO.AZMK8S.IO"))
	require.Equal(t, "AKS", detectClusterType("v1.29.3", "https://foo.azmk8s.io"))
	require.Equal(t, "Unmanaged", detectClusterType("Unknown", "https://example.com"))
}

func TestDetectClusterTypePrefersVersionWhenPresent(t *testing.T) {
	require.Equal(t, "EKS", detectClusterType("v1.28.3-eks-b1234", "https://mycluster.azmk8s.io"))
}

// TestClusterOverviewAKSVirtualNodes verifies that AKS clusters categorize
// nodes with the type=virtual-kubelet label as virtual nodes and count the
// remainder as VM nodes.
func TestClusterOverviewAKSVirtualNodes(t *testing.T) {
	now := time.Now()

	nodeVM := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "aks-nodepool1-12345678-vmss000000",
			ResourceVersion:   "10",
			CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2000m"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		},
	}

	nodeVirtual := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "virtual-node-aci-linux",
			ResourceVersion:   "11",
			CreationTimestamp: metav1.NewTime(now.Add(-1 * time.Hour)),
			Labels: map[string]string{
				"type": "virtual-kubelet",
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10000m"),
				corev1.ResourceMemory: resource.MustParse("100Gi"),
			},
		},
	}

	builder := &ClusterOverviewBuilder{
		ingest:         newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, "", nodeVM, nodeVirtual),
		namespaces:     staticNamespaces{},
		metrics:        fakeClusterMetrics{},
		cachedVersion:  "v1.29.0",
		versionFetched: now,
		serverHost:     "https://mycluster.azmk8s.io",
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)

	overview := payload.Overview
	require.Equal(t, "AKS", overview.ClusterType)
	require.Equal(t, 2, overview.TotalNodes)
	require.Equal(t, 1, overview.VirtualNodes)
	require.Equal(t, 1, overview.VMNodes)
	// EKS- and generic-only fields should be zero for AKS.
	require.Equal(t, 0, overview.FargateNodes)
	require.Equal(t, 0, overview.EC2Nodes)
	require.Equal(t, 0, overview.RegularNodes)
}

// TestClusterOverviewGKEShowsOnlyTotal verifies that GKE clusters only
// populate TotalNodes (no provider-specific breakdown).
func TestClusterOverviewGKEShowsOnlyTotal(t *testing.T) {
	now := time.Now()

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "gke-pool-1-abc123",
			ResourceVersion:   "10",
			CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2000m"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		},
	}

	builder := &ClusterOverviewBuilder{
		ingest:         newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, "", node),
		namespaces:     staticNamespaces{},
		metrics:        fakeClusterMetrics{},
		cachedVersion:  "v1.29.0-gke.1234",
		versionFetched: now,
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)

	overview := payload.Overview
	require.Equal(t, "GKE", overview.ClusterType)
	require.Equal(t, 1, overview.TotalNodes)
	// GKE nodes are counted as regular; the frontend does not display this breakdown.
	require.Equal(t, 1, overview.RegularNodes)
	// Provider-specific fields should be zero for GKE.
	require.Equal(t, 0, overview.FargateNodes)
	require.Equal(t, 0, overview.EC2Nodes)
	require.Equal(t, 0, overview.VirtualNodes)
	require.Equal(t, 0, overview.VMNodes)
}

func TestClusterOverviewSuppressesInitialMetricsErrors(t *testing.T) {
	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, ""),
		namespaces: staticNamespaces{},
		metrics: fakeClusterMetrics{
			meta: metrics.Metadata{
				LastError:           "metrics API unavailable (pods.metrics.k8s.io)",
				FailureCount:        1,
				ConsecutiveFailures: 1,
				SuccessCount:        0,
			},
		},
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, "", payload.Metrics.LastError)
	require.False(t, payload.Metrics.Stale)
	require.Equal(t, uint64(1), payload.Metrics.FailureCount)
	require.Equal(t, uint64(0), payload.Metrics.SuccessCount)
}

func TestClusterOverviewSurfacesRepeatedMetricsErrors(t *testing.T) {
	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, ""),
		namespaces: staticNamespaces{},
		metrics: fakeClusterMetrics{
			meta: metrics.Metadata{
				LastError:           "metrics API unavailable (pods.metrics.k8s.io)",
				FailureCount:        5,
				ConsecutiveFailures: 5,
				SuccessCount:        0,
			},
		},
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, "metrics API unavailable (pods.metrics.k8s.io)", payload.Metrics.LastError)
	require.False(t, payload.Metrics.Stale)
	require.Equal(t, uint64(5), payload.Metrics.FailureCount)
	require.Equal(t, uint64(0), payload.Metrics.SuccessCount)
}

func TestClusterOverviewSurfacesDisabledMetricsReason(t *testing.T) {
	// A DisabledPoller (metrics API forbidden, or metrics-server absent) reports
	// the SAME counters as the pristine pre-first-poll window: SuccessCount 0, no
	// failures, zero CollectedAt. Those trip the grace period, which would clear
	// its LastError and strand the UI on "Collecting metrics…" forever. The
	// Disabled flag must exempt it so the permanent reason reaches the payload.
	builder := &ClusterOverviewBuilder{
		ingest:     newFakePodAggregateSource(nil).withNodes(ClusterMeta{}, ""),
		namespaces: staticNamespaces{},
		metrics: fakeClusterMetrics{
			meta: metrics.Metadata{
				Disabled:            true,
				LastError:           "Insufficient permissions for Metrics API",
				FailureCount:        0,
				ConsecutiveFailures: 0,
				SuccessCount:        0,
			},
		},
	}

	snapshot, err := builder.Build(context.Background(), "")
	require.NoError(t, err)

	payload, ok := snapshot.Payload.(ClusterOverviewSnapshot)
	require.True(t, ok)
	require.Equal(t, "Insufficient permissions for Metrics API", payload.Metrics.LastError)
	require.True(t, payload.Metrics.Disabled)
}

// An events/v1 series keeps EventTime at its first occurrence and records each
// recurrence in Series.LastObservedTime. Recent Events must judge recency and
// order by the latest observation, the same time it displays: a Warning that
// started days ago but recurred a minute ago is the most recent warning.
func TestBuildRecentEventsUsesTheLatestObservationOfASeries(t *testing.T) {
	now := time.Now()
	series := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "web.series", Namespace: "default", UID: types.UID("series")},
		Type:       corev1.EventTypeWarning,
		Reason:     "FailedScheduling",
		EventTime:  metav1.NewMicroTime(now.Add(-30 * time.Hour)),
		Series: &corev1.EventSeries{
			Count:            40,
			LastObservedTime: metav1.NewMicroTime(now.Add(-time.Minute)),
		},
	}
	legacy := &corev1.Event{
		ObjectMeta:    metav1.ObjectMeta{Name: "api.legacy", Namespace: "default", UID: types.UID("legacy")},
		Type:          corev1.EventTypeWarning,
		Reason:        "BackOff",
		LastTimestamp: metav1.NewTime(now.Add(-10 * time.Minute)),
	}

	recent := buildRecentEvents([]eventRecord{eventRecordOf(ClusterMeta{ClusterID: "c1"}, legacy), eventRecordOf(ClusterMeta{ClusterID: "c1"}, series)}, ClusterMeta{ClusterID: "c1"})

	uids := make([]string, 0, len(recent))
	for _, event := range recent {
		uids = append(uids, event.EventUID)
	}
	require.Equal(t, []string{"series", "legacy"}, uids)
	require.Equal(t, series.Series.LastObservedTime.UnixMilli(), recent[0].Timestamp)
}
