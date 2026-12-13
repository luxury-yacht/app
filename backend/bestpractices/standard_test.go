package bestpractices

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// failuresOf builds one failure per check, in display order.
func failuresOf(ids ...CheckID) []Failure {
	failures := make([]Failure, 0, len(ids))
	for _, id := range ids {
		failures = append(failures, Failure{Check: id})
	}
	return ordered(failures).Failures
}

func checkIDs(failures []Failure) []CheckID {
	ids := make([]CheckID, 0, len(failures))
	for _, failure := range failures {
		ids = append(ids, failure.Check)
	}
	return ids
}

func TestNamespaceStandardPicksTheFindingsTheNamespaceShouldMeet(t *testing.T) {
	all := failuresOf(CheckPrivileged, CheckHostProbes, CheckRunAsNonRoot, CheckBarePod, CheckNoMemoryLimit)
	cases := []struct {
		name   string
		labels map[string]string
		want   []CheckID
	}{
		{"unlabelled namespaces meet baseline", nil,
			[]CheckID{CheckPrivileged, CheckHostProbes, CheckBarePod, CheckNoMemoryLimit}},
		{"privileged only drops Security", map[string]string{
			"pod-security.kubernetes.io/enforce": "privileged",
		}, []CheckID{CheckBarePod, CheckNoMemoryLimit}},
		{"every declared mode applies", map[string]string{
			"pod-security.kubernetes.io/enforce": "baseline",
			"pod-security.kubernetes.io/warn":    "restricted",
		}, []CheckID{CheckPrivileged, CheckHostProbes, CheckRunAsNonRoot, CheckBarePod, CheckNoMemoryLimit}},
		{"an invalid enforce level enforces restricted, as admission does", map[string]string{
			"pod-security.kubernetes.io/enforce": "strict",
		}, []CheckID{CheckPrivileged, CheckHostProbes, CheckRunAsNonRoot, CheckBarePod, CheckNoMemoryLimit}},
		{"an invalid audit level declares nothing", map[string]string{
			"pod-security.kubernetes.io/audit": "strict",
		}, []CheckID{CheckPrivileged, CheckHostProbes, CheckBarePod, CheckNoMemoryLimit}},
		{"a version pin drops checks added later", map[string]string{
			"pod-security.kubernetes.io/enforce":         "baseline",
			"pod-security.kubernetes.io/enforce-version": "v1.33",
		}, []CheckID{CheckPrivileged, CheckBarePod, CheckNoMemoryLimit}},
		{"a later version in another mode adds the checks it introduced", map[string]string{
			"pod-security.kubernetes.io/enforce":         "baseline",
			"pod-security.kubernetes.io/enforce-version": "v1.33",
			"pod-security.kubernetes.io/audit":           "baseline",
		}, []CheckID{CheckPrivileged, CheckHostProbes, CheckBarePod, CheckNoMemoryLimit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkIDs(NamespaceStandard(tc.labels).Applicable(all))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("applicable = %v, want %v", got, tc.want)
			}
		})
	}
}

// A namespace pinned to a Pod Security version is held to that version's
// rules, as admission holds it: v1.37 added net.ipv4.tcp_notsent_lowat to the
// safe sysctls, so it is still unsafe at v1.36.
func TestPinnedVersionsAreJudgedByThatVersionsRules(t *testing.T) {
	spec := restrictedPodSpec()
	spec.SecurityContext = &corev1.PodSecurityContext{Sysctls: []corev1.Sysctl{{Name: "net.ipv4.tcp_notsent_lowat", Value: "16384"}}}
	failures := CheckPod(ownedPod(spec)).Failures
	pinned := NamespaceStandard(map[string]string{
		"pod-security.kubernetes.io/enforce":         "baseline",
		"pod-security.kubernetes.io/enforce-version": "v1.36",
	})
	if got := checkIDs(pinned.Applicable(failures)); !slices.Contains(got, CheckSysctls) {
		t.Fatalf("baseline v1.36 applicable = %v, want the unsafe sysctl", got)
	}
	if got := checkIDs(BaselineStandard().Applicable(failures)); slices.Contains(got, CheckSysctls) {
		t.Fatalf("latest baseline allows the sysctl, but applicable = %v", got)
	}
	// Each mode is its own policy: warn or audit at latest, as the Pod
	// Security docs suggest beside a pinned enforce, doesn't lift the pin.
	for _, warn := range []string{"baseline", "restricted"} {
		pinnedWithWarn := NamespaceStandard(map[string]string{
			"pod-security.kubernetes.io/enforce":         "baseline",
			"pod-security.kubernetes.io/enforce-version": "v1.36",
			"pod-security.kubernetes.io/warn":            warn,
		})
		if got := checkIDs(pinnedWithWarn.Applicable(failures)); !slices.Contains(got, CheckSysctls) {
			t.Fatalf("baseline v1.36 with warn %s at latest: applicable = %v, want the unsafe sysctl", warn, got)
		}
	}
}

// At restricted, the admission controller replaces some baseline checks with
// stricter ones, so one problem is reported once.
func TestRestrictedReplacesOverriddenBaselineChecks(t *testing.T) {
	restricted := NamespaceStandard(map[string]string{"pod-security.kubernetes.io/enforce": "restricted"})
	failures := failuresOf(CheckSeccomp, CheckSeccompRestricted, CheckHostPathVolumes, CheckRestrictedVolumes, CheckPrivileged)
	got := checkIDs(restricted.Applicable(failures))
	want := []CheckID{CheckPrivileged, CheckSeccompRestricted, CheckRestrictedVolumes}
	if !slices.Equal(got, want) {
		t.Fatalf("applicable = %v, want %v", got, want)
	}
	if got := checkIDs(BaselineStandard().Applicable(failures)); !slices.Equal(got, []CheckID{CheckPrivileged, CheckHostPathVolumes, CheckSeccomp}) {
		t.Fatalf("baseline applicable = %v", got)
	}
}

// Details list what an object would also need to meet Restricted: the Security
// failures Restricted covers that the namespace's own level does not, and
// nothing once the namespace already declares Restricted.
func TestRestrictedGapListsWhatTheNamespaceLevelDoesNotAsk(t *testing.T) {
	failures := failuresOf(CheckPrivileged, CheckSeccomp, CheckSeccompRestricted, CheckRunAsNonRoot, CheckBarePod, CheckNoMemoryLimit)
	cases := []struct {
		name     string
		standard Standard
		want     []CheckID
	}{
		{"baseline", BaselineStandard(), []CheckID{CheckSeccompRestricted, CheckRunAsNonRoot}},
		{"privileged", PrivilegedStandard(), []CheckID{CheckPrivileged, CheckSeccompRestricted, CheckRunAsNonRoot}},
		{"restricted", NamespaceStandard(map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkIDs(tc.standard.RestrictedGap(failures))
			want := checkIDs(failuresOf(tc.want...))
			if !slices.Equal(got, want) {
				t.Fatalf("restricted gap = %v, want %v", got, want)
			}
		})
	}
}
