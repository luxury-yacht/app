package bestpractices

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/pod-security-admission/policy"
	"k8s.io/utils/ptr"
)

// restrictedPodSpec meets the restricted Pod Security Standard and every
// Resources and Reliability check, so each case changes one thing.
func restrictedPodSpec() corev1.PodSpec {
	return corev1.PodSpec{
		Containers: []corev1.Container{restrictedContainer("app")},
	}
}

func restrictedContainer(name string) corev1.Container {
	return corev1.Container{
		Name:  name,
		Image: "registry.example.com/team/app:1.4.2",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
		},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			RunAsNonRoot:             ptr.To(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
	}
}

func ownedPod(spec corev1.PodSpec) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "apps", OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "v1", Kind: "Node", Name: "node-a", Controller: ptr.To(true)},
		}},
		Spec: spec,
	}
}

func failedChecks(result Result) []CheckID {
	ids := make([]CheckID, 0, len(result.Failures))
	for _, failure := range result.Failures {
		ids = append(ids, failure.Check)
	}
	return ids
}

func failureDetail(t *testing.T, result Result, id CheckID) string {
	t.Helper()
	for _, failure := range result.Failures {
		if failure.Check == id {
			return failure.Detail
		}
	}
	t.Fatalf("no %s failure in %v", id, failedChecks(result))
	return ""
}

// A library upgrade that adds or renames a Pod Security check must place it in
// the registry, or its failures would be dropped without a label or order.
func TestRegistryCoversEveryPodSecurityCheck(t *testing.T) {
	registered := map[string]Check{}
	for _, check := range Checks() {
		if check.Category == CategorySecurity {
			registered[check.podSecurityID] = check
		}
	}
	for _, library := range policy.DefaultChecks() {
		check, ok := registered[string(library.ID)]
		if !ok {
			t.Errorf("Pod Security check %q has no registry entry", library.ID)
			continue
		}
		if string(check.Level) != string(library.Level) {
			t.Errorf("%s level = %q, library says %q", check.ID, check.Level, library.Level)
		}
		delete(registered, string(library.ID))
	}
	for id := range registered {
		t.Errorf("registry entry for %q matches no library check", id)
	}
}

// Finding type IDs are persisted in ignore rules and must stay unique.
func TestRegistryIDsAreUniqueAndCategorized(t *testing.T) {
	seen := map[CheckID]bool{}
	categories := map[Category]bool{}
	for _, category := range Categories() {
		categories[category.ID] = true
	}
	for _, check := range Checks() {
		if seen[check.ID] {
			t.Errorf("duplicate check ID %q", check.ID)
		}
		seen[check.ID] = true
		if !categories[check.Category] {
			t.Errorf("%s has unknown category %q", check.ID, check.Category)
		}
		if check.Label == "" {
			t.Errorf("%s needs a label", check.ID)
		}
	}
}

// Every finding explains its risk and how to fix it, so the card a user
// opens is never empty.
func TestEveryCheckExplainsWhyAndHowToFix(t *testing.T) {
	for _, check := range Checks() {
		if check.Why == "" {
			t.Errorf("%s needs a why", check.ID)
		}
		if len(check.Fix) == 0 || slices.Contains(check.Fix, "") {
			t.Errorf("%s needs fix steps, got %q", check.ID, check.Fix)
		}
	}
}

// Severity is fixed per check (John, 2026-12-12): every baseline Pod Security
// check gives a container a way to reach the node, so it is High; the
// restricted checks, and the app's own checks that cause outages or starve
// neighbours, are Medium; the rest are Low.
func TestSeverityFollowsTheAgreedRule(t *testing.T) {
	own := map[CheckID]Severity{
		CheckBarePod:            SeverityMedium,
		CheckNoReadinessProbe:   SeverityMedium,
		CheckNoDisruptionBudget: SeverityMedium,
		CheckImageTag:           SeverityLow,
		CheckNoMemoryLimit:      SeverityMedium,
		CheckNoMemoryRequest:    SeverityLow,
		CheckBestEffort:         SeverityMedium,
		CheckNoCPURequest:       SeverityLow,
	}
	for _, check := range Checks() {
		want, ok := own[check.ID]
		switch check.Level {
		case LevelBaseline:
			want, ok = SeverityHigh, true
		case LevelRestricted:
			want, ok = SeverityMedium, true
		}
		if !ok {
			t.Errorf("%s has no agreed severity", check.ID)
			continue
		}
		if check.Severity != want {
			t.Errorf("%s severity = %q, want %q", check.ID, check.Severity, want)
		}
	}
}

// Failures list the worst severity first, across categories, then in display
// order: a missing memory limit (Medium) outranks a latest tag (Low) though
// Reliability comes before Resources.
func TestFailuresAreOrderedWorstSeverityFirst(t *testing.T) {
	spec := restrictedPodSpec()
	spec.Containers[0].Resources = corev1.ResourceRequirements{}
	spec.Containers[0].Image = "app:latest"
	want := []CheckID{CheckNoMemoryLimit, CheckBestEffort, CheckImageTag, CheckNoMemoryRequest, CheckNoCPURequest}
	if got := failedChecks(CheckPod(ownedPod(spec))); !slices.Equal(got, want) {
		t.Fatalf("failed checks = %v, want %v", got, want)
	}
}

func TestSecurityChecksReportEachFailedPodSecurityCheck(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*corev1.PodSpec)
		want   []CheckID
	}{
		{"privileged container", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.Privileged = ptr.To(true)
		}, []CheckID{CheckPrivileged}},
		{"Windows HostProcess", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.WindowsOptions = &corev1.WindowsSecurityContextOptions{HostProcess: ptr.To(true)}
		}, []CheckID{CheckWindowsHostProcess}},
		{"host network", func(spec *corev1.PodSpec) { spec.HostNetwork = true }, []CheckID{CheckHostNamespaces}},
		{"hostPath volume", func(spec *corev1.PodSpec) {
			spec.Volumes = []corev1.Volume{{Name: "root", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}}}
		}, []CheckID{CheckHostPathVolumes, CheckRestrictedVolumes}},
		{"added capability", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.Capabilities.Add = []corev1.Capability{"SYS_ADMIN"}
		}, []CheckID{CheckCapabilities, CheckCapabilitiesRestricted}},
		{"unmasked /proc", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.ProcMount = ptr.To(corev1.UnmaskedProcMount)
		}, []CheckID{CheckProcMount, CheckProcMountRestricted}},
		{"unconfined seccomp", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.SeccompProfile.Type = corev1.SeccompProfileTypeUnconfined
		}, []CheckID{CheckSeccomp, CheckSeccompRestricted}},
		{"unconfined AppArmor", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.AppArmorProfile = &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}
		}, []CheckID{CheckAppArmor}},
		{"SELinux user", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.SELinuxOptions = &corev1.SELinuxOptions{User: "system_u"}
		}, []CheckID{CheckSELinux}},
		{"unsafe sysctl", func(spec *corev1.PodSpec) {
			spec.SecurityContext = &corev1.PodSecurityContext{Sysctls: []corev1.Sysctl{{Name: "kernel.msgmax", Value: "1"}}}
		}, []CheckID{CheckSysctls}},
		{"host port", func(spec *corev1.PodSpec) {
			spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 8080, HostPort: 8080}}
		}, []CheckID{CheckHostPorts}},
		{"probe on another host", func(spec *corev1.PodSpec) {
			spec.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{Host: "10.0.0.1", Port: intstr.FromInt32(8080)},
			}}
		}, []CheckID{CheckHostProbes}},
		{"privilege escalation unset", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.AllowPrivilegeEscalation = nil
		}, []CheckID{CheckPrivilegeEscalation}},
		{"runAsNonRoot unset", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.RunAsNonRoot = nil
		}, []CheckID{CheckRunAsNonRoot}},
		{"runs as UID 0", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.RunAsUser = ptr.To(int64(0))
		}, []CheckID{CheckRunAsUser}},
		{"capabilities not dropped", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.Capabilities = nil
		}, []CheckID{CheckCapabilitiesRestricted}},
		{"seccomp unset", func(spec *corev1.PodSpec) {
			spec.Containers[0].SecurityContext.SeccompProfile = nil
		}, []CheckID{CheckSeccompRestricted}},
		{"NFS volume", func(spec *corev1.PodSpec) {
			spec.Volumes = []corev1.Volume{{Name: "share", VolumeSource: corev1.VolumeSource{NFS: &corev1.NFSVolumeSource{Server: "nfs", Path: "/"}}}}
		}, []CheckID{CheckRestrictedVolumes}},
		{"unmasked /proc in a user namespace", func(spec *corev1.PodSpec) {
			spec.HostUsers = ptr.To(false)
			spec.Containers[0].SecurityContext.ProcMount = ptr.To(corev1.UnmaskedProcMount)
		}, []CheckID{CheckProcMountRestricted}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := restrictedPodSpec()
			tc.mutate(&spec)
			// Intake also records failures that hold only at older Pod
			// Security versions; these cases name the latest rules.
			var got []CheckID
			for _, failure := range CheckPod(ownedPod(spec)).Failures {
				if failure.Until == 0 {
					got = append(got, failure.Check)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("failed checks = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRestrictedPodPassesEveryCheck(t *testing.T) {
	if got := failedChecks(CheckPod(ownedPod(restrictedPodSpec()))); len(got) != 0 {
		t.Fatalf("restricted pod failed %v", got)
	}
}

// Users fix a failure in a named container, so the detail must name it.
func TestFailureDetailsNameTheContainer(t *testing.T) {
	spec := restrictedPodSpec()
	spec.Containers = append(spec.Containers, restrictedContainer("sidecar"))
	spec.Containers[1].SecurityContext.Privileged = ptr.To(true)
	spec.Containers[1].Resources = corev1.ResourceRequirements{}
	spec.Containers[1].Image = "busybox"
	result := CheckPod(ownedPod(spec))

	for _, id := range []CheckID{CheckPrivileged, CheckNoMemoryLimit, CheckNoMemoryRequest, CheckNoCPURequest, CheckImageTag} {
		detail := failureDetail(t, result, id)
		if !strings.Contains(detail, "sidecar") || strings.Contains(detail, "app") {
			t.Errorf("%s detail %q should name only the failing container", id, detail)
		}
	}
}

func TestResourceChecks(t *testing.T) {
	cases := []struct {
		name      string
		resources corev1.ResourceRequirements
		want      []CheckID
	}{
		{"no resources", corev1.ResourceRequirements{}, []CheckID{CheckNoMemoryLimit, CheckBestEffort, CheckNoMemoryRequest, CheckNoCPURequest}},
		{"limits imply requests", corev1.ResourceRequirements{Limits: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi"),
		}}, nil},
		{"explicit zero requests override limit defaults", corev1.ResourceRequirements{
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")},
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0"), corev1.ResourceMemory: resource.MustParse("0")},
		}, []CheckID{CheckNoMemoryRequest, CheckNoCPURequest}},
		{"CPU request only", corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("100m"),
		}}, []CheckID{CheckNoMemoryLimit, CheckNoMemoryRequest}},
		{"memory request only", corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("64Mi"),
		}}, []CheckID{CheckNoMemoryLimit, CheckNoCPURequest}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := restrictedPodSpec()
			spec.Containers[0].Resources = tc.resources
			if got := failedChecks(CheckPod(ownedPod(spec))); !slices.Equal(got, tc.want) {
				t.Fatalf("failed checks = %v, want %v", got, tc.want)
			}
		})
	}
}

// Init containers run before the pod's main containers, so their resources
// are not what the scheduler reserves for the running pod.
func TestResourceChecksIgnoreInitContainers(t *testing.T) {
	spec := restrictedPodSpec()
	init := restrictedContainer("migrate")
	init.Resources = corev1.ResourceRequirements{}
	spec.InitContainers = []corev1.Container{init}
	if got := failedChecks(CheckPod(ownedPod(spec))); len(got) != 0 {
		t.Fatalf("init container without resources failed %v", got)
	}
}

// A sidecar is an init container that keeps running, so what it reserves and
// may use matters as much as a regular container's.
func TestResourceChecksCoverSidecars(t *testing.T) {
	spec := restrictedPodSpec()
	sidecar := restrictedContainer("proxy")
	sidecar.RestartPolicy = ptr.To(corev1.ContainerRestartPolicyAlways)
	sidecar.Resources = corev1.ResourceRequirements{}
	spec.InitContainers = []corev1.Container{sidecar}
	result := CheckPod(ownedPod(spec))
	if got, want := failedChecks(result), []CheckID{CheckNoMemoryLimit, CheckNoMemoryRequest, CheckNoCPURequest}; !slices.Equal(got, want) {
		t.Fatalf("failed checks = %v, want %v", got, want)
	}
	for _, id := range failedChecks(result) {
		if detail := failureDetail(t, result, id); detail != `container "proxy"` {
			t.Errorf("%s detail = %q, want the sidecar", id, detail)
		}
	}
}

// BestEffort is the pod's QoS class, which Kubernetes takes from every
// container, init containers included, or from pod-level resources when the
// pod sets them; the kubelet evicts BestEffort pods first.
func TestBestEffortFollowsThePodsQoSClass(t *testing.T) {
	unsized := func() corev1.PodSpec {
		spec := restrictedPodSpec()
		spec.Containers[0].Resources = corev1.ResourceRequirements{}
		return spec
	}
	initWithCPU := unsized()
	init := restrictedContainer("migrate")
	init.Resources = corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}}
	initWithCPU.InitContainers = []corev1.Container{init}
	if got := failedChecks(CheckPod(ownedPod(initWithCPU))); slices.Contains(got, CheckBestEffort) {
		t.Fatalf("a pod whose init container requests CPU is Burstable, not BestEffort: %v", got)
	}

	podLevel := unsized()
	podLevel.Resources = &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
	}
	if got := failedChecks(CheckPod(ownedPod(podLevel))); len(got) != 0 {
		t.Fatalf("pod-level requests and limits size every container, but the pod failed %v", got)
	}
}

func TestImageTagCheck(t *testing.T) {
	cases := []struct {
		image  string
		failed bool
	}{
		{"nginx", true},
		{"nginx:latest", true},
		{"registry.example.com:5000/team/app", true},
		{"registry.example.com:5000/team/app:2.1", false},
		{"nginx:latest@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", false},
		{"nginx@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", false},
	}
	for _, tc := range cases {
		t.Run(tc.image, func(t *testing.T) {
			spec := restrictedPodSpec()
			spec.Containers[0].Image = tc.image
			got := slices.Contains(failedChecks(CheckPod(ownedPod(spec))), CheckImageTag)
			if got != tc.failed {
				t.Fatalf("image tag failure = %v, want %v", got, tc.failed)
			}
		})
	}
}

func TestImageTagCheckCoversInitContainers(t *testing.T) {
	spec := restrictedPodSpec()
	init := restrictedContainer("migrate")
	init.Image = "migrate:latest"
	spec.InitContainers = []corev1.Container{init}
	if detail := failureDetail(t, CheckPod(ownedPod(spec)), CheckImageTag); !strings.Contains(detail, "migrate") {
		t.Fatalf("detail %q should name the init container", detail)
	}
}

func TestPodOwnershipDecidesWhetherThePodIsChecked(t *testing.T) {
	controller := func(apiVersion, kind string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: "owner", Controller: ptr.To(true)}}
	}
	cases := []struct {
		name      string
		owners    []metav1.OwnerReference
		delegated bool
		bare      bool
	}{
		{"no owner", nil, false, true},
		{"non-controller owner only", []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "x"}}, false, true},
		{"mirror pod", controller("v1", "Node"), false, false},
		{"custom controller", controller("example.com/v1", "Runner"), false, false},
		{"ReplicaSet", controller("apps/v1", "ReplicaSet"), true, false},
		{"StatefulSet", controller("apps/v1", "StatefulSet"), true, false},
		{"DaemonSet", controller("apps/v1", "DaemonSet"), true, false},
		{"Job", controller("batch/v1", "Job"), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := ownedPod(restrictedPodSpec())
			pod.OwnerReferences = tc.owners
			result := CheckPod(pod)
			if result.Delegated != tc.delegated {
				t.Fatalf("delegated = %v, want %v", result.Delegated, tc.delegated)
			}
			if bare := slices.Contains(failedChecks(result), CheckBarePod); bare != tc.bare {
				t.Fatalf("bare pod failure = %v, want %v", bare, tc.bare)
			}
		})
	}
}

func TestJobCreatedByCronJobIsDelegated(t *testing.T) {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly-1", OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "batch/v1", Kind: "CronJob", Name: "nightly", Controller: ptr.To(true)},
		}},
	}
	job.Spec.Template.Spec = restrictedPodSpec()
	job.Spec.Template.Spec.HostNetwork = true
	if result := CheckJob(job); !result.Delegated || len(result.Failures) != 0 {
		t.Fatalf("CronJob-owned Job result = %+v, want delegated with no failures", result)
	}
	job.OwnerReferences = nil
	if got := failedChecks(CheckJob(job)); !slices.Equal(got, []CheckID{CheckHostNamespaces}) {
		t.Fatalf("standalone Job failed %v, want host namespaces", got)
	}
}

func TestTemplateChecksUseTemplateMetadata(t *testing.T) {
	deployment := appsv1.Deployment{}
	deployment.Spec.Template.Spec = restrictedPodSpec()
	deployment.Spec.Template.Spec.Containers[0].SecurityContext.AppArmorProfile = nil
	deployment.Spec.Template.Annotations = map[string]string{
		corev1.DeprecatedAppArmorBetaContainerAnnotationKeyPrefix + "app": corev1.DeprecatedAppArmorBetaProfileNameUnconfined,
	}
	result := CheckTemplate(&deployment.Spec.Template.ObjectMeta, &deployment.Spec.Template.Spec)
	if got := failedChecks(result); !slices.Equal(got, []CheckID{CheckAppArmor}) {
		t.Fatalf("failed checks = %v, want AppArmor from the template annotation", got)
	}
	if slices.Contains(failedChecks(result), CheckBarePod) {
		t.Fatal("a template is never a bare pod")
	}
}

// Intake and live Details run the same dispatch, so a kind is checked the same
// way whether it arrives typed from a reflector or as a live unstructured read.
func TestCheckDispatchesEachCheckedKind(t *testing.T) {
	latest := restrictedPodSpec()
	latest.Containers[0].Image = "app:latest"
	template := corev1.PodTemplateSpec{Spec: latest}
	cronJobOwner := []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: "nightly", Controller: ptr.To(true)}}
	cases := []struct {
		name    string
		obj     runtime.Object
		checked bool
		want    Result
	}{
		{"deployment", &appsv1.Deployment{Spec: appsv1.DeploymentSpec{Template: template}}, true, Result{Failures: []Failure{{Check: CheckImageTag, Detail: `app (app:latest)`}}}},
		{"statefulset", &appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{Template: template}}, true, Result{Failures: []Failure{{Check: CheckImageTag, Detail: `app (app:latest)`}}}},
		{"daemonset", &appsv1.DaemonSet{Spec: appsv1.DaemonSetSpec{Template: template}}, true, Result{Failures: []Failure{{Check: CheckImageTag, Detail: `app (app:latest)`}}}},
		{"cronjob", &batchv1.CronJob{Spec: batchv1.CronJobSpec{JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: template}}}}, true, Result{Failures: []Failure{{Check: CheckImageTag, Detail: `app (app:latest)`}}}},
		{"job", &batchv1.Job{Spec: batchv1.JobSpec{Template: template}}, true, Result{Failures: []Failure{{Check: CheckImageTag, Detail: `app (app:latest)`}}}},
		{"job created by a cronjob", &batchv1.Job{ObjectMeta: metav1.ObjectMeta{OwnerReferences: cronJobOwner}, Spec: batchv1.JobSpec{Template: template}}, true, Result{Delegated: true}},
		{"bare pod", &corev1.Pod{Spec: restrictedPodSpec()}, true, Result{Failures: []Failure{{Check: CheckBarePod}}}},
		{"replicaset", &appsv1.ReplicaSet{Spec: appsv1.ReplicaSetSpec{Template: template}}, false, Result{}},
		{"configmap", &corev1.ConfigMap{}, false, Result{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, checked := CheckObject(tc.obj)
			got.Join = JoinInputs{}
			if checked != tc.checked || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("CheckObject = %+v, %v; want %+v, %v", got, checked, tc.want, tc.checked)
			}
			fromLive, liveChecked := CheckUnstructured(liveObject(t, tc.obj))
			fromLive.Join = JoinInputs{}
			if liveChecked != tc.checked || !reflect.DeepEqual(fromLive, tc.want) {
				t.Fatalf("CheckUnstructured = %+v, %v; want %+v, %v", fromLive, liveChecked, tc.want, tc.checked)
			}
		})
	}
}

// liveObject is obj as the object-details live read returns it.
func liveObject(t *testing.T, obj runtime.Object) *unstructured.Unstructured {
	t.Helper()
	gvks, _, err := scheme.Scheme.ObjectKinds(obj)
	if err != nil || len(gvks) == 0 {
		t.Fatalf("no kind for %T: %v", obj, err)
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		t.Fatal(err)
	}
	live := &unstructured.Unstructured{Object: content}
	live.SetGroupVersionKind(gvks[0])
	return live
}

// The join checks are decided when findings are served, against the Services
// and disruption budgets in the object's namespace, so intake records what they
// read: the pods' labels, the containers when none has a readiness probe, and
// the replicas a node drain could evict together.
func TestCheckRecordsWhatTheJoinChecksRead(t *testing.T) {
	probed := restrictedContainer("app")
	probed.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/ready", Port: intstr.FromInt32(8080)}}}
	labels := map[string]string{"app": "web"}
	template := func(containers ...corev1.Container) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: containers}}
	}
	withInit := func(init corev1.Container, restart *corev1.ContainerRestartPolicy) corev1.PodTemplateSpec {
		init.Name, init.RestartPolicy = "init", restart
		spec := template(restrictedContainer("app"))
		spec.Spec.InitContainers = []corev1.Container{init}
		return spec
	}
	cases := []struct {
		name string
		obj  runtime.Object
		want JoinInputs
	}{
		{"a deployment's replicas and unprobed containers",
			&appsv1.Deployment{Spec: appsv1.DeploymentSpec{Replicas: ptr.To[int32](3), Template: template(restrictedContainer("app"), restrictedContainer("proxy"))}},
			JoinInputs{PodLabels: labels, Unprobed: `containers "app", "proxy"`, Replicas: 3}},
		{"a deployment that sets no replicas runs one",
			&appsv1.Deployment{Spec: appsv1.DeploymentSpec{Template: template(probed)}},
			JoinInputs{PodLabels: labels, Replicas: 1}},
		{"one probed container gates the pod's readiness",
			&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db"}, Spec: appsv1.StatefulSetSpec{Replicas: ptr.To[int32](2), Template: template(probed, restrictedContainer("proxy"))}},
			JoinInputs{PodLabels: labels, Replicas: 2, OrdinalPods: &OrdinalPods{SetName: "db"}}},
		{"a probed sidecar gates the pod's readiness",
			&appsv1.DaemonSet{Spec: appsv1.DaemonSetSpec{Template: withInit(probed, ptr.To(corev1.ContainerRestartPolicyAlways))}},
			JoinInputs{PodLabels: labels}},
		{"an init container that ends gates nothing",
			&appsv1.DaemonSet{Spec: appsv1.DaemonSetSpec{Template: withInit(probed, nil)}},
			JoinInputs{PodLabels: labels, Unprobed: `container "app"`}},
		{"a drain does not evict daemonset pods",
			&appsv1.DaemonSet{Spec: appsv1.DaemonSetSpec{Template: template(restrictedContainer("app"))}},
			JoinInputs{PodLabels: labels, Unprobed: `container "app"`}},
		{"a bare pod's own labels",
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{restrictedContainer("app")}}},
			JoinInputs{PodLabels: labels, Unprobed: `container "app"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, checked := CheckObject(tc.obj)
			if !checked || !reflect.DeepEqual(result.Join, tc.want) {
				t.Fatalf("join inputs = %+v, want %+v", result.Join, tc.want)
			}
		})
	}
}

// Kubernetes labels each StatefulSet pod with its own name and index, which the
// template can't carry, and charts expose single pods through Services that
// select them. Only pods the StatefulSet runs count.
func TestSelectorsReachStatefulSetPodsByTheirOwnLabels(t *testing.T) {
	set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "my-db"}}
	set.Spec.Replicas = ptr.To[int32](2)
	set.Spec.Ordinals = &appsv1.StatefulSetOrdinals{Start: 3}
	set.Spec.Template = corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "db"}}, Spec: restrictedPodSpec()}
	result, _ := CheckObject(set)
	for _, tc := range []struct {
		name     string
		selector map[string]string
		want     bool
	}{
		{"the template's labels", map[string]string{"app": "db"}, true},
		{"the first pod by name", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-3"}, true},
		{"the last pod by name and a shared label", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-4", "app": "db"}, true},
		{"a pod by index", map[string]string{"apps.kubernetes.io/pod-index": "4"}, true},
		{"a name and index of the same pod", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-4", "apps.kubernetes.io/pod-index": "4"}, true},
		{"a name and index of different pods", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-4", "apps.kubernetes.io/pod-index": "3"}, false},
		{"a pod below the first ordinal", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-2"}, false},
		{"a pod past the last replica", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-5"}, false},
		{"a malformed ordinal", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-03"}, false},
		{"another set's pod", map[string]string{"statefulset.kubernetes.io/pod-name": "db-3"}, false},
		{"its pod with another label", map[string]string{"statefulset.kubernetes.io/pod-name": "my-db-3", "app": "web"}, false},
	} {
		if got := result.Join.SelectedBy(labels.SelectorFromSet(tc.selector)); got != tc.want {
			t.Errorf("%s: selected = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Join failures merge into display order. A check whose store is still loading
// or can't be listed is skipped rather than guessed.
func TestJoinedMergesJoinFailuresInDisplayOrder(t *testing.T) {
	result := Result{
		Failures: failuresOf(CheckPrivileged, CheckImageTag),
		Join:     JoinInputs{PodLabels: map[string]string{"app": "web"}, Unprobed: `container "app"`, Replicas: 3},
	}
	cases := []struct {
		name    string
		result  Result
		answers JoinAnswers
		want    []Failure
	}{
		{"selected by a Service, no budget", result, JoinAnswers{ServicesKnown: true, SelectedByService: true, BudgetsKnown: true},
			[]Failure{{Check: CheckPrivileged}, {Check: CheckNoReadinessProbe, Detail: `container "app"`}, {Check: CheckNoDisruptionBudget, Detail: "3 replicas"}, {Check: CheckImageTag}}},
		{"no Service, covered by a budget", result, JoinAnswers{ServicesKnown: true, BudgetsKnown: true, CoveredByBudget: true},
			[]Failure{{Check: CheckPrivileged}, {Check: CheckImageTag}}},
		{"stores not known yet", result, JoinAnswers{SelectedByService: true},
			[]Failure{{Check: CheckPrivileged}, {Check: CheckImageTag}}},
		{"one replica needs no budget", Result{Join: JoinInputs{Replicas: 1}}, JoinAnswers{ServicesKnown: true, BudgetsKnown: true},
			[]Failure{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.result.Joined(tc.answers); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("joined = %+v, want %+v", got, tc.want)
			}
		})
	}
}
