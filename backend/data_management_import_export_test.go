//go:build !headless

package backend

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/appupdates"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func dataManagementFavorite(id, name string) Favorite {
	return Favorite{
		ID:        id,
		Name:      name,
		ViewType:  "global",
		View:      "attention",
		Namespace: "",
		Filters: FavoriteFilters{
			Kinds:      FavoriteFilterSelection{Mode: "all"},
			Namespaces: FavoriteFilterSelection{Mode: "all"},
			Clusters:   FavoriteFilterSelection{Mode: "all"},
		},
		TableState: FavoriteTableState{SortColumn: "name", SortDirection: "asc", ColumnVisibility: map[string]bool{}},
	}
}

func installDataManagementDialogs(t *testing.T, app *settingsEffectsTestFixture, savePath, openPath string) (*application.SaveFileDialogOptions, *application.OpenFileDialogOptions) {
	t.Helper()
	saveOptions := &application.SaveFileDialogOptions{}
	openOptions := &application.OpenFileDialogOptions{}
	app.DesktopShell.saveFileDialog = func(options *application.SaveFileDialogOptions) (string, error) {
		*saveOptions = *options
		return savePath, nil
	}
	app.DesktopShell.openFileDialog = func(options *application.OpenFileDialogOptions) (string, error) {
		*openOptions = *options
		return openPath, nil
	}
	return saveOptions, openOptions
}

func TestDataManagementDialogsDefaultToUserHomeDirectory(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	require.NotEmpty(t, home)

	exportPath := filepath.Join(t.TempDir(), "export.json")
	saveOptions, openOptions := installDataManagementDialogs(t, app, exportPath, "")

	_, err = app.DataManagement.exportDataFile("Export Data", "export.json", map[string]string{"data": "value"})
	require.NoError(t, err)
	_, _, err = app.DataManagement.chooseDataImportFile("Import Data")
	require.NoError(t, err)

	require.Equal(t, home, saveOptions.Directory)
	require.Equal(t, home, openOptions.Directory)
}

func TestExportSettingsExportsPreferencesAndSearchPathsOnly(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())

	settings := defaultSettingsFile()
	settings.Preferences.AppearanceMode = "dark"
	settings.Preferences.UseShortResourceNames = true
	settings.Kubeconfig.SearchPaths = []string{"/portable/kubeconfigs"}
	settings.Kubeconfig.Selected = []string{"/session/config:context"}
	settings.Kubeconfig.Active = "/session/config:context"
	settings.UI.ZoomLevel = 125
	settings.Clusters = map[string]settingsClusterSection{
		"cluster-a": {AllowedNamespaces: []string{"team-a"}},
	}
	require.NoError(t, app.Preferences.saveSettingsFile(settings))

	exportPath := filepath.Join(t.TempDir(), "settings-export.json")
	installDataManagementDialogs(t, app, exportPath, "")

	result, err := app.DataManagement.ExportSettings()
	require.NoError(t, err)
	require.False(t, result.Canceled)
	require.Equal(t, exportPath, result.Path)

	data, err := os.ReadFile(exportPath)
	require.NoError(t, err)
	var exported settingsDataFile
	require.NoError(t, json.Unmarshal(data, &exported))
	require.Equal(t, settingsDataFormat, exported.Format)
	require.Equal(t, settingsDataSchemaVersion, exported.SchemaVersion)
	require.Equal(t, "dark", exported.Preferences.AppearanceMode)
	require.True(t, exported.Preferences.UseShortResourceNames)
	require.Equal(t, []string{"/portable/kubeconfigs"}, exported.KubeconfigSearchPaths)

	var document map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &document))
	require.NotContains(t, document, "ui")
	require.NotContains(t, document, "clusters")
	require.NotContains(t, document, "attention")
	require.NotContains(t, document, "selectedKubeconfigs")
	require.NotContains(t, document, "persistence")
	require.NotContains(t, document, "telemetry")
	require.NotContains(t, string(data), "anonymizedId")
}

func TestImportSettingsReplacesPortableSettingsAndPreservesSessionState(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())

	current := defaultSettingsFile()
	current.Preferences.AppearanceMode = "dark"
	current.Kubeconfig.SearchPaths = []string{"/old/search"}
	current.Kubeconfig.Selected = []string{"/session/config:context"}
	current.Kubeconfig.Active = "/session/config:context"
	current.UI.ZoomLevel = 125
	current.Clusters = map[string]settingsClusterSection{
		"cluster-a": {AllowedNamespaces: []string{"team-a"}},
	}
	current.Attention = &settingsGlobalAttentionRules{FindingTypes: []string{"pod-restarts"}}
	require.NoError(t, app.Preferences.saveSettingsFile(current))
	ensurePreferencesLoaded(t, app.Preferences)

	persistencePath, err := app.UIState.getPersistenceFilePath()
	require.NoError(t, err)
	persistenceBefore := []byte(`{"schemaVersion":1,"updatedAt":"2026-01-01T00:00:00Z","clusterTabs":{"order":["cluster-a"]},"tables":{"gridtable":{"v1":{"pods":{"sort":"name"}}}}}`)
	require.NoError(t, os.WriteFile(persistencePath, persistenceBefore, 0o644))

	importDir := t.TempDir()
	imported := settingsDataFile{
		Format:        settingsDataFormat,
		SchemaVersion: settingsDataSchemaVersion,
		Preferences: settingsPreferences{
			AppearanceMode:           "light",
			UseShortResourceNames:    true,
			DimInactiveNamespaces:    boolPtr(false),
			ExclusiveNamespaces:      boolPtr(false),
			Refresh:                  &settingsRefresh{Auto: false, MetricsIntervalMs: 9000},
			GridTablePersistenceMode: "namespaced",
			DefaultTablePageSize:     100,
		},
		KubeconfigSearchPaths: []string{importDir},
	}
	importData, err := json.Marshal(imported)
	require.NoError(t, err)
	importPath := filepath.Join(t.TempDir(), "settings-import.json")
	require.NoError(t, os.WriteFile(importPath, importData, 0o600))
	installDataManagementDialogs(t, app, "", importPath)

	result, err := app.DataManagement.ImportSettings()
	require.NoError(t, err)
	require.False(t, result.Canceled)
	require.Equal(t, importPath, result.Path)

	saved, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, "light", saved.Preferences.AppearanceMode)
	require.True(t, saved.Preferences.UseShortResourceNames)
	require.False(t, *saved.Preferences.DimInactiveNamespaces)
	require.False(t, *saved.Preferences.ExclusiveNamespaces)
	require.False(t, saved.Preferences.Refresh.Auto)
	require.Equal(t, "namespaced", saved.Preferences.GridTablePersistenceMode)
	require.Equal(t, 100, saved.Preferences.DefaultTablePageSize)
	require.Equal(t, []string{importDir}, saved.Kubeconfig.SearchPaths)

	require.Equal(t, current.Kubeconfig.Selected, saved.Kubeconfig.Selected)
	require.Equal(t, current.Kubeconfig.Active, saved.Kubeconfig.Active)
	require.Equal(t, current.UI, saved.UI)
	require.Equal(t, current.Clusters, saved.Clusters)
	require.Equal(t, current.Attention, saved.Attention)
	require.Equal(t, current.Telemetry, saved.Telemetry)

	inMemory, err := app.Preferences.GetAppSettings()
	require.NoError(t, err)
	require.Equal(t, "light", inMemory.AppearanceMode)
	require.True(t, inMemory.UseShortResourceNames)
	require.Equal(t, current.Kubeconfig.Selected, inMemory.SelectedKubeconfigs)

	persistenceAfter, err := os.ReadFile(persistencePath)
	require.NoError(t, err)
	require.Equal(t, persistenceBefore, persistenceAfter)
}

func TestImportSettingsReleasesEarlierClustersIfAnotherHasAnUnsavedPanel(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	current := defaultSettingsFile()
	current.Kubeconfig.SearchPaths = []string{t.TempDir()}
	current.Preferences.AppearanceMode = "dark"
	require.NoError(t, app.Preferences.saveSettingsFile(current))
	selections := []string{
		filepath.Join(current.Kubeconfig.SearchPaths[0], "config") + ":dev",
		filepath.Join(current.Kubeconfig.SearchPaths[0], "config") + ":prod",
	}
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked(selections)
	app.Workspace.kubeconfigsMu.Unlock()

	var released []string
	blocked := errors.New("pending edit")
	app.Workspace.PanelWorkspaceDirectory().SetClusterRemovalHandlers(func(_ context.Context, clusterID string, _ context.CancelCauseFunc) (func(), error) {
		if clusterID == clusterIDOf(selections[1]) {
			return nil, blocked
		}
		return func() { released = append(released, clusterID) }, nil
	}, nil)
	document := settingsDataFile{
		Format: settingsDataFormat, SchemaVersion: settingsDataSchemaVersion,
		Preferences: settingsPreferences{AppearanceMode: "light"}, KubeconfigSearchPaths: []string{t.TempDir()},
	}
	data, err := json.Marshal(document)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	installDataManagementDialogs(t, app, "", path)

	_, err = app.DataManagement.ImportSettings()
	require.ErrorIs(t, err, blocked)
	require.Equal(t, []string{clusterIDOf(selections[0])}, released)
	require.Equal(t, selections, app.Workspace.GetSelectedKubeconfigs())
	saved, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, current.Kubeconfig.SearchPaths, saved.Kubeconfig.SearchPaths)
	require.Equal(t, current.Preferences.AppearanceMode, saved.Preferences.AppearanceMode)
}

func TestImportSettingsRejectsWrongFormatWithoutChangingSettings(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	current := defaultSettingsFile()
	current.Preferences.AppearanceMode = "dark"
	require.NoError(t, app.Preferences.saveSettingsFile(current))
	settingsPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	before, err := os.ReadFile(settingsPath)
	require.NoError(t, err)

	importPath := filepath.Join(t.TempDir(), "favorites.json")
	require.NoError(t, os.WriteFile(importPath, []byte(`{"format":"luxury-yacht-favorites","schemaVersion":1,"favorites":[]}`), 0o600))
	installDataManagementDialogs(t, app, "", importPath)

	_, err = app.DataManagement.ImportSettings()
	require.ErrorContains(t, err, "not a Luxury Yacht settings export")
	after, readErr := os.ReadFile(settingsPath)
	require.NoError(t, readErr)
	require.Equal(t, before, after)
}

func TestFavoritesExportImportRoundTripReplacesLibrary(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())

	original := &favoritesFile{
		Favorites: []Favorite{
			dataManagementFavorite("favorite-a", "Favorite A"),
			dataManagementFavorite("favorite-b", "Favorite B"),
		},
		Clusters: []string{"/kube/config:prod"},
	}
	require.NoError(t, app.Favorites.saveFavoritesFile(original))

	exportPath := filepath.Join(t.TempDir(), "favorites-export.json")
	installDataManagementDialogs(t, app, exportPath, exportPath)
	exportResult, err := app.DataManagement.ExportFavorites()
	require.NoError(t, err)
	require.False(t, exportResult.Canceled)

	exportData, err := os.ReadFile(exportPath)
	require.NoError(t, err)
	var exported favoritesDataFile
	require.NoError(t, json.Unmarshal(exportData, &exported))
	require.Equal(t, favoritesDataFormat, exported.Format)
	require.Equal(t, []string{"favorite-a", "favorite-b"}, []string{exported.Favorites[0].ID, exported.Favorites[1].ID})
	require.Equal(t, []string{"/kube/config:prod"}, exported.Clusters)

	require.NoError(t, app.Favorites.saveFavoritesFile(&favoritesFile{
		Favorites: []Favorite{dataManagementFavorite("replace-me", "Replace Me")},
		Clusters:  []string{"/kube/config:replace-me"},
	}))

	importResult, err := app.DataManagement.ImportFavorites()
	require.NoError(t, err)
	require.False(t, importResult.Canceled)
	require.Equal(t, 2, importResult.Imported)

	got, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, []string{"favorite-a", "favorite-b"}, []string{got[0].ID, got[1].ID})
	require.Equal(t, []int{0, 1}, []int{got[0].Order, got[1].Order})
	clusters, err := app.Favorites.GetFavoriteClusters()
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/config:prod"}, clusters)
}

// MIGRATION: delete this test.
// Version 1 exports hold schema v3 favorites with one table state per pane of
// a split view. Importing keeps each favorite's own view table.
func TestDecodeFavoritesDataFileFlattensPanedExports(t *testing.T) {
	pane := func(search string) string {
		return `{"filters":{"search":"` + search + `","kinds":{"mode":"all"},"namespaces":{"mode":"all"},"clusters":{"mode":"all"}},` +
			`"tableState":{"sortColumn":"name","sortDirection":"asc","columnVisibility":{}}}`
	}
	export := func(favorites string) []byte {
		return []byte(`{"format":"` + favoritesDataFormat + `","schemaVersion":1,"favorites":[` + favorites + `]}`)
	}

	document, err := decodeFavoritesDataFile(export(
		`{"id":"nodes","name":"Nodes","viewType":"cluster","view":"nodes","panes":{"nodes":` + pane("worker") + `,"pods":` + pane("pods") + `}},` +
			`{"id":"events","name":"Events","viewType":"cluster","view":"events","panes":{"main":` + pane("warn") + `}}`,
	))
	require.NoError(t, err)
	require.Equal(t, []string{"worker", "warn"}, []string{
		document.Favorites[0].Filters.Search, document.Favorites[1].Filters.Search,
	})
	require.Equal(t, []int{0, 1}, []int{document.Favorites[0].Order, document.Favorites[1].Order})

	_, err = decodeFavoritesDataFile(export(
		`{"id":"lost","name":"Lost","viewType":"cluster","view":"nodes","panes":{"pods":` + pane("pods") + `,"other":` + pane("x") + `}}`,
	))
	require.ErrorContains(t, err, `favorite "lost" has no table state for its view`)
}

func TestImportFavoritesRejectsDuplicateIDsWithoutChangingLibrary(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	beforeFavorite := dataManagementFavorite("existing", "Existing")
	require.NoError(t, app.Favorites.saveFavoritesFile(&favoritesFile{Favorites: []Favorite{beforeFavorite}}))

	duplicate := dataManagementFavorite("duplicate", "First")
	data, err := json.Marshal(favoritesDataFile{
		Format:        favoritesDataFormat,
		SchemaVersion: favoritesDataSchemaVersion,
		Favorites: []Favorite{
			duplicate,
			dataManagementFavorite("duplicate", "Second"),
		},
	})
	require.NoError(t, err)
	importPath := filepath.Join(t.TempDir(), "favorites-import.json")
	require.NoError(t, os.WriteFile(importPath, data, 0o600))
	installDataManagementDialogs(t, app, "", importPath)

	_, err = app.DataManagement.ImportFavorites()
	require.ErrorContains(t, err, `duplicate favorite ID "duplicate"`)
	got, readErr := app.Favorites.GetFavorites()
	require.NoError(t, readErr)
	require.Equal(t, []Favorite{beforeFavorite}, got)
}

func TestDataManagementDialogsTreatCancelAsSuccess(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	installDataManagementDialogs(t, app, "", "")

	for _, action := range []func() (DataManagementResult, error){
		app.DataManagement.ExportSettings,
		app.DataManagement.ImportSettings,
		app.DataManagement.ExportFavorites,
		app.DataManagement.ImportFavorites,
	} {
		result, err := action()
		require.NoError(t, err)
		require.True(t, result.Canceled)
		require.Empty(t, result.Path)
	}
}

func TestDataManagementRequiresAnInitializedAppContext(t *testing.T) {
	var nilCoordinator *DataManagementCoordinator
	_, err := nilCoordinator.ExportSettings()
	require.ErrorContains(t, err, "not initialised")

	app := newSettingsEffectsTestFixture(t)
	_, err = app.DataManagement.ExportSettings()
	require.ErrorContains(t, err, "application context is not available")
}

func TestFactoryResetClearsEveryAppOwnedArtifactAndRestoresRuntimePolicyDefaults(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	updateState := &fakeApplicationUpdateCoordinator{}
	app.Updates.coordinator = updateState

	require.NoError(t, app.Preferences.saveSettingsFile(defaultSettingsFile()))
	require.NoError(t, app.Favorites.saveFavoritesFile(&favoritesFile{
		Favorites: []Favorite{dataManagementFavorite("favorite", "Favorite")},
	}))
	require.NoError(t, app.UIState.SetClusterTabOrder([]string{"cluster-a"}))
	settingsPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	legacyStatePath := filepath.Join(filepath.Dir(settingsPath), "legacy", "state.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacyStatePath), 0o700))
	require.NoError(t, os.WriteFile(legacyStatePath, []byte("{}"), 0o600))
	staleWritePath := filepath.Join(filepath.Dir(settingsPath), ".tmp-8675309")
	require.NoError(t, os.WriteFile(staleWritePath, []byte("stale"), 0o600))
	siblingStatePath := filepath.Join(filepath.Dir(filepath.Dir(settingsPath)), "another-app", "state.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(siblingStatePath), 0o700))
	require.NoError(t, os.WriteFile(siblingStatePath, []byte("{}"), 0o600))
	externalKubeconfigPath := filepath.Join(t.TempDir(), "external-kubeconfig")
	require.NoError(t, os.WriteFile(externalKubeconfigPath, []byte("external"), 0o600))
	cachePath, err := app.Preferences.cacheDirPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(cachePath, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(cachePath, "cached"), []byte("x"), 0o600))
	app.PermissionFetchPolicy.SetPermissionFetchConcurrency(1)
	app.ContainerLogsPolicy.SetContainerLogsPerScopeLimit(1)
	searchPathResets := 0
	app.DataManagement.changeSearchPaths = func(_ []string, save func() error) error { searchPathResets++; return save() }
	resets := 0
	app.Lifecycle.signalState().eventEmitter = func(_ context.Context, name string, _ ...interface{}) {
		if name == "settings:factory-reset" {
			require.NoDirExists(t, filepath.Dir(settingsPath))
			require.NoDirExists(t, cachePath)
			resets++
		}
	}

	require.NoError(t, app.DataManagement.ClearAppState())
	require.NoError(t, app.DataManagement.ClearAppState(), "Factory Reset must be repeatable")
	require.Equal(t, 2, resets, "all windows must discard their local copies after each successful reset")

	favoritesPath, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	uiStatePath, err := app.UIState.getPersistenceFilePath()
	require.NoError(t, err)
	for _, path := range []string{settingsPath, favoritesPath, uiStatePath, staleWritePath, filepath.Dir(settingsPath), cachePath} {
		_, statErr := os.Lstat(path)
		require.ErrorIs(t, statErr, os.ErrNotExist, path)
	}
	require.FileExists(t, externalKubeconfigPath, "Factory Reset must preserve user-owned kubeconfig files")
	require.FileExists(t, siblingStatePath, "Factory Reset must preserve other applications' state")
	require.Nil(t, app.Preferences.appSettings)
	require.Equal(t, preferenceschema.DefaultPermissionSSRRFetchConcurrency, app.PermissionFetchPolicy.Concurrency())
	require.Equal(t, preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit, app.ContainerLogsPolicy.Limit())
	require.Equal(t, 2, updateState.resetCalls)
	require.Equal(t, 2, searchPathResets)
}

func TestFactoryResetRetiresWindowLayoutsBeforeReloadAndRejectsEditsFromOldPages(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	windows := app.Workspace.PanelWorkspaceDirectory()
	names := []string{"workspace-1", "workspace-2"}
	for _, name := range names {
		windows.BeginWorkspacePage(name, 1)
		_, err := windows.ApplyWorkspaceCommand(name, panelwindow.WorkspaceEdit{
			Page: 1, Sequence: 1, GlobalTables: `{"fleet":{"pageSize":25}}`,
		})
		require.NoError(t, err)
	}
	require.NoError(t, app.DataManagement.ClearAppState())
	for _, name := range names {
		require.Empty(t, windows.WorkspaceWindow(name).GlobalTables)
		_, err := windows.ApplyWorkspaceCommand(name, panelwindow.WorkspaceEdit{
			Page: 1, Sequence: 2, GlobalTables: `{"fleet":{"pageSize":75}}`,
		})
		require.ErrorIs(t, err, panelwindow.ErrStaleWorkspaceEdit)
		windows.BeginWorkspacePage(name, 2)
		_, err = windows.ApplyWorkspaceCommand(name, panelwindow.WorkspaceEdit{
			Page: 2, Sequence: 1, TableRevision: windows.WorkspaceWindow(name).TableRevision,
			GlobalTables: `{"fleet":{"pageSize":50}}`,
		})
		require.NoError(t, err)
	}
}

func TestFactoryResetPreservesAllOwnersUntilEveryWindowAllowsRemoval(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	updates := &fakeApplicationUpdateCoordinator{}
	app.Updates.coordinator = updates
	require.NoError(t, app.Preferences.saveSettingsFile(defaultSettingsFile()))
	require.NoError(t, app.Favorites.saveFavoritesFile(&favoritesFile{
		Favorites: []Favorite{dataManagementFavorite("kept", "Kept")},
	}))
	favorites, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	settings, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	config := filepath.Join(t.TempDir(), "config")
	selections := []string{config + ":red", config + ":blue"}
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked(selections)
	app.Workspace.kubeconfigsMu.Unlock()

	draft := errors.New("unsaved draft")
	dirty := true
	var released []string
	app.Workspace.PanelWorkspaceDirectory().SetClusterRemovalHandlers(func(_ context.Context, id string, _ context.CancelCauseFunc) (func(), error) {
		if dirty && id == clusterIDOf(selections[1]) {
			return nil, draft
		}
		return func() { released = append(released, id) }, nil
	}, nil)
	require.ErrorIs(t, app.DataManagement.ClearAppState(), draft)
	require.Equal(t, []string{clusterIDOf(selections[0])}, released)
	require.Equal(t, selections, app.Workspace.GetSelectedKubeconfigs())
	require.Zero(t, updates.resetCalls)
	require.FileExists(t, favorites)
	require.FileExists(t, settings)

	dirty = false
	require.NoError(t, app.DataManagement.ClearAppState())
	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
	require.Equal(t, 1, updates.resetCalls)
	require.NoFileExists(t, favorites)
	require.NoFileExists(t, settings)
}

func TestFactoryResetAttemptsIndependentOwnersAndReturnsPartialFailure(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Updates.coordinator = &fakeApplicationUpdateCoordinator{resetErr: errors.New("updater busy")}
	require.NoError(t, app.Favorites.saveFavoritesFile(&favoritesFile{
		Favorites: []Favorite{dataManagementFavorite("favorite", "Favorite")},
	}))
	favoritesPath, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	recoveryPath := filepath.Join(filepath.Dir(favoritesPath), "update-recovery.json")
	require.NoError(t, os.WriteFile(recoveryPath, []byte("recovery"), 0o600))
	app.Lifecycle.signalState().eventEmitter = func(_ context.Context, name string, _ ...interface{}) {
		require.NotEqual(t, "settings:factory-reset", name)
	}

	err = app.DataManagement.ClearAppState()

	require.ErrorContains(t, err, "updater busy")
	_, statErr := os.Lstat(favoritesPath)
	require.ErrorIs(t, statErr, os.ErrNotExist, "favorites reset must still run after updater failure")
	require.FileExists(t, recoveryPath, "the root sweep must not discard recovery data after an owner failure")
}

func TestFactoryResetSucceedsWhenUpdaterTempSetupFailed(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	foreignRoot := t.TempDir()
	foreignSentinel := filepath.Join(foreignRoot, "keep")
	require.NoError(t, os.WriteFile(foreignSentinel, []byte("foreign"), 0o600))
	updates := NewUpdateCoordinator(
		app.DesktopShell,
		app.signals.CtxOrBackground,
		app.signals.emitEvent,
		app.AppLogs.Logger(),
		ApplicationUpdateOptions{
			TempRoot:       foreignRoot,
			TempSetupError: errors.New("updater temp path is not owned by the current user"),
		},
	)
	app.Updates = updates
	app.DataManagement.updates = updates

	err := app.DataManagement.ClearAppState()

	require.NoError(t, err)
	require.Equal(t, appupdates.StatusDisabled, updates.coordinator.Snapshot().Status)
	require.FileExists(t, foreignSentinel)
}

func TestReadDataImportFileRejectsOversizedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oversized.json")
	require.NoError(t, os.WriteFile(path, make([]byte, maximumDataImportFileBytes+1), 0o600))

	_, err := readDataImportFile(path)
	require.ErrorContains(t, err, "import file exceeds")
}

// Integer settings are Go ints on disk, so a fractional value in an import
// fails to parse before validation and the import changes nothing.
func TestImportSettingsRejectsFractionalIntegerWithoutChangingSettings(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	require.NoError(t, app.Preferences.saveSettingsFile(defaultSettingsFile()))
	settingsPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	before, err := os.ReadFile(settingsPath)
	require.NoError(t, err)

	encoded, err := json.Marshal(settingsDataFile{
		Format:                settingsDataFormat,
		SchemaVersion:         settingsDataSchemaVersion,
		Preferences:           defaultSettingsFile().Preferences,
		KubeconfigSearchPaths: []string{"/portable/kubeconfigs"},
	})
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(encoded, &document))
	document["preferences"].(map[string]any)["defaultTablePageSize"] = 25.5
	encoded, err = json.Marshal(document)
	require.NoError(t, err)
	importPath := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(importPath, encoded, 0o600))
	installDataManagementDialogs(t, app, "", importPath)

	_, err = app.DataManagement.ImportSettings()
	require.ErrorContains(t, err, "parse settings import")
	after, err := os.ReadFile(settingsPath)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestDecodeSettingsDataFileRejectsInvalidPortableSettings(t *testing.T) {
	makeDocument := func() settingsDataFile {
		return settingsDataFile{
			Format:                settingsDataFormat,
			SchemaVersion:         settingsDataSchemaVersion,
			Preferences:           defaultSettingsFile().Preferences,
			KubeconfigSearchPaths: []string{"/portable/kubeconfigs"},
		}
	}

	t.Run("schema version", func(t *testing.T) {
		document := makeDocument()
		document.SchemaVersion++
		data, err := json.Marshal(document)
		require.NoError(t, err)
		_, _, err = decodeSettingsDataFile(data)
		require.ErrorContains(t, err, "unsupported settings export schema version")
	})

	t.Run("search paths", func(t *testing.T) {
		document := makeDocument()
		document.KubeconfigSearchPaths = []string{" "}
		data, err := json.Marshal(document)
		require.NoError(t, err)
		_, _, err = decodeSettingsDataFile(data)
		require.ErrorContains(t, err, "at least one kubeconfig search path")
	})

	t.Run("preference", func(t *testing.T) {
		document := makeDocument()
		document.Preferences.AppearanceMode = "sepia"
		data, err := json.Marshal(document)
		require.NoError(t, err)
		_, _, err = decodeSettingsDataFile(data)
		require.ErrorContains(t, err, "invalid appearance mode")
	})

	// Reading settings repairs a malformed theme color; an import still rejects it.
	t.Run("theme color", func(t *testing.T) {
		document := makeDocument()
		custom := defaultThemeValues()
		custom.ID, custom.Name, custom.ClusterPattern = "custom", "Custom", "prod-*"
		custom.AccentColorLight = "#zzz"
		document.Preferences.Themes = append(document.Preferences.Themes, custom)
		data, err := json.Marshal(document)
		require.NoError(t, err)
		_, _, err = decodeSettingsDataFile(data)
		require.ErrorContains(t, err, "invalid color format")
	})

	t.Run("theme", func(t *testing.T) {
		document := makeDocument()
		document.Preferences.Themes = append(document.Preferences.Themes, Theme{
			ID:   "custom",
			Name: " ",
		})
		data, err := json.Marshal(document)
		require.NoError(t, err)
		_, _, err = decodeSettingsDataFile(data)
		require.ErrorContains(t, err, "theme name is required")
	})
}

func TestDecodeSettingsImportRequestsAllSixRuntimeEffectRoutes(t *testing.T) {
	document := settingsDataFile{
		Format:                settingsDataFormat,
		SchemaVersion:         settingsDataSchemaVersion,
		Preferences:           defaultSettingsFile().Preferences,
		KubeconfigSearchPaths: []string{"/portable/kubeconfigs"},
	}
	data, err := json.Marshal(document)
	require.NoError(t, err)

	_, effects, err := decodeSettingsDataFile(data)
	require.NoError(t, err)
	require.Equal(t, allSettingsSideEffects(), effects)
}

func TestDecodeFavoritesDataFileRejectsInvalidFavorites(t *testing.T) {
	tests := []struct {
		name     string
		document favoritesDataFile
		message  string
	}{
		{
			name: "schema version",
			document: favoritesDataFile{
				Format:        favoritesDataFormat,
				SchemaVersion: favoritesDataSchemaVersion + 1,
			},
			message: "unsupported favorites export schema version",
		},
		{
			name: "missing ID",
			document: favoritesDataFile{
				Format:        favoritesDataFormat,
				SchemaVersion: favoritesDataSchemaVersion,
				Favorites:     []Favorite{dataManagementFavorite(" ", "Favorite")},
			},
			message: "missing an ID",
		},
		{
			name: "missing name",
			document: favoritesDataFile{
				Format:        favoritesDataFormat,
				SchemaVersion: favoritesDataSchemaVersion,
				Favorites:     []Favorite{dataManagementFavorite("favorite", " ")},
			},
			message: "missing a name",
		},
		{
			name: "duplicate name",
			document: favoritesDataFile{
				Format:        favoritesDataFormat,
				SchemaVersion: favoritesDataSchemaVersion,
				Favorites: []Favorite{
					dataManagementFavorite("first", "Favorite"),
					dataManagementFavorite("second", " Favorite "),
				},
			},
			message: `duplicate favorite name "Favorite"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(test.document)
			require.NoError(t, err)
			_, err = decodeFavoritesDataFile(data)
			require.ErrorContains(t, err, test.message)
		})
	}
}

// Dismissing the import file picker is a cancel, not a failure. macOS and Linux
// report it as an empty selection; Windows as Wails' "cancelled by user" error.
func TestImportReportsADismissedFilePickerAsCanceled(t *testing.T) {
	dismissals := map[string]func(*application.OpenFileDialogOptions) (string, error){
		"empty selection": func(*application.OpenFileDialogOptions) (string, error) { return "", nil },
		"windows cancel":  func(*application.OpenFileDialogOptions) (string, error) { return "", errors.New("cancelled by user") },
	}
	for name, dialog := range dismissals {
		t.Run(name, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newSettingsEffectsTestFixture(t)
			setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
			app.DesktopShell.openFileDialog = dialog

			settings, err := app.DataManagement.ImportSettings()
			require.NoError(t, err)
			require.Equal(t, DataManagementResult{Canceled: true}, settings)

			favorites, err := app.DataManagement.ImportFavorites()
			require.NoError(t, err)
			require.Equal(t, DataManagementResult{Canceled: true}, favorites)
		})
	}
}

func TestFactoryResetFencesLateTableDefaultsAcrossWindows(t *testing.T) {
	setTestConfigEnv(t)
	app := newSettingsEffectsTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, t.Context())
	windows := app.Workspace.PanelWorkspaceDirectory()
	windows.BeginWorkspacePage("workspace-1", 1)
	key := "gridtable:v1:abc123:cluster-nodes"
	old := json.RawMessage(`{"version":3,"pageSize":75}`)
	before := windows.TableRevision()
	require.NoError(t, app.UIState.SetGridTablePersistence(key, old, before))
	require.NoError(t, app.DataManagement.ClearAppState())
	require.NoError(t, app.UIState.SetGridTablePersistence(key, old, before))
	entries, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.Empty(t, entries)

	windows.BeginWorkspacePage("workspace-2", 2)
	fresh := json.RawMessage(`{"version":3,"pageSize":100}`)
	require.NoError(t, app.UIState.SetGridTablePersistence(key, fresh, windows.TableRevision()))
	require.NoError(t, app.UIState.DeleteGridTablePersistence(key, before))
	entries, err = app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.JSONEq(t, string(fresh), string(entries[key]))
}
