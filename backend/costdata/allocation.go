// Package costdata allocates hourly compute costs from a single cluster's priced nodes and scheduled pods.
package costdata

import (
	"fmt"
	"math"
	"strings"

	"github.com/luxury-yacht/app/backend/resourcemodel"
)

type Algorithm string

const (
	RequestBased  Algorithm = "request-based"
	CapacityBased Algorithm = "capacity-based"
)

// Resources contains allocatable or requested CPU and memory.
type Resources struct {
	CPUMillicores int64
	MemoryBytes   int64
}

// PricedNode represents a node with a known hourly compute price in USD.
type PricedNode struct {
	Ref                resourcemodel.ResourceRef
	HourlyCostUSD      float64
	Allocatable        Resources
	BillFullCostToPods bool // For pod-level billing such as Fargate.
}

// ScheduledPod contains the effective resource requests of a pod and its resolved
// workload. A nil Workload means the pod is a standalone workload.
type ScheduledPod struct {
	Ref      resourcemodel.ResourceRef
	Node     resourcemodel.ResourceRef
	Workload *resourcemodel.ResourceRef
	Requests Resources
}

type Breakdown struct {
	ClusterID         string
	Algorithm         Algorithm
	HourlyCostUSD     float64
	IdleHourlyCostUSD float64
	Nodes             map[resourcemodel.ResourceRef]float64
	Namespaces        map[string]*NamespaceCost
}

type NamespaceCost struct {
	HourlyCostUSD float64
	Workloads     map[resourcemodel.ResourceRef]*WorkloadCost
}

type WorkloadCost struct {
	HourlyCostUSD float64
	Pods          map[resourcemodel.ResourceRef]float64
}

// Calculate allocates known node costs among pods and rolls them up by workload
// and namespace. Pass the scheduled pods across all namespaces so each node's
// allocation accounts for all of its tenants. Pods on unpriced nodes are omitted.
func Calculate(clusterID string, algorithm Algorithm, nodes []PricedNode, pods []ScheduledPod) (Breakdown, error) {
	if strings.TrimSpace(clusterID) == "" {
		return Breakdown{}, fmt.Errorf("cost allocation requires a cluster ID")
	}
	if algorithm == "" {
		algorithm = RequestBased
	}
	if algorithm != RequestBased && algorithm != CapacityBased {
		return Breakdown{}, fmt.Errorf("unknown cost allocation algorithm %q", algorithm)
	}
	podsByNode, err := groupPodsByNode(clusterID, pods)
	if err != nil {
		return Breakdown{}, err
	}
	result := Breakdown{
		ClusterID:  clusterID,
		Algorithm:  algorithm,
		Nodes:      make(map[resourcemodel.ResourceRef]float64, len(nodes)),
		Namespaces: make(map[string]*NamespaceCost),
	}
	for _, node := range nodes {
		if err := result.addNode(node, podsByNode[node.Ref.Name]); err != nil {
			return Breakdown{}, err
		}
	}
	return result, nil
}

func groupPodsByNode(clusterID string, pods []ScheduledPod) (map[string][]ScheduledPod, error) {
	podsByNode := make(map[string][]ScheduledPod)
	seen := make(map[resourcemodel.ResourceRef]struct{}, len(pods))
	for _, pod := range pods {
		if err := validatePod(clusterID, pod); err != nil {
			return nil, err
		}
		if pod.Requests.CPUMillicores < 0 || pod.Requests.MemoryBytes < 0 {
			return nil, fmt.Errorf("pod %s/%s has negative resource requests", pod.Ref.Namespace, pod.Ref.Name)
		}
		key := costRef(pod.Ref)
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate pod %s/%s in cost allocation", key.Namespace, key.Name)
		}
		seen[key] = struct{}{}
		podsByNode[pod.Node.Name] = append(podsByNode[pod.Node.Name], pod)
	}
	return podsByNode, nil
}

func (result *Breakdown) addNode(node PricedNode, pods []ScheduledPod) error {
	if err := validateNode(result.ClusterID, node.Ref); err != nil {
		return err
	}
	key := costRef(node.Ref)
	if _, exists := result.Nodes[key]; exists {
		return fmt.Errorf("duplicate price for node %q", key.Name)
	}
	if node.HourlyCostUSD < 0 || math.IsNaN(node.HourlyCostUSD) || math.IsInf(node.HourlyCostUSD, 0) {
		return fmt.Errorf("invalid hourly price for node %q", key.Name)
	}
	result.Nodes[key] = node.HourlyCostUSD
	result.HourlyCostUSD += node.HourlyCostUSD
	cpuBase, memoryBase := sumRequests(pods)
	if result.Algorithm == CapacityBased && !node.BillFullCostToPods && node.Allocatable.CPUMillicores > 0 && node.Allocatable.MemoryBytes > 0 {
		// Use requests as the minimum denominator so pods cannot cost more than the node.
		cpuBase = max(cpuBase, float64(node.Allocatable.CPUMillicores))
		memoryBase = max(memoryBase, float64(node.Allocatable.MemoryBytes))
	}
	var allocated float64
	for _, pod := range pods {
		cost := node.HourlyCostUSD * requestFraction(pod.Requests, cpuBase, memoryBase, len(pods))
		result.addPod(pod, cost)
		allocated += cost
	}
	// A tiny remainder can come from adding floating-point shares.
	if idle := node.HourlyCostUSD - allocated; idle > 1e-9 {
		result.IdleHourlyCostUSD += idle
	}
	return nil
}

func (result *Breakdown) addPod(pod ScheduledPod, cost float64) {
	namespace := result.Namespaces[pod.Ref.Namespace]
	if namespace == nil {
		namespace = &NamespaceCost{Workloads: make(map[resourcemodel.ResourceRef]*WorkloadCost)}
		result.Namespaces[pod.Ref.Namespace] = namespace
	}
	podRef := costRef(pod.Ref)
	workloadRef := podRef
	if pod.Workload != nil {
		workloadRef = costRef(*pod.Workload)
	}
	workload := namespace.Workloads[workloadRef]
	if workload == nil {
		workload = &WorkloadCost{Pods: make(map[resourcemodel.ResourceRef]float64)}
		namespace.Workloads[workloadRef] = workload
	}
	namespace.HourlyCostUSD += cost
	workload.HourlyCostUSD += cost
	workload.Pods[podRef] = cost
}

func sumRequests(pods []ScheduledPod) (cpu, memory float64) {
	for _, pod := range pods {
		cpu += float64(pod.Requests.CPUMillicores)
		memory += float64(pod.Requests.MemoryBytes)
	}
	return cpu, memory
}

func requestFraction(requests Resources, cpuBase, memoryBase float64, podCount int) float64 {
	switch {
	case cpuBase > 0 && memoryBase > 0:
		return (float64(requests.CPUMillicores)/cpuBase + float64(requests.MemoryBytes)/memoryBase) / 2
	case cpuBase > 0:
		return float64(requests.CPUMillicores) / cpuBase
	case memoryBase > 0:
		return float64(requests.MemoryBytes) / memoryBase
	default:
		return 1 / float64(podCount)
	}
}
