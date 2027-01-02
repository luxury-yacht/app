package backend

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

type fixtureComputeRates struct{}

func (fixtureComputeRates) VM(context.Context, costdata.VM) (float64, error) { return 1, nil }
func (fixtureComputeRates) Fargate(context.Context, string) (costdata.FargateRates, error) {
	return costdata.FargateRates{CPU: 1, Memory: 2}, nil
}

type failingComputeRates struct{ err error }

func (rates failingComputeRates) VM(context.Context, costdata.VM) (float64, error) {
	return 0, rates.err
}
func (rates failingComputeRates) Fargate(context.Context, string) (costdata.FargateRates, error) {
	return costdata.FargateRates{}, rates.err
}

// vmRateFunc prices VMs with a function.
type vmRateFunc func(vm costdata.VM) (float64, error)

func (price vmRateFunc) VM(_ context.Context, vm costdata.VM) (float64, error) {
	return price(vm)
}

// pricedBy opens each provider's price lookup as one function of the
// provider and the VM.
func pricedBy(price func(provider costPricingProvider, vm costdata.VM) (float64, error)) func(context.Context, costPricingProvider) (computeRates, error) {
	return func(_ context.Context, provider costPricingProvider) (computeRates, error) {
		return vmRateFunc(func(vm costdata.VM) (float64, error) {
			return price(provider, vm)
		}), nil
	}
}

// aksCostNode is an AKS VM in eastus; spot makes it Spot capacity.
func aksCostNode(name string, spot bool) *corev1.Node {
	labels := map[string]string{corev1.LabelTopologyRegion: "eastus", corev1.LabelInstanceTypeStable: "Standard_D4s_v3"}
	if spot {
		labels["kubernetes.azure.com/scalesetpriority"] = "spot"
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       corev1.NodeSpec{ProviderID: "azure:///subscriptions/sub/resourceGroups/mc_rg/providers/Microsoft.Compute/virtualMachineScaleSets/aks-pool-1/virtualMachines/" + name},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}, Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	}
}

// gkeCostNode is a GKE Standard VM in us-central1; spot makes it Spot
// capacity.
func gkeCostNode(name string, spot bool) *corev1.Node {
	labels := map[string]string{corev1.LabelTopologyRegion: "us-central1", corev1.LabelTopologyZone: "us-central1-a", corev1.LabelInstanceTypeStable: "e2-standard-4"}
	if spot {
		labels["cloud.google.com/gke-spot"] = "true"
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       corev1.NodeSpec{ProviderID: "gce://project/us-central1-a/" + name},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}, Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("16Gi")}},
	}
}

// gcpAPIKeyProvider saves a GCP provider whose API key lives in a mock
// credential store.
func gcpAPIKeyProvider(t *testing.T, p *PreferencesService, name, apiKey string, clusterIDs ...string) {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	require.NoError(t, p.SaveCostProvider(SaveCostProviderRequest{
		Name: name, Cloud: CostCloudGCP, Method: CostProviderMethodGCPAPIKey, APIKey: &apiKey, ClusterIDs: clusterIDs,
	}))
}

func ec2CostNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{corev1.LabelTopologyRegion: "us-east-1", corev1.LabelInstanceTypeStable: "c6a.large"}},
		Spec:       corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-123"},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}, Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	}
}

func runningCostPod(name, node string, owner *metav1.OwnerReference, cpu, memory string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps"},
		Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if owner != nil {
		pod.OwnerReferences = []metav1.OwnerReference{*owner}
	}
	return pod
}

func controllerRef(apiVersion, kind, name string) *metav1.OwnerReference {
	controller := true
	return &metav1.OwnerReference{APIVersion: apiVersion, Kind: kind, Name: name, Controller: &controller}
}

func costReportService(t *testing.T, objects ...runtime.Object) (*NodeCostService, *cgofake.Clientset) {
	t.Helper()
	clusterClient := cgofake.NewClientset(objects...)
	allowSelfSubjectAccessReviews(clusterClient)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:aws", &clusterClients{client: clusterClient})
	service := newNodeCostService(nodeCostSources{
		resolveProvider: func(id string, cloud CostCloud) (costPricingProvider, error) {
			require.Equal(t, "config:aws", id)
			require.Equal(t, CostCloudAWS, cloud)
			return costPricingProvider{Name: "pricing", Cloud: CostCloudAWS, AWS: costdata.AWSAuthentication{Profile: "pricing"}}, nil
		},
		readCostScope: func(string) ([]string, error) { return nil, nil },
		readCostNodes: fixture.gateway.readClusterCostNodes,
		readCostPods:  fixture.gateway.readClusterCostPods,
	}, nil)
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return fixtureComputeRates{}, nil
	}
	return service, clusterClient
}

func listedPods(client *cgofake.Clientset) bool {
	for _, action := range client.Actions() {
		if action.Matches("list", "pods") {
			return true
		}
	}
	return false
}

func TestClusterCostReportAllocatesLiveNodeRatesInBothModes(t *testing.T) {
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "web-5", Namespace: "apps", OwnerReferences: []metav1.OwnerReference{*controllerRef("apps/v1", "Deployment", "web")}}}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "nightly-29001", Namespace: "apps", OwnerReferences: []metav1.OwnerReference{*controllerRef("batch/v1", "CronJob", "nightly")}}}
	web := runningCostPod("web-1", "worker", controllerRef("apps/v1", "ReplicaSet", rs.Name), "1", "2Gi")
	nightly := runningCostPod("nightly-29001-x", "worker", controllerRef("batch/v1", "Job", job.Name), "500m", "1Gi")
	rs.UID, job.UID = "rs-uid", "job-uid"
	web.OwnerReferences[0].UID, nightly.OwnerReferences[0].UID = rs.UID, job.UID
	service, _ := costReportService(t, ec2CostNode("worker"), rs, job, web, nightly)

	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.Equal(t, 1, report.PricedNodes)
	require.Equal(t, 1.0, report.TotalHourlyUSD)
	require.False(t, report.OwnerResolutionLimited)
	require.Equal(t, "config:aws", report.RequestBased.Pods[0].Ref.ClusterID)
	workloads := map[string]float64{}
	for _, row := range report.CapacityBased.Workloads {
		workloads[row.Ref.Kind+"/"+row.Ref.Name] = row.HourlyUSD
	}
	// Capacity-based charges each pod its share of the node's 2 CPU / 4Gi.
	require.Equal(t, map[string]float64{"Deployment/web": 0.5, "CronJob/nightly": 0.25}, workloads)
	require.Equal(t, 0.25, report.CapacityBased.IdleHourlyUSD)
}

func TestClusterCostReportDoesNotCreditReplacementControllersForOldPods(t *testing.T) {
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-rs", UID: "new-rs", OwnerReferences: []metav1.OwnerReference{*controllerRef("apps/v1", "Deployment", "new-web")}}}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "backup", UID: "new-job", OwnerReferences: []metav1.OwnerReference{*controllerRef("batch/v1", "CronJob", "new-backup")}}}
	web := runningCostPod("web-1", "worker", controllerRef("apps/v1", "ReplicaSet", rs.Name), "1", "2Gi")
	backup := runningCostPod("backup-1", "worker", controllerRef("batch/v1", "Job", job.Name), "500m", "1Gi")
	web.OwnerReferences[0].UID, backup.OwnerReferences[0].UID = "old-rs", "old-job"
	service, _ := costReportService(t, ec2CostNode("worker"), rs, job, web, backup)
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	workloads := map[string]float64{}
	for _, row := range report.CapacityBased.Workloads {
		workloads[row.Ref.Kind+"/"+row.Ref.Name] = row.HourlyUSD
	}
	require.Equal(t, map[string]float64{"ReplicaSet/web-rs": 0.5, "Job/backup": 0.25}, workloads)
}

func TestClusterCostReportReadsPodsOnlyForAPricedAWSCluster(t *testing.T) {
	kind := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "kind-worker"},
		Spec:       corev1.NodeSpec{ProviderID: "kind://docker/kind/kind-worker"},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}},
	}
	service, client := costReportService(t, kind, runningCostPod("web-1", kind.Name, nil, "1", "1Gi"))
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusUnsupported, report.Status)
	require.Equal(t, 1, report.TotalNodes)
	require.False(t, listedPods(client), "an unsupported cluster must not list its pods")

	service, client = costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	service.resolveProvider = func(string, CostCloud) (costPricingProvider, error) { return costPricingProvider{}, nil }
	report, err = service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusUnconfigured, report.Status)
	require.False(t, listedPods(client), "a cluster without an AWS provider must not list its pods")

	service, client = costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	report, err = service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.True(t, listedPods(client))
}

func TestClusterCostReportExplainsAndLogsPricingFailuresOnce(t *testing.T) {
	logger := NewLogger(100)
	service, _ := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	service.logger = logger
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return failingComputeRates{err: fmt.Errorf("%w: pricing:GetProducts is not allowed", costdata.ErrAccessDenied)}, nil
	}
	for range 2 {
		report, err := service.GetClusterCostReport(t.Context(), "config:aws")
		require.NoError(t, err)
		require.Equal(t, ClusterCostReportStatusUnavailable, report.Status)
		require.Equal(t, CostPricingIssueAccessDenied, report.PricingIssue)
	}
	var logged []LogEntry
	for _, entry := range logger.GetEntries() {
		if entry.Source == logsources.CostData {
			logged = append(logged, entry)
		}
	}
	require.Len(t, logged, 1)
	require.Equal(t, "config:aws", logged[0].ClusterID)
	require.Contains(t, logged[0].Message, "pricing:GetProducts is not allowed")

	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return nil, fmt.Errorf("%w: the SSO session has expired", costdata.ErrCredentials)
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusUnavailable, report.Status)
	require.Equal(t, CostPricingIssueCredentials, report.PricingIssue)
}

// A price list still loading past the report's deadline is not a pricing
// failure: the report is pending, so the view reads it again, and nothing is
// logged.
func TestClusterCostReportIsPendingWhileThePriceListLoads(t *testing.T) {
	logger := NewLogger(100)
	service, _ := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	service.logger = logger
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return failingComputeRates{err: fmt.Errorf("%w: %w", costdata.ErrPricesLoading, context.DeadlineExceeded)}, nil
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusPending, report.Status)
	require.Empty(t, report.PricingIssue)
	for _, entry := range logger.GetEntries() {
		require.NotEqual(t, logsources.CostData, entry.Source, "a loading price list is not a failure to log")
	}
}

// wholePriceList is a lookup that reads its cloud's whole price list before it
// can price any VM, as the GCP catalog does.
type wholePriceList struct {
	loadErr error
	// onLoad runs while the list loads, with the wait's context.
	onLoad func(ctx context.Context)
}

func (wholePriceList) VM(context.Context, costdata.VM) (float64, error) { return 1, nil }
func (list wholePriceList) LoadPrices(ctx context.Context) error {
	if list.onLoad != nil {
		list.onLoad(ctx)
	}
	return list.loadErr
}

// A cloud whose whole price list must load first answers before the report
// lists the cluster's pods: a list still loading or refused for the key costs
// no pod reads, so each pending retry stays cheap.
func TestClusterCostReportReadsAWholePriceListBeforeListingPods(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status ClusterCostReportStatus
		issue  CostPricingIssue
	}{
		{name: "loading", err: fmt.Errorf("%w: %w", costdata.ErrPricesLoading, context.DeadlineExceeded), status: ClusterCostReportStatusPending},
		{name: "refused", err: fmt.Errorf("%w: API key not valid", costdata.ErrCredentials), status: ClusterCostReportStatusUnavailable, issue: CostPricingIssueCredentials},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, client := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
			service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
				return wholePriceList{loadErr: tc.err}, nil
			}
			report, err := service.GetClusterCostReport(t.Context(), "config:aws")
			require.NoError(t, err)
			require.Equal(t, tc.status, report.Status)
			require.Equal(t, tc.issue, report.PricingIssue)
			require.False(t, listedPods(client), "a price list that cannot answer yet must not list pods")
		})
	}

	service, client := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return wholePriceList{}, nil
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.True(t, listedPods(client))
}

// The report waits on a whole price list for only part of its deadline: a
// list that loads at the very end of that wait still leaves the pod reads most
// of the report's time, and one still loading makes the report pending.
func TestClusterCostReportLeavesPodReadsTimeAfterAPriceListLoads(t *testing.T) {
	service, _ := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	var loadEnds, podReadEnds time.Time
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return wholePriceList{onLoad: func(ctx context.Context) { loadEnds, _ = ctx.Deadline() }}, nil
	}
	readPods := service.readCostPods
	service.readCostPods = func(ctx context.Context, clusterID string) (clusterCostPods, error) {
		podReadEnds, _ = ctx.Deadline()
		return readPods(ctx, clusterID)
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.GreaterOrEqual(t, podReadEnds.Sub(loadEnds), 15*time.Second)
}

// A namespace scope saved while the report waited on its price list keeps the
// report from listing pods across every namespace.
func TestClusterCostReportRechecksTheNamespaceScopeBeforeListingPods(t *testing.T) {
	service, client := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	var scope []string
	service.readCostScope = func(string) ([]string, error) { return scope, nil }
	service.openComputeRates = func(context.Context, costPricingProvider) (computeRates, error) {
		return wholePriceList{onLoad: func(context.Context) { scope = []string{"apps"} }}, nil
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusScoped, report.Status)
	require.False(t, listedPods(client), "a scoped cluster must not list pods across every namespace")
}

// Only AWS Spot prices vary by availability zone, so identical nodes spread
// across zones share one regional lookup; a report has one deadline for all of
// them.
func TestClusterCostReportLooksUpARegionalRateOncePerInstanceType(t *testing.T) {
	zoned := func(name, zone string, spot bool) *corev1.Node {
		node := ec2CostNode(name)
		node.Labels[corev1.LabelTopologyZone] = zone
		if spot {
			node.Labels["karpenter.sh/capacity-type"] = "spot"
		}
		return node
	}
	service, _ := costReportService(t,
		zoned("a", "us-east-1a", false), zoned("b", "us-east-1b", false), zoned("c", "us-east-1c", false),
		zoned("spot-a", "us-east-1a", true), zoned("spot-a2", "us-east-1a", true), zoned("spot-b", "us-east-1b", true),
	)
	var priced []costdata.VM
	service.openComputeRates = pricedBy(func(_ costPricingProvider, vm costdata.VM) (float64, error) {
		priced = append(priced, vm)
		return 1, nil
	})
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, 6, report.PricedNodes)
	require.ElementsMatch(t, []costdata.VM{
		{Region: "us-east-1", InstanceType: "c6a.large"},
		{Region: "us-east-1", Zone: "us-east-1a", InstanceType: "c6a.large", Spot: true},
		{Region: "us-east-1", Zone: "us-east-1b", InstanceType: "c6a.large", Spot: true},
	}, priced)
}

// An AKS cluster is priced only by an Azure provider, which reads public
// prices with no credentials; Spot capacity is charged the Spot rate.
func TestClusterCostReportPricesAzureVMsThroughAnAzureProvider(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newClusterRuntimeTestFixture(t).Preferences
	clusterClient := cgofake.NewClientset(aksCostNode("aks-1", false), aksCostNode("aks-spot", true), runningCostPod("web-1", "aks-1", nil, "1", "2Gi"))
	allowSelfSubjectAccessReviews(clusterClient)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:aks", &clusterClients{client: clusterClient})
	service := newNodeCostService(nodeCostSources{
		resolveProvider: preferences.resolveCostProvider,
		readCostScope:   preferences.clusterAllowedNamespaces,
		readCostNodes:   fixture.gateway.readClusterCostNodes,
		readCostPods:    fixture.gateway.readClusterCostPods,
	}, nil)
	var priced []string
	service.openComputeRates = pricedBy(func(provider costPricingProvider, vm costdata.VM) (float64, error) {
		priced = append(priced, fmt.Sprintf("%s/%s %s %s spot=%t", provider.Cloud, provider.Name, vm.Region, vm.InstanceType, vm.Spot))
		if vm.Spot {
			return 0.038554, nil
		}
		return 0.192, nil
	})

	// An AWS provider never prices an AKS cluster, even one assigned to it.
	awsProfileProvider(t, preferences, "billing", "billing-sso", "config:aks")
	report, err := service.GetClusterCostReport(t.Context(), "config:aks")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusUnconfigured, report.Status)
	require.False(t, listedPods(clusterClient), "an unconfigured cluster must not list its pods")

	require.NoError(t, preferences.SaveCostProvider(SaveCostProviderRequest{
		Name: "public", Cloud: CostCloudAzure, Method: CostProviderMethodAzurePublic, ClusterIDs: []string{"config:aks"},
	}))
	report, err = service.GetClusterCostReport(t.Context(), "config:aks")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.Equal(t, 2, report.TotalNodes)
	require.Equal(t, 2, report.PricedNodes)
	require.InDelta(t, 0.192+0.038554, report.TotalHourlyUSD, 1e-9)
	require.ElementsMatch(t, []string{
		"azure/public eastus Standard_D4s_v3 spot=false",
		"azure/public eastus Standard_D4s_v3 spot=true",
	}, priced)
}

// A GKE cluster is priced only by a GCP provider, whose API key reads the
// public Compute Engine prices; Spot capacity is charged the Spot rate.
func TestClusterCostReportPricesGKEVMsThroughAGCPProvider(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newClusterRuntimeTestFixture(t).Preferences
	clusterClient := cgofake.NewClientset(gkeCostNode("gke-pool-1-a", false), gkeCostNode("gke-spot-1-a", true), runningCostPod("web-1", "gke-pool-1-a", nil, "1", "2Gi"))
	allowSelfSubjectAccessReviews(clusterClient)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:gke", &clusterClients{client: clusterClient})
	service := newNodeCostService(nodeCostSources{
		resolveProvider: preferences.resolveCostProvider,
		readCostScope:   preferences.clusterAllowedNamespaces,
		readCostNodes:   fixture.gateway.readClusterCostNodes,
		readCostPods:    fixture.gateway.readClusterCostPods,
	}, nil)
	var priced []string
	service.openComputeRates = pricedBy(func(provider costPricingProvider, vm costdata.VM) (float64, error) {
		priced = append(priced, fmt.Sprintf("%s/%s key=%s %s %s spot=%t", provider.Cloud, provider.Name, provider.GCP.APIKey, vm.Region, vm.InstanceType, vm.Spot))
		if vm.Spot {
			return 0.080424, nil
		}
		return 0.13402284, nil
	})

	// An AWS provider never prices a GKE cluster, even one assigned to it.
	awsProfileProvider(t, preferences, "billing", "billing-sso", "config:gke")
	report, err := service.GetClusterCostReport(t.Context(), "config:gke")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusUnconfigured, report.Status)
	require.False(t, listedPods(clusterClient), "an unconfigured cluster must not list its pods")

	gcpAPIKeyProvider(t, preferences, "pricing", "AIza-test", "config:gke")
	report, err = service.GetClusterCostReport(t.Context(), "config:gke")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.Equal(t, 2, report.TotalNodes)
	require.Equal(t, 2, report.PricedNodes)
	require.InDelta(t, 0.13402284+0.080424, report.TotalHourlyUSD, 1e-9)
	require.ElementsMatch(t, []string{
		"gcp/pricing key=AIza-test us-central1 e2-standard-4 spot=false",
		"gcp/pricing key=AIza-test us-central1 e2-standard-4 spot=true",
	}, priced)
}

// A Spot EC2 node is charged its availability zone's Spot rate, never the
// on-demand rate of its instance type.
func TestClusterCostReportChargesSpotEC2NodesTheirZonesSpotRate(t *testing.T) {
	spot := ec2CostNode("spot")
	spot.Labels["karpenter.sh/capacity-type"] = "spot"
	spot.Labels[corev1.LabelTopologyZone] = "us-east-1b"
	service, _ := costReportService(t, ec2CostNode("worker"), spot)
	var priced []costdata.VM
	service.openComputeRates = pricedBy(func(_ costPricingProvider, vm costdata.VM) (float64, error) {
		priced = append(priced, vm)
		if vm.Spot {
			return 0.25, nil
		}
		return 1, nil
	})
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.Equal(t, 2, report.PricedNodes)
	require.Equal(t, 1.25, report.TotalHourlyUSD)
	require.ElementsMatch(t, []costdata.VM{
		{Region: "us-east-1", InstanceType: "c6a.large"},
		{Region: "us-east-1", Zone: "us-east-1b", InstanceType: "c6a.large", Spot: true},
	}, priced)
}

// Each provider opens its own cloud's price lookup: an Azure provider reads
// public prices with no credentials, and an AWS provider without credentials
// fails as a credential problem before any request.
func TestProvidersOpenTheirOwnCloudsPriceLookup(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	rates, err := openComputeRates(t.Context(), costPricingProvider{Name: "public", Cloud: CostCloudAzure})
	require.NoError(t, err)
	require.NotNil(t, rates)
	_, err = openComputeRates(t.Context(), costPricingProvider{Name: "billing", Cloud: CostCloudAWS, AWS: costdata.AWSAuthentication{Profile: "missing"}})
	require.ErrorIs(t, err, costdata.ErrCredentials)
	_, err = openComputeRates(t.Context(), costPricingProvider{Name: "unknown", Cloud: "moon"})
	require.Error(t, err)
}

func TestFargateCostUsesBilledSizeWithoutAllocatingIdleCapacity(t *testing.T) {
	const cluster = "config:eks"
	node := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "fargate", Labels: map[string]string{
		"eks.amazonaws.com/compute-type": "fargate", corev1.LabelTopologyRegion: "us-east-1",
	}}}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "apps", Annotations: map[string]string{"CapacityProvisioned": "0.25vCPU 0.5GB"}},
		Spec:       corev1.PodSpec{NodeName: node.Name}, Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pods, billed := costPods(cluster, clusterCostPods{pods: []corev1.Pod{pod}})
	priced, err := priceComputeNodes(t.Context(), cluster, CostCloudAWS, []corev1.Node{node}, billed, fixtureComputeRates{})
	require.NoError(t, err)
	require.Len(t, priced, 1)
	report, err := allocateClusterCostReport(ClusterCostReport{ClusterID: cluster}, priced, pods)
	require.NoError(t, err)
	require.Equal(t, 1.25, report.TotalHourlyUSD)
	require.Equal(t, 1.25, report.CapacityBased.Pods[0].HourlyUSD)
	require.Zero(t, report.CapacityBased.IdleHourlyUSD)
}

func TestClusterCostReportDoesNotReadOutsideUserNamespaceScope(t *testing.T) {
	service := newNodeCostService(nodeCostSources{readCostScope: func(id string) ([]string, error) {
		require.Equal(t, "config:scoped", id)
		return []string{"team-a"}, nil
	}}, nil)
	report, err := service.GetClusterCostReport(t.Context(), "config:scoped")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusScoped, report.Status)
}

// A mirror pod's controller is its Node, which is cluster-scoped: each workload
// row is a Node reference navigation can open, and names the namespace whose
// pods it prices, so filtering a namespace keeps that namespace's share.
func TestClusterCostReportScopesWorkloadOwnersFromTheCatalog(t *testing.T) {
	apiServer := runningCostPod("kube-apiserver-worker", "worker", controllerRef("v1", "Node", "worker"), "1", "2Gi")
	apiServer.Namespace = "kube-system"
	agent := runningCostPod("agent-worker", "worker", controllerRef("v1", "Node", "worker"), "500m", "1Gi")
	service, _ := costReportService(t, ec2CostNode("worker"), apiServer, agent)

	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	nodeRef := resourcemodel.ResourceRef{ClusterID: "config:aws", Version: "v1", Kind: "Node", Name: "worker"}
	// Capacity-based charges each pod its share of the node's 2 CPU / 4Gi.
	require.Equal(t, []ClusterCostRow{
		{Ref: nodeRef, Namespace: "kube-system", HourlyUSD: 0.5},
		{Ref: nodeRef, Namespace: "apps", HourlyUSD: 0.25},
	}, report.CapacityBased.Workloads)
	namespaces := map[string]float64{}
	for _, row := range report.CapacityBased.Namespaces {
		namespaces[row.Ref.Name] = row.HourlyUSD
	}
	require.Equal(t, map[string]float64{"kube-system": 0.5, "apps": 0.25}, namespaces)
}

// The Kubernetes client lookup trims a cluster ID, so an ID with surrounding
// whitespace still reaches the cluster: its saved scope and provider must apply
// to it too, or the report would list pods outside the user's scope.
func TestClusterCostReportUsesOneTrimmedClusterIDForEveryLookup(t *testing.T) {
	service, client := costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	service.readCostScope = func(id string) ([]string, error) {
		return map[string][]string{"config:aws": {"team-a"}}[id], nil
	}
	report, err := service.GetClusterCostReport(t.Context(), " config:aws ")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusScoped, report.Status)
	require.Equal(t, "config:aws", report.ClusterID)
	require.False(t, listedPods(client), "a scoped cluster must not list its pods")

	// Unscoped, the cluster's own provider prices it (costReportService checks
	// the provider lookup's ID).
	service, _ = costReportService(t, ec2CostNode("worker"), runningCostPod("web-1", "worker", nil, "1", "1Gi"))
	report, err = service.GetClusterCostReport(t.Context(), "\tconfig:aws\n")
	require.NoError(t, err)
	require.Equal(t, ClusterCostReportStatusReady, report.Status)
	require.Equal(t, "config:aws", report.RequestBased.Pods[0].Ref.ClusterID)
}
