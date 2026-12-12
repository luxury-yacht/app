package bestpractices

import psaapi "k8s.io/pod-security-admission/api"

// Standard is the Pod Security Standards level and version a namespace's
// workloads are held to. Failures are recorded at intake against the latest
// version; Applicable keeps the ones the standard covers. A check whose
// behaviour changed between versions is judged by its latest behaviour.
type Standard struct {
	level   psaapi.Level
	version psaapi.Version
}

// BaselineStandard is the standard for a namespace that declares no level, and
// for every namespace when namespaces can't be read: the app treats baseline as
// good practice, whatever the cluster's admission default.
func BaselineStandard() Standard {
	return Standard{level: psaapi.LevelBaseline, version: psaapi.LatestVersion()}
}

// PrivilegedStandard holds no Security checks, as a namespace that declares
// privileged. The view also uses it while namespace levels are still loading,
// so a privileged namespace never flashes Security findings.
func PrivilegedStandard() Standard {
	return Standard{level: psaapi.LevelPrivileged, version: psaapi.LatestVersion()}
}

type podSecurityMode struct {
	level, version string
	// failClosed marks enforce: admission enforces restricted when the level
	// label is invalid, while audit and warn fail open.
	failClosed bool
}

var podSecurityModes = []podSecurityMode{
	{level: psaapi.EnforceLevelLabel, version: psaapi.EnforceVersionLabel, failClosed: true},
	{level: psaapi.AuditLevelLabel, version: psaapi.AuditVersionLabel},
	{level: psaapi.WarnLevelLabel, version: psaapi.WarnVersionLabel},
}

// NamespaceStandard is the strictest standard a namespace's enforce, audit and
// warn labels declare, each at its own <mode>-version (latest when unset or
// invalid). A namespace that declares no valid level is held to baseline.
func NamespaceStandard(labels map[string]string) Standard {
	var strictest Standard
	declared := false
	for _, mode := range podSecurityModes {
		candidate, ok := declaredStandard(labels, mode)
		if !ok {
			continue
		}
		if !declared || candidate.stricterThan(strictest) {
			strictest = candidate
		}
		declared = true
	}
	if !declared {
		return BaselineStandard()
	}
	return strictest
}

func declaredStandard(labels map[string]string, mode podSecurityMode) (Standard, bool) {
	value, ok := labels[mode.level]
	if !ok {
		return Standard{}, false
	}
	// ParseLevel returns restricted with its error, matching admission's
	// fail-closed enforce.
	level, err := psaapi.ParseLevel(value)
	if err != nil && !mode.failClosed {
		return Standard{}, false
	}
	// ParseVersion returns latest with its error, as admission does.
	version, _ := psaapi.ParseVersion(labels[mode.version])
	return Standard{level: level, version: version}, true
}

func (s Standard) stricterThan(other Standard) bool {
	if comparison := psaapi.CompareLevels(s.level, other.level); comparison != 0 {
		return comparison > 0
	}
	return other.version.Older(s.version)
}

// Applicable keeps the failures this standard covers: every non-Security
// failure, and Security failures at or below its level that its version
// includes. At restricted, a baseline failure is dropped when a stricter
// restricted check replaces it, as admission's restricted evaluation does.
func (s Standard) Applicable(failures []Failure) []Failure {
	security := make(map[CheckID]securityCheck)
	overridden := make(map[CheckID]bool)
	for _, check := range loadSecurityChecks() {
		security[check.id] = check
		if s.level == psaapi.LevelRestricted && s.includes(check) {
			for _, id := range check.overrides {
				overridden[id] = true
			}
		}
	}
	kept := make([]Failure, 0, len(failures))
	for _, failure := range failures {
		if check, ok := security[failure.Check]; ok && (!s.includes(check) || overridden[failure.Check]) {
			continue
		}
		kept = append(kept, failure)
	}
	return kept
}

func (s Standard) includes(check securityCheck) bool {
	if psaapi.CompareLevels(check.level.Level, s.level) > 0 {
		return false
	}
	return !s.version.Older(check.minimumVersion)
}

// RestrictedGap lists what an object would also need to meet the latest
// Restricted standard: the Security failures Restricted covers that this
// standard does not. It is empty when the standard is already Restricted.
func (s Standard) RestrictedGap(failures []Failure) []Failure {
	if s.level == psaapi.LevelRestricted {
		return nil
	}
	covered := make(map[CheckID]bool)
	for _, failure := range s.Applicable(failures) {
		covered[failure.Check] = true
	}
	restricted := Standard{level: psaapi.LevelRestricted, version: psaapi.LatestVersion()}
	var gap []Failure
	for _, failure := range restricted.Applicable(failures) {
		if !covered[failure.Check] {
			gap = append(gap, failure)
		}
	}
	return gap
}
