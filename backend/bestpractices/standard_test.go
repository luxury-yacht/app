package bestpractices

import (
	"slices"
	"testing"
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
		{"strictest mode wins", map[string]string{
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
		{"the newest version at the strictest level wins", map[string]string{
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
