package bestpractices

import (
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	psaapi "k8s.io/pod-security-admission/api"
	"k8s.io/pod-security-admission/policy"
)

// securityCheck evaluates one Pod Security check on its own. The library's
// evaluator returns results without check IDs, so one evaluator per check is
// how each failure keeps its identity, level and detail.
type securityCheck struct {
	id        CheckID
	level     psaapi.Level
	evaluator policy.Evaluator
	// windows are the check's revisions in the library, oldest first; each
	// covers the Pod Security versions up to the next one's.
	windows []securityWindow
}

// securityWindow is one revision of a check: the first Pod Security version
// it applies to, the minor versions it covers, and the baseline checks it
// replaces at the restricted level, as the library's restricted evaluation
// skips them.
type securityWindow struct {
	version      psaapi.Version
	since, until int
	overrides    []CheckID
}

// windowAt is the revision admission applies at version, if the check
// existed then.
func (c securityCheck) windowAt(version psaapi.Version) (securityWindow, bool) {
	var found securityWindow
	ok := false
	for _, window := range c.windows {
		if version.Older(window.version) {
			break
		}
		found, ok = window, true
	}
	return found, ok
}

var (
	securityChecksOnce sync.Once
	securityChecks     []securityCheck
)

// loadSecurityChecks builds the per-check evaluators once, from the library's
// default checks matched to registry entries. Each check is evaluated at every
// revision; namespace version pins pick the revision when findings are served.
func loadSecurityChecks() []securityCheck {
	securityChecksOnce.Do(func() {
		securityChecks = buildSecurityChecks()
	})
	return securityChecks
}

func buildSecurityChecks() []securityCheck {
	library := make(map[string]policy.Check)
	for _, check := range policy.DefaultChecks() {
		library[string(check.ID)] = check
	}
	ids := registryPodSecurityIDs()
	var built []securityCheck
	for _, check := range checks {
		definition, ok := library[check.podSecurityID]
		if check.Category != CategorySecurity || !ok {
			continue
		}
		if security, ok := newSecurityCheck(check, definition, ids); ok {
			built = append(built, security)
		}
	}
	return built
}

// registryPodSecurityIDs maps the library's check IDs to the registry's.
func registryPodSecurityIDs() map[string]CheckID {
	ids := make(map[string]CheckID)
	for _, check := range checks {
		if check.Category == CategorySecurity {
			ids[check.podSecurityID] = check.ID
		}
	}
	return ids
}

func newSecurityCheck(check Check, definition policy.Check, ids map[string]CheckID) (securityCheck, bool) {
	evaluator, err := policy.NewEvaluator([]policy.Check{definition}, nil)
	if err != nil {
		return securityCheck{}, false
	}
	return securityCheck{
		id:        check.ID,
		level:     psaapi.Level(check.Level),
		evaluator: evaluator,
		windows:   securityWindows(definition, ids),
	}, true
}

func securityWindows(definition policy.Check, ids map[string]CheckID) []securityWindow {
	windows := make([]securityWindow, 0, len(definition.Versions))
	for index, revision := range definition.Versions {
		window := securityWindow{version: revision.MinimumVersion, since: revision.MinimumVersion.Minor()}
		if index+1 < len(definition.Versions) {
			window.until = definition.Versions[index+1].MinimumVersion.Minor()
		}
		for _, override := range revision.OverrideCheckIDs {
			if id, ok := ids[string(override)]; ok {
				window.overrides = append(window.overrides, id)
			}
		}
		windows = append(windows, window)
	}
	return windows
}

// securityFailures evaluates each check at each of its revisions. Neighbouring
// revisions that fail the same way make one failure, so a pod that fails a
// check at every version records it once.
func securityFailures(meta *metav1.ObjectMeta, spec *corev1.PodSpec) []Failure {
	var failures []Failure
	for _, check := range loadSecurityChecks() {
		var open *Failure
		for _, window := range check.windows {
			detail, failed := check.evaluate(window, meta, spec)
			switch {
			case !failed:
				open = nil
			case open != nil && open.Detail == detail:
				open.Until = window.until
			default:
				failures = append(failures, Failure{Check: check.id, Detail: detail, Since: window.since, Until: window.until})
				open = &failures[len(failures)-1]
			}
		}
	}
	return failures
}

// evaluate runs the check's revision for window, returning where it fails.
func (c securityCheck) evaluate(window securityWindow, meta *metav1.ObjectMeta, spec *corev1.PodSpec) (string, bool) {
	for _, result := range c.evaluator.EvaluatePod(psaapi.LevelVersion{Level: c.level, Version: window.version}, meta, spec) {
		if result.Allowed {
			continue
		}
		if result.ForbiddenDetail != "" {
			return result.ForbiddenDetail, true
		}
		return result.ForbiddenReason, true
	}
	return "", false
}
