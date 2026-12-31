package snapshot

import (
	"testing"

	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// Every total must be what Kubernetes reserves: containers plus sidecars, or an
// init container's peak when that is larger, and nothing for a finished pod.
func TestPodTotalsMatchWhatKubernetesReserves(t *testing.T) {
	cpu := func(value string) corev1.ResourceRequirements {
		list := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(value), corev1.ResourceMemory: resource.MustParse("1Ki")}
		return corev1.ResourceRequirements{Requests: list, Limits: list}
	}
	pod := func(name string, phase corev1.PodPhase, spec corev1.PodSpec) streamrows.PodAggregate {
		spec.NodeName = "node-1"
		return projectPodAggregate(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a"}, Spec: spec, Status: corev1.PodStatus{Phase: phase},
		}, PodOwnerSources{})
	}
	pods := []streamrows.PodAggregate{
		pod("migrates-first", corev1.PodRunning, corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "migrate", Resources: cpu("2")}},
			Containers:     []corev1.Container{{Name: "api", Resources: cpu("1500m")}},
		}),
		pod("with-sidecar", corev1.PodPending, corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "proxy", RestartPolicy: ptr.To(corev1.ContainerRestartPolicyAlways), Resources: cpu("100m")}},
			Containers:     []corev1.Container{{Name: "api", Resources: cpu("400m")}},
		}),
		pod("done", corev1.PodSucceeded, corev1.PodSpec{Containers: []corev1.Container{{Name: "job", Resources: cpu("8")}}}),
		pod("broken", corev1.PodFailed, corev1.PodSpec{Containers: []corev1.Container{{Name: "job", Resources: cpu("8")}}}),
	}
	const wantCPU, wantMemory = int64(2500), int64(3 * 1024)

	node := reaggregateNodeSummary(streamrows.NodeSummary{}, pods, nil)
	require.Equal(t, [4]int64{wantCPU, wantCPU, wantMemory, wantMemory},
		[4]int64{node.CPURequestsMilli, node.CPULimitsMilli, node.MemoryRequestsBytes, node.MemoryLimitsBytes}, "Nodes")

	overview := clusterOverviewAccumulator{}
	rows := make([]observation.Value, 0, len(pods))
	for _, aggregate := range pods {
		overview.addPod(aggregate)
		rows = append(rows, streamrows.PodObservation.Store(streamrows.PodFacts{PodAggregate: aggregate}))
	}
	require.Equal(t, [4]int64{wantCPU, wantCPU, wantMemory, wantMemory},
		[4]int64{overview.cpuRequestsMilli, overview.cpuLimitsMilli, overview.memRequestsBytes, overview.memLimitsBytes}, "Overview")

	workload := aggregateWorkloadPodResources(pods, nil)
	require.Equal(t, [2]int64{wantCPU, wantMemory}, [2]int64{workload.CPURequestMilli, workload.MemoryRequestBytes}, "Workloads")

	rollups := namespaceWorkloadRollups{
		namespaces: map[string]struct{}{}, unhealthy: map[string]int{}, reservations: map[string]namespaceResourceReservations{},
	}
	addNamespacePodRollups(&rollups, rows)
	require.Equal(t, wantCPU, rollups.reservations["team-a"].cpuRequestsMilli, "Namespaces")
}
