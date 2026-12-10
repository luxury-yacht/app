package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/nodes"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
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

// ClusterCostReportStatus says whether a cluster cost report has allocations
// or why it has none.
type ClusterCostReportStatus string

const (
	ClusterCostReportStatusReady ClusterCostReportStatus = "ready"
	// ClusterCostReportStatusScoped: the user's namespace scope hides pods
	// that share the nodes, so allocation would be misleading.
	ClusterCostReportStatusScoped       ClusterCostReportStatus = "scoped"
	ClusterCostReportStatusEmpty        ClusterCostReportStatus = "empty"
	ClusterCostReportStatusUnsupported  ClusterCostReportStatus = "unsupported"
	ClusterCostReportStatusUnconfigured ClusterCostReportStatus = "unconfigured"
	ClusterCostReportStatusUnavailable  ClusterCostReportStatus = "unavailable"
)

type ClusterCostReport struct {
	Status                 ClusterCostReportStatus `json:"status"`
	ClusterID              string                  `json:"clusterId"`
	TotalHourlyUSD         float64                 `json:"totalHourlyUSD"`
	PricedNodes            int                     `json:"pricedNodes"`
	TotalNodes             int                     `json:"totalNodes"`
	OwnerResolutionLimited bool                    `json:"ownerResolutionLimited"`
	// PricingIssue explains the first AWS pricing failure, for an unavailable
	// report or one with unpriced nodes.
	PricingIssue  CostPricingIssue     `json:"pricingIssue,omitempty"`
	Nodes         []ClusterCostRow     `json:"nodes"`
	RequestBased  ClusterCostBreakdown `json:"requestBased"`
	CapacityBased ClusterCostBreakdown `json:"capacityBased"`
}

// clusterCostPods are the running pods and the owner lookups that attribute
// them to workloads.
type clusterCostPods struct {
	pods            []corev1.Pod
	replicaSetOwner podres.ReplicaSetOwnerLookup
	jobOwner        podres.JobControllerOwnerLookup
	// ownerScope reports whether an owner kind is namespaced, and whether the
	// cluster knows the kind.
	ownerScope             func(schema.GroupVersionKind) (namespaced, known bool)
	ownerResolutionLimited bool
}

// clusterPricing is the resolved provider and its open price lookup.
type clusterPricing struct {
	auth  costdata.AWSAuthentication
	rates computeRates
}

type computeRates interface {
	EC2(context.Context, string, string) (float64, error)
	Fargate(context.Context, string) (costdata.FargateRates, error)
}

func openAWSComputeRates(ctx context.Context, auth costdata.AWSAuthentication) (computeRates, error) {
	return costdata.NewAWSPriceLookup(ctx, auth)
}

// GetClusterCostReport reads only what the report needs: nodes decide whether
// the cluster can be priced, and pods are listed only once a provider is ready.
func (s *NodeCostService) GetClusterCostReport(ctx context.Context, clusterID string) (ClusterCostReport, error) {
	clusterID = canonicalCostClusterID(clusterID)
	report := ClusterCostReport{ClusterID: clusterID}
	if clusterID == "" {
		return report, fmt.Errorf("cluster ID is required")
	}
	scope, err := s.readCostScope(clusterID)
	if err != nil {
		return report, err
	}
	if len(scope) != 0 {
		report.Status = ClusterCostReportStatusScoped
		return report, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	clusterNodes, err := s.readCostNodes(ctx, clusterID)
	if err != nil {
		return report, err
	}
	report.TotalNodes = len(clusterNodes)
	if status, priceable := costNodeCoverage(clusterNodes); !priceable {
		report.Status = status
		return report, nil
	}
	pricing, ready, err := s.openClusterPricing(ctx, &report)
	if err != nil || !ready {
		return report, err
	}
	pods, err := s.readCostPods(ctx, clusterID)
	if err != nil {
		return report, err
	}
	return s.priceClusterCostReport(ctx, report, clusterNodes, pods, pricing)
}

// costNodeCoverage reports why no node in the cluster can be priced.
func costNodeCoverage(clusterNodes []corev1.Node) (ClusterCostReportStatus, bool) {
	if len(clusterNodes) == 0 {
		return ClusterCostReportStatusEmpty, false
	}
	if !slices.ContainsFunc(clusterNodes, func(node corev1.Node) bool { return isFargateNode(&node) || nodes.SupportsEC2ListPrice(&node) }) {
		return ClusterCostReportStatusUnsupported, false
	}
	return "", true
}

// openClusterPricing resolves the cluster's provider and opens its price
// lookup. When pricing cannot run it records why on the report.
func (s *NodeCostService) openClusterPricing(ctx context.Context, report *ClusterCostReport) (clusterPricing, bool, error) {
	auth, err := s.resolveProfile(report.ClusterID)
	if err != nil {
		if !errors.Is(err, costdata.ErrCredentials) {
			return clusterPricing{}, false, err
		}
		report.Status = ClusterCostReportStatusUnavailable
		report.PricingIssue = s.pricingFailure(report.ClusterID, auth, err)
		return clusterPricing{}, false, nil
	}
	if !auth.Configured() {
		report.Status = ClusterCostReportStatusUnconfigured
		return clusterPricing{}, false, nil
	}
	rates, err := s.openComputeRates(ctx, auth)
	if err != nil {
		report.Status = ClusterCostReportStatusUnavailable
		report.PricingIssue = s.pricingFailure(report.ClusterID, auth, err)
		return clusterPricing{}, false, nil
	}
	return clusterPricing{auth: auth, rates: rates}, true, nil
}

func (s *NodeCostService) priceClusterCostReport(ctx context.Context, report ClusterCostReport, clusterNodes []corev1.Node, pods clusterCostPods, pricing clusterPricing) (ClusterCostReport, error) {
	report.OwnerResolutionLimited = pods.ownerResolutionLimited
	scheduled, billed := costPods(report.ClusterID, pods)
	priced, lookupErr := priceComputeNodes(ctx, report.ClusterID, clusterNodes, billed, pricing.rates)
	report.PricedNodes = len(priced)
	if lookupErr != nil {
		report.PricingIssue = s.pricingFailure(report.ClusterID, pricing.auth, lookupErr)
	}
	if len(priced) == 0 {
		report.Status = ClusterCostReportStatusUnavailable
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
	report.Status = ClusterCostReportStatusReady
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

func costPods(clusterID string, inputs clusterCostPods) ([]costdata.ScheduledPod, map[string]costdata.Resources) {
	pods := inputs.pods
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
			Workload: costWorkloadRef(clusterID, pod, inputs),
			Requests: resources,
		})
		size := fargateBilledSize(pod.Annotations["CapacityProvisioned"], resources)
		previous := billed[pod.Spec.NodeName]
		billed[pod.Spec.NodeName] = costdata.Resources{CPUMillicores: previous.CPUMillicores + size.CPUMillicores, MemoryBytes: previous.MemoryBytes + size.MemoryBytes}
	}
	return scheduled, billed
}

// costWorkloadRef is the workload a pod's cost counts toward: its controller,
// in the pod's namespace only when the owner's kind is namespaced, so a Node
// that controls mirror pods stays cluster-scoped. nil leaves the pod as its
// own workload: it has no controller, or the cluster doesn't know the owner's
// kind, so no reference to it would open.
func costWorkloadRef(clusterID string, pod *corev1.Pod, inputs clusterCostPods) *resourcemodel.ResourceRef {
	gvk, name, ok := podres.CostWorkloadOwner(pod, inputs.replicaSetOwner, inputs.jobOwner)
	if !ok || inputs.ownerScope == nil {
		return nil
	}
	namespaced, known := inputs.ownerScope(gvk)
	if !known {
		return nil
	}
	ref := resourcemodel.ResourceRef{ClusterID: clusterID, Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind, Name: name}
	if namespaced {
		ref.Namespace = pod.Namespace
	}
	if resourcemodel.ValidateResourceRef(ref) != nil {
		return nil
	}
	return &ref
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
	err  error
}

func isFargateNode(node *corev1.Node) bool {
	return node.Labels["eks.amazonaws.com/compute-type"] == "fargate"
}

// priceComputeNodes prices each node once per region and instance type. It
// returns the first lookup failure alongside the nodes it could price.
func priceComputeNodes(ctx context.Context, clusterID string, source []corev1.Node, billed map[string]costdata.Resources, provider computeRates) ([]costdata.PricedNode, error) {
	ec2 := make(map[computePriceKey]cachedComputeRate[float64])
	fargate := make(map[string]cachedComputeRate[costdata.FargateRates])
	priced := make([]costdata.PricedNode, 0, len(source))
	var firstErr error
	for i := range source {
		node := &source[i]
		region := node.Labels[corev1.LabelTopologyRegion]
		price := costdata.PricedNode{Ref: costNodeRef(clusterID, node.Name), Allocatable: costResources(node.Status.Allocatable)}
		var ok bool
		var err error
		switch {
		case isFargateNode(node) && region != "":
			price.BillFullCostToPods = true
			price.HourlyCostUSD, ok, err = fargateNodeRate(ctx, region, billed, node.Name, fargate, provider)
		case nodes.SupportsEC2ListPrice(node) && region != "":
			price.HourlyCostUSD, ok, err = ec2NodeRate(ctx, computePriceKey{region, node.Labels[corev1.LabelInstanceTypeStable]}, ec2, provider)
		}
		if ok {
			priced = append(priced, price)
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return priced, firstErr
}

func ec2NodeRate(ctx context.Context, key computePriceKey, prices map[computePriceKey]cachedComputeRate[float64], provider computeRates) (float64, bool, error) {
	if key.instance == "" {
		return 0, false, nil
	}
	price, seen := prices[key]
	if !seen {
		rate, err := provider.EC2(ctx, key.region, key.instance)
		price = cachedComputeRate[float64]{rate, err}
		prices[key] = price
	}
	return price.rate, price.err == nil, price.err
}

// fargateNodeRate prices a Fargate node from the size billed for its pods. A
// node without running pods costs nothing.
func fargateNodeRate(ctx context.Context, region string, billed map[string]costdata.Resources, nodeName string, prices map[string]cachedComputeRate[costdata.FargateRates], provider computeRates) (float64, bool, error) {
	size, hasPods := billed[nodeName]
	if !hasPods {
		return 0, true, nil
	}
	if size.CPUMillicores <= 0 || size.MemoryBytes <= 0 {
		return 0, false, nil
	}
	price, seen := prices[region]
	if !seen {
		rate, err := provider.Fargate(ctx, region)
		price = cachedComputeRate[costdata.FargateRates]{rate, err}
		prices[region] = price
	}
	hourlyUSD := price.rate.CPU*float64(size.CPUMillicores)/1000 + price.rate.Memory*float64(size.MemoryBytes)/bytesPerGiB
	return hourlyUSD, price.err == nil, price.err
}

func projectCostBreakdown(data costdata.Breakdown) ClusterCostBreakdown {
	breakdown := ClusterCostBreakdown{IdleHourlyUSD: data.IdleHourlyCostUSD}
	// A cluster-scoped owner (a Node controlling mirror pods) can have pods in
	// several namespaces; its row sums them.
	workloads := make(map[resourcemodel.ResourceRef]float64)
	for ns, totals := range data.Namespaces {
		breakdown.Namespaces = append(breakdown.Namespaces, ClusterCostRow{
			Ref: resourcemodel.ResourceRef{ClusterID: data.ClusterID, Version: "v1", Kind: "Namespace", Name: ns}, HourlyUSD: totals.HourlyCostUSD,
		})
		for ref, workload := range totals.Workloads {
			workloads[ref] += workload.HourlyCostUSD
			for ref, price := range workload.Pods {
				breakdown.Pods = append(breakdown.Pods, ClusterCostRow{Ref: ref, HourlyUSD: price})
			}
		}
	}
	for ref, hourlyUSD := range workloads {
		breakdown.Workloads = append(breakdown.Workloads, ClusterCostRow{Ref: ref, HourlyUSD: hourlyUSD})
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
