package backend

import (
	"testing"

	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
)

func attentionIgnoredRef(clusterID, uid string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{
		ClusterID: clusterID,
		Group:     "apps",
		Version:   "v1",
		Kind:      "Deployment",
		Resource:  "deployments",
		Namespace: "payments",
		Name:      "checkout",
		UID:       uid,
	}
}

func TestClusterAttentionIgnoresPersistPerCluster(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	alpha := attentionIgnoredRef("cluster-a", "uid-a")
	beta := attentionIgnoredRef("cluster-b", "uid-b")

	_, err := app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", alpha, "restarts")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionFindingType("cluster-a", "restarts")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionObjectFinding("cluster-b", beta, "restarts")
	require.NoError(t, err)

	alphaRules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, err)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: alpha, FindingType: "restarts"}}, alphaRules.ObjectFindings)
	require.Equal(t, []string{"restarts"}, alphaRules.ClusterFindingTypes)
	betaRules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-b")
	require.NoError(t, err)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: beta, FindingType: "restarts"}}, betaRules.ObjectFindings)
	require.Empty(t, betaRules.ClusterFindingTypes)
}

func TestClusterAttentionIgnoreObjectRequiresExactClusterIdentity(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", attentionIgnoredRef("cluster-b", "uid-a"), "restarts")
	require.ErrorContains(t, err, "clusterId")
	_, err = app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", attentionIgnoredRef("cluster-a", ""), "restarts")
	require.ErrorContains(t, err, "uid")

	rules, getErr := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, getErr)
	require.Empty(t, rules.ObjectFindings)
}

func TestClusterAttentionIgnoreFindingTypeUsesCentralCatalog(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Attention.IgnoreClusterAttentionFindingType("cluster-a", "not-a-finding-type")
	require.ErrorContains(t, err, "unknown finding type")
	rules, getErr := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, getErr)
	require.Empty(t, rules.ClusterFindingTypes)
}

func TestClusterAttentionCanRestoreATypeRemovedFromTheCatalog(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	settings.Clusters = map[string]settingsClusterSection{
		"cluster-a": {Attention: &settingsClusterAttentionRules{FindingTypes: []string{"removed-type"}}},
	}
	require.NoError(t, app.Preferences.saveSettingsFile(settings))

	_, err = app.Attention.RestoreClusterAttentionFindingType("cluster-a", "removed-type")
	require.NoError(t, err)
	rules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, err)
	require.Empty(t, rules.ClusterFindingTypes)
}

func TestClusterAttentionIgnoreMutationsPreserveNamespaceScope(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	ref := attentionIgnoredRef("cluster-a", "uid-a")

	_, err := app.Workspace.SetClusterAllowedNamespaces("cluster-a", []string{"payments"})
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", ref, "restarts")
	require.NoError(t, err)
	_, err = app.Workspace.SetClusterAllowedNamespaces("cluster-a", nil)
	require.NoError(t, err)

	rules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, err)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: ref, FindingType: "restarts"}}, rules.ObjectFindings)
	file, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Contains(t, file.Clusters, "cluster-a")
}

func TestPruneClusterAttentionIgnoredObjectRemovesOnlyObsoleteIdentity(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	obsolete := attentionIgnoredRef("cluster-a", "uid-old")
	current := attentionIgnoredRef("cluster-a", "uid-current")
	current.Name = "current"

	_, err := app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", obsolete, "restarts")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", current, "replica-mismatch")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionFindingType("cluster-a", "restarts")
	require.NoError(t, err)

	require.NoError(t, app.Attention.pruneClusterAttentionIgnoredObject("cluster-a", obsolete))
	rules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, err)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: current, FindingType: "replica-mismatch"}}, rules.ObjectFindings)
	require.Equal(t, []string{"restarts"}, rules.ClusterFindingTypes)
}

func TestClusterAttentionRestoreRemovesEmptyClusterSection(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	ref := attentionIgnoredRef("cluster-a", "uid-a")
	_, err := app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", ref, "restarts")
	require.NoError(t, err)

	_, err = app.Attention.RestoreClusterAttentionObjectFinding("cluster-a", ref, "restarts")
	require.NoError(t, err)
	file, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.NotContains(t, file.Clusters, "cluster-a")
}

func TestAttentionIgnoreScopesPersistWithExactMeaning(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	ref := attentionIgnoredRef("cluster-a", "uid-a")

	_, err := app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", ref, "restarts")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionFindingType("cluster-a", "replica-mismatch")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreGlobalAttentionFindingType("cluster-a", "warning-event")
	require.NoError(t, err)

	alphaRules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-a")
	require.NoError(t, err)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: ref, FindingType: "restarts"}}, alphaRules.ObjectFindings)
	require.Equal(t, []string{"replica-mismatch"}, alphaRules.ClusterFindingTypes)
	require.Equal(t, []string{"warning-event"}, alphaRules.GlobalFindingTypes)

	betaRules, err := app.Attention.GetClusterAttentionIgnoreRules("cluster-b")
	require.NoError(t, err)
	require.Empty(t, betaRules.ObjectFindings)
	require.Empty(t, betaRules.ClusterFindingTypes)
	require.Equal(t, []string{"warning-event"}, betaRules.GlobalFindingTypes)

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, []string{"warning-event"}, settings.Attention.FindingTypes)
	require.Equal(t, []string{"replica-mismatch"}, settings.Clusters["cluster-a"].Attention.FindingTypes)
}

// Best Practices findings are ignored through Attention's store and service:
// one rule per type or object reaches the cluster's Best Practices view.
func TestBestPracticesIgnoresUseTheSharedIgnoreStore(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	practices, err := snapshot.RegisterClusterBestPracticesDomain(domain.New(), nil, snapshot.ClusterMeta{ClusterID: "cluster-a"}, nil, snapshot.AttentionIgnoreRules{}, nil, nil)
	require.NoError(t, err)
	app.Refresh.setRefreshSubsystem("cluster-a", &system.Subsystem{IgnoreTargets: &snapshot.FindingIgnoreTargets{BestPractices: practices}})
	ref := attentionIgnoredRef("cluster-a", "uid-a")

	_, err = app.Attention.IgnoreClusterAttentionFindingType("cluster-a", "best-practice-privileged")
	require.NoError(t, err)
	_, err = app.Attention.IgnoreClusterAttentionObjectFinding("cluster-a", ref, "best-practice-image-tag")
	require.NoError(t, err)

	rules := practices.IgnoreRules()
	require.Equal(t, []string{"best-practice-privileged"}, rules.ClusterFindingTypes)
	require.Equal(t, []snapshot.AttentionObjectFindingIgnore{{Ref: ref, FindingType: "best-practice-image-tag"}}, rules.ObjectFindings)

	require.NoError(t, app.Attention.pruneClusterAttentionIgnoredObject("cluster-a", ref))
	require.Empty(t, practices.IgnoreRules().ObjectFindings)
	require.Equal(t, rules.ClusterFindingTypes, practices.IgnoreRules().ClusterFindingTypes)
}

func TestClusterFindingIgnoresWithoutTableAccess(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	_, err := app.Attention.IgnoreClusterAttentionFindingType("alpha", "restarts")
	require.NoError(t, err)
	alpha, err := app.Attention.GetClusterFindingIgnores("alpha", "cluster-attention")
	require.NoError(t, err)
	require.Equal(t, "alpha", alpha.ClusterID)
	require.Equal(t, []string{"restarts"}, alpha.IgnoreRules.ClusterFindingTypes)
	require.Equal(t, snapshot.AttentionFindingTypes(), alpha.FindingTypes)

	beta, err := app.Attention.GetClusterFindingIgnores("beta", "cluster-best-practices")
	require.NoError(t, err)
	require.Equal(t, "beta", beta.ClusterID)
	require.Empty(t, beta.IgnoreRules.ClusterFindingTypes)
	require.NotEmpty(t, beta.FindingTypes)
	for _, definition := range beta.FindingTypes {
		require.Contains(t, definition.ID, "best-practice-")
	}
	_, err = app.Attention.GetClusterFindingIgnores(" ", "cluster-attention")
	require.Error(t, err)
	_, err = app.Attention.GetClusterFindingIgnores("alpha", "namespaces")
	require.Error(t, err)
}
