package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeMultiContextKubeconfig(t *testing.T, path string, contexts []string) {
	t.Helper()

	if len(contexts) == 0 {
		contexts = []string{"default"}
	}

	current := contexts[0]
	content := "apiVersion: v1\nkind: Config\npreferences: {}\nclusters:\n- cluster:\n    insecure-skip-tls-verify: true\n    server: https://127.0.0.1:6443\n  name: test-cluster\nusers:\n- name: test-user\n  user:\n    token: test-token\ncontexts:\n"
	for _, ctx := range contexts {
		content += "- context:\n    cluster: test-cluster\n    user: test-user\n  name: " + ctx + "\n"
	}
	content += "current-context: " + current + "\n"

	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestKubeconfigWatcher_DetectsFileCreation(t *testing.T) {
	dir := t.TempDir()
	app := newWorkspaceCoordinatorTestFixture(t)

	var called atomic.Int32
	w, err := newKubeconfigWatcher(app.AppLogs.Logger(), func(_ []string) {
		called.Add(1)
	})
	require.NoError(t, err)
	defer w.stop()

	require.NoError(t, w.updateWatchedPaths([]watchedPath{{dir: dir}}))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new-config"), []byte("x"), 0o644))

	assert.Eventually(t, func() bool { return called.Load() > 0 }, 2*time.Second, 50*time.Millisecond)
}

func TestKubeconfigWatcher_FilenameFilter(t *testing.T) {
	dir := t.TempDir()
	app := newWorkspaceCoordinatorTestFixture(t)

	changesCh := make(chan []string, 4)
	w, err := newKubeconfigWatcher(app.AppLogs.Logger(), func(paths []string) {
		changesCh <- paths
	})
	require.NoError(t, err)
	defer w.stop()

	require.NoError(t, w.updateWatchedPaths([]watchedPath{{
		dir:         dir,
		filterFiles: map[string]struct{}{"target": {}},
	}}))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored"), []byte("x"), 0o644))
	time.Sleep(700 * time.Millisecond)
	select {
	case <-changesCh:
		t.Fatal("unexpected callback for ignored filename")
	default:
	}

	targetPath := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(targetPath, []byte("x"), 0o644))
	assert.Eventually(t, func() bool {
		select {
		case paths := <-changesCh:
			for _, p := range paths {
				if filepath.Clean(p) == filepath.Clean(targetPath) {
					return true
				}
			}
			return false
		default:
			return false
		}
	}, 2*time.Second, 50*time.Millisecond)
}

func TestKubeconfigWatcher_DebounceAccumulatesPaths(t *testing.T) {
	dir := t.TempDir()
	app := newWorkspaceCoordinatorTestFixture(t)

	changesCh := make(chan []string, 2)
	w, err := newKubeconfigWatcher(app.AppLogs.Logger(), func(paths []string) {
		changesCh <- paths
	})
	require.NoError(t, err)
	defer w.stop()

	require.NoError(t, w.updateWatchedPaths([]watchedPath{{dir: dir}}))

	fileA := filepath.Join(dir, "a")
	fileB := filepath.Join(dir, "b")
	require.NoError(t, os.WriteFile(fileA, []byte("1"), 0o644))
	require.NoError(t, os.WriteFile(fileB, []byte("2"), 0o644))

	var got []string
	assert.Eventually(t, func() bool {
		select {
		case got = <-changesCh:
			return len(got) >= 2
		default:
			return false
		}
	}, 2*time.Second, 50*time.Millisecond)
	assert.ElementsMatch(t, []string{filepath.Clean(fileA), filepath.Clean(fileB)}, got)
}

func TestApp_HandleKubeconfigChange_ContextRemovedDeselectsOnlyAffectedFromSameFile(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.sessions.seedClients(make(map[string]*clusterClients))
	app.Refresh.resourceProjection.sessions.replaceAllRefresh(make(map[string]*system.Subsystem))
	app.Refresh.resourceProjection.sessions.seedCatalogs(make(map[string]*objectCatalogEntry))
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})
	setRefreshServiceReadyForTest(app.Refresh)
	setRefreshRuntimeContextForTest(app.Refresh, context.Background())
	app.Preferences.appSettings = getDefaultAppSettings()

	baseDir := t.TempDir()
	configPath := filepath.Join(baseDir, "shared-config")
	writeMultiContextKubeconfig(t, configPath, []string{"ctx-keep", "ctx-remove"})
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{configPath}))

	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.selectedKubeconfigs = []string{configPath + ":ctx-keep", configPath + ":ctx-remove"}
	app.Workspace.kubeconfigsMu.Unlock()
	app.Preferences.appSettings.SelectedKubeconfigs = []string{configPath + ":ctx-keep", configPath + ":ctx-remove"}

	keepMeta := clusterMetaForSelection(kubeconfigSelection{Path: configPath, Context: "ctx-keep"})
	removeMeta := clusterMetaForSelection(kubeconfigSelection{Path: configPath, Context: "ctx-remove"})

	app.ClusterRuntime.sessions.seedClient(keepMeta.ID, &clusterClients{
		meta: keepMeta,
		// Use a different client path in this unit test so the "kept" cluster is not
		// marked as affected and the watcher does not trigger a real rebuild/auth flow.
		// The regression we care about here is path+context deselection from the
		// selected list when multiple selections share one kubeconfig file.
		kubeconfigPath:    filepath.Join(baseDir, "other-config"),
		kubeconfigContext: "ctx-keep",
	})
	app.ClusterRuntime.sessions.seedClient(removeMeta.ID, &clusterClients{
		meta:              removeMeta,
		kubeconfigPath:    configPath,
		kubeconfigContext: "ctx-remove",
	})
	app.Refresh.resourceProjection.sessions.replaceRefresh(keepMeta.ID, &system.Subsystem{})
	app.Refresh.resourceProjection.sessions.replaceRefresh(removeMeta.ID, &system.Subsystem{})

	// Remove only one context from the shared file.
	writeMultiContextKubeconfig(t, configPath, []string{"ctx-keep"})
	app.Workspace.handleKubeconfigChange([]string{configPath})
	require.True(t, app.Workspace.waitForSelectionMutationIdle(5*time.Second))

	selected := app.Workspace.GetSelectedKubeconfigs()
	assert.Equal(t, []string{configPath + ":ctx-keep"}, selected)
	_, removedStillPresent := app.ClusterRuntime.snapshotClusterClients()[removeMeta.ID]
	assert.False(t, removedStillPresent)
	_, keptStillPresent := app.ClusterRuntime.snapshotClusterClients()[keepMeta.ID]
	assert.True(t, keptStillPresent)
}

func TestApp_HandleKubeconfigChange_TransientInvalidWriteDoesNotDeselect(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.sessions.seedClients(make(map[string]*clusterClients))
	app.Refresh.resourceProjection.sessions.replaceAllRefresh(make(map[string]*system.Subsystem))
	app.Refresh.resourceProjection.sessions.seedCatalogs(make(map[string]*objectCatalogEntry))
	app.Preferences.appSettings = getDefaultAppSettings()

	baseDir := t.TempDir()
	configDir := filepath.Join(baseDir, "configs")
	require.NoError(t, os.MkdirAll(configDir, 0o755))
	configPath := filepath.Join(configDir, "watched")
	writeMultiContextKubeconfig(t, configPath, []string{"ctx"})
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{configPath}))

	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.selectedKubeconfigs = []string{configPath + ":ctx"}
	app.Workspace.kubeconfigsMu.Unlock()
	app.Preferences.appSettings.SelectedKubeconfigs = []string{configPath + ":ctx"}

	meta := clusterMetaForSelection(kubeconfigSelection{Path: configPath, Context: "ctx"})
	app.ClusterRuntime.sessions.seedClient(meta.ID, &clusterClients{
		meta:              meta,
		kubeconfigPath:    configPath,
		kubeconfigContext: "ctx",
	})

	// Simulate an editor intermediate write that leaves the file temporarily invalid.
	require.NoError(t, os.WriteFile(configPath, []byte("not: valid: yaml: ["), 0o644))
	app.Workspace.handleKubeconfigChange([]string{configPath})
	require.True(t, app.Workspace.waitForSelectionMutationIdle(5*time.Second))

	assert.Equal(t, []string{configPath + ":ctx"}, app.Workspace.GetSelectedKubeconfigs())
	_, stillPresent := app.ClusterRuntime.snapshotClusterClients()[meta.ID]
	assert.True(t, stillPresent)
}

func TestInspectKubeconfigFileClassifiesDiskState(t *testing.T) {
	baseDir := t.TempDir()
	missing := inspectKubeconfigFile(filepath.Join(baseDir, "missing"))
	require.True(t, missing.missing)

	directory := inspectKubeconfigFile(baseDir)
	require.ErrorContains(t, directory.loadErr, "path is a directory")

	invalidPath := filepath.Join(baseDir, "invalid")
	require.NoError(t, os.WriteFile(invalidPath, []byte("not: valid: ["), 0o600))
	require.Error(t, inspectKubeconfigFile(invalidPath).loadErr)

	validPath := filepath.Join(baseDir, "valid")
	writeMultiContextKubeconfig(t, validPath, []string{"ctx-a", "ctx-b"})
	valid := inspectKubeconfigFile(validPath)
	require.NoError(t, valid.loadErr)
	require.Contains(t, valid.contexts, "ctx-a")
	require.Contains(t, valid.contexts, "ctx-b")

	inspector := kubeconfigFileInspector{cache: make(map[string]kubeconfigFileInspection)}
	first := inspector.inspect(validPath)
	require.NoError(t, os.WriteFile(validPath, []byte("invalid: ["), 0o600))
	second := inspector.inspect(validPath)
	require.Equal(t, first.contexts, second.contexts, "one watcher event must inspect each file once")
}

func TestClassifyChangedKubeconfigClusterCoversEveryDisposition(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := kubeconfigSelection{Path: "/tmp/config", Context: "ctx-a"}
	inspector := &kubeconfigFileInspector{cache: map[string]kubeconfigFileInspection{
		kubeconfigPathKey(selection.Path): {loadErr: os.ErrPermission},
	}}

	require.Equal(t, changedKubeconfigReconnect, app.Workspace.classifyChangedKubeconfig(
		selection,
		map[kubeconfigSelectionKey]struct{}{newKubeconfigSelectionKey(selection.Path, selection.Context): {}},
		inspector,
	))
	require.Equal(t, changedKubeconfigKeep, app.Workspace.classifyChangedKubeconfig(selection, nil, inspector))
	require.Equal(t, changedKubeconfigDeselect, app.Workspace.classifyInspectedKubeconfig("ctx-a", kubeconfigFileInspection{missing: true}))
	require.Equal(t, changedKubeconfigReconnect, app.Workspace.classifyInspectedKubeconfig("ctx-a", kubeconfigFileInspection{
		contexts: map[string]struct{}{"ctx-a": {}},
	}))
	require.Equal(t, changedKubeconfigDeselect, app.Workspace.classifyInspectedKubeconfig("ctx-a", kubeconfigFileInspection{
		contexts: map[string]struct{}{"ctx-b": {}},
	}))
}

// A cluster whose kubeconfig is gone must close, even while the data services of
// another open cluster cannot start.
func TestDeselectClustersDoesNotDependOnOtherClusters(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.sessions.seedClients(make(map[string]*clusterClients))

	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.selectedKubeconfigs = []string{"/path/a:ctx-a", "/path/b:ctx-b"}
	app.Workspace.kubeconfigsMu.Unlock()

	app.ClusterRuntime.sessions.seedClient(clusterIDOf("/path/a:ctx-a"), &clusterClients{
		meta:              ClusterMeta{ID: clusterIDOf("/path/a:ctx-a"), Name: "a"},
		kubeconfigPath:    "/path/a",
		kubeconfigContext: "ctx-a",
	})
	app.ClusterRuntime.sessions.seedClient(clusterIDOf("/path/b:ctx-b"), &clusterClients{
		meta:              ClusterMeta{ID: clusterIDOf("/path/b:ctx-b"), Name: "b"},
		kubeconfigPath:    "/path/b",
		kubeconfigContext: "ctx-b",
	})
	app.Preferences.appSettings = &AppSettings{SelectedKubeconfigs: []string{"/path/a:ctx-a", "/path/b:ctx-b"}}

	originalBuilder := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(context.Context, system.Config) (*system.Subsystem, error) {
		return nil, errors.New("the other cluster cannot start")
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = originalBuilder })

	app.Workspace.selectionMutationMu.Lock()
	app.Workspace.deselectClusters([]string{clusterIDOf("/path/b:ctx-b")})
	app.Workspace.selectionMutationMu.Unlock()

	require.Equal(t, []string{"/path/a:ctx-a"}, app.Workspace.GetSelectedKubeconfigs())
	require.NotNil(t, app.ClusterRuntime.clusterClientsForID(clusterIDOf("/path/a:ctx-a")))
	require.Nil(t, app.ClusterRuntime.clusterClientsForID(clusterIDOf("/path/b:ctx-b")))
	require.Equal(t, []string{"/path/a:ctx-a"}, app.Preferences.appSettings.SelectedKubeconfigs)
}

func TestKubeconfigWatcherMergedSearchPathsPreserveFilenameAdmission(t *testing.T) {
	for _, fullDirectoryFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(fullDirectoryFirst), func(t *testing.T) {
			dir := t.TempDir()
			first := filepath.Join(dir, "first")
			second := filepath.Join(dir, "second.bak")
			directories := make(map[string]*kubeconfigWatchDirectory)
			if fullDirectoryFirst {
				mergeKubeconfigWatchDirectory(directories, dir)
			}
			mergeKubeconfigWatchDirectory(directories, first)
			mergeKubeconfigWatchDirectory(directories, second)
			watcher := &kubeconfigWatcher{}
			watcher.replaceWatchedPaths(mergeWatchedPaths(kubeconfigWatchedPaths(directories)))
			require.True(t, watcher.acceptsEventPath(first))
			require.Equal(t, !fullDirectoryFirst, watcher.acceptsEventPath(second), "explicit files bypass directory filename heuristics")
			require.Equal(t, fullDirectoryFirst, watcher.acceptsEventPath(filepath.Join(dir, "third")))

			mergeKubeconfigWatchDirectory(directories, dir)
			watcher.replaceWatchedPaths(mergeWatchedPaths(kubeconfigWatchedPaths(directories)))
			require.True(t, watcher.acceptsEventPath(filepath.Join(dir, "third")))
			require.False(t, watcher.acceptsEventPath(second), "whole-directory watches retain filename heuristics")
		})
	}
}

// A folder can only be watched while the app may still open files. Discovery
// must go on without the watcher.
func TestKubeconfigDiscoveryRunsWithoutAWatcher(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	require.NoError(t, app.ClusterRuntime.startKubeconfigWatcher())
	t.Cleanup(app.ClusterRuntime.stopKubeconfigWatcher)
	original := newFSWatcher
	newFSWatcher = func() (*fsnotify.Watcher, error) { return nil, errors.New("too many open files") }
	t.Cleanup(func() { newFSWatcher = original })
	watcher := app.ClusterRuntime.currentKubeconfigWatcher()
	watcher.mu.Lock()
	watcher.directoryLost = true
	watcher.mu.Unlock()

	dir := filepath.Join(os.Getenv("HOME"), ".kube")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	writeMultiContextKubeconfig(t, filepath.Join(dir, "config"), []string{"found"})
	require.NoError(t, app.ClusterRuntime.refreshKubeconfigDiscoveryAndWatch())
	require.Equal(t, 1, app.ClusterRuntime.availableKubeconfigCount())
}

// Discovery can still be running when the app quits.
func TestStoppedKubeconfigWatcherOpensNoOther(t *testing.T) {
	watcher, err := newKubeconfigWatcher(nil, func([]string) {})
	require.NoError(t, err)
	watcher.directoryLost = true
	watcher.stop()
	opened := 0
	original := newFSWatcher
	newFSWatcher = func() (*fsnotify.Watcher, error) { opened++; return original() }
	t.Cleanup(func() { newFSWatcher = original })
	require.NoError(t, watcher.updateWatchedPaths([]watchedPath{{dir: t.TempDir()}}))
	require.Zero(t, opened, "nothing would close it")
}

// Windows reports a write to a folder whenever a file in it changes. Taking that
// for a replaced folder would reconnect every cluster whose file is in it.
func TestKubeconfigWatcherIgnoresWritesToAFolder(t *testing.T) {
	root := t.TempDir()
	folder, file := filepath.Join(root, "clusters"), filepath.Join(root, "config")
	require.NoError(t, os.Mkdir(folder, 0o755))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	watcher, err := newKubeconfigWatcher(nil, func([]string) {})
	require.NoError(t, err)
	t.Cleanup(watcher.stop)
	require.NoError(t, watcher.updateWatchedPaths([]watchedPath{{dir: root}, {dir: folder}}))
	require.False(t, watcher.acceptsEvent(fsnotify.Event{Name: folder, Op: fsnotify.Write}))
	require.True(t, watcher.acceptsEvent(fsnotify.Event{Name: folder, Op: fsnotify.Create}))
	require.True(t, watcher.acceptsEvent(fsnotify.Event{Name: file, Op: fsnotify.Write}))
}

// Taking away and restoring the right to read a kubeconfig changes no content, but what
// the app may do with it. The app reads the file in turn, which must not count as one.
func TestKubeconfigWatcherReportsAPermissionChangeOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	writeMultiContextKubeconfig(t, path, []string{"alpha"})
	changes := make(chan []string, 8)
	w, err := newKubeconfigWatcher(nil, func(paths []string) {
		_, _ = os.ReadFile(path)
		changes <- paths
	})
	require.NoError(t, err)
	defer w.stop()
	require.NoError(t, w.updateWatchedPaths([]watchedPath{{dir: filepath.Dir(path)}}))

	for _, mode := range []os.FileMode{0o000, 0o600} {
		require.NoError(t, os.Chmod(path, mode))
		select {
		case paths := <-changes:
			require.Equal(t, []string{path}, paths)
		case <-time.After(3 * time.Second):
			t.Fatalf("no change reported for mode %o", mode)
		}
	}
	select {
	case paths := <-changes:
		t.Fatalf("reading the file counted as a change of %v", paths)
	case <-time.After(3 * config.KubeconfigWatcherDebounceInterval):
	}
}
