package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func setTestAppRuntimeReady(t testing.TB, lifecycle interface {
	setApplicationContext(context.Context)
	markRuntimeReady() bool
}, ctx context.Context) {
	t.Helper()
	lifecycle.setApplicationContext(ctx)
	if !lifecycle.markRuntimeReady() {
		t.Fatal("expected app runtime to become ready")
	}
}

func setRefreshRuntimeContextForTest(refreshCoordinator *RefreshCoordinator, parent context.Context) {
	refreshCoordinator.refreshRuntimeMu.Lock()
	defer refreshCoordinator.refreshRuntimeMu.Unlock()
	if refreshCoordinator.refreshCancel != nil {
		refreshCoordinator.refreshCancel()
	}
	if parent == nil {
		refreshCoordinator.refreshDone = nil
		refreshCoordinator.refreshCancel = nil
		return
	}
	ctx, cancel := context.WithCancel(parent)
	refreshCoordinator.refreshDone = ctx.Done()
	refreshCoordinator.refreshCancel = cancel
	refreshCoordinator.refreshRuntimeStopped = false
}

func setTestConfigEnv(t *testing.T) {
	t.Helper()
	baseDir := t.TempDir()
	t.Setenv("HOME", baseDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(baseDir, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(baseDir, ".cache"))
	t.Setenv("APPDATA", filepath.Join(baseDir, "AppData", "Roaming"))
}

func writeTestFileWithParents(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, data, mode))
}

func ensurePreferencesLoaded(t testing.TB, preferences *PreferencesService) PreferencesSnapshot {
	t.Helper()
	snapshot, err := preferences.EnsureLoaded()
	require.NoError(t, err)
	return snapshot
}

func updatePreference(preferences *PreferencesService, key string, value any) error {
	_, err := preferences.UpdateAppPreferences(UpdateAppPreferencesRequest{
		Changes: []AppPreferenceChange{{Key: key, Value: value}},
	})
	return err
}

func updatePreferences(preferences *PreferencesService, changes ...AppPreferenceChange) error {
	_, err := preferences.UpdateAppPreferences(UpdateAppPreferencesRequest{Changes: changes})
	return err
}

// clusterIDOf is the ID of the cluster a "path:context" selection opens.
func clusterIDOf(selection string) string {
	parsed, err := parseKubeconfigSelection(selection)
	if err != nil {
		panic(err)
	}
	return clusterMetaForSelection(parsed).ID
}
