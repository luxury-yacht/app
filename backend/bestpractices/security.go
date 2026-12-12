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
	level     psaapi.LevelVersion
	evaluator policy.Evaluator
	// minimumVersion is the first Pod Security Standards version with the check.
	minimumVersion psaapi.Version
	// overrides are the baseline checks this restricted check replaces at the
	// restricted level, as the library's restricted evaluation skips them.
	overrides []CheckID
}

var (
	securityChecksOnce sync.Once
	securityChecks     []securityCheck
)

// loadSecurityChecks builds the per-check evaluators once, from the library's
// default checks matched to registry entries. Checks are evaluated at the
// latest version; namespace version pins are applied when findings are served.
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
		id:             check.ID,
		level:          psaapi.LevelVersion{Level: psaapi.Level(check.Level), Version: psaapi.LatestVersion()},
		evaluator:      evaluator,
		minimumVersion: definition.Versions[0].MinimumVersion,
		overrides:      overriddenChecks(definition, ids),
	}, true
}

func overriddenChecks(definition policy.Check, ids map[string]CheckID) []CheckID {
	latest := definition.Versions[len(definition.Versions)-1]
	overrides := make([]CheckID, 0, len(latest.OverrideCheckIDs))
	for _, override := range latest.OverrideCheckIDs {
		if id, ok := ids[string(override)]; ok {
			overrides = append(overrides, id)
		}
	}
	return overrides
}

func securityFailures(meta *metav1.ObjectMeta, spec *corev1.PodSpec) []Failure {
	var failures []Failure
	for _, check := range loadSecurityChecks() {
		for _, result := range check.evaluator.EvaluatePod(check.level, meta, spec) {
			if result.Allowed {
				continue
			}
			detail := result.ForbiddenDetail
			if detail == "" {
				detail = result.ForbiddenReason
			}
			failures = append(failures, Failure{Check: check.id, Detail: detail})
		}
	}
	return failures
}
