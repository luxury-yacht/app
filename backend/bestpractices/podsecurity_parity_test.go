package bestpractices

import (
	"fmt"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	psaapi "k8s.io/pod-security-admission/api"
	"k8s.io/pod-security-admission/policy"
	"k8s.io/utils/ptr"
)

// Security findings must match what Pod Security admission reports for the
// namespace's policies, at any pinned version: one mode's findings are the
// library evaluator's violations at that level and version, and several
// modes' findings are the union of each mode's.
func TestSecurityFindingsMatchPodSecurityAdmission(t *testing.T) {
	admission, err := policy.NewEvaluator(policy.DefaultChecks(), nil)
	if err != nil {
		t.Fatal(err)
	}
	versions := podSecurityVersions(t)
	for name, mutate := range podSecurityVariants() {
		spec := restrictedPodSpec()
		mutate(&spec)
		pod := ownedPod(spec)
		failures := CheckPod(pod).Failures
		for _, level := range []psaapi.Level{psaapi.LevelBaseline, psaapi.LevelRestricted} {
			for _, version := range versions {
				labels := map[string]string{psaapi.EnforceLevelLabel: string(level), psaapi.EnforceVersionLabel: version}
				parsed, _ := psaapi.ParseVersion(version)
				var want []string
				for _, result := range admission.EvaluatePod(psaapi.LevelVersion{Level: level, Version: parsed}, &pod.ObjectMeta, &pod.Spec) {
					if !result.Allowed {
						want = append(want, forbiddenDetail(result))
					}
				}
				got := securityDetails(NamespaceStandard(labels).Applicable(failures))
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("%s at %s %s: findings %q, admission %q", name, level, version, got, want)
				}
			}
		}
		for _, modes := range [][2]string{{"baseline", "v1.36"}, {"restricted", "v1.30"}, {"baseline", "v1.20"}} {
			pinned := map[string]string{psaapi.EnforceLevelLabel: modes[0], psaapi.EnforceVersionLabel: modes[1]}
			for _, warn := range []string{"baseline", "restricted"} {
				latestWarn := map[string]string{psaapi.WarnLevelLabel: warn}
				both := map[string]string{psaapi.WarnLevelLabel: warn}
				for key, value := range pinned {
					both[key] = value
				}
				want := unionIDs(NamespaceStandard(pinned).Applicable(failures), NamespaceStandard(latestWarn).Applicable(failures))
				applicable := NamespaceStandard(both).Applicable(failures)
				if got := securityIDs(applicable); !slices.Equal(got, want) {
					t.Errorf("%s at enforce %s %s with warn %s: findings %v, want each mode's %v", name, modes[0], modes[1], warn, got, want)
				}
				// A check two modes fail at different versions is one finding.
				if repeated := repeatedSecurityChecks(applicable); len(repeated) > 0 {
					t.Errorf("%s at enforce %s %s with warn %s: %v reported more than once", name, modes[0], modes[1], warn, repeated)
				}
			}
		}
	}
}

// podSecurityVersions is "latest" and every pinned version from v1.0 to two
// past the newest version a library check changed at. LatestVersion carries
// no minor, so the newest one comes from the check definitions.
func podSecurityVersions(t *testing.T) []string {
	t.Helper()
	newest := 0
	for _, check := range policy.DefaultChecks() {
		for _, versioned := range check.Versions {
			if minimum := versioned.MinimumVersion; !minimum.Latest() && minimum.Minor() > newest {
				newest = minimum.Minor()
			}
		}
	}
	if newest == 0 {
		t.Fatal("the library's checks name no pinned version")
	}
	versions := []string{"latest"}
	for minor := 0; minor <= newest+2; minor++ {
		versions = append(versions, fmt.Sprintf("v1.%d", minor))
	}
	return versions
}

func forbiddenDetail(result policy.CheckResult) string {
	if result.ForbiddenDetail != "" {
		return result.ForbiddenDetail
	}
	return result.ForbiddenReason
}

func securityDetails(failures []Failure) []string {
	var details []string
	for _, failure := range failures {
		if check, ok := Lookup(failure.Check); ok && check.Category == CategorySecurity {
			details = append(details, failure.Detail)
		}
	}
	slices.Sort(details)
	return details
}

func securityIDs(failures []Failure) []CheckID {
	var ids []CheckID
	for _, failure := range failures {
		if check, ok := Lookup(failure.Check); ok && check.Category == CategorySecurity && !slices.Contains(ids, failure.Check) {
			ids = append(ids, failure.Check)
		}
	}
	slices.Sort(ids)
	return ids
}

func repeatedSecurityChecks(failures []Failure) []CheckID {
	seen := make(map[CheckID]bool)
	var repeated []CheckID
	for _, failure := range failures {
		if check, ok := Lookup(failure.Check); ok && check.Category == CategorySecurity {
			if seen[failure.Check] {
				repeated = append(repeated, failure.Check)
			}
			seen[failure.Check] = true
		}
	}
	return repeated
}

func unionIDs(lists ...[]Failure) []CheckID {
	return securityIDs(slices.Concat(lists...))
}

// podSecurityVariants each break the restricted pod in one way, or a few at
// once, including fields whose rules changed between Pod Security versions.
func podSecurityVariants() map[string]func(*corev1.PodSpec) {
	sysctl := func(name string) func(*corev1.PodSpec) {
		return func(s *corev1.PodSpec) {
			s.SecurityContext = &corev1.PodSecurityContext{Sysctls: []corev1.Sysctl{{Name: name, Value: "1"}}}
		}
	}
	unmasked := corev1.UnmaskedProcMount
	return map[string]func(*corev1.PodSpec){
		"restricted pod":        func(*corev1.PodSpec) {},
		"sysctl safe from 1.37": sysctl("net.ipv4.tcp_notsent_lowat"),
		"sysctl safe from 1.27": sysctl("net.ipv4.ip_local_reserved_ports"),
		"privileged":            func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.Privileged = ptr.To(true) },
		"added capability": func(s *corev1.PodSpec) {
			s.Containers[0].SecurityContext.Capabilities.Add = []corev1.Capability{"NET_ADMIN"}
		},
		"capabilities not dropped": func(s *corev1.PodSpec) {
			s.Containers[0].SecurityContext.Capabilities = nil
		},
		"may run as root": func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.RunAsNonRoot = nil },
		"runs as UID 0":   func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.RunAsUser = ptr.To(int64(0)) },
		"UID 0 in user ns": func(s *corev1.PodSpec) {
			s.HostUsers = ptr.To(false)
			s.Containers[0].SecurityContext.RunAsUser = ptr.To(int64(0))
			s.Containers[0].SecurityContext.RunAsNonRoot = nil
		},
		"seccomp unconfined": func(s *corev1.PodSpec) {
			s.Containers[0].SecurityContext.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}
		},
		"no seccomp profile": func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.SeccompProfile = nil },
		"unmasked proc":      func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.ProcMount = &unmasked },
		"unmasked proc in user ns": func(s *corev1.PodSpec) {
			s.HostUsers = ptr.To(false)
			s.Containers[0].SecurityContext.ProcMount = &unmasked
		},
		"host path": func(s *corev1.PodSpec) {
			s.Volumes = []corev1.Volume{{Name: "host", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}}}
		},
		"privilege escalation":       func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.AllowPrivilegeEscalation = ptr.To(true) },
		"privilege escalation unset": func(s *corev1.PodSpec) { s.Containers[0].SecurityContext.AllowPrivilegeEscalation = nil },
		"host network":               func(s *corev1.PodSpec) { s.HostNetwork = true },
		"host port": func(s *corev1.PodSpec) {
			s.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 80, HostPort: 80}}
		},
		"custom SELinux type": func(s *corev1.PodSpec) {
			s.Containers[0].SecurityContext.SELinuxOptions = &corev1.SELinuxOptions{Type: "spc_t"}
		},
		"probe on another host": func(s *corev1.PodSpec) {
			s.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Host: "10.0.0.1"}}}
		},
		"several at once": func(s *corev1.PodSpec) {
			s.HostNetwork = true
			s.Containers[0].SecurityContext.Capabilities = &corev1.Capabilities{Add: []corev1.Capability{"SYS_ADMIN"}}
			s.Containers[0].SecurityContext.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}
			s.SecurityContext = &corev1.PodSecurityContext{Sysctls: []corev1.Sysctl{
				{Name: "net.ipv4.tcp_notsent_lowat", Value: "1"}, {Name: "kernel.msgmax", Value: "1"},
			}}
		},
	}
}
