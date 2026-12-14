package bestpractices

import (
	"slices"

	psaapi "k8s.io/pod-security-admission/api"
)

// Standard is the Pod Security policies a namespace's workloads are held to:
// one per declared enforce, audit or warn mode, each a level at its own
// version. Intake records each Security failure with the versions it fails
// at; Applicable keeps the ones any policy holds the object to, so a pinned
// version is judged by that version's rules, as each mode's admission
// evaluation judges it on its own.
type Standard struct {
	// policies holds the declared policies in mode order without duplicates;
	// an array keeps Standard comparable, so a namespace's change is seen.
	policies [len(podSecurityModes)]podSecurityPolicy
	count    int
}

// podSecurityPolicy is one mode's level at its version.
type podSecurityPolicy struct {
	level   psaapi.Level
	version psaapi.Version
}

func latestStandard(level psaapi.Level) Standard {
	var standard Standard
	standard.add(podSecurityPolicy{level: level, version: psaapi.LatestVersion()})
	return standard
}

// BaselineStandard is the standard for a namespace that declares no level, and
// for every namespace when namespaces can't be read: the app treats baseline as
// good practice, whatever the cluster's admission default.
func BaselineStandard() Standard {
	return latestStandard(psaapi.LevelBaseline)
}

// PrivilegedStandard holds no Security checks, as a namespace that declares
// privileged. The view also uses it while namespace levels are still loading,
// so a privileged namespace never flashes Security findings.
func PrivilegedStandard() Standard {
	return latestStandard(psaapi.LevelPrivileged)
}

type podSecurityMode struct {
	level, version string
	// failClosed marks enforce: admission enforces restricted when the level
	// label is invalid, while audit and warn fail open.
	failClosed bool
}

var podSecurityModes = [...]podSecurityMode{
	{level: psaapi.EnforceLevelLabel, version: psaapi.EnforceVersionLabel, failClosed: true},
	{level: psaapi.AuditLevelLabel, version: psaapi.AuditVersionLabel},
	{level: psaapi.WarnLevelLabel, version: psaapi.WarnVersionLabel},
}

// NamespaceStandard is the policies a namespace's enforce, audit and warn
// labels declare, each at its own <mode>-version (latest when unset or
// invalid). A namespace that declares no valid level is held to baseline.
func NamespaceStandard(labels map[string]string) Standard {
	var standard Standard
	for _, mode := range podSecurityModes {
		if policy, ok := declaredPolicy(labels, mode); ok {
			standard.add(policy)
		}
	}
	if standard.count == 0 {
		return BaselineStandard()
	}
	return standard
}

func (s *Standard) add(policy podSecurityPolicy) {
	if slices.Contains(s.declared(), policy) {
		return
	}
	s.policies[s.count] = policy
	s.count++
}

func (s Standard) declared() []podSecurityPolicy {
	return s.policies[:s.count]
}

func declaredPolicy(labels map[string]string, mode podSecurityMode) (podSecurityPolicy, bool) {
	value, ok := labels[mode.level]
	if !ok {
		return podSecurityPolicy{}, false
	}
	// ParseLevel returns restricted with its error, matching admission's
	// fail-closed enforce.
	level, err := psaapi.ParseLevel(value)
	if err != nil && !mode.failClosed {
		return podSecurityPolicy{}, false
	}
	// ParseVersion returns latest with its error, as admission does.
	version, _ := psaapi.ParseVersion(labels[mode.version])
	return podSecurityPolicy{level: level, version: version}, true
}

// Applicable keeps the failures this standard covers: every non-Security
// failure, and each Security failure some policy holds the object to, once.
// Each policy is judged on its own: at restricted, a baseline failure is
// dropped when a stricter restricted check replaces it at that version, as
// admission's restricted evaluation does, but a baseline policy beside it
// still holds the object to that baseline check.
func (s Standard) Applicable(failures []Failure) []Failure {
	checks := loadSecurityChecks()
	security := make(map[CheckID]securityCheck, len(checks))
	for _, check := range checks {
		security[check.id] = check
	}
	overridden := make([]map[CheckID]bool, s.count)
	for index, policy := range s.declared() {
		overridden[index] = policy.overridden(checks)
	}
	kept := make([]Failure, 0, len(failures))
	held := make(map[CheckID]bool)
	for _, failure := range failures {
		check, isSecurity := security[failure.Check]
		if isSecurity && (held[failure.Check] || !s.holds(check, failure, overridden)) {
			continue
		}
		held[failure.Check] = isSecurity
		kept = append(kept, failure)
	}
	return kept
}

// holds reports whether any policy holds the object to a Security failure.
func (s Standard) holds(check securityCheck, failure Failure, overridden []map[CheckID]bool) bool {
	for index, policy := range s.declared() {
		if policy.keeps(check, failure, overridden[index]) {
			return true
		}
	}
	return false
}

// overridden is the baseline checks restricted checks replace at the
// policy's version; none below restricted.
func (p podSecurityPolicy) overridden(checks []securityCheck) map[CheckID]bool {
	overridden := make(map[CheckID]bool)
	if p.level != psaapi.LevelRestricted {
		return overridden
	}
	for _, check := range checks {
		if window, exists := check.windowAt(p.version); exists {
			for _, id := range window.overrides {
				overridden[id] = true
			}
		}
	}
	return overridden
}

// keeps reports whether the policy holds an object to a Security failure:
// the check is at or below its level, existed at its version, fails there,
// and no restricted check replaces it.
func (p podSecurityPolicy) keeps(check securityCheck, failure Failure, overridden map[CheckID]bool) bool {
	_, exists := check.windowAt(p.version)
	return psaapi.CompareLevels(check.level, p.level) <= 0 && exists && failure.failsAt(p.version) && !overridden[failure.Check]
}

// failsAt reports whether a Security failure holds at version. A failure with
// no window holds at every version.
func (f Failure) failsAt(version psaapi.Version) bool {
	if version.Latest() || version.Major() > 1 {
		return f.Until == 0
	}
	return version.Minor() >= f.Since && (f.Until == 0 || version.Minor() < f.Until)
}

// RestrictedGap lists what an object would also need to meet the latest
// Restricted standard: the Security failures Restricted covers that this
// standard does not. It is empty when a mode already declares Restricted.
func (s Standard) RestrictedGap(failures []Failure) []Failure {
	if s.declaresRestricted() {
		return nil
	}
	covered := make(map[CheckID]bool)
	for _, failure := range s.Applicable(failures) {
		covered[failure.Check] = true
	}
	restricted := latestStandard(psaapi.LevelRestricted)
	var gap []Failure
	for _, failure := range restricted.Applicable(failures) {
		if !covered[failure.Check] {
			gap = append(gap, failure)
		}
	}
	return gap
}

func (s Standard) declaresRestricted() bool {
	return slices.ContainsFunc(s.declared(), func(policy podSecurityPolicy) bool {
		return policy.level == psaapi.LevelRestricted
	})
}
