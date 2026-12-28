package bestpractices

import (
	"encoding/gob"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/podcontainers"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/kubectl/pkg/util/qos"
	"k8s.io/utils/ptr"
)

// Failure is one failed check. Detail names where it fails (containers,
// volumes, fields), as the Pod Security checks report it.
type Failure struct {
	Check  CheckID
	Detail string
	// Since and Until bound the Pod Security Standards versions (v1 minor
	// versions) a Security failure holds at: from Since up to, not including,
	// Until; Until 0 is every later version, latest included. Both are 0 for
	// the app's own checks, which hold at every version.
	Since, Until int
}

// Result is the outcome of checking one object. A delegated object's pod spec
// comes from a workload template the view checks instead (a pod created by a
// ReplicaSet, StatefulSet, DaemonSet or Job, or a Job created by a CronJob),
// so it is not evaluated and has no failures. Failures are in Precedence order.
type Result struct {
	Delegated bool
	Failures  []Failure
	// Join is what the join checks read. They are decided when findings are
	// served, so a Service or budget change needs no re-intake.
	Join JoinInputs
}

// JoinInputs are what the join checks read from an object at intake.
type JoinInputs struct {
	// PodLabels are the labels its pods carry, which Services and budgets
	// select: the template's, or a pod's own.
	PodLabels map[string]string
	// Unprobed names the regular and sidecar containers when none of them has a
	// readiness probe; it is empty when one does, since that probe gates the
	// pod's readiness.
	Unprobed string
	// Replicas is the desired replica count of a Deployment or StatefulSet,
	// whose pods a node drain evicts; zero for other kinds.
	Replicas int32
	// OrdinalPods is set for a StatefulSet, whose pods each carry labels of
	// their own on top of PodLabels.
	OrdinalPods *OrdinalPods
}

// OrdinalPods numbers a StatefulSet's pods: Replicas of them, from Start.
// Kubernetes labels each with its name and index, so a Service can select one.
type OrdinalPods struct {
	SetName string
	Start   int32
}

// SelectedBy reports whether a selector matches any of the object's pods.
func (j JoinInputs) SelectedBy(selector labels.Selector) bool {
	if selector.Matches(labels.Set(j.PodLabels)) {
		return true
	}
	ordinal, ok := j.selectedOrdinal(selector)
	if !ok {
		return false
	}
	index := strconv.Itoa(ordinal)
	podLabels := labels.Merge(j.PodLabels, labels.Set{
		appsv1.StatefulSetPodNameLabel: j.OrdinalPods.SetName + "-" + index,
		appsv1.PodIndexLabel:           index,
	})
	return selector.Matches(podLabels)
}

// selectedOrdinal is the one StatefulSet pod a selector asks for by the pod's
// own name or index, when the StatefulSet runs that pod.
func (j JoinInputs) selectedOrdinal(selector labels.Selector) (int, bool) {
	if j.OrdinalPods == nil {
		return 0, false
	}
	index, found := selector.RequiresExactMatch(appsv1.PodIndexLabel)
	if name, byName := selector.RequiresExactMatch(appsv1.StatefulSetPodNameLabel); byName {
		index, found = strings.CutPrefix(name, j.OrdinalPods.SetName+"-")
	}
	ordinal, err := strconv.Atoi(index)
	first := int(j.OrdinalPods.Start)
	return ordinal, found && err == nil && ordinal >= first && ordinal < first+int(j.Replicas)
}

// PodSelector is the pod selector a Service routes traffic by or a
// PodDisruptionBudget protects. Intake records it on the selecting object's
// Practices half, and the join checks match it against JoinInputs.PodLabels.
type PodSelector struct {
	Selector metav1.LabelSelector
}

// Ingest spill encodes each Bundle half through an interface, so its concrete
// type must be registered with gob. The spill discovers types by projecting an
// empty object, and an empty Service or PodDisruptionBudget selects no pods,
// so the selector registers itself.
func init() {
	gob.Register(PodSelector{})
}

// NeedsServiceJoin: the object fails the readiness probe check if a Service
// selects its pods.
func (j JoinInputs) NeedsServiceJoin() bool { return j.Unprobed != "" }

// NeedsBudgetJoin: the object fails the disruption budget check unless a
// budget covers its pods.
func (j JoinInputs) NeedsBudgetJoin() bool { return j.Replicas > 1 }

// MayFail reports whether the object fails a check now or may fail a join
// check, so the serving index keeps it.
func (r Result) MayFail() bool {
	return len(r.Failures) > 0 || r.Join.NeedsServiceJoin() || r.Join.NeedsBudgetJoin()
}

// JoinAnswers are the serving join's answers for one object. A store that is
// still loading or can't be listed is not known.
type JoinAnswers struct {
	ServicesKnown, SelectedByService bool
	BudgetsKnown, CoveredByBudget    bool
}

// Joined merges the join checks' failures into the object's failures, in
// Precedence order: no readiness probe when a Service selects its pods, and
// several replicas when no disruption budget covers them. A check whose store
// is not known is skipped rather than guessed.
func (r Result) Joined(answers JoinAnswers) []Failure {
	failures := append(make([]Failure, 0, len(r.Failures)+2), r.Failures...)
	if answers.ServicesKnown && answers.SelectedByService && r.Join.NeedsServiceJoin() {
		failures = append(failures, Failure{Check: CheckNoReadinessProbe, Detail: r.Join.Unprobed})
	}
	if answers.BudgetsKnown && !answers.CoveredByBudget && r.Join.NeedsBudgetJoin() {
		failures = append(failures, Failure{Check: CheckNoDisruptionBudget, Detail: fmt.Sprintf("%d replicas", r.Join.Replicas)})
	}
	return ordered(failures).Failures
}

// templateControllers are the controllers whose pod template the view checks.
// A Deployment's pods are created by its ReplicaSets, which carry the
// Deployment's template; a ReplicaSet created by another controller (an Argo
// Rollout, say) carries that controller's template, so its replicas are not
// checked one by one either.
var templateControllers = map[schema.GroupKind]bool{
	{Group: "apps", Kind: "Deployment"}:  true,
	{Group: "apps", Kind: "ReplicaSet"}:  true,
	{Group: "apps", Kind: "StatefulSet"}: true,
	{Group: "apps", Kind: "DaemonSet"}:   true,
	{Group: "batch", Kind: "Job"}:        true,
	{Group: "batch", Kind: "CronJob"}:    true,
}

// CheckPod checks a pod that no workload template covers: a bare pod, a static
// pod's mirror, or a pod a custom controller created.
func CheckPod(pod *corev1.Pod) Result {
	if pod == nil {
		return Result{}
	}
	controller := metav1.GetControllerOf(pod)
	if controlledByTemplate(controller) {
		return Result{Delegated: true}
	}
	failures := checkSpec(&pod.ObjectMeta, &pod.Spec)
	if controller == nil {
		failures = append(failures, Failure{Check: CheckBarePod})
	}
	result := ordered(failures)
	result.Join = joinInputs(&pod.ObjectMeta, &pod.Spec)
	return result
}

// CheckJob checks a Job's pod template unless a CronJob created the Job.
func CheckJob(job *batchv1.Job) Result {
	if job == nil {
		return Result{}
	}
	if controlledByTemplate(metav1.GetControllerOf(job)) {
		return Result{Delegated: true}
	}
	return CheckTemplate(&job.Spec.Template.ObjectMeta, &job.Spec.Template.Spec)
}

// CheckTemplate checks a workload's pod template.
func CheckTemplate(meta *metav1.ObjectMeta, spec *corev1.PodSpec) Result {
	if meta == nil || spec == nil {
		return Result{}
	}
	result := ordered(checkSpec(meta, spec))
	result.Join = joinInputs(meta, spec)
	return result
}

// checkReplicated checks the template of a workload whose pods a drain
// evicts, recording its desired replicas (one when unset) for the budget check.
func checkReplicated(meta *metav1.ObjectMeta, spec *corev1.PodSpec, replicas *int32) Result {
	result := CheckTemplate(meta, spec)
	result.Join.Replicas = ptr.Deref(replicas, 1)
	return result
}

// checkStatefulSet also records how the set numbers its pods.
func checkStatefulSet(set *appsv1.StatefulSet) Result {
	result := checkReplicated(&set.Spec.Template.ObjectMeta, &set.Spec.Template.Spec, set.Spec.Replicas)
	result.Join.OrdinalPods = &OrdinalPods{SetName: set.Name}
	if set.Spec.Ordinals != nil {
		result.Join.OrdinalPods.Start = set.Spec.Ordinals.Start
	}
	return result
}

func joinInputs(meta *metav1.ObjectMeta, spec *corev1.PodSpec) JoinInputs {
	inputs := JoinInputs{PodLabels: meta.Labels}
	names := make([]string, 0, len(spec.Containers))
	for container := range podcontainers.LongRunning(spec) {
		if container.ReadinessProbe != nil {
			return inputs
		}
		names = append(names, container.Name)
	}
	if len(names) > 0 {
		inputs.Unprobed = containerList(names)
	}
	return inputs
}

func controlledByTemplate(controller *metav1.OwnerReference) bool {
	if controller == nil {
		return false
	}
	gv, err := schema.ParseGroupVersion(controller.APIVersion)
	return err == nil && templateControllers[schema.GroupKind{Group: gv.Group, Kind: controller.Kind}]
}

func checkSpec(meta *metav1.ObjectMeta, spec *corev1.PodSpec) []Failure {
	failures := securityFailures(meta, spec)
	failures = append(failures, resourceFailures(spec)...)
	return append(failures, imageTagFailures(spec)...)
}

func ordered(failures []Failure) Result {
	sort.SliceStable(failures, func(i, j int) bool { return Precedence(failures[i].Check) < Precedence(failures[j].Check) })
	return Result{Failures: failures}
}

// resourceFailures checks the containers the scheduler reserves resources for
// while the pod runs, the regular ones and the sidecars, and the pod's QoS class. Pod-level requests and limits
// size every container that sets none of its own. A limit without a request
// counts as a request: the API server sets the request to the limit when the
// pod is created.
func resourceFailures(spec *corev1.PodSpec) []Failure {
	pod := sizing(spec.Resources)
	var noMemoryLimit, noMemoryRequest, noCPURequest []string
	for container := range podcontainers.LongRunning(spec) {
		own := sizing(&container.Resources)
		noMemoryLimit = appendIf(noMemoryLimit, !pod.memoryLimit && !own.memoryLimit, container.Name)
		noMemoryRequest = appendIf(noMemoryRequest, !pod.memoryRequest && !own.memoryRequest, container.Name)
		noCPURequest = appendIf(noCPURequest, !pod.cpuRequest && !own.cpuRequest, container.Name)
	}
	var failures []Failure
	failures = appendContainerFailure(failures, CheckNoMemoryLimit, noMemoryLimit)
	failures = appendContainerFailure(failures, CheckNoMemoryRequest, noMemoryRequest)
	// Kubernetes' own QoS rule: init containers count, and pod-level resources
	// decide when the pod sets them.
	if len(spec.Containers) > 0 && qos.ComputePodQOS(&corev1.Pod{Spec: *spec}) == corev1.PodQOSBestEffort {
		failures = append(failures, Failure{Check: CheckBestEffort})
	}
	return appendContainerFailure(failures, CheckNoCPURequest, noCPURequest)
}

// resourceSizing is what one set of requests and limits reserves or caps.
type resourceSizing struct {
	memoryLimit, memoryRequest, cpuRequest bool
}

func sizing(resources *corev1.ResourceRequirements) resourceSizing {
	if resources == nil {
		return resourceSizing{}
	}
	memoryLimit := hasQuantity(resources.Limits, corev1.ResourceMemory)
	return resourceSizing{
		memoryLimit:   memoryLimit,
		memoryRequest: hasRequest(resources, corev1.ResourceMemory),
		cpuRequest:    hasRequest(resources, corev1.ResourceCPU),
	}
}

// Limits default only omitted requests. An explicit zero reserves nothing.
func hasRequest(resources *corev1.ResourceRequirements, name corev1.ResourceName) bool {
	if request, present := resources.Requests[name]; present {
		return !request.IsZero()
	}
	return hasQuantity(resources.Limits, name)
}

func hasQuantity(list corev1.ResourceList, name corev1.ResourceName) bool {
	quantity, ok := list[name]
	return ok && !quantity.IsZero()
}

func appendIf(names []string, condition bool, name string) []string {
	if condition {
		return append(names, name)
	}
	return names
}

func appendContainerFailure(failures []Failure, id CheckID, containers []string) []Failure {
	if len(containers) == 0 {
		return failures
	}
	return append(failures, Failure{Check: id, Detail: containerList(containers)})
}

func containerList(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, `"`+name+`"`)
	}
	noun := "container "
	if len(names) > 1 {
		noun = "containers "
	}
	return noun + strings.Join(quoted, ", ")
}

// imageTagFailures checks the images the pod's spec declares; ephemeral debug
// containers are added at runtime and are not part of the spec users deploy.
func imageTagFailures(spec *corev1.PodSpec) []Failure {
	var unpinned []string
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for _, container := range containers {
			if !imagePinned(container.Image) {
				unpinned = append(unpinned, container.Name+" ("+container.Image+")")
			}
		}
	}
	if len(unpinned) == 0 {
		return nil
	}
	return []Failure{{Check: CheckImageTag, Detail: strings.Join(unpinned, ", ")}}
}

// imagePinned reports whether an image reference names a fixed image: a digest,
// or a tag other than latest. A registry port (host:5000/app) is not a tag.
func imagePinned(image string) bool {
	if strings.Contains(image, "@") {
		return true
	}
	lastComponent := image[strings.LastIndex(image, "/")+1:]
	separator := strings.LastIndex(lastComponent, ":")
	if separator < 0 {
		return false
	}
	return lastComponent[separator+1:] != "latest"
}

// CheckObject checks any kind the view checks: a workload's pod template, or a
// pod or Job no workload template covers. Intake and live Details both call
// it, so they always agree. The bool is false for kinds that are not checked.
func CheckObject(obj runtime.Object) (Result, bool) {
	switch typed := obj.(type) {
	case *corev1.Pod:
		return CheckPod(typed), true
	case *appsv1.Deployment:
		return checkReplicated(&typed.Spec.Template.ObjectMeta, &typed.Spec.Template.Spec, typed.Spec.Replicas), true
	case *appsv1.StatefulSet:
		return checkStatefulSet(typed), true
	case *appsv1.DaemonSet:
		return CheckTemplate(&typed.Spec.Template.ObjectMeta, &typed.Spec.Template.Spec), true
	case *batchv1.Job:
		return CheckJob(typed), true
	case *batchv1.CronJob:
		template := &typed.Spec.JobTemplate.Spec.Template
		return CheckTemplate(&template.ObjectMeta, &template.Spec), true
	default:
		return Result{}, false
	}
}

// checkedKinds builds an empty typed object for each kind CheckObject checks.
var checkedKinds = map[schema.GroupKind]func() runtime.Object{
	{Kind: "Pod"}:                        func() runtime.Object { return &corev1.Pod{} },
	{Group: "apps", Kind: "Deployment"}:  func() runtime.Object { return &appsv1.Deployment{} },
	{Group: "apps", Kind: "StatefulSet"}: func() runtime.Object { return &appsv1.StatefulSet{} },
	{Group: "apps", Kind: "DaemonSet"}:   func() runtime.Object { return &appsv1.DaemonSet{} },
	{Group: "batch", Kind: "Job"}:        func() runtime.Object { return &batchv1.Job{} },
	{Group: "batch", Kind: "CronJob"}:    func() runtime.Object { return &batchv1.CronJob{} },
}

// CheckUnstructured checks a live read of a kind the view checks, as
// CheckObject does. The bool is false for other kinds and for an object that
// does not convert to its typed form.
func CheckUnstructured(obj *unstructured.Unstructured) (Result, bool) {
	if obj == nil {
		return Result{}, false
	}
	newObject, ok := checkedKinds[obj.GroupVersionKind().GroupKind()]
	if !ok {
		return Result{}, false
	}
	typed := newObject()
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, typed); err != nil {
		return Result{}, false
	}
	return CheckObject(typed)
}
