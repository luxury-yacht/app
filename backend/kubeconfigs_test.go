package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Fixtures install an entire list at once. Windows can edit only a single path.
func (a *WorkspaceCoordinator) SetKubeconfigSearchPaths(paths []string) error {
	return a.runPreemptingSelectionMutation("set-kubeconfig-search-paths", func(*selectionMutation) error {
		return a.saveKubeconfigSearchPaths(paths)
	})
}

func TestOpenKubeconfigSearchPathDialogUsesWailsDirectoryOptions(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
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
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.DesktopShell.openFileDialog = func(*application.OpenFileDialogOptions) (string, error) {
		return "", errors.New("cancelled by user")
	}

	selected, err := app.DesktopShell.OpenKubeconfigSearchPathDialog()

	require.NoError(t, err)
	require.Empty(t, selected)
}

// createTempKubeconfig creates a temporary kubeconfig file for testing
func createTempKubeconfig(t *testing.T, dir, filename, context string) string {
	// Use insecure-skip-tls-verify instead of invalid certificate
	kubeconfigContent := `apiVersion: v1
clusters:
- cluster:
    insecure-skip-tls-verify: true
    server: https://127.0.0.1:6443
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: test-user
  name: ` + context + `
current-context: ` + context + `
kind: Config
preferences: {}
users:
- name: test-user
  user:
    token: test-token
`

	configPath := filepath.Join(dir, filename)
	err := os.WriteFile(configPath, []byte(kubeconfigContent), 0644)
	require.NoError(t, err)
	return configPath
}

// hasKubeconfig returns true when a matching path/context entry exists.
func hasKubeconfig(configs []KubeconfigInfo, path string, context string) bool {
	for _, config := range configs {
		if config.Path == path && config.Context == context {
			return true
		}
	}
	return false
}

// findKubeconfig returns the matching entry (or nil) so tests can inspect fields.
func findKubeconfig(configs []KubeconfigInfo, path string, context string) *KubeconfigInfo {
	for i := range configs {
		if configs[i].Path == path && configs[i].Context == context {
			return &configs[i]
		}
	}
	return nil
}

func TestAppendKubeconfigFromFileMarksInvalidContexts(t *testing.T) {
	dir := t.TempDir()
	// "valid-ctx" references an existing cluster+user; "broken-ctx" references a
	// cluster that is not defined in the file, so clientcmd.ConfirmUsable fails.
	content := `apiVersion: v1
clusters:
- cluster:
    insecure-skip-tls-verify: true
    server: https://127.0.0.1:6443
  name: good-cluster
contexts:
- context:
    cluster: good-cluster
    user: good-user
  name: valid-ctx
- context:
    cluster: missing-cluster
    user: good-user
  name: broken-ctx
kind: Config
preferences: {}
users:
- name: good-user
  user:
    token: test-token
`
	path := filepath.Join(dir, "multi-config")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.appendKubeconfigFromFile(path, "multi-config", "", false, map[string]struct{}{})

	valid := findKubeconfig(app.ClusterRuntime.availableKubeconfigs, path, "valid-ctx")
	require.NotNil(t, valid, "expected valid-ctx to be discovered")
	assert.False(t, valid.Invalid, "valid-ctx references an existing cluster and user")
	assert.Empty(t, valid.InvalidReason)

	broken := findKubeconfig(app.ClusterRuntime.availableKubeconfigs, path, "broken-ctx")
	require.NotNil(t, broken, "expected broken-ctx to be discovered")
	assert.True(t, broken.Invalid, "broken-ctx references a missing cluster")
	assert.NotEmpty(t, broken.InvalidReason)
}

// kubectl reads relative paths from the folder of the kubeconfig, whichever folder
// it runs in. A context that the app marks invalid cannot be opened.
func TestRelativeFilePathsInAKubeconfigStartAtItsFolder(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "certs"), 0o700))
	for _, name := range []string{"ca.crt", "me.crt", "me.key"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "certs", name), testCertificate(t), 0o600))
	}
	path := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters:
- name: cluster
  cluster: {server: "https://127.0.0.1:6443", certificate-authority: certs/ca.crt}
- name: missing-ca
  cluster: {server: "https://127.0.0.1:6443", certificate-authority: certs/gone.crt}
users:
- name: user
  user: {client-certificate: certs/me.crt, client-key: ./certs/me.key}
contexts:
- name: complete
  context: {cluster: cluster, user: user}
- name: missing-ca
  context: {cluster: missing-ca, user: user}
`), 0o600))

	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.appendKubeconfigFromFile(path, "config", "", false, map[string]struct{}{})

	complete := findKubeconfig(app.ClusterRuntime.availableKubeconfigs, path, "complete")
	require.NotNil(t, complete)
	assert.False(t, complete.Invalid, complete.InvalidReason)
	missing := findKubeconfig(app.ClusterRuntime.availableKubeconfigs, path, "missing-ca")
	require.NotNil(t, missing)
	assert.True(t, missing.Invalid)
	assert.Contains(t, missing.InvalidReason, filepath.Join(dir, "certs", "gone.crt"), "the reason names the file to look for")
}

func TestApp_discoverKubeconfigs(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T) (string, func())
		expectError bool
		expectedLen int
	}{
		{
			name: "discover multiple kubeconfigs",
			setup: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				kubeDir := filepath.Join(tempDir, ".kube")
				err := os.MkdirAll(kubeDir, 0755)
				require.NoError(t, err)

				// Create test kubeconfig files
				createTempKubeconfig(t, kubeDir, "config", "default-context")
				createTempKubeconfig(t, kubeDir, "test-config", "test-context")
				createTempKubeconfig(t, kubeDir, ".kubeconfig", "hidden-context")

				// Create an invalid file that should be skipped
				invalidPath := filepath.Join(kubeDir, "invalid.txt")
				err = os.WriteFile(invalidPath, []byte("not a kubeconfig"), 0644)
				require.NoError(t, err)

				return tempDir, func() {}
			},
			expectError: false,
			expectedLen: 3,
		},
		{
			name: "no kube directory",
			setup: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				return tempDir, func() {}
			},
			expectError: false,
			expectedLen: 0,
		},
		{
			name: "empty kube directory",
			setup: func(t *testing.T) (string, func()) {
				tempDir := t.TempDir()
				kubeDir := filepath.Join(tempDir, ".kube")
				err := os.MkdirAll(kubeDir, 0755)
				require.NoError(t, err)
				return tempDir, func() {}
			},
			expectError: false,
			expectedLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTestConfigEnv(t)
			homeDir, cleanup := tt.setup(t)
			defer cleanup()

			// Temporarily override home directory for kubeconfig expansion.
			t.Setenv("HOME", homeDir)

			app := newWorkspaceCoordinatorTestFixture(t)
			err := app.ClusterRuntime.discoverKubeconfigs()

			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Len(t, app.ClusterRuntime.availableKubeconfigs, tt.expectedLen)

				if tt.expectedLen > 0 {
					// Check that default config is marked as default
					foundDefault := false
					for _, kc := range app.ClusterRuntime.availableKubeconfigs {
						if kc.Name == "config" {
							assert.True(t, kc.IsDefault)
							foundDefault = true
						}
						assert.NotEmpty(t, kc.Path)
						assert.NotEmpty(t, kc.Context)
					}
					if tt.expectedLen >= 3 { // Only check if we expect the default config
						assert.True(t, foundDefault, "Should have found default kubeconfig")
					}
				}
			}
		})
	}
}

// TestAppendKubeconfigFromFileAcceptsMissingExecHelper pins the target contract:
// kubeconfig discovery validates by parsing YAML only and must accept a kubeconfig
// whose user declares an exec credential plugin, even when that helper binary does
// not exist. Discovery must never require a provider binary to be installed.
func TestAppendKubeconfigFromFileAcceptsMissingExecHelper(t *testing.T) {
	dir := t.TempDir()
	content := `apiVersion: v1
clusters:
- cluster:
    insecure-skip-tls-verify: true
    server: https://127.0.0.1:6443
  name: exec-cluster
contexts:
- context:
    cluster: exec-cluster
    user: exec-user
  name: exec-context
current-context: exec-context
kind: Config
preferences: {}
users:
- name: exec-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: definitely-missing-helper
`
	path := filepath.Join(dir, "exec-config")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.appendKubeconfigFromFile(path, "exec-config", "", false, map[string]struct{}{})

	require.True(t, hasKubeconfig(app.ClusterRuntime.availableKubeconfigs, path, "exec-context"),
		"discovery must accept a kubeconfig whose user.exec.command helper is missing")
}

func TestApp_GetKubeconfigs(t *testing.T) {
	setTestConfigEnv(t)
	// Setup temp directory with kubeconfig
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	err := os.MkdirAll(kubeDir, 0755)
	require.NoError(t, err)
	createTempKubeconfig(t, kubeDir, "config", "default-context")

	// Override home directory for kubeconfig expansion.
	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)

	// Test that GetKubeconfigs discovers configs if not already done
	result, err := app.ClusterRuntime.GetKubeconfigs()
	assert.NoError(t, err)
	configs := result.Kubeconfigs
	assert.Len(t, configs, 1)
	assert.Equal(t, "config", configs[0].Name)
	assert.True(t, configs[0].IsDefault)

	// Test that subsequent calls return cached results
	result2, err := app.ClusterRuntime.GetKubeconfigs()
	assert.NoError(t, err)
	assert.Equal(t, result, result2)
}

func TestApp_GetKubeconfigsReportsMissingSearchPathsAsEmptyState(t *testing.T) {
	setTestConfigEnv(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	result, err := app.ClusterRuntime.GetKubeconfigs()

	require.NoError(t, err)
	assert.Empty(t, result.Kubeconfigs)
	assert.Equal(t, KubeconfigDiscoveryStateSearchPathsMissing, result.State)
}

func TestApp_GetKubeconfigsReportsNoConfiguredSearchPathsAsEmptyState(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	settings.Kubeconfig.SearchPaths = []string{}
	require.NoError(t, app.Preferences.saveSettingsFile(settings))

	result, err := app.ClusterRuntime.GetKubeconfigs()

	require.NoError(t, err)
	assert.Empty(t, result.Kubeconfigs)
	assert.Equal(t, KubeconfigDiscoveryStateSearchPathsMissing, result.State)
}

func TestApp_GetKubeconfigsReportsEmptySearchPathsAsNoKubeconfigs(t *testing.T) {
	setTestConfigEnv(t)
	homeDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(homeDir, ".kube"), 0o755))
	t.Setenv("HOME", homeDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	result, err := app.ClusterRuntime.GetKubeconfigs()

	require.NoError(t, err)
	assert.Empty(t, result.Kubeconfigs)
	assert.Equal(t, KubeconfigDiscoveryStateNoKubeconfigs, result.State)
	assert.Equal(t, []string{"~/.kube"}, result.SearchPaths)
}

func TestNormalizeKubeconfigSearchPathsDedupesResolvedPaths(t *testing.T) {
	setTestConfigEnv(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	paths := []string{
		"~/config",
		filepath.Join(homeDir, "config"),
		"  ",
	}

	normalized := normalizeKubeconfigSearchPaths(paths)
	require.Equal(t, []string{"~/config"}, normalized)
}

func TestNormalizeKubeconfigSearchPathsWindowsCaseInsensitive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only path normalization")
	}

	paths := []string{
		`C:\Users\Example\.kube`,
		`c:\Users\Example\.kube`,
		`C:/Users/Example/.kube`,
	}

	normalized := normalizeKubeconfigSearchPaths(paths)
	require.Len(t, normalized, 1)
	require.Contains(t, normalized, `C:\Users\Example\.kube`)
}

func TestNormalizeKubeconfigSearchPathsMixedFilesAndDirs(t *testing.T) {
	setTestConfigEnv(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	dirName := "configs"
	fileName := "config"
	dirPath := filepath.Join(homeDir, dirName)
	require.NoError(t, os.MkdirAll(dirPath, 0o755))
	filePath := filepath.Join(homeDir, fileName)
	require.NoError(t, os.WriteFile(filePath, []byte("data"), 0o644))

	paths := []string{
		filepath.Join("~", dirName),
		dirPath,
		filepath.Join("~", fileName),
		filePath,
	}

	normalized := normalizeKubeconfigSearchPaths(paths)
	require.Equal(
		t,
		[]string{filepath.Join("~", dirName), filepath.Join("~", fileName)},
		normalized,
	)
}

func TestApp_GetKubeconfigSearchPathsDefaults(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	paths, err := app.Preferences.KubeconfigSearchPaths()
	require.NoError(t, err)
	require.Equal(t, defaultKubeconfigSearchPaths(), paths)
}

func TestKubeconfigFolderEditsKeepChangesMadeWhilePickingAnotherFolder(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	first, peer, mine := t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{first}))
	// Both windows started with just the first directory.
	require.NoError(t, app.Workspace.SetKubeconfigSearchPath(peer, true))
	require.NoError(t, app.Workspace.SetKubeconfigSearchPath(mine, true))
	paths, err := app.Preferences.KubeconfigSearchPaths()
	require.NoError(t, err)
	require.Equal(t, []string{first, peer, mine}, paths)
	require.NoError(t, app.Workspace.SetKubeconfigSearchPath(first, false))
	require.NoError(t, app.Workspace.SetKubeconfigSearchPath(first, false))
	require.NoError(t, app.Workspace.SetKubeconfigSearchPath(mine, false))
	require.Error(t, app.Workspace.SetKubeconfigSearchPath(peer, false))
	discovery, err := app.ClusterRuntime.GetKubeconfigs()
	require.NoError(t, err)
	require.Equal(t, []string{peer}, discovery.SearchPaths)
}

func TestApp_SetKubeconfigSearchPathsPersistsAndDiscovers(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	baseDir := t.TempDir()
	dirPath := filepath.Join(baseDir, "configs")
	require.NoError(t, os.MkdirAll(dirPath, 0o755))
	dirConfigPath := createTempKubeconfig(t, dirPath, "config", "dir-context")

	fileOnlyDir := filepath.Join(baseDir, "explicit")
	require.NoError(t, os.MkdirAll(fileOnlyDir, 0o755))
	fileOnlyPath := createTempKubeconfig(t, fileOnlyDir, "custom-config", "file-context")

	paths := []string{dirPath, "  ", fileOnlyPath, dirPath}
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths(paths))

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, []string{dirPath, fileOnlyPath}, settings.Kubeconfig.SearchPaths)

	require.NotEmpty(t, app.ClusterRuntime.availableKubeconfigs)
	assert.True(t, hasKubeconfig(app.ClusterRuntime.availableKubeconfigs, dirConfigPath, "dir-context"))
	assert.True(t, hasKubeconfig(app.ClusterRuntime.availableKubeconfigs, fileOnlyPath, "file-context"))
}

func TestApp_SetKubeconfigSearchPathsPrunesSelectionsFromRemovedPaths(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Preferences.appSettings = getDefaultAppSettings()
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})
	setRefreshServiceReadyForTest(app.Refresh)
	setRefreshRuntimeContextForTest(app.Refresh, context.Background())

	baseDir := t.TempDir()
	dirA := filepath.Join(baseDir, "configs-a")
	dirB := filepath.Join(baseDir, "configs-b")
	require.NoError(t, os.MkdirAll(dirA, 0o755))
	require.NoError(t, os.MkdirAll(dirB, 0o755))

	configA := createTempKubeconfig(t, dirA, "cluster-a", "ctx-a")
	configB := createTempKubeconfig(t, dirB, "cluster-b", "ctx-b")

	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{dirA, dirB}))

	selectionA := configA + ":ctx-a"
	selectionB := configB + ":ctx-b"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.selectedKubeconfigs = []string{selectionA, selectionB}
	app.Workspace.kubeconfigsMu.Unlock()
	app.Preferences.appSettings.SelectedKubeconfigs = []string{selectionA, selectionB}

	metaA := clusterMetaForSelection(kubeconfigSelection{Path: configA, Context: "ctx-a"})
	metaB := clusterMetaForSelection(kubeconfigSelection{Path: configB, Context: "ctx-b"})

	app.ClusterRuntime.sessions.seedClient(metaA.ID, &clusterClients{
		meta:              metaA,
		kubeconfigPath:    configA,
		kubeconfigContext: "ctx-a",
	})
	app.ClusterRuntime.sessions.seedClient(metaB.ID, &clusterClients{
		meta:              metaB,
		kubeconfigPath:    configB,
		kubeconfigContext: "ctx-b",
	})
	app.Refresh.resourceProjection.sessions.replaceRefresh(metaA.ID, &system.Subsystem{})
	app.Refresh.resourceProjection.sessions.replaceRefresh(metaB.ID, &system.Subsystem{})

	app.Workspace.workspaceSelectionsMu.Lock()
	app.Workspace.setWorkspaceSelectionsLocked("reader", []string{selectionB})
	app.Workspace.setWorkspaceSelectionsLocked("other", []string{selectionA, selectionB})
	app.Workspace.workspaceSelectionsMu.Unlock()
	app.Refresh.SetWindowVisibleCluster("reader", metaB.ID)
	app.Refresh.SetWindowVisibleCluster("other", metaA.ID, metaB.ID)

	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{dirA}))

	reader := app.Workspace.GetClusterWorkspaceStateForWindow("reader")
	assert.Empty(t, reader.SelectedKubeconfigs)
	assert.Empty(t, reader.VisibleClusterID)
	assert.Equal(t, metaA.ID, app.Workspace.GetClusterWorkspaceStateForWindow("other").VisibleClusterID)
	app.Refresh.governorMu.Lock()
	assert.NotContains(t, app.Refresh.comparedClustersLocked(), metaB.ID)
	app.Refresh.governorMu.Unlock()

	assert.Equal(t, []string{selectionA}, app.Workspace.GetSelectedKubeconfigs())
	require.NotNil(t, app.Preferences.appSettings)
	assert.Equal(t, []string{selectionA}, app.Preferences.appSettings.SelectedKubeconfigs)

	_, kept := app.ClusterRuntime.snapshotClusterClients()[metaA.ID]
	assert.True(t, kept)
	_, removed := app.ClusterRuntime.snapshotClusterClients()[metaB.ID]
	assert.False(t, removed)

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	assert.Equal(t, []string{dirA}, settings.Kubeconfig.SearchPaths)
}

func TestApp_SetKubeconfigSearchPathsRejectsEmptyList(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)

	err := app.Workspace.SetKubeconfigSearchPaths([]string{" ", ""})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one kubeconfig search path is required")

	settings, loadErr := app.Preferences.loadSettingsFile()
	require.NoError(t, loadErr)
	assert.Equal(t, defaultKubeconfigSearchPaths(), settings.Kubeconfig.SearchPaths)
}

func TestApp_GetSelectedKubeconfigs(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	assert.Empty(t, app.Workspace.GetSelectedKubeconfigs())

	app.Workspace.selectedKubeconfigs = []string{"/path/one:ctx", "/path/two:other"}
	assert.Equal(t, []string{"/path/one:ctx", "/path/two:other"}, app.Workspace.GetSelectedKubeconfigs())
}

// stubDataServices lets a cluster that does not exist start its data services.
func stubDataServices(t *testing.T) {
	t.Helper()
	original := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(context.Context, system.Config) (*system.Subsystem, error) {
		return &system.Subsystem{Manager: refresh.NewManager(nil, nil, nil, nil, nil)}, nil
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = original })
}

func TestApp_SetKubeconfig(t *testing.T) {
	setTestConfigEnv(t)
	stubDataServices(t)
	// Setup temp directory with kubeconfig
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	err := os.MkdirAll(kubeDir, 0755)
	require.NoError(t, err)

	configPath := createTempKubeconfig(t, kubeDir, "config", "default-context")
	testConfigPath := createTempKubeconfig(t, kubeDir, "test-config", "test-context")

	// Override home directory for kubeconfig expansion.
	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())

	// Discover kubeconfigs first
	err = app.ClusterRuntime.discoverKubeconfigs()
	require.NoError(t, err)

	tests := []struct {
		name           string
		kubeconfigPath string
		expectError    bool
		errorContains  string
	}{
		{
			name:           "set valid kubeconfig - validation only",
			kubeconfigPath: configPath + ":default-context",
			expectError:    false,
		},
		{
			name:           "set another valid kubeconfig - validation only",
			kubeconfigPath: testConfigPath + ":test-context",
			expectError:    false,
		},
		{
			name:           "set non-existent kubeconfig",
			kubeconfigPath: "/non/existent/path:nonexistent-context",
			expectError:    true,
			errorContains:  "kubeconfig context not found",
		},
		{
			name: "set invalid kubeconfig",
			kubeconfigPath: func() string {
				invalidPath := filepath.Join(kubeDir, "invalid")
				os.WriteFile(invalidPath, []byte("invalid content"), 0644)
				// Add to available configs to test validation
				app.ClusterRuntime.availableKubeconfigs = append(app.ClusterRuntime.availableKubeconfigs, KubeconfigInfo{
					Name:    "invalid",
					Path:    invalidPath,
					Context: "invalid-context",
				})
				return invalidPath + ":invalid-context"
			}(),
			expectError:   true,
			errorContains: "failed to build config from",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := app.Workspace.SetKubeconfig(tt.kubeconfigPath)

			if tt.expectError {
				assert.Error(t, err)
				if tt.errorContains != "" {
					assert.Contains(t, err.Error(), tt.errorContains)
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, []string{tt.kubeconfigPath}, app.Workspace.selectedKubeconfigs)
			}
			// Serialize teardown with auth/watcher mutation paths under race mode.
			app.Workspace.selectionMutationMu.Lock()
			app.Refresh.teardownRefreshSubsystem()
			app.Workspace.selectionMutationMu.Unlock()
		})
	}
}

func TestApp_SetSelectedKubeconfigs(t *testing.T) {
	setTestConfigEnv(t)
	stubDataServices(t)
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	require.NoError(t, os.MkdirAll(kubeDir, 0755))

	configPath := createTempKubeconfig(t, kubeDir, "config", "default-context")
	testConfigPath := createTempKubeconfig(t, kubeDir, "test-config", "test-context")

	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Workspace.kubeClientInitializer = func(context.Context) error { return nil }

	require.NoError(t, app.ClusterRuntime.discoverKubeconfigs())

	selections := []string{configPath + ":default-context", testConfigPath + ":test-context"}
	require.NoError(t, app.Workspace.SetSelectedKubeconfigs(selections))

	assert.Equal(t, selections, app.Workspace.selectedKubeconfigs)
	assert.GreaterOrEqual(t, app.Workspace.selectionGeneration.Load(), uint64(1))
	require.NotNil(t, app.Preferences.appSettings)
	assert.Equal(t, selections, app.Preferences.appSettings.SelectedKubeconfigs)
	// Serialize teardown with auth/watcher mutation paths under race mode.
	app.Workspace.selectionMutationMu.Lock()
	app.Refresh.teardownRefreshSubsystem()
	app.Workspace.selectionMutationMu.Unlock()
}

func TestApp_SetSelectedKubeconfigsAllowsSameContextNameFromDifferentFiles(t *testing.T) {
	setTestConfigEnv(t)
	stubDataServices(t)
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	require.NoError(t, os.MkdirAll(kubeDir, 0755))

	configPath := createTempKubeconfig(t, kubeDir, "config", "same-context")
	testConfigPath := createTempKubeconfig(t, kubeDir, "test-config", "same-context")

	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Workspace.kubeClientInitializer = func(context.Context) error { return nil }

	require.NoError(t, app.ClusterRuntime.discoverKubeconfigs())

	// Same context name from different files should be allowed.
	selections := []string{configPath + ":same-context", testConfigPath + ":same-context"}
	err := app.Workspace.SetSelectedKubeconfigs(selections)
	require.NoError(t, err)
}

func TestApp_SetSelectedKubeconfigsRejectsDuplicateSelections(t *testing.T) {
	setTestConfigEnv(t)
	tempDir := t.TempDir()
	kubeDir := filepath.Join(tempDir, ".kube")
	require.NoError(t, os.MkdirAll(kubeDir, 0755))

	configPath := createTempKubeconfig(t, kubeDir, "config", "my-context")

	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Workspace.kubeClientInitializer = func(context.Context) error { return nil }

	require.NoError(t, app.ClusterRuntime.discoverKubeconfigs())

	// Exact same selection twice should be rejected.
	selections := []string{configPath + ":my-context", configPath + ":my-context"}
	err := app.Workspace.SetSelectedKubeconfigs(selections)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate selection")
}

func TestApp_SetSelectedKubeconfigsClearsSelection(t *testing.T) {
	setTestConfigEnv(t)
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Workspace.selectedKubeconfigs = []string{"/path/to/config:ctx"}

	require.NoError(t, app.Workspace.SetSelectedKubeconfigs(nil))
	assert.Empty(t, app.Workspace.selectedKubeconfigs)
	require.NotNil(t, app.Preferences.appSettings)
	assert.Empty(t, app.Preferences.appSettings.SelectedKubeconfigs)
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

	app := newWorkspaceCoordinatorTestFixture(t)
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
