package costdata_test

import (
	"math"
	"testing"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
)

const clusterID = "production"

func TestRequestBasedAllocationRollsUpPodCostsAndKeepsEmptyNodesIdle(t *testing.T) {
	node := nodeRef("worker")
	empty := nodeRef("empty")
	api := resourcemodel.ResourceRef{ClusterID: clusterID, Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "shop", Name: "api"}
	first := podRef("shop", "api-one")
	second := podRef("shop", "api-two")
	standalone := podRef("batch", "import")

	result, err := costdata.Calculate(clusterID, "", []costdata.PricedNode{
		{Ref: node, HourlyCostUSD: 12},
		{Ref: empty, HourlyCostUSD: 2},
	}, []costdata.ScheduledPod{
		{Ref: first, Node: node, Workload: &api, Requests: costdata.Resources{CPUMillicores: 500, MemoryBytes: 400}},
		{Ref: second, Node: node, Workload: &api, Requests: costdata.Resources{CPUMillicores: 1000, MemoryBytes: 200}},
		{Ref: standalone, Node: node, Requests: costdata.Resources{CPUMillicores: 500, MemoryBytes: 200}},
	})
	require.NoError(t, err)
	require.Equal(t, costdata.RequestBased, result.Algorithm)
	require.Equal(t, clusterID, result.ClusterID)
	require.Equal(t, 14.0, result.HourlyCostUSD)
	require.Equal(t, 2.0, result.IdleHourlyCostUSD)
	require.Equal(t, map[resourcemodel.ResourceRef]float64{node: 12, empty: 2}, result.Nodes)
	require.Equal(t, 9.0, result.Namespaces["shop"].HourlyCostUSD)
	require.Equal(t, 9.0, result.Namespaces["shop"].Workloads[api].HourlyCostUSD)
	require.Equal(t, map[resourcemodel.ResourceRef]float64{first: 4.5, second: 4.5}, result.Namespaces["shop"].Workloads[api].Pods)
	require.Equal(t, 3.0, result.Namespaces["batch"].HourlyCostUSD)
	require.Equal(t, 3.0, result.Namespaces["batch"].Workloads[standalone].Pods[standalone])
}

func TestCapacityBasedAllocationChargesOnlyReservedCapacity(t *testing.T) {
	node := nodeRef("worker")
	pod := podRef("shop", "api")
	for _, tt := range []struct {
		name               string
		allocatable        costdata.Resources
		billFullCostToPods bool
		wantPod, wantIdle  float64
	}{
		{
			name: "unused capacity is idle", allocatable: costdata.Resources{CPUMillicores: 2000, MemoryBytes: 800},
			wantPod: 3, wantIdle: 5,
		},
		{
			name: "requests exceed allocatable CPU", allocatable: costdata.Resources{CPUMillicores: 250, MemoryBytes: 800},
			wantPod: 6, wantIdle: 2,
		},
		{
			name: "allocatable memory is missing", allocatable: costdata.Resources{CPUMillicores: 2000},
			wantPod: 8,
		},
		{
			name: "Fargate bills the full provisioned size", allocatable: costdata.Resources{CPUMillicores: 2000, MemoryBytes: 800},
			billFullCostToPods: true, wantPod: 8,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := costdata.Calculate(clusterID, costdata.CapacityBased, []costdata.PricedNode{
				{Ref: node, HourlyCostUSD: 8, Allocatable: tt.allocatable, BillFullCostToPods: tt.billFullCostToPods},
			}, []costdata.ScheduledPod{
				{Ref: pod, Node: node, Requests: costdata.Resources{CPUMillicores: 500, MemoryBytes: 400}},
			})
			require.NoError(t, err)
			require.Equal(t, 8.0, result.HourlyCostUSD)
			require.Equal(t, tt.wantIdle, result.IdleHourlyCostUSD)
			require.Equal(t, tt.wantPod, result.Namespaces["shop"].Workloads[pod].Pods[pod])
		})
	}
}

func TestCalculateRejectsWrongClusterAndIncompleteObjectIdentity(t *testing.T) {
	node := nodeRef("worker")
	pod := podRef("shop", "api")
	foreignNode := node
	foreignNode.ClusterID = "staging"
	foreignPod := pod
	foreignPod.ClusterID = "staging"
	incompletePod := pod
	incompletePod.Namespace = ""
	foreignWorkload := resourcemodel.ResourceRef{ClusterID: "staging", Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "shop", Name: "api"}
	incompleteWorkload := foreignWorkload
	incompleteWorkload.ClusterID = clusterID
	incompleteWorkload.Version = ""
	wrongNamespaceWorkload := foreignWorkload
	wrongNamespaceWorkload.ClusterID = clusterID
	wrongNamespaceWorkload.Namespace = "batch"

	for _, tt := range []struct {
		name string
		node resourcemodel.ResourceRef
		pod  costdata.ScheduledPod
	}{
		{"node price from another cluster", foreignNode, costdata.ScheduledPod{Ref: pod, Node: node}},
		{"same node name in another cluster", node, costdata.ScheduledPod{Ref: pod, Node: foreignNode}},
		{"pod from another cluster", node, costdata.ScheduledPod{Ref: foreignPod, Node: node}},
		{"pod without a namespace", node, costdata.ScheduledPod{Ref: incompletePod, Node: node}},
		{"workload from another cluster", node, costdata.ScheduledPod{Ref: pod, Node: node, Workload: &foreignWorkload}},
		{"workload without a version", node, costdata.ScheduledPod{Ref: pod, Node: node, Workload: &incompleteWorkload}},
		{"workload from another namespace", node, costdata.ScheduledPod{Ref: pod, Node: node, Workload: &wrongNamespaceWorkload}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := costdata.Calculate(clusterID, costdata.RequestBased, []costdata.PricedNode{
				{Ref: tt.node, HourlyCostUSD: 8},
			}, []costdata.ScheduledPod{tt.pod})
			require.Error(t, err)
			require.Empty(t, result)
		})
	}
}

func TestCalculateRejectsInputsThatWouldProduceMisleadingTotals(t *testing.T) {
	node := costdata.PricedNode{Ref: nodeRef("worker"), HourlyCostUSD: 8}
	pod := costdata.ScheduledPod{Ref: podRef("shop", "api"), Node: node.Ref}
	invalidPrice := node
	invalidPrice.HourlyCostUSD = math.NaN()
	invalidRequests := pod
	invalidRequests.Requests.MemoryBytes = -1
	for _, tt := range []struct {
		name      string
		cluster   string
		algorithm costdata.Algorithm
		nodes     []costdata.PricedNode
		pods      []costdata.ScheduledPod
	}{
		{"no cluster for empty snapshot", "", "", nil, nil},
		{"unknown algorithm", clusterID, "usage-based", []costdata.PricedNode{node}, []costdata.ScheduledPod{pod}},
		{"duplicate node prices", clusterID, "", []costdata.PricedNode{node, node}, nil},
		{"duplicate pod requests", clusterID, "", []costdata.PricedNode{node}, []costdata.ScheduledPod{pod, pod}},
		{"non-finite rate", clusterID, "", []costdata.PricedNode{invalidPrice}, nil},
		{"negative requests", clusterID, "", []costdata.PricedNode{node}, []costdata.ScheduledPod{invalidRequests}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := costdata.Calculate(tt.cluster, tt.algorithm, tt.nodes, tt.pods)
			require.Error(t, err)
			require.Empty(t, result)
		})
	}
}

func TestRequestBasedAllocationWithoutBothResourceRequests(t *testing.T) {
	node := nodeRef("worker")
	first, second := podRef("shop", "one"), podRef("shop", "two")
	for _, tt := range []struct {
		name          string
		first, second costdata.Resources
		wantFirst     float64
	}{
		{"CPU only", costdata.Resources{CPUMillicores: 100}, costdata.Resources{CPUMillicores: 300}, 2},
		{"memory only", costdata.Resources{MemoryBytes: 300}, costdata.Resources{MemoryBytes: 100}, 6},
		{"no requests", costdata.Resources{}, costdata.Resources{}, 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := costdata.Calculate(clusterID, costdata.RequestBased, []costdata.PricedNode{
				{Ref: node, HourlyCostUSD: 8},
			}, []costdata.ScheduledPod{
				{Ref: first, Node: node, Requests: tt.first},
				{Ref: second, Node: node, Requests: tt.second},
			})
			require.NoError(t, err)
			require.Zero(t, result.IdleHourlyCostUSD)
			require.Equal(t, tt.wantFirst, result.Namespaces["shop"].Workloads[first].Pods[first])
			require.Equal(t, 8-tt.wantFirst, result.Namespaces["shop"].Workloads[second].Pods[second])
		})
	}
}

func TestCalculateDistinguishesAnUnpricedNodeFromAKnownZeroPrice(t *testing.T) {
	freeNode, unpricedNode := nodeRef("free"), nodeRef("unpriced")
	freePod, unpricedPod := podRef("free", "api"), podRef("unpriced", "api")
	result, err := costdata.Calculate(clusterID, costdata.RequestBased, []costdata.PricedNode{
		{Ref: freeNode, HourlyCostUSD: 0},
	}, []costdata.ScheduledPod{
		{Ref: freePod, Node: freeNode},
		{Ref: unpricedPod, Node: unpricedNode},
	})
	require.NoError(t, err)
	require.Equal(t, map[resourcemodel.ResourceRef]float64{freeNode: 0}, result.Nodes)
	require.NotContains(t, result.Namespaces, unpricedPod.Namespace)
	require.Equal(t, map[resourcemodel.ResourceRef]float64{freePod: 0}, result.Namespaces[freePod.Namespace].Workloads[freePod].Pods)
}

func nodeRef(name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: clusterID, Version: "v1", Kind: "Node", Name: name}
}

func podRef(namespace, name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: clusterID, Version: "v1", Kind: "Pod", Namespace: namespace, Name: name}
}
