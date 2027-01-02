package backend

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

func TestResetViewsRetiresCheckpointsAndDelayedTableEditsAcrossWindows(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	d := app.Workspace.PanelWorkspaceDirectory()
	edit := panelwindow.WorkspaceEdit{Page: 1, Sequence: 1,
		GlobalTables: `{"fleet":{"pageSize":75}}`,
		Tables:       []panelwindow.WorkspaceTables{{ClusterID: "east", Entries: `{"pods":{"pageSize":75}}`}},
	}
	for _, name := range []string{"source", "target"} {
		d.SetWindowClusters(name, []string{"east"})
		d.BeginWorkspacePage(name, 1)
		_, err := d.ApplyWorkspaceCommand(name, edit)
		require.NoError(t, err)
	}
	before := d.WorkspaceCursor("source")
	_, err := d.BeginViewTransfer("move", "source", "target", "east", false)
	require.NoError(t, err)
	// A window can have local layouts even if there is no defaults file.
	_, err = NewUIStateStore(d, func(uint64) {}).ClearGridTablePersistence()
	require.NoError(t, err)
	require.NotEqual(t, before, d.WorkspaceCursor("source"))
	edit.Sequence++
	_, err = d.ApplyWorkspaceCommand("source", edit)
	require.ErrorIs(t, err, panelwindow.ErrStaleWorkspaceEdit)
	require.NoError(t, d.CommitViewTransfer("move", "source", "target", "east"))
	d.BeginWorkspacePage("target", 2)
	state := d.WorkspaceWindow("target")
	require.JSONEq(t, "{}", state.GlobalTables)
	require.Len(t, state.Tables, 1)
	require.JSONEq(t, "{}", state.Tables[0].Entries)
	edit.Page = 2
	edit.TableRevision = state.TableRevision
	edit.Tables[0].Entries = `{"pods":{"pageSize":100}}`
	_, err = d.ApplyWorkspaceCommand("target", edit)
	require.NoError(t, err)
	require.Equal(t, edit.Tables, d.WorkspaceWindow("target").Tables)
}

func TestResetViewsDiscardsWritesFromOldRenderersUntilTheyObserveTheReset(t *testing.T) {
	setTestConfigEnv(t)
	d := panelwindow.NewWorkspaceDirectory()
	var events []uint64
	store := NewUIStateStore(d, func(revision uint64) {
		events = append(events, revision)
	})
	key := "gridtable:v1:abc123:cluster-nodes"
	old := json.RawMessage(`{"version":3,"pageSize":75}`)
	require.NoError(t, store.SetGridTablePersistence(key, old, 0))
	reset, err := store.ClearGridTablePersistence()
	require.NoError(t, err)
	require.Equal(t, []uint64{1}, events)
	require.Equal(t, events[0], reset.Revision)

	fresh := json.RawMessage(`{"version":3,"pageSize":100}`)
	require.NoError(t, store.SetGridTablePersistence(key, fresh, reset.Revision))
	require.NoError(t, store.SetGridTablePersistence(key, old, 0))
	require.NoError(t, store.DeleteGridTablePersistence(key, 0))
	entries, err := store.GetGridTablePersistence()
	require.NoError(t, err)
	require.JSONEq(t, string(fresh), string(entries[key]))

	path, err := store.getPersistenceFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte("invalid JSON"), 0o644)
	_, err = store.ClearGridTablePersistence()
	require.Error(t, err)
	require.Equal(t, reset.Revision, d.TableRevision())
	require.Len(t, events, 1)
}

func TestAppFavoritesRoundTrip(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	// Initially empty.
	favs, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Empty(t, favs)

	// Add a favorite.
	fav := Favorite{
		Name:             "prod / default / Pods",
		ClusterSelection: "/path/config:prod",
		ViewType:         "namespace",
		View:             "pods",
		Namespace:        "default",
		Filters: FavoriteFilters{
			Search:     "nginx",
			Kinds:      FavoriteFilterSelection{Mode: "some", Values: []string{"Pod"}},
			Namespaces: FavoriteFilterSelection{Mode: "some", Values: []string{""}},
			QueryFacets: map[string]FavoriteFilterSelection{
				"apiGroups":      {Mode: "some", Values: []string{"apps"}},
				"resourceScopes": {Mode: "some", Values: []string{"Namespace"}},
			},
		},
		TableState: FavoriteTableState{SortColumn: "name", SortDirection: "asc", ColumnOrder: []string{"kind", "name", "age"}},
	}
	added, err := app.Favorites.AddFavorite(fav)
	require.NoError(t, err)
	require.NotEmpty(t, added.ID)
	require.Equal(t, "prod / default / Pods", added.Name)
	require.Equal(t, 0, added.Order)

	// Get should return it.
	favs, err = app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Len(t, favs, 1)
	require.Equal(t, added.ID, favs[0].ID)
	require.Equal(t, fav.Filters.QueryFacets, favs[0].Filters.QueryFacets)
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{""}}, favs[0].Filters.Namespaces)
	require.Equal(t, []string{"kind", "name", "age"}, favs[0].TableState.ColumnOrder)

	// Update the name.
	added.Name = "Renamed"
	require.NoError(t, app.Favorites.UpdateFavorite(added))
	favs, err = app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, "Renamed", favs[0].Name)

	// Delete.
	require.NoError(t, app.Favorites.DeleteFavorite(added.ID))
	favs, err = app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Empty(t, favs)
}

// Favorite clusters live in favorites.json beside the view favorites: toggling
// one returns the saved list, view favorite edits keep it, and a new service
// reads it back.
func TestAppFavoriteClustersPersistBesideViewFavorites(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	clusters, err := app.Favorites.GetFavoriteClusters()
	require.NoError(t, err)
	require.Empty(t, clusters)

	clusters, err = app.Favorites.SetClusterFavorite("/kube/config:prod", true)
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/config:prod"}, clusters)
	clusters, err = app.Favorites.SetClusterFavorite("/kube/config:prod", true)
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/config:prod"}, clusters)
	clusters, err = app.Favorites.SetClusterFavorite("/kube/other:dev", true)
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/config:prod", "/kube/other:dev"}, clusters)

	_, err = app.Favorites.SetClusterFavorite("  ", true)
	status := errorstatus.Classify(err)
	require.Equal(t, errorstatus.ReasonBadRequest, status.Reason)

	_, err = app.Favorites.AddFavorite(Favorite{Name: "Nodes", ViewType: "cluster", View: "nodes"})
	require.NoError(t, err)

	reloaded, err := newPersistenceTestFixture().Favorites.GetFavoriteClusters()
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/config:prod", "/kube/other:dev"}, reloaded)

	clusters, err = app.Favorites.SetClusterFavorite("/kube/config:prod", false)
	require.NoError(t, err)
	require.Equal(t, []string{"/kube/other:dev"}, clusters)
	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Len(t, favorites, 1)
}

func TestAppAddFavoriteRejectsDuplicateName(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	_, err := app.Favorites.AddFavorite(Favorite{Name: "My Favorite", ViewType: "cluster", View: "nodes"})
	require.NoError(t, err)
	_, err = app.Favorites.AddFavorite(Favorite{Name: "  My Favorite  ", ViewType: "cluster", View: "events"})

	require.EqualError(t, err, `favorite name "My Favorite" already exists`)
	favorites, getErr := app.Favorites.GetFavorites()
	require.NoError(t, getErr)
	require.Len(t, favorites, 1)
}

func TestAppAddFavoriteRejectsEmptyName(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	_, err := app.Favorites.AddFavorite(Favorite{
		Name:     "   ",
		ViewType: "cluster",
		View:     "nodes",
	})

	require.EqualError(t, err, "favorite name must not be empty")
}

func TestAppUpdateFavoriteRejectsAnotherFavoritesName(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	first, err := app.Favorites.AddFavorite(Favorite{Name: "First", ViewType: "cluster", View: "nodes"})
	require.NoError(t, err)
	second, err := app.Favorites.AddFavorite(Favorite{Name: "Second", ViewType: "cluster", View: "events"})
	require.NoError(t, err)
	second.Name = first.Name

	err = app.Favorites.UpdateFavorite(second)

	require.EqualError(t, err, `favorite name "First" already exists`)
	favorites, getErr := app.Favorites.GetFavorites()
	require.NoError(t, getErr)
	require.Equal(t, []string{"First", "Second"}, []string{favorites[0].Name, favorites[1].Name})
}

// MIGRATION: delete this test.
func TestLoadFavoritesFileMigratesV2FavoritesIndividually(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{
		"schemaVersion": 2,
		"favorites": [
			{
				"id": "first",
				"name": "First",
				"clusterSelection": "/clusters/alpha",
				"clusterId": "alpha:context",
				"clusterName": "alpha",
				"viewType": "cluster",
				"view": "browse",
				"namespace": "",
				"filters": {
					"search": "deploy",
					"kinds": {"mode":"some","values":["Deployment"]},
					"namespaces": {"mode":"all"},
					"clusters": {"mode":"some","values":["alpha:context"]},
					"queryFacets": {"apiGroups":{"mode":"some","values":["apps"]}},
					"caseSensitive": true,
					"includeMetadata": true
				},
				"tableState": {
					"sortColumn": "kind",
					"sortDirection": "desc",
					"columnVisibility": {"namespace":false}
				},
				"order": 0
			},
			{
				"id": "broken",
				"name": "Broken",
				"viewType": "cluster",
				"view": "nodes",
				"filters": "not-an-object",
				"tableState": {"sortColumn":"name","sortDirection":"asc"},
				"order": 1
			},
			{
				"id": "last",
				"name": "Last",
				"viewType": "cluster",
				"view": "events",
				"filters": {
					"kinds": {"mode":"none"},
					"namespaces": {"mode":"all"},
					"clusters": {"mode":"all"}
				},
				"tableState": {"sortColumn":"name","sortDirection":"asc","columnVisibility":{}},
				"order": 2
			}
		]
	}`), 0o644)

	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Len(t, favorites, 2)
	require.Equal(t, []string{"first", "last"}, []string{favorites[0].ID, favorites[1].ID})
	require.Equal(t, []int{0, 1}, []int{favorites[0].Order, favorites[1].Order})

	first := favorites[0]
	require.Equal(t, "alpha:context", first.ClusterID)
	require.Equal(t, "alpha", first.ClusterName)
	require.Equal(t, "deploy", first.Filters.Search)
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{"Deployment"}}, first.Filters.Kinds)
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{"apps"}}, first.Filters.QueryFacets["apiGroups"])
	require.Equal(t, "kind", first.TableState.SortColumn)
	require.Equal(t, map[string]bool{"namespace": false}, first.TableState.ColumnVisibility)

	rewritten, err := os.ReadFile(path)
	require.NoError(t, err)
	rewrittenState := favoritesFile{}
	require.NoError(t, json.Unmarshal(rewritten, &rewrittenState))
	require.Equal(t, favoritesSchemaVersion, rewrittenState.SchemaVersion)
	require.Equal(t, []string{"first", "last"}, []string{rewrittenState.Favorites[0].ID, rewrittenState.Favorites[1].ID})
	// Search always ignores case now: a stored Match case flag loads and is not written back.
	require.NotContains(t, string(rewritten), "caseSensitive")
}

// MIGRATION: delete this test.
// Schema v3 stored one table state per pane of a split view. Each favorite
// keeps only its own view's table; the extra panes are dropped.
func TestLoadFavoritesFileFlattensV3PanesToTheViewsOwnTable(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	pane := func(search, sort string) string {
		return `{"filters":{"search":"` + search + `","kinds":{"mode":"all"},"namespaces":{"mode":"all"},"clusters":{"mode":"all"}},` +
			`"tableState":{"sortColumn":"` + sort + `","sortDirection":"asc","columnVisibility":{}}}`
	}
	writeTestFileWithParents(t, path, []byte(`{
		"schemaVersion": 3,
		"favorites": [
			{"id":"workloads","name":"Workloads","viewType":"namespace","view":"workloads","namespace":"team-a",
			 "panes":{"workloads":`+pane("api", "kind")+`,"pods":`+pane("pod-filter", "node")+`},"order":0},
			{"id":"nodes","name":"Nodes","viewType":"cluster","view":"nodes",
			 "panes":{"nodes":`+pane("worker", "cpu")+`,"pods":`+pane("pod-filter", "age")+`},"order":1},
			{"id":"pods-view","name":"Pods view","viewType":"namespace","view":"pods","namespace":"team-a",
			 "panes":{"pods":`+pane("crash", "restarts")+`},"order":2},
			{"id":"legacy-pods","name":"Legacy Pods","viewType":"namespace","view":"pods","namespace":"team-a",
			 "panes":{"main":`+pane("legacy", "node")+`},"order":3},
			{"id":"events","name":"Events","viewType":"cluster","view":"events",
			 "panes":{"main":`+pane("warn", "age")+`},"order":4},
			{"id":"unknown","name":"Unknown","viewType":"cluster","view":"config",
			 "panes":{"a":`+pane("a", "name")+`,"b":`+pane("b", "name")+`},"order":5}
		]
	}`), 0o644)

	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)

	type flat struct{ id, search, sort string }
	got := make([]flat, 0, len(favorites))
	for _, favorite := range favorites {
		got = append(got, flat{favorite.ID, favorite.Filters.Search, favorite.TableState.SortColumn})
	}
	require.Equal(t, []flat{
		{"workloads", "api", "kind"},
		{"nodes", "worker", "cpu"},
		{"pods-view", "crash", "restarts"},
		{"legacy-pods", "legacy", "node"},
		{"events", "warn", "age"},
	}, got, "a favorite with no table for its view is dropped")
	require.Equal(t, []int{0, 1, 2, 3, 4}, []int{
		favorites[0].Order, favorites[1].Order, favorites[2].Order, favorites[3].Order, favorites[4].Order,
	})

	rewritten, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(rewritten), `"panes"`)
	rewrittenState := favoritesFile{}
	require.NoError(t, json.Unmarshal(rewritten, &rewrittenState))
	require.Equal(t, favoritesSchemaVersion, rewrittenState.SchemaVersion)
}

// MIGRATION: delete this test.
func TestLoadFavoritesFileMigratesV1FavoritesLeftOnDiskByV2(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{
		"schemaVersion": 1,
		"favorites": [
			{
				"id": "pods",
				"name": "Pods",
				"clusterSelection": "/clusters/alpha",
				"clusterId": "alpha:context",
				"clusterName": "alpha",
				"viewType": "namespace",
				"view": "pods",
				"namespace": "team-a",
				"filters": {
					"search": "api",
					"kinds": [],
					"namespaces": ["team-a"],
					"queryFacets": {"nodes": ["node-a"]},
					"caseSensitive": true,
					"includeMetadata": false
				},
				"tableState": {"sortColumn":"node","sortDirection":"desc","columnVisibility":{"cpu":false}},
				"order": 0
			},
			{
				"id": "broken",
				"name": "Broken",
				"viewType": "cluster",
				"view": "nodes",
				"filters": "not-an-object",
				"tableState": {"sortColumn":"name","sortDirection":"asc"},
				"order": 1
			},
			{
				"id": "config",
				"name": "Config",
				"clusterSelection": "/clusters/alpha",
				"clusterId": "alpha:context",
				"clusterName": "alpha",
				"viewType": "namespace",
				"view": "config",
				"namespace": "team-a",
				"filters": {
					"search": "settings",
					"kinds": ["ConfigMap"],
					"namespaces": [],
					"queryFacets": {"apiGroups": []},
					"caseSensitive": false,
					"includeMetadata": true
				},
				"tableState": {"sortColumn":"name","sortDirection":"asc","columnVisibility":{}},
				"order": 2
			}
		]
	}`), 0o644)

	state, err := app.Favorites.loadFavoritesFile()
	require.NoError(t, err)
	require.Equal(t, favoritesSchemaVersion, state.SchemaVersion)
	require.Len(t, state.Favorites, 2)
	require.Equal(t, []string{"pods", "config"}, []string{state.Favorites[0].ID, state.Favorites[1].ID})
	require.Equal(t, []int{0, 1}, []int{state.Favorites[0].Order, state.Favorites[1].Order})

	pods := state.Favorites[0]
	require.Equal(t, "pods", pods.View)
	require.Equal(t, "alpha:context", pods.ClusterID)
	require.Equal(t, FavoriteFilterSelection{Mode: "all"}, pods.Filters.Kinds)
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{"team-a"}}, pods.Filters.Namespaces)
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{"node-a"}}, pods.Filters.QueryFacets["nodes"])
	require.Equal(t, "node", pods.TableState.SortColumn)

	config := state.Favorites[1]
	require.Equal(t, FavoriteFilterSelection{Mode: "some", Values: []string{"ConfigMap"}}, config.Filters.Kinds)
	require.Equal(t, FavoriteFilterSelection{Mode: "all"}, config.Filters.Namespaces)
	require.Equal(t, FavoriteFilterSelection{Mode: "all"}, config.Filters.QueryFacets["apiGroups"])

	rewritten, err := os.ReadFile(path)
	require.NoError(t, err)
	rewrittenState := favoritesFile{}
	require.NoError(t, json.Unmarshal(rewritten, &rewrittenState))
	require.Equal(t, favoritesSchemaVersion, rewrittenState.SchemaVersion)
	require.Equal(t, []string{"pods", "config"}, []string{rewrittenState.Favorites[0].ID, rewrittenState.Favorites[1].ID})
}

func TestLoadFavoritesFileRejectsFutureSchema(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{"schemaVersion":999,"favorites":[]}`), 0o644)

	_, err = app.Favorites.loadFavoritesFile()
	require.ErrorContains(t, err, "newer than supported")
}

func TestAppFavoritesOrdering(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	a, _ := app.Favorites.AddFavorite(Favorite{Name: "A", ViewType: "cluster", View: "nodes"})
	b, _ := app.Favorites.AddFavorite(Favorite{Name: "B", ViewType: "cluster", View: "rbac"})
	c, _ := app.Favorites.AddFavorite(Favorite{Name: "C", ViewType: "namespace", View: "pods", Namespace: "default"})

	// Reorder: C, A, B
	require.NoError(t, app.Favorites.SetFavoriteOrder([]string{c.ID, a.ID, b.ID}))

	favs, _ := app.Favorites.GetFavorites()
	require.Equal(t, "C", favs[0].Name)
	require.Equal(t, 0, favs[0].Order)
	require.Equal(t, "A", favs[1].Name)
	require.Equal(t, 1, favs[1].Order)
	require.Equal(t, "B", favs[2].Name)
	require.Equal(t, 2, favs[2].Order)
}

func TestAppDeleteFavoriteNotFound(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	err := app.Favorites.DeleteFavorite("nonexistent")
	require.Error(t, err)
}

func TestAppUpdateFavoriteNotFound(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	err := app.Favorites.UpdateFavorite(Favorite{ID: "nonexistent", Name: "X"})
	require.EqualError(t, err, `favorite "nonexistent" not found`)
}

func TestAppClusterTabOrderRoundTrip(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	err := app.UIState.SetClusterTabOrder([]string{"/path/config:prod", "/path/config:prod", "  ", "/path/other:dev"})
	require.NoError(t, err)

	order, err := app.UIState.GetClusterTabOrder()
	require.NoError(t, err)
	require.Equal(t, []string{"/path/config:prod", "/path/other:dev"}, order)
}

func TestAppGridTablePersistenceCRUD(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	key := "gridtable:v1:abc123:cluster-nodes"
	payload := json.RawMessage(`{"version":1,"columnVisibility":{"name":false}}`)

	require.NoError(t, app.UIState.SetGridTablePersistence(key, payload, 0))

	entries, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.Contains(t, entries, key)
	require.JSONEq(t, string(payload), string(entries[key]))

	require.NoError(t, app.UIState.DeleteGridTablePersistence(key, 0))
	entries, err = app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.NotContains(t, entries, key)

	require.NoError(t, app.UIState.SetGridTablePersistence(key, payload, 0))
	require.NoError(t, app.UIState.SetGridTablePersistence(key+"-2", payload, 0))

	require.NoError(t, app.UIState.DeleteGridTablePersistenceEntries([]string{key}, 0))
	entries, err = app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.NotContains(t, entries, key)
	require.Contains(t, entries, key+"-2")

	reset, err := app.UIState.ClearGridTablePersistence()
	require.NoError(t, err)
	require.Equal(t, 1, reset.Removed)
	entries, err = app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.Len(t, entries, 0)
}

func TestDeleteGridTablePersistenceBlankKeyDoesNotAccessFile(t *testing.T) {
	setTestConfigEnv(t)
	store := newTestUIStateStore()
	path, err := store.getPersistenceFilePath()
	require.NoError(t, err)
	require.NoError(t, store.DeleteGridTablePersistence("missing", 0))
	require.NoFileExists(t, path)

	invalidFile := []byte("invalid persistence JSON")
	writeTestFileWithParents(t, path, invalidFile, 0o644)
	require.NoError(t, store.DeleteGridTablePersistence(" \t\n", 0))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, invalidFile, after)
	require.Error(t, store.DeleteGridTablePersistence("saved-view", 0))
}

func TestLoadPersistenceFileNormalizesDefaults(t *testing.T) {
	// Ensure persistence file normalization restores required defaults.
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	configPath, err := app.UIState.getPersistenceFilePath()
	require.NoError(t, err)

	writeTestFileWithParents(t, configPath, []byte(`{"schemaVersion":0}`), 0o644)

	state, err := app.UIState.loadPersistenceFile()
	require.NoError(t, err)
	require.Equal(t, persistenceSchemaVersion, state.SchemaVersion)
	require.NotNil(t, state.Tables.GridTable)
	require.NotNil(t, state.Tables.GridTable[gridTablePersistenceVersionKey])
}

func TestSavePersistenceFileOverwritesExistingData(t *testing.T) {
	// Verify persistence writes overwrite existing file contents.
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()

	state := defaultPersistenceFile()
	state.ClusterTabs.Order = []string{"alpha"}
	require.NoError(t, app.UIState.savePersistenceFile(state))

	state.ClusterTabs.Order = []string{"beta"}
	require.NoError(t, app.UIState.savePersistenceFile(state))

	loaded, err := app.UIState.loadPersistenceFile()
	require.NoError(t, err)
	require.Equal(t, []string{"beta"}, loaded.ClusterTabs.Order)
}

func TestFavoriteOrderIgnoresRepeatedAndMissingIDs(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	var ids []string
	for _, name := range []string{"A", "B", "C"} {
		favorite, err := app.Favorites.AddFavorite(Favorite{Name: name, ViewType: "cluster", View: "nodes"})
		require.NoError(t, err)
		ids = append(ids, favorite.ID)
	}
	require.NoError(t, app.Favorites.SetFavoriteOrder([]string{"missing", ids[2], ids[2], ids[0]}))
	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Len(t, favorites, 3)
	for i, id := range []string{ids[2], ids[0], ids[1]} {
		require.Equal(t, id, favorites[i].ID)
		require.Equal(t, i, favorites[i].Order)
	}
}

func TestFavoriteFiltersPreserveClusterIdentityAndEmptyValues(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	favorite := Favorite{Name: "Exact cluster filters", ViewType: "cluster", View: "nodes", Filters: FavoriteFilters{
		Clusters:    FavoriteFilterSelection{Mode: "some", Values: []string{"Prod:context", "prod:context", " Prod:context "}},
		QueryFacets: map[string]FavoriteFilterSelection{"team": {Mode: "some", Values: []string{"", "__empty__", "__EMPTY__"}}},
	}}
	_, err := app.Favorites.AddFavorite(favorite)
	require.NoError(t, err)
	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	filters := favorites[0].Filters
	require.Equal(t, []string{"Prod:context", "prod:context"}, filters.Clusters.Values)
	require.Equal(t, []string{"", "__empty__"}, filters.QueryFacets["team"].Values)
}

// MIGRATION: delete this test.
func TestFavoriteV1MigrationPreservesCaseDistinctClusters(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{"schemaVersion":1,"favorites":[{"id":"nodes","name":"Nodes","viewType":"cluster","view":"nodes","filters":{"clusters":["Prod:context","prod:context"]},"tableState":{"sortColumn":"name"}}]}`), 0o644)
	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Len(t, favorites, 1)
	require.Equal(t, []string{"Prod:context", "prod:context"}, favorites[0].Filters.Clusters.Values)
}

// The saved cluster ID can come from an older version or from another computer.
// The kubeconfig path and context say which cluster the favorite opens.
func TestFavoriteClusterComesFromItsKubeconfig(t *testing.T) {
	setTestConfigEnv(t)
	app := newPersistenceTestFixture()
	path, err := app.Favorites.getFavoritesFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, path, []byte(`{"schemaVersion":4,"favorites":[
		{"id":"pinned","name":"Pinned","clusterSelection":"/kube/prod.yaml:prod","clusterId":"prod.yaml:prod","viewType":"cluster","view":"nodes"},
		{"id":"any","name":"Any","viewType":"cluster","view":"nodes"}]}`), 0o644)

	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, clusterIDOf("/kube/prod.yaml:prod"), favorites[0].ClusterID)
	require.Empty(t, favorites[1].ClusterID, "a favorite for any cluster stays one")
}
