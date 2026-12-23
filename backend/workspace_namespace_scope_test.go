package backend

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetClusterAllowedNamespacesEmptyByDefault(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	namespaces, err := app.Workspace.GetClusterAllowedNamespaces("kc:ctx")
	require.NoError(t, err)
	require.Empty(t, namespaces)
}

func TestSetClusterAllowedNamespacesPersistsPerCluster(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:alpha", []string{"prod", "staging"})
	require.NoError(t, err)
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:beta", []string{"dev"})
	require.NoError(t, err)

	alpha, err := app.Workspace.GetClusterAllowedNamespaces("kc:alpha")
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "staging"}, alpha)

	beta, err := app.Workspace.GetClusterAllowedNamespaces("kc:beta")
	require.NoError(t, err)
	require.Equal(t, []string{"dev"}, beta)

	// The section must be on disk, not only in memory: a fresh load sees it.
	file, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "staging"}, file.Clusters["kc:alpha"].AllowedNamespaces)
	require.Equal(t, []string{"dev"}, file.Clusters["kc:beta"].AllowedNamespaces)
}

func TestSetClusterAllowedNamespacesNormalizes(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	normalized, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{" prod ", "prod", "", "dev"})
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "dev"}, normalized)

	stored, err := app.Workspace.GetClusterAllowedNamespaces("kc:ctx")
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "dev"}, stored)
}

func TestSetClusterAllowedNamespacesRejectsInvalidName(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod", "Not_Valid!"})
	require.ErrorContains(t, err, "Not_Valid!")

	// The whole batch is rejected: nothing persisted.
	stored, getErr := app.Workspace.GetClusterAllowedNamespaces("kc:ctx")
	require.NoError(t, getErr)
	require.Empty(t, stored)
}

func TestSetClusterAllowedNamespacesRequiresClusterID(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Workspace.SetClusterAllowedNamespaces("", []string{"prod"})
	require.Error(t, err)
}

func TestSetClusterAllowedNamespacesClearsEntryWhenEmpty(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod"})
	require.NoError(t, err)
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:ctx", nil)
	require.NoError(t, err)

	stored, err := app.Workspace.GetClusterAllowedNamespaces("kc:ctx")
	require.NoError(t, err)
	require.Empty(t, stored)

	file, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	_, exists := file.Clusters["kc:ctx"]
	require.False(t, exists, "cleared cluster entry must be removed from settings.json")
}

func TestClusterAllowedNamespacesSurviveSaveAppSettings(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod"})
	require.NoError(t, err)

	// A global-preferences save (load-mutate-save) must not drop the
	// per-cluster section.
	ensurePreferencesLoaded(t, app.Preferences)
	require.NoError(t, app.Preferences.saveAppSettings())

	stored, err := app.Workspace.GetClusterAllowedNamespaces("kc:ctx")
	require.NoError(t, err)
	require.Equal(t, []string{"prod"}, stored)
}

func TestSetClusterAllowedNamespacesRequestsRebuildOnlyOnChange(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	var rebuilt []string
	app.Workspace.requestClusterScopeRebuildFn = func(clusterID string) {
		rebuilt = append(rebuilt, clusterID)
	}

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod", "dev"})
	require.NoError(t, err)
	require.Equal(t, []string{"kc:ctx"}, rebuilt, "first set must rebuild the affected cluster")

	// Same set, same order: no rebuild.
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod", "dev"})
	require.NoError(t, err)
	require.Len(t, rebuilt, 1, "unchanged scope must not rebuild")

	// Same set, different order: scope semantics unchanged, no rebuild.
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"dev", "prod"})
	require.NoError(t, err)
	require.Len(t, rebuilt, 1, "reordered scope must not rebuild")

	// Removing a namespace is a change.
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"dev"})
	require.NoError(t, err)
	require.Equal(t, []string{"kc:ctx", "kc:ctx"}, rebuilt)

	// A failed set must not rebuild.
	_, err = app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"Bad!"})
	require.Error(t, err)
	require.Len(t, rebuilt, 2)
}

func TestRefreshAllowedNamespacesReadsPersistedScope(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	require.Empty(t, app.Refresh.refreshAllowedNamespaces("kc:ctx"))

	_, err := app.Workspace.SetClusterAllowedNamespaces("kc:ctx", []string{"prod", "dev"})
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "dev"}, app.Refresh.refreshAllowedNamespaces("kc:ctx"))
	require.Empty(t, app.Refresh.refreshAllowedNamespaces("kc:other"))
}

func TestScopeRebuildQueueCoalescesUntilStarted(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	require.True(t, app.Workspace.tryQueueScopeRebuild("kc:ctx"))
	require.False(t, app.Workspace.tryQueueScopeRebuild("kc:ctx"),
		"edits while a rebuild is queued coalesce into it (it reads the latest persisted scope)")
	require.True(t, app.Workspace.tryQueueScopeRebuild("kc:other"), "the queue is per cluster")

	app.Workspace.markScopeRebuildStarted("kc:ctx")
	require.True(t, app.Workspace.tryQueueScopeRebuild("kc:ctx"),
		"an edit after the rebuild started needs a fresh rebuild")
}

func TestPerformClusterScopeRebuildEmitsScopeChangedEvent(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	var events []string
	app.Lifecycle.signalState().eventEmitter = func(_ context.Context, name string, _ ...interface{}) {
		events = append(events, name)
	}

	// No live subsystem/clients: teardown and rebuild are warn-level no-ops,
	// but the frontend must still hear that the scope epoch changed.
	app.Workspace.performClusterScopeRebuild(context.Background(), "kc:ctx")

	require.Equal(t, []string{"cluster:scope:changed"}, events,
		"the frontend restarts streams and refetches on this event")
}
