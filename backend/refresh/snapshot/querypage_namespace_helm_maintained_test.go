package snapshot

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	chartcommon "helm.sh/helm/v4/pkg/chart/common"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	corev1 "k8s.io/api/core/v1"
)

// An export compares each page's object clock to decide when to restart.
// A delete during filtering must not put the new clock on the old page.
func TestHelmExportDetectsDeletionDuringPageRead(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c"}
	ctx := WithClusterMeta(t.Context(), meta)
	secret := helmReleaseSecret(t, newHelmRelease("app", "team", 1, releasecommon.StatusDeployed, time.Now()))
	builder, feed := fedHelmBuilder(t, secret)
	read := func() (NamespaceHelmSnapshot, uint64) {
		t.Helper()
		snap, err := builder.Build(ctx, "c|namespace:team?limit=10")
		require.NoError(t, err)
		return snap.Payload.(NamespaceHelmSnapshot), snap.Version
	}
	before, version := read()
	require.Len(t, before.Rows, 1)
	// The kind filter runs on the copy of the published rows.
	kind := builder.maintained.adapter.Kind
	builder.maintained.adapter.Kind = func(row NamespaceHelmSummary) string {
		feed.DeleteBundle(helmSecretBundle(secret))
		return kind(row)
	}
	during, current := read()
	require.Equal(t, before, during)
	require.Equal(t, version, current)
	after, next := read()
	require.Empty(t, after.Rows)
	require.Greater(t, next, version)
}

// A scoped relist can replace every Secret for one release. Neither the gap
// after deleting its old revision nor an intermediate revision is a page.
func TestHelmPageKeepsLatestCommittedRevisionThroughoutRelist(t *testing.T) {
	ctx := WithClusterMeta(t.Context(), ClusterMeta{ClusterID: "c"})
	revision := func(version int) *corev1.Secret {
		return helmReleaseSecret(t, newHelmRelease("app", "team", version, releasecommon.StatusDeployed, time.Now()))
	}
	old := revision(1)
	builder, feed := fedHelmBuilder(t, old)
	read := func(want int) uint64 {
		t.Helper()
		snap, err := builder.Build(ctx, "c|namespace:team?limit=10")
		require.NoError(t, err)
		page := snap.Payload.(NamespaceHelmSnapshot)
		require.Len(t, page.Rows, 1)
		require.Equal(t, want, page.Rows[0].Revision)
		return snap.Version
	}
	before := read(1)
	feed.BeginRelist("team")
	feed.DeleteBundle(helmSecretBundle(old))
	require.Equal(t, before, read(1))
	feed.UpsertBundle(helmSecretBundle(revision(2)))
	require.Equal(t, before, read(1))
	feed.UpsertBundle(helmSecretBundle(revision(3)))
	feed.EndRelist("team")
	require.Greater(t, read(3), before)
}

// The release table keeps only the decoded fields a row reads. Its rows must
// equal the rows the full releases map to, with the latest revision winning, a
// superseded or uninstalled latest hiding its release, and query scopes
// applied.
func TestHelmReleaseRowsMatchTheirFullReleases(t *testing.T) {
	now := time.Now()
	full := func(rls *release.Release) *release.Release {
		rls.Manifest = "kind: ConfigMap"
		rls.Config = map[string]interface{}{"replicas": 3}
		rls.Chart.Templates = []*chartcommon.File{{Name: "templates/cm.yaml", Data: []byte("kind: ConfigMap")}}
		rls.Chart.Values = map[string]interface{}{"image": "nginx"}
		rls.Chart.Metadata.Annotations = map[string]string{"category": "web"}
		rls.Info.Notes = "thanks for installing"
		return rls
	}
	appV2 := full(newHelmRelease("app", "default", 2, releasecommon.StatusDeployed, now))
	db := full(newHelmRelease("db", "default", 1, releasecommon.StatusFailed, now))
	secrets := []*corev1.Secret{
		helmReleaseSecret(t, full(newHelmRelease("app", "default", 1, releasecommon.StatusSuperseded, now))),
		helmReleaseSecret(t, appV2),
		helmReleaseSecret(t, db),
		helmReleaseSecret(t, full(newHelmRelease("svc", "staging", 2, releasecommon.StatusSuperseded, now))),
		helmReleaseSecret(t, full(newHelmRelease("svc", "staging", 3, releasecommon.StatusUninstalled, now))),
	}
	builder := syncedHelmBuilder(t, secrets...)

	for _, tc := range []struct {
		scope    string
		releases []*release.Release
	}{
		{"namespace:all", []*release.Release{appV2, db}},
		{"namespace:default", []*release.Release{appV2, db}},
		{"namespace:staging", nil},
		{"namespace:all?search=app", []*release.Release{appV2}},
	} {
		snap, err := builder.Build(context.Background(), tc.scope)
		require.NoError(t, err, tc.scope)
		want := make([]NamespaceHelmSummary, 0, len(tc.releases))
		for _, rls := range tc.releases {
			row, ok := mapHelmRelease(rls, "", ClusterMeta{})
			require.True(t, ok)
			want = append(want, row)
		}
		sort.Slice(want, func(i, j int) bool { return want[i].Ref.Name < want[j].Ref.Name })
		require.Equal(t, want, snap.Payload.(NamespaceHelmSnapshot).Rows, tc.scope)
	}
}

// Deleting a release's latest revision reverts its row to the prior current
// revision, and deleting the last revision removes the row.
func TestHelmReleaseRowRevertsWhenItsLatestRevisionIsDeleted(t *testing.T) {
	now := time.Now()
	v1 := helmReleaseSecret(t, newHelmRelease("app", "default", 1, releasecommon.StatusDeployed, now))
	v2 := helmReleaseSecret(t, newHelmRelease("app", "default", 2, releasecommon.StatusDeployed, now))
	builder, feed := fedHelmBuilder(t, v1, v2)
	require.Equal(t, []int{2}, helmRevisions(builder))

	feed.DeleteBundle(helmSecretBundle(v2))
	require.Equal(t, []int{1}, helmRevisions(builder))

	feed.DeleteBundle(helmSecretBundle(v1))
	require.Empty(t, helmRevisions(builder))
}

func helmRevisions(builder *NamespaceHelmBuilder) []int {
	var revisions []int
	for _, row := range builder.maintained.rowsInNamespace("") {
		revisions = append(revisions, row.Revision)
	}
	return revisions
}
