// Package bestpractices checks a pod spec against configuration good practice:
// the Kubernetes Pod Security Standards (through the admission controller's own
// k8s.io/pod-security-admission checks), resource requests and limits, image
// tags, and bare pods. It is the one check function the Best Practices view
// (at intake) and object details share, so both always agree.
package bestpractices

import "slices"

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

// Severity is how much harm a failed check risks. It is fixed per check, so
// every object failing a check gets the same severity.
type Severity string

const (
	SeverityHigh   Severity = "high"
	SeverityMedium Severity = "medium"
	SeverityLow    Severity = "low"
)

// severityOrder lists severities worst first.
var severityOrder = []Severity{SeverityHigh, SeverityMedium, SeverityLow}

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

// Guidance tells a user why a failed check matters and how to fix it. The
// steps name fields, not objects; the failure's own message says where.
type Guidance struct {
	Why string
	Fix []string
	// Example is an optional YAML fragment showing the fix.
	Example string
}

// Check is one registered check.
type Check struct {
	ID       CheckID
	Category Category
	Label    string
	Severity Severity
	Guidance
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
// declare restricted. Lists sort by severity first (Precedence).
var checks = []Check{
	security(CheckPrivileged, LevelBaseline, "privileged", "Runs privileged", Guidance{
		Why: "A privileged container gets every Linux capability and direct access to the node's devices. Anyone who compromises it controls the node and every pod on it.",
		Fix: []string{
			"Remove securityContext.privileged from the container, or set it to false.",
			"If it needs one device or capability, grant only that, for example one entry under securityContext.capabilities.add.",
			"If it must stay privileged, such as a network or storage node agent, label its namespace privileged or ignore this check for the object.",
		},
		Example: "securityContext:\n  privileged: false",
	}),
	security(CheckWindowsHostProcess, LevelBaseline, "windowsHostProcess", "Runs as a Windows host process", Guidance{
		Why: "A HostProcess container runs on the Windows node as a host process, with the node's network and file system, so nothing isolates it from the node.",
		Fix: []string{
			"Remove securityContext.windowsOptions.hostProcess from the pod and its containers, or set it to false.",
			"Keep HostProcess only for node agents that must manage the node, in a namespace labelled privileged.",
		},
		Example: "securityContext:\n  windowsOptions:\n    hostProcess: false",
	}),
	security(CheckHostNamespaces, LevelBaseline, "hostNamespaces", "Shares the node's namespaces", Guidance{
		Why: "Sharing the node's network, process or IPC namespace lets the pod see and reach the node's traffic, processes and shared memory, around network policies and process isolation.",
		Fix: []string{
			"Remove hostNetwork, hostPID and hostIPC from the pod spec, or set them to false.",
			"Expose ports through a Service instead of the node's network.",
		},
		Example: "hostNetwork: false\nhostPID: false\nhostIPC: false",
	}),
	security(CheckHostPathVolumes, LevelBaseline, "hostPathVolumes", "Mounts the node's file system", Guidance{
		Why: "A hostPath volume mounts part of the node's file system into the pod. Writes can change the node, and reads can expose other pods' data and credentials.",
		Fix: []string{
			"Replace each hostPath volume with a PersistentVolumeClaim, emptyDir, ConfigMap or Secret.",
			"If a node agent must read node files, mount the narrowest path read-only and label its namespace privileged.",
		},
		Example: "volumes:\n  - name: data\n    persistentVolumeClaim:\n      claimName: data",
	}),
	security(CheckCapabilities, LevelBaseline, "capabilities_baseline", "Adds non-default capabilities", Guidance{
		Why: "Capabilities beyond the default set, such as SYS_ADMIN or NET_ADMIN, give the container root-level control over parts of the node's kernel.",
		Fix: []string{
			"Remove the extra entries from securityContext.capabilities.add.",
			"If the workload needs one, keep only that capability and label its namespace privileged, or ignore this check for the object.",
		},
		Example: "securityContext:\n  capabilities:\n    drop: [ALL]\n    add: [NET_BIND_SERVICE]",
	}),
	security(CheckProcMount, LevelBaseline, "procMount", "Unmasked /proc", Guidance{
		Why:     "An unmasked /proc exposes kernel interfaces the container runtime normally hides, which helps an attacker break out to the node.",
		Fix:     []string{"Remove securityContext.procMount, or set it to Default."},
		Example: "securityContext:\n  procMount: Default",
	}),
	security(CheckSeccomp, LevelBaseline, "seccompProfile_baseline", "Seccomp disabled", Guidance{
		Why:     "An Unconfined seccomp profile lets the container make every system call, including rarely used ones that kernel exploits rely on.",
		Fix:     []string{"Set securityContext.seccompProfile.type to RuntimeDefault, or Localhost with your own profile, instead of Unconfined."},
		Example: "securityContext:\n  seccompProfile:\n    type: RuntimeDefault",
	}),
	security(CheckAppArmor, LevelBaseline, "appArmorProfile", "AppArmor disabled", Guidance{
		Why: "An unconfined AppArmor profile removes the limits on which files and kernel features the container can use.",
		Fix: []string{
			"Set securityContext.appArmorProfile.type to RuntimeDefault, or remove the Unconfined setting.",
			"Remove container.apparmor.security.beta.kubernetes.io annotations set to unconfined.",
		},
		Example: "securityContext:\n  appArmorProfile:\n    type: RuntimeDefault",
	}),
	security(CheckSELinux, LevelBaseline, "seLinuxOptions", "Sets custom SELinux options", Guidance{
		Why: "A custom SELinux user, role or type can place the container outside the policy that confines containers.",
		Fix: []string{
			"Remove seLinuxOptions.user and seLinuxOptions.role.",
			"Remove seLinuxOptions.type, or use a standard container type such as container_t.",
		},
	}),
	security(CheckSysctls, LevelBaseline, "sysctls", "Unsafe sysctls", Guidance{
		Why: "Sysctls outside the safe set change kernel settings that other pods on the node share.",
		Fix: []string{
			"Remove the unsafe entries from securityContext.sysctls.",
			"If a workload needs one, ask the node administrator to allow it on dedicated nodes.",
		},
	}),
	security(CheckHostPorts, LevelBaseline, "hostPorts", "Binds ports on the node", Guidance{
		Why: "A host port binds the container to a port on the node itself. It goes around network policies, and only one pod per node can use each port.",
		Fix: []string{
			"Remove hostPort from the container's ports.",
			"Expose the port through a Service, such as NodePort or LoadBalancer, instead.",
		},
		Example: "ports:\n  - containerPort: 8080",
	}),
	security(CheckHostProbes, LevelBaseline, "hostProbesAndHostLifecycle", "Probes or hooks on another host", Guidance{
		Why: "A probe or lifecycle hook with a host field makes the kubelet send requests to another address, which can reach services the pod itself can't.",
		Fix: []string{"Remove the host field from httpGet and tcpSocket in the container's probes and lifecycle hooks, so they target the pod."},
	}),
	security(CheckPrivilegeEscalation, LevelRestricted, "allowPrivilegeEscalation", "Privilege escalation allowed", Guidance{
		Why:     "Unless allowPrivilegeEscalation is false, a process can gain more privileges than its parent, for example through a setuid binary.",
		Fix:     []string{"Set securityContext.allowPrivilegeEscalation to false on every container."},
		Example: "securityContext:\n  allowPrivilegeEscalation: false",
	}),
	security(CheckRunAsNonRoot, LevelRestricted, "runAsNonRoot", "Can run as root", Guidance{
		Why: "Unless runAsNonRoot is true, the container may run as root, which turns any escape into root on the node.",
		Fix: []string{
			"Set securityContext.runAsNonRoot to true on the pod or every container.",
			"Make sure the image runs as a non-root user, or set runAsUser.",
		},
		Example: "securityContext:\n  runAsNonRoot: true",
	}),
	security(CheckRunAsUser, LevelRestricted, "runAsUser", "Runs as UID 0", Guidance{
		Why:     "runAsUser: 0 runs the container as root on purpose.",
		Fix:     []string{"Set runAsUser to a non-zero user ID, or remove it so the image's non-root user applies."},
		Example: "securityContext:\n  runAsUser: 10001",
	}),
	security(CheckCapabilitiesRestricted, LevelRestricted, "capabilities_restricted", "Capabilities not dropped", Guidance{
		Why: "The default capabilities include ones most apps never need, such as NET_RAW, which can send spoofed network traffic.",
		Fix: []string{
			"Drop ALL capabilities on every container.",
			"Add back only NET_BIND_SERVICE, if the container listens on a port below 1024.",
		},
		Example: "securityContext:\n  capabilities:\n    drop: [ALL]",
	}),
	security(CheckSeccompRestricted, LevelRestricted, "seccompProfile_restricted", "No seccomp profile", Guidance{
		Why:     "Without a seccomp profile the container can make every system call; RuntimeDefault blocks the ones containers rarely need.",
		Fix:     []string{"Set securityContext.seccompProfile.type to RuntimeDefault on the pod, or Localhost with your own profile."},
		Example: "securityContext:\n  seccompProfile:\n    type: RuntimeDefault",
	}),
	security(CheckRestrictedVolumes, LevelRestricted, "restrictedVolumes", "Uses disallowed volume types", Guidance{
		Why: "Restricted allows only volume types that can't reach into the node or around storage access controls.",
		Fix: []string{"Replace other volume types with a persistentVolumeClaim, or with configMap, secret, emptyDir, projected, downwardAPI, csi or ephemeral."},
	}),
	security(CheckProcMountRestricted, LevelRestricted, "procMount_restricted", "Unmasked /proc in a user namespace", Guidance{
		Why:     "Even in a user namespace, an unmasked /proc exposes kernel interfaces the container runtime normally hides.",
		Fix:     []string{"Remove securityContext.procMount, or set it to Default."},
		Example: "securityContext:\n  procMount: Default",
	}),

	own(CheckBarePod, CategoryReliability, SeverityMedium, "No controller to recreate it", Guidance{
		Why: "Nothing recreates the pod if its node fails, it is evicted, or someone deletes it.",
		Fix: []string{
			"Run it from a Deployment, StatefulSet or Job instead.",
			"If it is a one-off debug pod, delete it when you're done, or ignore this check for it.",
		},
	}),
	own(CheckNoReadinessProbe, CategoryReliability, SeverityMedium, "No readiness probe behind a Service", Guidance{
		Why: "The Service sends the pods traffic as soon as they start, and keeps sending it while they are broken, so requests fail during rollouts and outages.",
		Fix: []string{
			"Add a readinessProbe to the container that serves the traffic, one that succeeds only when it can handle requests.",
			"Prefer an HTTP check of a health endpoint over a plain TCP check.",
		},
		Example: "readinessProbe:\n  httpGet:\n    path: /healthz\n    port: 8080\n  periodSeconds: 5",
	}),
	own(CheckNoDisruptionBudget, CategoryReliability, SeverityMedium, "Several replicas, no PodDisruptionBudget", Guidance{
		Why: "A node drain or cluster upgrade can evict every replica at once and take the workload down.",
		Fix: []string{
			"Create a PodDisruptionBudget whose selector matches the workload's pod labels.",
			"Set maxUnavailable or minAvailable so a drain always leaves enough replicas running.",
		},
		Example: "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: web\nspec:\n  maxUnavailable: 1\n  selector:\n    matchLabels:\n      app: web",
	}),
	own(CheckImageTag, CategoryReliability, SeverityLow, "Image tag not pinned", Guidance{
		Why: "What runs depends on when each pod pulled its image, so replicas can run different code and Git no longer says what's deployed.",
		Fix: []string{
			"Pin the image to a version tag or a digest.",
			"Change the tag through your release pipeline.",
		},
		Example: "image: registry.example.com/web:1.4.2",
	}),

	own(CheckNoMemoryLimit, CategoryResources, SeverityMedium, "No memory limit", Guidance{
		Why:     "Without a memory limit the container can use all of the node's memory, and the kernel kills other pods to make room.",
		Fix:     []string{"Set resources.limits.memory to the most the container should ever use."},
		Example: "resources:\n  limits:\n    memory: 256Mi",
	}),
	own(CheckNoMemoryRequest, CategoryResources, SeverityLow, "No memory request", Guidance{
		Why:     "The scheduler reserves no memory for the container, so its node can be overcommitted and pods get evicted under memory pressure.",
		Fix:     []string{"Set resources.requests.memory to the container's typical usage."},
		Example: "resources:\n  requests:\n    memory: 128Mi",
	}),
	own(CheckBestEffort, CategoryResources, SeverityMedium, "No requests at all (BestEffort)", Guidance{
		Why:     "A pod with no requests or limits is BestEffort: nothing is reserved for it, and it is evicted first when its node runs short.",
		Fix:     []string{"Set CPU and memory requests on every container."},
		Example: "resources:\n  requests:\n    cpu: 100m\n    memory: 128Mi",
	}),
	own(CheckNoCPURequest, CategoryResources, SeverityLow, "No CPU request", Guidance{
		Why:     "The scheduler reserves no CPU for the container, so nodes get overcommitted and CPU-based autoscaling can't work.",
		Fix:     []string{"Set resources.requests.cpu to the container's typical usage."},
		Example: "resources:\n  requests:\n    cpu: 100m",
	}),
}

// security registers a Pod Security check. Every baseline check gives a
// container a way to reach the node, so it is High; restricted checks harden
// further and are Medium.
func security(id CheckID, level Level, podSecurityID, label string, guidance Guidance) Check {
	severity := SeverityMedium
	if level == LevelBaseline {
		severity = SeverityHigh
	}
	return Check{
		ID: id, Category: CategorySecurity, Label: label, Severity: severity, Guidance: guidance,
		Level: level, podSecurityID: podSecurityID,
	}
}

// own registers one of the app's own Reliability or Resources checks.
func own(id CheckID, category Category, severity Severity, label string, guidance Guidance) Check {
	return Check{ID: id, Category: category, Label: label, Severity: severity, Guidance: guidance}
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

// Rank is a check's position in display order; lower is worse within a category.
// Precedence compares checks across categories. An unknown check ranks after
// every registered one.
func Rank(id CheckID) int {
	if index, ok := checkOrder[id]; ok {
		return index
	}
	return len(checks)
}

// Severities returns the severities worst first.
func Severities() []Severity {
	return append([]Severity(nil), severityOrder...)
}

// Precedence orders checks worst first across categories: by severity, then
// display order. An unknown check comes after every registered one.
func Precedence(id CheckID) int {
	check, ok := Lookup(id)
	if !ok {
		return len(severityOrder) * len(checks)
	}
	return slices.Index(severityOrder, check.Severity)*len(checks) + Rank(id)
}

var checkOrder = func() map[CheckID]int {
	order := make(map[CheckID]int, len(checks))
	for index, check := range checks {
		order[check.ID] = index
	}
	return order
}()
