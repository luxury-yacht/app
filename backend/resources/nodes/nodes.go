/*
 * backend/resources/nodes/nodes.go
 *
 * Node resource handlers and maintenance operations.
 * - Supports cordon, uncordon, drain, and delete workflows.
 */

package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	restypes "github.com/luxury-yacht/app/backend/resources/types"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	kubectldrain "k8s.io/kubectl/pkg/drain"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
)

type Service struct {
	deps       common.Dependencies
	drainStore *nodemaintenance.Store
}

const maxNodeDrainGracePeriodSeconds = 900

func NewService(deps common.Dependencies, stores ...*nodemaintenance.Store) *Service {
	service := &Service{deps: deps}
	if len(stores) > 0 {
		service.drainStore = stores[0]
	}
	return service
}

// Node returns detailed information about a single node.
func (s *Service) Node(ctx context.Context, name string) (*NodeDetails, error) {
	if err := s.ensureClient("Nodes"); err != nil {
		return nil, err
	}

	client := s.deps.KubernetesClient
	node, err := client.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		err = s.logError(err, fmt.Sprintf("Failed to get node %s", name), "get")
		return nil, fmt.Errorf("failed to get node: %w", err)
	}

	pods := s.listPodsForNode(ctx, name)
	nodeMetrics := s.getNodeMetrics(ctx, name)

	return s.buildNodeDetails(node, pods, nodeMetrics), nil
}

// Cordon marks a node as unschedulable. A non-empty uid limits it to that node.
func (s *Service) Cordon(ctx context.Context, nodeName, uid string) error {
	return s.setUnschedulable(ctx, nodeName, uid, true)
}

// Uncordon marks a node as schedulable. A non-empty uid limits it to that node.
func (s *Service) Uncordon(ctx context.Context, nodeName, uid string) error {
	return s.setUnschedulable(ctx, nodeName, uid, false)
}

func (s *Service) setUnschedulable(ctx context.Context, nodeName, uid string, unschedulable bool) error {
	if err := s.ensureClient("Nodes"); err != nil {
		return err
	}

	patch, err := json.Marshal(common.SpecPatchForUID(map[string]any{"unschedulable": unschedulable}, uid))
	if err != nil {
		return fmt.Errorf("failed to marshal node patch: %w", err)
	}
	if _, err := s.deps.KubernetesClient.CoreV1().Nodes().Patch(
		ctx, nodeName, types.StrategicMergePatchType, patch, metav1.PatchOptions{},
	); err != nil {
		return fmt.Errorf("failed to patch node %s: %w", nodeName, err)
	}
	return nil
}

// RequireUID refuses when the node now under this name is not the one with this
// UID. A drain is many writes, so it has no single request to bind to the UID.
func (s *Service) RequireUID(ctx context.Context, nodeName, uid string) error {
	if uid == "" {
		return nil
	}
	if err := s.ensureClient("Nodes"); err != nil {
		return err
	}
	node, err := s.deps.KubernetesClient.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("failed to get node %s: %w", nodeName, err)
	}
	if string(node.UID) != uid {
		return apierrors.NewConflict(corev1.Resource("nodes"), nodeName, errors.New("the node was replaced after it was selected"))
	}
	return nil
}

// Drain evicts or deletes pods on the node according to the provided options. A
// non-empty uid limits it to that node.
func (s *Service) Drain(ctx context.Context, nodeName, uid string, options restypes.DrainNodeOptions) (err error) {
	job, err := s.prepareDrainJob(nodeName, options)
	if err != nil {
		return err
	}

	return s.runDrainJob(ctx, job, nodeName, uid, options)
}

// StartDrainWithCompletion starts a drain job and invokes onComplete after the job
// exits. A non-empty uid limits it to that node.
func (s *Service) StartDrainWithCompletion(ctx context.Context, nodeName, uid string, options restypes.DrainNodeOptions, onComplete func(string)) (*nodemaintenance.DrainJob, error) {
	job, err := s.prepareDrainJob(nodeName, options)
	if err != nil {
		return nil, err
	}
	store := s.drainStore

	ctx, cancel := context.WithCancel(ctx)
	store.RegisterCancel(job.ID, cancel)
	deps := s.deps.WithOperationContext(ctx)
	go func() {
		defer store.ClearCancel(job.ID)
		defer cancel()
		if onComplete != nil {
			defer onComplete(job.ID)
		}
		_ = NewService(deps, store).runDrainJob(ctx, job, nodeName, uid, options)
	}()

	return job, nil
}

func (s *Service) prepareDrainJob(nodeName string, options restypes.DrainNodeOptions) (*nodemaintenance.DrainJob, error) {
	if err := ValidateDrainOptions(options); err != nil {
		return nil, err
	}
	store, err := s.requireDrainStore()
	if err != nil {
		return nil, err
	}
	return store.StartDrainForClusterIfIdle(nodeName, options, s.deps.ClusterID, s.deps.ClusterName)
}

func (s *Service) requireDrainStore() (*nodemaintenance.Store, error) {
	if s == nil || s.drainStore == nil {
		return nil, fmt.Errorf("node maintenance store is not configured")
	}
	return s.drainStore, nil
}

func (s *Service) runDrainJob(ctx context.Context, job *nodemaintenance.DrainJob, nodeName, uid string, options restypes.DrainNodeOptions) (err error) {
	cordoned := false

	defer func() {
		s.finalizeDrain(job, cordoned, drainFailure(ctx, err))
	}()

	if err = s.cordonForDrain(ctx, job, nodeName, uid); err != nil {
		return err
	}
	cordoned = true

	return s.runKubectlDrain(ctx, nodeName, uid, options, job)
}

// drainFailure names a cancelled drain as cancelled. kubectl formats its errors
// without wrapping them and words a cancellation as a timeout, so only the drain's
// own context can show it.
func drainFailure(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return err
}

// selectedNodeGoneError is a drain stopped because the node it cordoned no longer
// holds its name, so there is no cordon left to report.
type selectedNodeGoneError struct{ error }

func (e selectedNodeGoneError) Unwrap() error { return e.error }

func asSelectedNodeGone(err error, nodeName string) error {
	if apierrors.IsConflict(err) || errorstatus.ConfirmsObjectAbsent(err, corev1.Resource("nodes"), nodeName) {
		return selectedNodeGoneError{err}
	}
	return err
}

// finalizeDrain updates drain status when the drain operation finishes.
func (s *Service) finalizeDrain(job *nodemaintenance.DrainJob, cordoned bool, err error) {
	if job == nil {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			job.Complete(nodemaintenance.DrainStatusCancelled, "Drain cancelled")
			return
		}
		var nodeGone selectedNodeGoneError
		if cordoned && !errors.As(err, &nodeGone) {
			job.AddInfo(nodemaintenance.DrainPhaseCordonRetained, "Node remains cordoned after drain failure")
		}
		job.Complete(nodemaintenance.DrainStatusFailed, err.Error())
		return
	}
	job.Complete(nodemaintenance.DrainStatusSucceeded, "Drain completed successfully")
}

// cordonForDrain marks the node unschedulable and records drain events.
func (s *Service) cordonForDrain(ctx context.Context, job *nodemaintenance.DrainJob, nodeName, uid string) error {
	job.AddInfo(nodemaintenance.DrainPhaseCordon, "Cordoning node")
	if cordonErr := s.Cordon(ctx, nodeName, uid); cordonErr != nil {
		job.AddInfo(nodemaintenance.DrainPhaseError, fmt.Sprintf("Failed to cordon node: %v", cordonErr))
		return fmt.Errorf("failed to cordon node before draining: %w", cordonErr)
	}
	return nil
}

// ValidateDrainOptions rejects invalid drain options before starting node mutations.
func ValidateDrainOptions(options restypes.DrainNodeOptions) error {
	grace := options.GracePeriodSeconds
	if grace != nil {
		if *grace < 0 {
			return fmt.Errorf("gracePeriodSeconds must be non-negative")
		}
		if *grace > maxNodeDrainGracePeriodSeconds {
			return fmt.Errorf("gracePeriodSeconds must be less than or equal to %d", maxNodeDrainGracePeriodSeconds)
		}
	}
	if timeout := options.TimeoutSeconds; timeout != nil && *timeout < 0 {
		return fmt.Errorf("timeoutSeconds must be non-negative")
	}
	return nil
}

func drainHelperGracePeriod(options restypes.DrainNodeOptions) int {
	if options.GracePeriodSeconds == nil {
		return -1
	}
	return *options.GracePeriodSeconds
}

func drainHelperTimeout(options restypes.DrainNodeOptions) time.Duration {
	if options.TimeoutSeconds == nil || *options.TimeoutSeconds == 0 {
		return 0
	}
	return time.Duration(*options.TimeoutSeconds) * time.Second
}

func (s *Service) runKubectlDrain(ctx context.Context, nodeName, uid string, options restypes.DrainNodeOptions, job *nodemaintenance.DrainJob) error {
	drainer := s.newDrainHelper(ctx, options, job)
	list, errs := drainer.GetPodsForDeletion(nodeName)
	if len(errs) > 0 {
		err := utilerrors.NewAggregate(errs)
		job.AddInfo(nodemaintenance.DrainPhaseError, err.Error())
		return err
	}
	// Checked after the list: the same UID at the cordon and here means the selected
	// node held the name while the pods were listed, and only those pods are removed.
	if err := s.RequireUID(ctx, nodeName, uid); err != nil {
		job.AddInfo(nodemaintenance.DrainPhaseError, err.Error())
		return asSelectedNodeGone(err, nodeName)
	}
	if warnings := list.Warnings(); warnings != "" {
		job.AddInfo(nodemaintenance.DrainPhaseWarning, warnings)
	}

	pods := list.Pods()
	removalClient, err := clientForListedPods(ctx, drainer.Client, pods, !options.DisableEviction)
	if err != nil {
		job.AddInfo(nodemaintenance.DrainPhaseError, err.Error())
		return err
	}
	drainer.Client = removalClient
	job.AddInfo(nodemaintenance.DrainPhasePlan, fmt.Sprintf("%s %d pods", drainOperationLabel(options), len(pods)))
	if options.SkipWaitForPodsToTerminate {
		job.AddInfo(nodemaintenance.DrainPhaseSkipWait, "Submitting pod deletion or eviction without waiting for termination")
		return s.deleteOrEvictPodsWithoutWait(drainer, pods)
	}

	job.AddInfo(nodemaintenance.DrainPhaseWait, "Waiting for pods to terminate")
	removalCtx, cancelRemoval := withDrainTimeout(ctx, drainer.Timeout)
	defer cancelRemoval()
	drainer.Ctx = removalCtx
	if err := drainer.DeleteOrEvictPods(pods); err != nil {
		if ctx.Err() != nil {
			return err
		}
		if errors.Is(removalCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("drain timed out after %s while waiting for pods to terminate: %w", drainer.Timeout, err)
		}
		job.AddInfo(nodemaintenance.DrainPhaseError, err.Error())
		return err
	}
	job.AddInfo(nodemaintenance.DrainPhaseWaitComplete, "All pods drained")
	return nil
}

// withDrainTimeout puts the drain's timeout on kubectl's requests too. Its own timer
// is checked only between them, so a slow request could outlast it and the next
// eviction still go out.
func withDrainTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

func (s *Service) newDrainHelper(ctx context.Context, options restypes.DrainNodeOptions, job *nodemaintenance.DrainJob) *kubectldrain.Helper {
	return &kubectldrain.Helper{
		Ctx:                  ctx,
		Client:               s.deps.KubernetesClient,
		Force:                options.Force,
		GracePeriodSeconds:   drainHelperGracePeriod(options),
		IgnoreAllDaemonSets:  options.IgnoreDaemonSets,
		Timeout:              drainHelperTimeout(options),
		DeleteEmptyDirData:   options.DeleteEmptyDirData,
		DisableEviction:      options.DisableEviction,
		EvictErrorRetryDelay: config.NodeDrainRetryDelay,
		Out:                  io.Discard,
		ErrOut:               io.Discard,
		OnPodDeletionOrEvictionStarted: func(pod *corev1.Pod, usingEviction bool) {
			job.AddPodEvent(drainPodStartedPhase(usingEviction), pod.Namespace, pod.Name, drainPodStartedMessage(usingEviction), false)
		},
		OnPodDeletionOrEvictionFinished: func(pod *corev1.Pod, usingEviction bool, err error) {
			if err != nil {
				job.AddPodEvent(drainPodErrorPhase(usingEviction), pod.Namespace, pod.Name, err.Error(), true)
				return
			}
			job.AddPodEvent(drainPodFinishedPhase(usingEviction), pod.Namespace, pod.Name, drainPodFinishedMessage(usingEviction), false)
		},
	}
}

func (s *Service) deleteOrEvictPodsWithoutWait(drainer *kubectldrain.Helper, pods []corev1.Pod) error {
	if len(pods) == 0 {
		return nil
	}

	mode, err := resolvePodRemovalMode(drainer)
	if err != nil {
		return err
	}

	for _, pod := range pods {
		if err := drainer.Ctx.Err(); err != nil {
			return err
		}
		if err := removePodWithoutWait(drainer, pod, mode); err != nil {
			return err
		}
	}
	return nil
}

type podRemovalMode struct {
	usingEviction bool
	groupVersion  schema.GroupVersion
}

func resolvePodRemovalMode(drainer *kubectldrain.Helper) (podRemovalMode, error) {
	mode := podRemovalMode{groupVersion: corev1.SchemeGroupVersion}
	if drainer.DisableEviction {
		return mode, nil
	}
	discoveredGroupVersion, err := kubectldrain.CheckEvictionSupport(drainer.Client)
	if err != nil {
		return podRemovalMode{}, err
	}
	if !discoveredGroupVersion.Empty() {
		mode.usingEviction = true
		mode.groupVersion = discoveredGroupVersion
	}
	return mode, nil
}

func removePodWithoutWait(drainer *kubectldrain.Helper, pod corev1.Pod, mode podRemovalMode) error {
	if drainer.OnPodDeletionOrEvictionStarted != nil {
		activePod := pod
		drainer.OnPodDeletionOrEvictionStarted(&activePod, mode.usingEviction)
	}
	var err error
	if mode.usingEviction {
		err = drainer.EvictPod(pod, mode.groupVersion)
	} else {
		err = drainer.DeletePod(pod)
	}
	if apierrors.IsNotFound(err) {
		err = nil
	}
	if drainer.OnPodDeletionOrEvictionFinished != nil {
		finishedPod := pod
		drainer.OnPodDeletionOrEvictionFinished(&finishedPod, mode.usingEviction, err)
	}
	if err != nil {
		return fmt.Errorf("error when %s pod %s/%s: %w", drainOperationGerund(mode.usingEviction), pod.Namespace, pod.Name, err)
	}
	return nil
}

func drainOperationLabel(options restypes.DrainNodeOptions) string {
	if options.DisableEviction {
		return "Deleting"
	}
	return "Evicting"
}

func drainOperationGerund(usingEviction bool) string {
	if usingEviction {
		return "evicting"
	}
	return "deleting"
}

func drainPodStartedPhase(usingEviction bool) nodemaintenance.DrainEventPhase {
	if usingEviction {
		return nodemaintenance.DrainPhaseEvicting
	}
	return nodemaintenance.DrainPhaseDeleting
}

func drainPodStartedMessage(usingEviction bool) string {
	if usingEviction {
		return "Evicting pod"
	}
	return "Deleting pod"
}

func drainPodFinishedPhase(usingEviction bool) nodemaintenance.DrainEventPhase {
	if usingEviction {
		return nodemaintenance.DrainPhaseEvicted
	}
	return nodemaintenance.DrainPhaseDeleted
}

func drainPodFinishedMessage(usingEviction bool) string {
	if usingEviction {
		return "Pod evicted"
	}
	return "Pod deleted"
}

func drainPodErrorPhase(usingEviction bool) nodemaintenance.DrainEventPhase {
	if usingEviction {
		return nodemaintenance.DrainPhaseEvictError
	}
	return nodemaintenance.DrainPhaseDeleteError
}

// Delete removes a node from the cluster. A non-empty uid limits the delete to
// that node.
func (s *Service) Delete(ctx context.Context, nodeName string, force bool, uid string) error {
	if err := s.ensureClient("Nodes"); err != nil {
		return err
	}

	deleteOptions := common.UserDeleteOptions(uid)
	if force {
		zero := int64(0)
		deleteOptions.GracePeriodSeconds = &zero
	}

	if err := s.deps.KubernetesClient.CoreV1().Nodes().Delete(ctx, nodeName, deleteOptions); err != nil {
		err = s.logError(err, fmt.Sprintf("Failed to delete node %s", nodeName), "delete")
		return fmt.Errorf("failed to delete node: %w", err)
	}

	return nil
}

// nodePodFieldSelector returns the field selector for pods scheduled on a node.
func nodePodFieldSelector(nodeName string) string {
	return fields.OneTermEqualSelector("spec.nodeName", nodeName).String()
}

func (s *Service) buildNodeDetails(node *corev1.Node, pods []corev1.Pod, nodeMetrics corev1.ResourceList) *NodeDetails {
	model := BuildResourceModel(s.deps.ClusterID, node)
	podProjection := nodePodProjection{}
	for _, pod := range pods {
		podProjection.add(s.deps.ClusterID, pod)
	}
	details := newNodeDetails(node, model, podProjection)
	details.Conditions = projectNodeConditions(node.Status.Conditions)
	details.Taints = projectNodeTaints(node.Spec.Taints)
	details.Roles = deriveNodeRoles(node.Labels)
	setNodeAddresses(details, node.Status.Addresses)
	setNodeCapacity(details, node.Status.Capacity, node.Status.Allocatable)
	setNodeRequests(details, podProjection.cpuRequests, podProjection.cpuLimits, podProjection.memRequests, podProjection.memLimits)
	setNodeUsage(details, nodeMetrics)
	details.Kind = "node"
	setLegacySummaries(details)
	return details
}

type nodePodProjection struct {
	podsList    []restypes.PodSimpleInfo
	restarts    int32
	cpuRequests int64
	cpuLimits   int64
	memRequests int64
	memLimits   int64
}

func (projection *nodePodProjection) add(clusterID string, pod corev1.Pod) {
	podModel := podres.BuildResourceModel(clusterID, &pod)
	podFacts := podres.BuildFacts(&pod)
	projection.restarts += podFacts.RestartCount
	projection.podsList = append(projection.podsList, restypes.PodSimpleInfo{
		Kind:             "Pod",
		Name:             pod.Name,
		Namespace:        pod.Namespace,
		StatusProjection: restypes.NewStatusProjection(podModel.Status),
		Ready:            fmt.Sprintf("%d/%d", podFacts.ReadyContainers, podFacts.TotalContainers),
		Restarts:         podFacts.RestartCount,
		Age:              common.FormatAge(pod.CreationTimestamp.Time),
	})
	if podConsumesNodeResources(pod.Status.Phase) {
		projection.addContainers(pod.Spec.Containers)
	}
}

func podConsumesNodeResources(phase corev1.PodPhase) bool {
	switch phase {
	case corev1.PodRunning, corev1.PodPending:
		return true
	default:
		return false
	}
}

func (projection *nodePodProjection) addContainers(containers []corev1.Container) {
	for _, container := range containers {
		addCPUAndMemory(container.Resources.Requests, &projection.cpuRequests, &projection.memRequests)
		addCPUAndMemory(container.Resources.Limits, &projection.cpuLimits, &projection.memLimits)
	}
}

func addCPUAndMemory(resources corev1.ResourceList, cpuTotal, memoryTotal *int64) {
	if cpu, ok := resources[corev1.ResourceCPU]; ok {
		*cpuTotal += cpu.MilliValue()
	}
	if memory, ok := resources[corev1.ResourceMemory]; ok {
		*memoryTotal += memory.Value()
	}
}

func newNodeDetails(node *corev1.Node, model resourcemodel.ResourceModel, pods nodePodProjection) *NodeDetails {
	return &NodeDetails{
		EC2PricingEligible: SupportsEC2ListPrice(node),
		Name:               node.Name,
		StatusProjection:   restypes.NewStatusProjection(model.Status),
		Unschedulable:      node.Spec.Unschedulable,
		Architecture:       node.Status.NodeInfo.Architecture,
		OS:                 node.Status.NodeInfo.OperatingSystem,
		OSImage:            node.Status.NodeInfo.OSImage,
		KernelVersion:      node.Status.NodeInfo.KernelVersion,
		ContainerRuntime:   node.Status.NodeInfo.ContainerRuntimeVersion,
		KubeletVersion:     node.Status.NodeInfo.KubeletVersion,
		Labels:             node.Labels,
		Annotations:        node.Annotations,
		PodsList:           pods.podsList,
		PodsCount:          len(pods.podsList),
		Restarts:           pods.restarts,
	}
}

func projectNodeConditions(conditions []corev1.NodeCondition) []NodeCondition {
	var projected []NodeCondition
	for _, condition := range conditions {
		projected = append(projected, NodeCondition{
			Kind:    string(condition.Type),
			Status:  string(condition.Status),
			Reason:  condition.Reason,
			Message: condition.Message,
		})
	}
	return projected
}

func projectNodeTaints(taints []corev1.Taint) []NodeTaint {
	var projected []NodeTaint
	for _, taint := range taints {
		projected = append(projected, NodeTaint{
			Key:    taint.Key,
			Value:  taint.Value,
			Effect: string(taint.Effect),
		})
	}
	return projected
}

func (s *Service) listPodsForNode(ctx context.Context, name string) []corev1.Pod {
	ctx, cancel := context.WithTimeout(ctx, config.NamespaceOperationTimeout)
	defer cancel()

	podList, err := s.deps.KubernetesClient.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: nodePodFieldSelector(name),
	})
	if err != nil {
		s.logInfo(fmt.Sprintf("Failed to list pods for node %s: %v", name, err))
		return nil
	}
	return podList.Items
}

func (s *Service) getNodeMetrics(ctx context.Context, name string) corev1.ResourceList {
	s.ensureMetricsClient()
	if s.deps.MetricsClient == nil {
		return nil
	}

	metric, err := s.deps.MetricsClient.MetricsV1beta1().NodeMetricses().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		s.logInfo(fmt.Sprintf("Failed to fetch metrics for node %s: %v", name, err))
		return nil
	}
	return metric.Usage
}

func (s *Service) ensureMetricsClient() {
	if s.deps.MetricsClient != nil {
		return
	}
	if s.deps.RestConfig == nil || s.deps.SetMetricsClient == nil {
		return
	}

	metricsClient, err := metricsclient.NewForConfig(s.deps.RestConfig)
	if err != nil {
		s.logInfo(fmt.Sprintf("Metrics client not available: %v", err))
		return
	}

	s.deps.SetMetricsClient(metricsClient)
	s.deps.MetricsClient = metricsClient
}

func (s *Service) ensureClient(resource string) error {
	if s.deps.EnsureClient != nil {
		if err := s.deps.EnsureClient(resource); err != nil {
			return err
		}
	}
	if s.deps.KubernetesClient == nil {
		return fmt.Errorf("kubernetes client not initialized")
	}
	return nil
}

func deriveNodeRoles(labels map[string]string) string {
	if labels == nil {
		return "worker"
	}

	var roles []string
	if _, ok := labels["node-role.kubernetes.io/control-plane"]; ok {
		roles = append(roles, "control-plane")
	} else if _, ok := labels["node-role.kubernetes.io/master"]; ok {
		roles = append(roles, "master")
	}
	if _, ok := labels["node-role.kubernetes.io/worker"]; ok {
		roles = append(roles, "worker")
	}
	for label := range labels {
		if role, ok := strings.CutPrefix(label, "node-role.kubernetes.io/"); ok {
			if role != "control-plane" && role != "master" && role != "worker" {
				roles = append(roles, role)
			}
		}
	}
	if len(roles) == 0 {
		return "worker"
	}
	return strings.Join(roles, ",")
}

func setNodeAddresses(details *NodeDetails, addresses []corev1.NodeAddress) {
	for _, addr := range addresses {
		switch addr.Type {
		case corev1.NodeInternalIP:
			details.InternalIP = addr.Address
		case corev1.NodeExternalIP:
			details.ExternalIP = addr.Address
		case corev1.NodeHostName:
			details.Hostname = addr.Address
		}
	}
}

func setNodeCapacity(details *NodeDetails, capacity, allocatable corev1.ResourceList) {
	if cpu, ok := capacity[corev1.ResourceCPU]; ok {
		details.CPUCapacity = cpu.String()
	}
	if cpu, ok := allocatable[corev1.ResourceCPU]; ok {
		details.CPUAllocatable = cpu.String()
	}
	if mem, ok := capacity[corev1.ResourceMemory]; ok {
		details.MemoryCapacity = formatMemoryBytes(mem.Value())
	}
	if mem, ok := allocatable[corev1.ResourceMemory]; ok {
		details.MemoryAllocatable = formatMemoryBytes(mem.Value())
	}
	if pods, ok := capacity[corev1.ResourcePods]; ok {
		details.PodsCapacity = pods.String()
	}
	if pods, ok := allocatable[corev1.ResourcePods]; ok {
		details.PodsAllocatable = pods.String()
	}
	if storage, ok := capacity[corev1.ResourceEphemeralStorage]; ok {
		details.StorageCapacity = formatMemoryBytes(storage.Value())
	}
}

func setNodeRequests(details *NodeDetails, cpuRequests, cpuLimits, memRequests, memLimits int64) {
	if cpuRequests > 0 {
		details.CPURequests = fmt.Sprintf("%dm", cpuRequests)
	} else {
		details.CPURequests = "0m"
	}
	if cpuLimits > 0 {
		details.CPULimits = fmt.Sprintf("%dm", cpuLimits)
	} else {
		details.CPULimits = "0m"
	}
	if memRequests > 0 {
		details.MemRequests = formatMemoryBytes(memRequests)
	} else {
		details.MemRequests = "0Mi"
	}
	if memLimits > 0 {
		details.MemLimits = formatMemoryBytes(memLimits)
	} else {
		details.MemLimits = "0Mi"
	}
}

func setNodeUsage(details *NodeDetails, usage corev1.ResourceList) {
	if usage == nil {
		return
	}
	if cpu, ok := usage[corev1.ResourceCPU]; ok {
		details.CPUUsage = fmt.Sprintf("%dm", cpu.MilliValue())
	}
	if mem, ok := usage[corev1.ResourceMemory]; ok {
		details.MemoryUsage = formatMemoryBytes(mem.Value())
	}
}

func setLegacySummaries(details *NodeDetails) {
	if details.CPUCapacity != "" {
		details.CPU = details.CPUCapacity
	}
	if details.MemoryCapacity != "" {
		details.Memory = details.MemoryCapacity
	}
	details.Pods = fmt.Sprintf("%d/%s", details.PodsCount, details.PodsCapacity)
}

func formatMemoryBytes(bytes int64) string {
	gb := float64(bytes) / (1024 * 1024 * 1024)
	if gb >= 1 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	mb := float64(bytes) / (1024 * 1024)
	if mb >= 1 {
		return fmt.Sprintf("%.0f MB", mb)
	}
	kb := float64(bytes) / 1024
	return fmt.Sprintf("%.0f KB", kb)
}

func (s *Service) logInfo(msg string) {
	applog.Info(s.deps.Logger, msg, "NodeOperations")
}

func (s *Service) logError(err error, msg string, action string) error {
	return s.deps.LogResourceRequestFailure(err, msg, action, Identity, "NodeOperations")
}
