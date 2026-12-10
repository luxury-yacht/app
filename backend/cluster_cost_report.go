package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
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
	Ref resourcemodel.ResourceRef `json:"ref"`
	// Namespace is the namespace whose pods the row prices; empty for nodes.
	// A cluster-scoped owner, such as a Node controlling mirror pods, has a
	// row in each namespace its pods run in.
	Namespace string  `json:"namespace"`
	HourlyUSD float64 `json:"hourlyUSD"`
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
	// ClusterCostReportStatusPending: the cloud's price list is still loading
	// past the report's deadline; read the report again.
	ClusterCostReportStatusPending ClusterCostReportStatus = "pending"
)

type ClusterCostReport struct {
	Status                 ClusterCostReportStatus `json:"status"`
	ClusterID              string                  `json:"clusterId"`
	TotalHourlyUSD         float64                 `json:"totalHourlyUSD"`
	PricedNodes            int                     `json:"pricedNodes"`
	TotalNodes             int                     `json:"totalNodes"`
	OwnerResolutionLimited bool                    `json:"ownerResolutionLimited"`
	// PricingIssue explains the first pricing failure, for an unavailable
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
	provider costPricingProvider
	rates    computeRates
}

// computeRates prices one cloud's Linux VMs, on demand or Spot.
type computeRates interface {
	VM(ctx context.Context, vm costdata.VM) (float64, error)
}

// priceListLoader is a lookup that must read its cloud's whole price list
// before it can price any VM; only the GCP lookup is one.
type priceListLoader interface {
	LoadPrices(ctx context.Context) error
}

// fargateRates prices EKS Fargate capacity; only the AWS lookup has it.
type fargateRates interface {
	Fargate(ctx context.Context, region string) (costdata.FargateRates, error)
}

// azurePriceClient reads Azure's public price list; the report and node
// estimate deadlines bound each lookup sooner.
var azurePriceClient = &http.Client{Timeout: 30 * time.Second}

// gcpPriceClient reads the Cloud Billing Catalog. A catalog read outlives the
// report and estimate deadlines, so the client bounds each page instead.
var gcpPriceClient = &http.Client{Timeout: time.Minute}

// gcpComputeCatalogs keeps each GCP API key's Compute Engine rates for the
// session. The catalog has no filter, so each read is the whole price list;
// Google changes Spot prices at most once a day.
var gcpComputeCatalogs = costdata.NewGCPCatalogCache(6 * time.Hour)

// openComputeRates opens the price lookup of the provider's cloud.
func openComputeRates(ctx context.Context, provider costPricingProvider) (computeRates, error) {
	switch provider.Cloud {
	case CostCloudAWS:
		return costdata.NewAWSPriceLookup(ctx, provider.AWS)
	case CostCloudAzure:
		return costdata.NewAzurePriceLookup(azurePriceClient, costdata.AzureRetailPricesURL), nil
	case CostCloudGCP:
		return costdata.NewGCPPriceLookup(gcpPriceClient, costdata.GCPComputeSKUsURL, provider.GCP, gcpComputeCatalogs), nil
	default:
		return nil, fmt.Errorf("cloud %q has no price lookup", provider.Cloud)
	}
}

// listPriceCostClouds maps each node list-price cloud to its provider cloud.
var listPriceCostClouds = map[string]CostCloud{
	nodes.ListPriceCloudAWS:   CostCloudAWS,
	nodes.ListPriceCloudAzure: CostCloudAzure,
	nodes.ListPriceCloudGCP:   CostCloudGCP,
}

// costNodeCloud is the cloud whose prices cover a node, or "" when none do.
func costNodeCloud(node *corev1.Node) CostCloud {
	if isFargateNode(node) {
		return CostCloudAWS
	}
	return listPriceCostClouds[nodes.ListPriceCloud(node)]
}

// GetClusterCostReport reads only what the report needs: nodes decide whether
// the cluster can be priced, and pods are listed only once a provider is ready
// and any whole price list it reads has loaded.
func (s *NodeCostService) GetClusterCostReport(ctx context.Context, clusterID string) (ClusterCostReport, error) {
	clusterID = canonicalCostClusterID(clusterID)
	report := ClusterCostReport{ClusterID: clusterID}
	if clusterID == "" {
		return report, fmt.Errorf("cluster ID is required")
	}
	if scoped, err := s.costScoped(clusterID); err != nil || scoped {
		return scopedCostReport(report, scoped), err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	clusterNodes, err := s.readCostNodes(ctx, clusterID)
	if err != nil {
		return report, err
	}
	report.TotalNodes = len(clusterNodes)
	cloud, status := costNodeCoverage(clusterNodes)
	if cloud == "" {
		report.Status = status
		return report, nil
	}
	pricing, ready, err := s.openClusterPricing(ctx, &report, cloud)
	if err != nil || !ready {
		return report, err
	}
	// A namespace scope saved while the price list loaded must not see a
	// cluster-wide pod list.
	if scoped, err := s.costScoped(clusterID); err != nil || scoped {
		return scopedCostReport(ClusterCostReport{ClusterID: clusterID}, scoped), err
	}
	pods, err := s.readCostPods(ctx, clusterID)
	if err != nil {
		return report, err
	}
	return s.priceClusterCostReport(ctx, report, clusterNodes, pods, pricing)
}

// costScoped reports whether the user limited the cluster to a namespace
// scope, which keeps the report from reading across every namespace.
func (s *NodeCostService) costScoped(clusterID string) (bool, error) {
	scope, err := s.readCostScope(clusterID)
	return len(scope) != 0, err
}

func scopedCostReport(report ClusterCostReport, scoped bool) ClusterCostReport {
	if scoped {
		report.Status = ClusterCostReportStatusScoped
	}
	return report
}

// costNodeCoverage picks the cloud that prices the cluster: the first cloud,
// in Settings order, with a node it can price. Nodes of any other cloud stay
// unpriced. With no such node it reports why.
func costNodeCoverage(clusterNodes []corev1.Node) (CostCloud, ClusterCostReportStatus) {
	if len(clusterNodes) == 0 {
		return "", ClusterCostReportStatusEmpty
	}
	for _, cloud := range costProviderClouds {
		if slices.ContainsFunc(clusterNodes, func(node corev1.Node) bool { return costNodeCloud(&node) == cloud.Cloud }) {
			return cloud.Cloud, ""
		}
	}
	return "", ClusterCostReportStatusUnsupported
}

// openClusterPricing resolves the cluster's provider for the cloud and opens
// its price lookup. When pricing cannot run it records why on the report.
func (s *NodeCostService) openClusterPricing(ctx context.Context, report *ClusterCostReport, cloud CostCloud) (clusterPricing, bool, error) {
	provider, err := s.resolveProvider(report.ClusterID, cloud)
	if err != nil {
		if !errors.Is(err, costdata.ErrCredentials) {
			return clusterPricing{}, false, err
		}
		report.Status = ClusterCostReportStatusUnavailable
		report.PricingIssue = s.pricingFailure(report.ClusterID, provider, err)
		return clusterPricing{}, false, nil
	}
	if !provider.configured() {
		report.Status = ClusterCostReportStatusUnconfigured
		return clusterPricing{}, false, nil
	}
	rates, err := s.openComputeRates(ctx, provider)
	if err == nil {
		err = loadPriceList(ctx, rates)
	}
	switch {
	case errors.Is(err, costdata.ErrPricesLoading):
		// The price list read runs on; the view reads the report again.
		report.Status = ClusterCostReportStatusPending
		return clusterPricing{}, false, nil
	case err != nil:
		report.Status = ClusterCostReportStatusUnavailable
		report.PricingIssue = s.pricingFailure(report.ClusterID, provider, err)
		return clusterPricing{}, false, nil
	}
	return clusterPricing{provider: provider, rates: rates}, true, nil
}

// priceListWait is the part of the report's deadline it waits on a whole
// price list, so a list that loads late still leaves the pod reads most of it.
const priceListWait = 10 * time.Second

// loadPriceList reads a whole price list before the report lists pods, so a
// list still loading or refused costs no Kubernetes reads. A list still
// loading when the wait ends makes the report pending. Lookups that price each
// VM on its own have nothing to load.
func loadPriceList(ctx context.Context, rates computeRates) error {
	loader, ok := rates.(priceListLoader)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, priceListWait)
	defer cancel()
	return loader.LoadPrices(ctx)
}

func (s *NodeCostService) priceClusterCostReport(ctx context.Context, report ClusterCostReport, clusterNodes []corev1.Node, pods clusterCostPods, pricing clusterPricing) (ClusterCostReport, error) {
	report.OwnerResolutionLimited = pods.ownerResolutionLimited
	scheduled, billed := costPods(report.ClusterID, pods)
	priced, lookupErr := priceComputeNodes(ctx, report.ClusterID, pricing.provider.Cloud, clusterNodes, billed, pricing.rates)
	if errors.Is(lookupErr, costdata.ErrPricesLoading) {
		// The price list read runs on; the view reads the report again.
		report.Status = ClusterCostReportStatusPending
		return report, nil
	}
	report.PricedNodes = len(priced)
	if lookupErr != nil {
		report.PricingIssue = s.pricingFailure(report.ClusterID, pricing.provider, lookupErr)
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

type cachedComputeRate[T any] struct {
	rate T
	err  error
}

func isFargateNode(node *corev1.Node) bool {
	return node.Labels["eks.amazonaws.com/compute-type"] == "fargate"
}

// priceComputeNodes prices the cloud's nodes once per price key (see
// nodeVM). It returns the nodes it could price and, when a lookup found the
// price list still loading, that; otherwise the first lookup failure.
func priceComputeNodes(ctx context.Context, clusterID string, cloud CostCloud, source []corev1.Node, billed map[string]costdata.Resources, provider computeRates) ([]costdata.PricedNode, error) {
	vms := make(map[costdata.VM]cachedComputeRate[float64])
	fargate := make(map[string]cachedComputeRate[costdata.FargateRates])
	fargateProvider, _ := provider.(fargateRates)
	priced := make([]costdata.PricedNode, 0, len(source))
	var firstErr, loading error
	for i := range source {
		node := &source[i]
		region := node.Labels[corev1.LabelTopologyRegion]
		price := costdata.PricedNode{Ref: costNodeRef(clusterID, node.Name), Allocatable: costResources(node.Status.Allocatable)}
		var ok bool
		var err error
		switch {
		case region == "" || costNodeCloud(node) != cloud:
		case isFargateNode(node) && fargateProvider != nil:
			price.BillFullCostToPods = true
			price.HourlyCostUSD, ok, err = fargateNodeRate(ctx, region, billed, node.Name, fargate, fargateProvider)
		case nodes.ListPriceCloud(node) != "":
			price.HourlyCostUSD, ok, err = vmNodeRate(ctx, nodeVM(node), vms, provider)
		}
		if ok {
			priced = append(priced, price)
		}
		switch {
		case errors.Is(err, costdata.ErrPricesLoading):
			loading = err
		case firstErr == nil:
			firstErr = err
		}
	}
	if loading != nil {
		return priced, loading
	}
	return priced, firstErr
}

// nodeVM describes the VM a list-priced node runs on, which is also its price
// key. Only AWS Spot prices vary by availability zone, so every other VM
// leaves the zone out and identical nodes in different zones share one lookup.
func nodeVM(node *corev1.Node) costdata.VM {
	vm := costdata.VM{
		Region:       node.Labels[corev1.LabelTopologyRegion],
		InstanceType: node.Labels[corev1.LabelInstanceTypeStable],
		Spot:         nodes.NodeListPriceCapacity(node) == nodes.ListPriceSpot,
	}
	if vm.Spot && nodes.ListPriceCloud(node) == nodes.ListPriceCloudAWS {
		vm.Zone = node.Labels[corev1.LabelTopologyZone]
	}
	return vm
}

func vmNodeRate(ctx context.Context, vm costdata.VM, prices map[costdata.VM]cachedComputeRate[float64], provider computeRates) (float64, bool, error) {
	if vm.InstanceType == "" {
		return 0, false, nil
	}
	price, seen := prices[vm]
	if !seen {
		rate, err := provider.VM(ctx, vm)
		price = cachedComputeRate[float64]{rate, err}
		prices[vm] = price
	}
	return price.rate, price.err == nil, price.err
}

// fargateNodeRate prices a Fargate node from the size billed for its pods. A
// node without running pods costs nothing.
func fargateNodeRate(ctx context.Context, region string, billed map[string]costdata.Resources, nodeName string, prices map[string]cachedComputeRate[costdata.FargateRates], provider fargateRates) (float64, bool, error) {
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
	for ns, totals := range data.Namespaces {
		breakdown.Namespaces = append(breakdown.Namespaces, ClusterCostRow{
			Ref: resourcemodel.ResourceRef{ClusterID: data.ClusterID, Version: "v1", Kind: "Namespace", Name: ns}, Namespace: ns, HourlyUSD: totals.HourlyCostUSD,
		})
		for ref, workload := range totals.Workloads {
			breakdown.Workloads = append(breakdown.Workloads, ClusterCostRow{Ref: ref, Namespace: ns, HourlyUSD: workload.HourlyCostUSD})
			for ref, price := range workload.Pods {
				breakdown.Pods = append(breakdown.Pods, ClusterCostRow{Ref: ref, Namespace: ns, HourlyUSD: price})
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
		return cmp.Or(cmp.Compare(b.HourlyUSD, a.HourlyUSD), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Ref.Name, b.Ref.Name), cmp.Compare(a.Ref.Group, b.Ref.Group), cmp.Compare(a.Ref.Version, b.Ref.Version), cmp.Compare(a.Ref.Kind, b.Ref.Kind))
	})
}
