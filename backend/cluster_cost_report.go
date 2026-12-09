package backend

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/nodes"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	podresource "k8s.io/component-helpers/resource"
)

type ClusterCostRow struct {
	Ref       resourcemodel.ResourceRef `json:"ref"`
	HourlyUSD float64                   `json:"hourlyUSD"`
}

type ClusterCostBreakdown struct {
	IdleHourlyUSD float64          `json:"idleHourlyUSD"`
	Namespaces    []ClusterCostRow `json:"namespaces"`
	Workloads     []ClusterCostRow `json:"workloads"`
	Pods          []ClusterCostRow `json:"pods"`
}

type ClusterCostReport struct {
	Status                 string               `json:"status"`
	ClusterID              string               `json:"clusterId"`
	TotalHourlyUSD         float64              `json:"totalHourlyUSD"`
	PricedNodes            int                  `json:"pricedNodes"`
	TotalNodes             int                  `json:"totalNodes"`
	OwnerResolutionLimited bool                 `json:"ownerResolutionLimited"`
	Nodes                  []ClusterCostRow     `json:"nodes"`
	RequestBased           ClusterCostBreakdown `json:"requestBased"`
	CapacityBased          ClusterCostBreakdown `json:"capacityBased"`
}

type clusterCostInputs struct {
	nodes                  []corev1.Node
	pods                   []corev1.Pod
	replicaSetOwner        podres.ReplicaSetOwnerLookup
	ownerResolutionLimited bool
}

type computeRates interface {
	EC2(context.Context, string, string) (float64, error)
	Fargate(context.Context, string) (costdata.FargateRates, error)
}

func openAWSComputeRates(ctx context.Context, auth costdata.AWSAuthentication) (computeRates, error) {
	return costdata.NewAWSPriceLookup(ctx, auth)
}

func (s *NodeCostService) GetClusterCostReport(ctx context.Context, clusterID string) (ClusterCostReport, error) {
	report := ClusterCostReport{ClusterID: clusterID}
	if strings.TrimSpace(clusterID) == "" {
		return report, fmt.Errorf("cluster ID is required")
	}
	scope, err := s.readCostScope(clusterID)
	if err != nil {
		return report, err
	}
	if len(scope) != 0 {
		report.Status = "scoped"
		return report, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	inputs, err := s.readClusterCosts(ctx, clusterID)
	if err != nil {
		return report, err
	}
	return s.buildClusterCostReport(ctx, report, inputs)
}

func (s *NodeCostService) buildClusterCostReport(ctx context.Context, report ClusterCostReport, inputs clusterCostInputs) (ClusterCostReport, error) {
	report.TotalNodes = len(inputs.nodes)
	report.OwnerResolutionLimited = inputs.ownerResolutionLimited
	if len(inputs.nodes) == 0 {
		report.Status = "empty"
		return report, nil
	}
	if !slices.ContainsFunc(inputs.nodes, func(node corev1.Node) bool { return isFargateNode(&node) || nodes.SupportsEC2ListPrice(&node) }) {
		report.Status = "unsupported"
		return report, nil
	}
	auth, err := s.resolveProfile(report.ClusterID)
	if err != nil {
		report.Status = "unavailable"
		return report, nil
	}
	if !auth.Configured() {
		report.Status = "unconfigured"
		return report, nil
	}
	rates, err := s.openComputeRates(ctx, auth)
	if err != nil {
		report.Status = "unavailable"
		return report, nil
	}
	scheduled, billed := costPods(report.ClusterID, inputs.pods, inputs.replicaSetOwner)
	priced := priceComputeNodes(ctx, report.ClusterID, inputs.nodes, billed, rates)
	report.PricedNodes = len(priced)
	if len(priced) == 0 {
		report.Status = "unavailable"
		return report, nil
	}
	return allocateClusterCostReport(report, priced, scheduled)
}

func allocateClusterCostReport(report ClusterCostReport, priced []costdata.PricedNode, scheduled []costdata.ScheduledPod) (ClusterCostReport, error) {
	requested, err := costdata.Calculate(report.ClusterID, costdata.RequestBased, priced, scheduled)
	if err != nil {
		return report, err
	}
	capacity, err := costdata.Calculate(report.ClusterID, costdata.CapacityBased, priced, scheduled)
	if err != nil {
		return report, err
	}
	report.Status = "ready"
	report.TotalHourlyUSD = requested.HourlyCostUSD
	report.Nodes = make([]ClusterCostRow, 0, len(priced))
	for _, node := range priced {
		report.Nodes = append(report.Nodes, ClusterCostRow{Ref: node.Ref, HourlyUSD: node.HourlyCostUSD})
	}
	sortClusterCostRows(report.Nodes)
	report.RequestBased = projectCostBreakdown(requested)
	report.CapacityBased = projectCostBreakdown(capacity)
	return report, nil
}

func costPods(clusterID string, pods []corev1.Pod, rsOwner podres.ReplicaSetOwnerLookup) ([]costdata.ScheduledPod, map[string]costdata.Resources) {
	scheduled := make([]costdata.ScheduledPod, 0, len(pods))
	billed := make(map[string]costdata.Resources)
	for i := range pods {
		pod := &pods[i]
		if pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodRunning {
			continue
		}
		request := podresource.PodRequests(pod, podresource.PodResourcesOptions{})
		resources := costResources(request)
		scheduled = append(scheduled, costdata.ScheduledPod{
			Ref:      resourcemodel.ResourceRef{ClusterID: clusterID, Version: "v1", Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name},
			Node:     costNodeRef(clusterID, pod.Spec.NodeName),
			Workload: podres.CostWorkloadRef(clusterID, pod, rsOwner),
			Requests: resources,
		})
		size := fargateBilledSize(pod.Annotations["CapacityProvisioned"], resources)
		previous := billed[pod.Spec.NodeName]
		billed[pod.Spec.NodeName] = costdata.Resources{CPUMillicores: previous.CPUMillicores + size.CPUMillicores, MemoryBytes: previous.MemoryBytes + size.MemoryBytes}
	}
	return scheduled, billed
}

const bytesPerGiB = 1 << 30

func fargateBilledSize(annotation string, fallback costdata.Resources) costdata.Resources {
	var cpu, memory float64
	if _, err := fmt.Sscanf(annotation, "%fvCPU %fGB", &cpu, &memory); err != nil {
		return fallback
	}
	if !(cpu > 0 && cpu < math.MaxInt64/1000 && memory > 0 && memory < math.MaxInt64/bytesPerGiB) {
		return fallback
	}
	return costdata.Resources{CPUMillicores: int64(cpu * 1000), MemoryBytes: int64(memory * bytesPerGiB)}
}

func costResources(values corev1.ResourceList) costdata.Resources {
	return costdata.Resources{CPUMillicores: values.Cpu().MilliValue(), MemoryBytes: values.Memory().Value()}
}

func costNodeRef(clusterID, name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: clusterID, Version: "v1", Kind: "Node", Name: name}
}

type computePriceKey struct {
	region, instance string
}

type cachedComputeRate[T any] struct {
	rate T
	ok   bool
}

func isFargateNode(node *corev1.Node) bool {
	return node.Labels["eks.amazonaws.com/compute-type"] == "fargate"
}

func priceComputeNodes(ctx context.Context, clusterID string, source []corev1.Node, billed map[string]costdata.Resources, provider computeRates) []costdata.PricedNode {
	ec2 := make(map[computePriceKey]cachedComputeRate[float64])
	fargate := make(map[string]cachedComputeRate[costdata.FargateRates])
	priced := make([]costdata.PricedNode, 0, len(source))
	for i := range source {
		node := &source[i]
		region := node.Labels[corev1.LabelTopologyRegion]
		price := costdata.PricedNode{Ref: costNodeRef(clusterID, node.Name), Allocatable: costResources(node.Status.Allocatable)}
		var ok bool
		switch {
		case isFargateNode(node) && region != "":
			price.BillFullCostToPods = true
			size, hasPods := billed[node.Name]
			if hasPods {
				price.HourlyCostUSD, ok = fargateNodeRate(ctx, region, size, fargate, provider)
			} else {
				ok = true
			}
		case nodes.SupportsEC2ListPrice(node) && region != "":
			price.HourlyCostUSD, ok = ec2NodeRate(ctx, computePriceKey{region, node.Labels[corev1.LabelInstanceTypeStable]}, ec2, provider)
		}
		if ok {
			priced = append(priced, price)
		}
	}
	return priced
}

func ec2NodeRate(ctx context.Context, key computePriceKey, prices map[computePriceKey]cachedComputeRate[float64], provider computeRates) (float64, bool) {
	if key.instance == "" {
		return 0, false
	}
	price, seen := prices[key]
	if !seen {
		rate, err := provider.EC2(ctx, key.region, key.instance)
		price = cachedComputeRate[float64]{rate, err == nil}
		prices[key] = price
	}
	return price.rate, price.ok
}

func fargateNodeRate(ctx context.Context, region string, size costdata.Resources, prices map[string]cachedComputeRate[costdata.FargateRates], provider computeRates) (float64, bool) {
	if size.CPUMillicores <= 0 || size.MemoryBytes <= 0 {
		return 0, false
	}
	price, seen := prices[region]
	if !seen {
		rate, err := provider.Fargate(ctx, region)
		price = cachedComputeRate[costdata.FargateRates]{rate, err == nil}
		prices[region] = price
	}
	hourlyUSD := price.rate.CPU*float64(size.CPUMillicores)/1000 + price.rate.Memory*float64(size.MemoryBytes)/bytesPerGiB
	return hourlyUSD, price.ok
}

func projectCostBreakdown(data costdata.Breakdown) ClusterCostBreakdown {
	breakdown := ClusterCostBreakdown{IdleHourlyUSD: data.IdleHourlyCostUSD}
	for ns, totals := range data.Namespaces {
		breakdown.Namespaces = append(breakdown.Namespaces, ClusterCostRow{
			Ref: resourcemodel.ResourceRef{ClusterID: data.ClusterID, Version: "v1", Kind: "Namespace", Name: ns}, HourlyUSD: totals.HourlyCostUSD,
		})
		for ref, workload := range totals.Workloads {
			breakdown.Workloads = append(breakdown.Workloads, ClusterCostRow{Ref: ref, HourlyUSD: workload.HourlyCostUSD})
			for ref, price := range workload.Pods {
				breakdown.Pods = append(breakdown.Pods, ClusterCostRow{Ref: ref, HourlyUSD: price})
			}
		}
	}
	sortClusterCostRows(breakdown.Namespaces)
	sortClusterCostRows(breakdown.Workloads)
	sortClusterCostRows(breakdown.Pods)
	return breakdown
}

func sortClusterCostRows(rows []ClusterCostRow) {
	slices.SortFunc(rows, func(a, b ClusterCostRow) int {
		return cmp.Or(cmp.Compare(b.HourlyUSD, a.HourlyUSD), cmp.Compare(a.Ref.Namespace, b.Ref.Namespace), cmp.Compare(a.Ref.Name, b.Ref.Name), cmp.Compare(a.Ref.Group, b.Ref.Group), cmp.Compare(a.Ref.Version, b.Ref.Version), cmp.Compare(a.Ref.Kind, b.Ref.Kind))
	})
}
