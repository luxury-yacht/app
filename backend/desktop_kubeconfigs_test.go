//go:build !headless

package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestOpenKubeconfigSearchPathDialogUsesWailsDirectoryOptions(t *testing.T) {
	setTestConfigEnv(t)
	app := newDesktopWorkspaceTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	var options application.OpenFileDialogOptions
	app.DesktopShell.openFileDialog = func(input *application.OpenFileDialogOptions) (string, error) {
		options = *input
		return "/selected", nil
	}

	selected, err := app.DesktopShell.OpenKubeconfigSearchPathDialog()

	require.NoError(t, err)
	require.Equal(t, "/selected", selected)
	require.True(t, options.CanChooseDirectories)
	require.False(t, options.CanChooseFiles)
	require.Equal(t, "Select kubeconfig directory", options.Title)
	require.NotEmpty(t, options.Directory)
}

// Dismissing the folder picker selects nothing and is not an error, including
// Windows' "cancelled by user" dismissal.
func TestOpenKubeconfigSearchPathDialogTreatsADismissedPickerAsNoSelection(t *testing.T) {
	setTestConfigEnv(t)
	app := newDesktopWorkspaceTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.DesktopShell.openFileDialog = func(*application.OpenFileDialogOptions) (string, error) {
		return "", errors.New("cancelled by user")
	}

	selected, err := app.DesktopShell.OpenKubeconfigSearchPathDialog()

	require.NoError(t, err)
	require.Empty(t, selected)
}

func TestApp_discoverKubeconfigs_noAutoSelection(t *testing.T) {
	setTestConfigEnv(t)
	// Setup temp directory with multiple kubeconfigs
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	err := os.MkdirAll(kubeDir, 0755)
	require.NoError(t, err)

	configPath := createTempKubeconfig(t, kubeDir, "config", "default-context")
	createTempKubeconfig(t, kubeDir, "test-config", "test-context")

	// Override home directory for kubeconfig expansion.
	t.Setenv("HOME", tempDir)

	app := newDesktopWorkspaceTestFixture(t)
	ctx := context.Background()

	// Setup app state (avoid startup which has runtime calls)
	setTestAppRuntimeReady(t, app.Lifecycle, ctx)
	app.Lifecycle.setupEnvironment()
	err = app.ClusterRuntime.discoverKubeconfigs()
	require.NoError(t, err)

	// Verify kubeconfigs were discovered but not auto-selected
	assert.True(t, app.Lifecycle.runtimeAvailable())
	assert.NoError(t, app.Lifecycle.CtxOrBackground().Err())
	assert.Len(t, app.ClusterRuntime.availableKubeconfigs, 2)
	assert.Empty(t, app.Workspace.selectedKubeconfigs) // No auto-selection

	// Verify default config is marked correctly
	foundDefault := false
	for _, kc := range app.ClusterRuntime.availableKubeconfigs {
		if kc.IsDefault {
			foundDefault = true
			assert.Equal(t, configPath, kc.Path)
		}
	}
	assert.True(t, foundDefault)
}
