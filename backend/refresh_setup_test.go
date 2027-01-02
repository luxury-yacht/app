/*
 * backend/refresh_setup_test.go
 *
 * Tests for refresh subsystem setup orchestration.
 */

package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
)

// TestSharedContainerLogsTargetLimiterDoesNotDeadlockBeforeSettingsLoad is the
// regression for the startup self-deadlock: the accessor held
// containerLogsTargetLimiterMu (and settingsMu) while loading settings, whose
// tail re-entered the accessor and blocked forever on the same non-reentrant mutex
// (stack: buildRefreshSubsystemForSelection → sharedContainerLogsTargetLimiter →
// settings load → sharedContainerLogsTargetLimiter). The accessor must return a
// limiter without ever calling back into settings loading — containerLogsTargetLimiterMu
// is a LEAF lock; the settings paths push the configured limit via SetLimit after load.
func TestSharedContainerLogsTargetLimiterDoesNotDeadlockBeforeSettingsLoad(t *testing.T) {
	refreshCoordinator := newRefreshCoordinatorTestFixture(t).Refresh // settings are not yet loaded

	done := make(chan *containerlogsstream.GlobalTargetLimiter, 1)
	go func() {
		done <- refreshCoordinator.sharedContainerLogsTargetLimiter()
	}()

	select {
	case limiter := <-done:
		if limiter == nil {
			t.Fatal("expected the accessor to create a limiter")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sharedContainerLogsTargetLimiter deadlocked when app settings were not yet loaded")
	}
}

// An open cluster keeps the services it was built with, so they must see a limit that
// the user changes later.
func TestPerTabLogLimitReachesAnOpenCluster(t *testing.T) {
	setTestConfigEnv(t)
	app := newRefreshCoordinatorTestFixture(t)
	require.NoError(t, updatePreference(app.Preferences, preferenceschema.KeyObjPanelLogsTargetPerScopeLimit, 1))
	var built system.Config
	original := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(_ context.Context, cfg system.Config) (*system.Subsystem, error) {
		built = cfg
		return nil, errors.New("only the configuration matters here")
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = original })
	_, err := app.Refresh.buildRefreshSubsystemForSelection(context.Background(), &clusterClients{}, ClusterMeta{ID: "cluster-a", Name: "a"})
	require.Error(t, err)
	require.Equal(t, 1, built.ContainerLogsPerScopeLimit.Limit())

	changed := built.ContainerLogsPerScopeLimit.Changed()
	require.NoError(t, updatePreference(app.Preferences, preferenceschema.KeyObjPanelLogsTargetPerScopeLimit, 2))
	select {
	case <-changed:
	default:
		t.Fatal("open Logs tabs were not told about the new limit")
	}
	require.Equal(t, 2, built.ContainerLogsPerScopeLimit.Limit())
}
