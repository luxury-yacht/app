package system

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// newUnevenAccessHarness serves a cluster limited to three namespaces, for an
// identity that may not read the denied resources in team-c.
func newUnevenAccessHarness(t *testing.T, denied ...string) *reflectorHarness {
	t.Helper()
	server := ingesttest.NewAPIServer(t, reflectedBuiltinKinds...)
	server.Allow(func(attrs authorizationv1.ResourceAttributes) bool {
		for _, resource := range denied {
			if attrs.Resource == resource && attrs.Namespace != "team-a" && attrs.Namespace != "team-b" {
				return false
			}
		}
		return attrs.Group != "metrics.k8s.io"
	})
	namespaces := []string{"team-a", "team-b", "team-c"}
	for _, name := range namespaces {
		server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
		server.Create(t, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: name}})
		server.Create(t, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: name}})
	}
	return newReflectorHarness(t, server, "", func(cfg *Config) { cfg.AllowedNamespaces = namespaces })
}

func tableEnvelope(t *testing.T, h *reflectorHarness, domainName, scope string) snapshot.ResourceQueryEnvelope {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), domainName, "c1|"+scope)
	require.NoError(t, err)
	switch payload := snap.Payload.(type) {
	case snapshot.PodSnapshot:
		return payload.ResourceQueryEnvelope
	case snapshot.NamespaceWorkloadsSnapshot:
		return payload.ResourceQueryEnvelope
	default:
		t.Fatalf("no table envelope in %T", snap.Payload)
		return snapshot.ResourceQueryEnvelope{}
	}
}

// A table that lists only the readable namespaces must not look complete: a
// missing namespace would read as one with no Pods in it.
func TestTableReportsNamespacesTheIdentityCannotRead(t *testing.T) {
	h := newUnevenAccessHarness(t, "pods")

	all := tableEnvelope(t, h, "pods", "namespace:all?limit=50")
	require.Equal(t, snapshot.ResourceQueryPartial, all.Completeness)
	require.Len(t, all.Issues, 1)
	require.Contains(t, all.Issues[0].Summary, "1 of 3 namespaces")
	require.Contains(t, all.Issues[0].Message, "1 of 3 namespaces")
	require.NotContains(t, all.Issues[0].Message, "team-c", "ordinary tables count namespaces and never name them")

	// Only the namespaces the query covers count.
	readable := tableEnvelope(t, h, "pods", "namespace:all?limit=50&namespaces=team-a&namespaces=team-b")
	require.Empty(t, readable.Issues)
	require.Equal(t, snapshot.ResourceQueryComplete, readable.Completeness)
	filtered := tableEnvelope(t, h, "pods", "namespace:all?limit=50&namespaces=team-a&namespaces=team-c")
	require.Contains(t, filtered.Issues[0].Summary, "1 of 2 namespaces")
	require.Empty(t, tableEnvelope(t, h, "pods", "namespace:team-a?limit=50").Issues)

	// A namespace view with nothing readable in it is missing the whole kind.
	denied := tableEnvelope(t, h, "pods", "namespace:team-c?limit=50")
	require.Equal(t, snapshot.ResourceQueryPartial, denied.Completeness)
	require.Len(t, denied.Issues, 1)
	require.NotContains(t, denied.Issues[0].Summary, "namespaces")
}

// Saying a whole namespace is missing when only one of its kinds is would be
// false, so a table of several kinds names the kind instead.
func TestTableNamesTheKindMissingFromANamespaceItOtherwiseLists(t *testing.T) {
	h := newUnevenAccessHarness(t, "cronjobs")

	workloads := tableEnvelope(t, h, "namespace-workloads", "namespace:all?limit=50")
	require.Len(t, workloads.Issues, 1)
	require.Equal(t, "CronJob", workloads.Issues[0].Kind)
	require.Contains(t, workloads.Issues[0].Summary, "CronJobs")
	require.Contains(t, workloads.Issues[0].Summary, "1 of 3 namespaces")

	withoutCronJobs := tableEnvelope(t, h, "namespace-workloads", "namespace:all?limit=50&kinds=Deployment")
	require.Empty(t, withoutCronJobs.Issues)
}

// When no kind in the table can be read in the same namespace, the namespace
// itself is missing, however many kinds that is.
func TestTableReportsAWhollyMissingNamespaceOnce(t *testing.T) {
	denied := []string{"pods", "deployments", "statefulsets", "daemonsets", "jobs", "cronjobs"}
	for _, resources := range [][]string{denied, append(denied, "replicasets")} {
		h := newUnevenAccessHarness(t, resources...)
		workloads := tableEnvelope(t, h, "namespace-workloads", "namespace:all?limit=50")
		require.NotEmpty(t, workloads.Issues)
		summaries := map[string]bool{}
		for _, issue := range workloads.Issues {
			summaries[issue.Summary] = true
		}
		require.Len(t, summaries, 1, "one missing namespace is one gap, not one per kind")
	}
}

func TestWorkloadsReportMissingReplicaSetsOnlyInAffectedNamespaces(t *testing.T) {
	h := newUnevenAccessHarness(t, "replicasets")
	all := tableEnvelope(t, h, "namespace-workloads", "namespace:all?limit=50")
	require.Len(t, all.Issues, 1)
	require.Equal(t, "ReplicaSet", all.Issues[0].Kind)
	require.Contains(t, all.Issues[0].Summary, "1 of 3 namespaces")
	require.Empty(t, tableEnvelope(t, h, "namespace-workloads", "namespace:team-a?limit=50").Issues)
	require.Empty(t, tableEnvelope(t, h, "namespace-workloads", "namespace:all?limit=50&kinds=Job").Issues)
}
