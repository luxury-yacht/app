// Package bestpractices checks a pod spec against configuration good practice:
// the Kubernetes Pod Security Standards (through the admission controller's own
// k8s.io/pod-security-admission checks), resource requests and limits, image
// tags, and bare pods. It is the one check function the Best Practices view
// (at intake) and object details share, so both always agree.
package bestpractices

// Category groups checks in the Best Practices view.
type Category string

const (
	CategorySecurity    Category = "security"
	CategoryReliability Category = "reliability"
	CategoryResources   Category = "resources"
)

// Level is the Pod Security Standards level a Security check belongs to. Other
// categories have no level.
type Level string

const (
	LevelBaseline   Level = "baseline"
	LevelRestricted Level = "restricted"
)

// CheckID is a check's stable identity. It is persisted as the finding type in
// ignore rules, so it never changes once released.
type CheckID string

const (
	CheckPrivileged         CheckID = "best-practice-privileged"
	CheckWindowsHostProcess CheckID = "best-practice-windows-host-process"
	CheckHostNamespaces     CheckID = "best-practice-host-namespaces"
	CheckHostPathVolumes    CheckID = "best-practice-host-path-volumes"
	CheckCapabilities       CheckID = "best-practice-capabilities"
	CheckProcMount          CheckID = "best-practice-proc-mount"
	CheckSeccomp            CheckID = "best-practice-seccomp"
	CheckAppArmor           CheckID = "best-practice-apparmor"
	CheckSELinux            CheckID = "best-practice-selinux"
	CheckSysctls            CheckID = "best-practice-sysctls"
	CheckHostPorts          CheckID = "best-practice-host-ports"
	CheckHostProbes         CheckID = "best-practice-host-probes"

	CheckPrivilegeEscalation    CheckID = "best-practice-privilege-escalation"
	CheckRunAsNonRoot           CheckID = "best-practice-run-as-non-root"
	CheckRunAsUser              CheckID = "best-practice-run-as-user"
	CheckCapabilitiesRestricted CheckID = "best-practice-capabilities-restricted"
	CheckSeccompRestricted      CheckID = "best-practice-seccomp-restricted"
	CheckRestrictedVolumes      CheckID = "best-practice-restricted-volumes"
	CheckProcMountRestricted    CheckID = "best-practice-proc-mount-restricted"

	CheckBarePod            CheckID = "best-practice-bare-pod"
	CheckNoReadinessProbe   CheckID = "best-practice-no-readiness-probe"
	CheckNoDisruptionBudget CheckID = "best-practice-no-disruption-budget"
	CheckImageTag           CheckID = "best-practice-image-tag"

	CheckNoMemoryLimit   CheckID = "best-practice-no-memory-limit"
	CheckNoMemoryRequest CheckID = "best-practice-no-memory-request"
	CheckBestEffort      CheckID = "best-practice-best-effort"
	CheckNoCPURequest    CheckID = "best-practice-no-cpu-request"
)

// Check is one registered check.
type Check struct {
	ID       CheckID
	Category Category
	Label    string
	// Level is set for Security checks only.
	Level Level
	// podSecurityID names the k8s.io/pod-security-admission check behind a
	// Security check.
	podSecurityID string
}

// CategoryDefinition is one category in display order.
type CategoryDefinition struct {
	ID    Category
	Label string
}

var categories = []CategoryDefinition{
	{ID: CategorySecurity, Label: "Security"},
	{ID: CategoryReliability, Label: "Reliability"},
	{ID: CategoryResources, Label: "Resources"},
}

// checks is the fixed display order, worst first within each category:
// Security by how much access a failure gives, Reliability by how directly
// users see the failure, Resources by how many other workloads it can hurt.
// Restricted checks follow baseline, since they show only in namespaces that
// declare restricted.
var checks = []Check{
	security(CheckPrivileged, LevelBaseline, "privileged", "Privileged containers"),
	security(CheckWindowsHostProcess, LevelBaseline, "windowsHostProcess", "Windows HostProcess containers"),
	security(CheckHostNamespaces, LevelBaseline, "hostNamespaces", "Host namespaces"),
	security(CheckHostPathVolumes, LevelBaseline, "hostPathVolumes", "HostPath volumes"),
	security(CheckCapabilities, LevelBaseline, "capabilities_baseline", "Added capabilities"),
	security(CheckProcMount, LevelBaseline, "procMount", "Unmasked /proc"),
	security(CheckSeccomp, LevelBaseline, "seccompProfile_baseline", "Seccomp disabled"),
	security(CheckAppArmor, LevelBaseline, "appArmorProfile", "AppArmor disabled"),
	security(CheckSELinux, LevelBaseline, "seLinuxOptions", "Custom SELinux options"),
	security(CheckSysctls, LevelBaseline, "sysctls", "Unsafe sysctls"),
	security(CheckHostPorts, LevelBaseline, "hostPorts", "Host ports"),
	security(CheckHostProbes, LevelBaseline, "hostProbesAndHostLifecycle", "Probes or hooks on another host"),
	security(CheckPrivilegeEscalation, LevelRestricted, "allowPrivilegeEscalation", "Privilege escalation allowed"),
	security(CheckRunAsNonRoot, LevelRestricted, "runAsNonRoot", "Can run as root"),
	security(CheckRunAsUser, LevelRestricted, "runAsUser", "Runs as UID 0"),
	security(CheckCapabilitiesRestricted, LevelRestricted, "capabilities_restricted", "Capabilities not dropped"),
	security(CheckSeccompRestricted, LevelRestricted, "seccompProfile_restricted", "No seccomp profile"),
	security(CheckRestrictedVolumes, LevelRestricted, "restrictedVolumes", "Volume types"),
	security(CheckProcMountRestricted, LevelRestricted, "procMount_restricted", "Unmasked /proc in a user namespace"),

	{ID: CheckBarePod, Category: CategoryReliability, Label: "Bare pod"},
	{ID: CheckNoReadinessProbe, Category: CategoryReliability, Label: "No readiness probe behind a Service"},
	{ID: CheckNoDisruptionBudget, Category: CategoryReliability, Label: "Several replicas, no PodDisruptionBudget"},
	{ID: CheckImageTag, Category: CategoryReliability, Label: "Image tag latest or none"},

	{ID: CheckNoMemoryLimit, Category: CategoryResources, Label: "No memory limit"},
	{ID: CheckNoMemoryRequest, Category: CategoryResources, Label: "No memory request"},
	{ID: CheckBestEffort, Category: CategoryResources, Label: "No requests at all (BestEffort)"},
	{ID: CheckNoCPURequest, Category: CategoryResources, Label: "No CPU request"},
}

func security(id CheckID, level Level, podSecurityID, label string) Check {
	return Check{ID: id, Category: CategorySecurity, Label: label, Level: level, podSecurityID: podSecurityID}
}

// Categories returns the categories in display order.
func Categories() []CategoryDefinition {
	return append([]CategoryDefinition(nil), categories...)
}

// Checks returns every check in display order.
func Checks() []Check {
	return append([]Check(nil), checks...)
}

// Lookup returns the registered check with id.
func Lookup(id CheckID) (Check, bool) {
	index, ok := checkOrder[id]
	if !ok {
		return Check{}, false
	}
	return checks[index], true
}

// Rank is a check's position in display order; lower is worse. An unknown
// check ranks after every registered one.
func Rank(id CheckID) int {
	if index, ok := checkOrder[id]; ok {
		return index
	}
	return len(checks)
}

var checkOrder = func() map[CheckID]int {
	order := make(map[CheckID]int, len(checks))
	for index, check := range checks {
		order[check.ID] = index
	}
	return order
}()
