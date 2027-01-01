//go:build !headless

// MIGRATION: delete with saved_data_migration.go.
package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

// oldInstall is a home directory as v2.15.0 or an earlier version left it.
type oldInstall struct {
	t    *testing.T
	home string
}

func newOldInstall(t *testing.T) oldInstall {
	t.Helper()
	setTestConfigEnv(t)
	return oldInstall{t: t, home: os.Getenv("HOME")}
}

// kubeconfig writes a kubeconfig with one context and returns the ID its
// cluster has now.
func (i oldInstall) kubeconfig(relativePath, contextName string) string {
	i.t.Helper()
	path := filepath.Join(i.home, relativePath)
	writeTestFileWithParents(i.t, path, []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: %q, context: {cluster: c, user: u}}]
`, contextName)), 0o600)
	return clusterIDFor(path, contextName)
}

func (i oldInstall) write(name, contents string) {
	i.t.Helper()
	writeTestFileWithParents(i.t, i.path(name), []byte(contents), 0o644)
}

func (i oldInstall) read(name string) string {
	i.t.Helper()
	data, err := os.ReadFile(i.path(name))
	require.NoError(i.t, err)
	return string(data)
}

func (i oldInstall) path(name string) string {
	i.t.Helper()
	settings, err := (&PreferencesService{}).getSettingsFilePath()
	require.NoError(i.t, err)
	return filepath.Join(filepath.Dir(settings), name)
}

// start converts the saved data as a launch does.
// TestStartupConvertsDataSavedByAnOlderVersion covers the launch itself.
func (i oldInstall) start() *settingsEffectsTestFixture {
	i.t.Helper()
	app := newSettingsEffectsTestFixture(i.t)
	(&savedDataMigration{
		logger: app.AppLogs.Logger(), clusterRuntime: app.ClusterRuntime,
		preferences: app.Preferences, favorites: app.Favorites, uiState: app.UIState,
	}).run()
	return app
}

const oldEmptyPersistence = `{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{}}}}`

// Settings, table layouts, favorites and workspaces were saved under an ID made
// of the kubeconfig's file name and context. After an update each must still
// belong to its cluster before the first window reads it.
func TestDataSavedByAnOlderVersionStaysWithItsCluster(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("settings.json", `{"schemaVersion":1,"clusters":{
		"prod.yaml:prod":{
			"allowedNamespaces":["team-a"],
			"attention":{"findingTypes":["pod-restarts"],"objectFindings":[{"findingType":"pod-restarts",
				"ref":{"clusterId":"prod.yaml:prod","group":"","version":"v1","kind":"Pod","namespace":"team-a","name":"web"}}]},
			"costProvider":"in-house"},
		"gone.yaml:gone":{"allowedNamespaces":["team-b"]}}}`)
	install.write("persistence.json", `{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{
		"gridtable:v1:3adf21b07320:cluster-nodes":{"version":3,"pageSize":50},
		"gridtable:v1:d311b751df64:namespace-pods:team-a":{"version":3,"pageSize":100}}}}}`)

	app := install.start()

	namespaces, err := app.Preferences.clusterAllowedNamespaces(prod)
	require.NoError(t, err)
	require.Equal(t, []string{"team-a"}, namespaces)
	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, "in-house", settings.Clusters[prod].CostProvider)
	require.Equal(t, []string{"pod-restarts"}, settings.Clusters[prod].Attention.FindingTypes)
	require.Equal(t, prod, settings.Clusters[prod].Attention.ObjectFindings[0].Ref.ClusterID,
		"an ignored finding names the object's cluster too")
	require.NotContains(t, settings.Clusters, "prod.yaml:prod")
	require.Equal(t, []string{"team-b"}, settings.Clusters["gone.yaml:gone"].AllowedNamespaces,
		"settings of a cluster whose kubeconfig is not there are left alone")

	layouts, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.Len(t, layouts, 2)
	require.JSONEq(t, `{"version":3,"pageSize":50}`, string(layouts["gridtable:v1:"+layoutHash(prod)+":cluster-nodes"]))
	// A webview without Web Crypto names layouts with another hash.
	require.JSONEq(t, `{"version":3,"pageSize":100}`,
		string(layouts["gridtable:v1:"+layoutFallbackHash(prod)+":namespace-pods:team-a"]))
}

func TestLayoutFallbackHashMatchesTheFrontend(t *testing.T) {
	// The same value as in gridTablePersistence.test.ts.
	require.Equal(t, "a3649d57d06a", layoutFallbackHash("cluster-😀"))
}

func TestWorkspaceSavedByAnOlderVersionStillOpens(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.kubeconfig(".kube/stage.yaml", "stage")
	panel := `{"clusterId":"prod.yaml:prod","groupId":"right","activePanelId":"obj:prod.yaml:prod:/v1/pod:team-a:%[1]s","tabs":[
		{"kind":"object","activeView":"yaml","panelId":"obj:prod.yaml:prod:/v1/pod:team-a:%[1]s",
		 "objectRef":{"clusterId":"prod.yaml:prod","group":"","version":"v1","kind":"Pod","namespace":"team-a","name":"%[1]s"}},
		{"kind":"identity","activeView":"details","panelId":"obj:identity:[\"prod.yaml:prod\",\"User\",\"%[1]s\"]",
		 "identityRef":{"clusterId":"prod.yaml:prod","kind":"User","name":"%[1]s"}},
		{"kind":"api-resource","activeView":"details","panelId":"obj:api-resource:[\"prod.yaml:prod\",\"apps\",\"%[1]s\"]",
		 "apiResourceRef":{"clusterId":"prod.yaml:prod","group":"apps","kind":"Deployment","resource":"%[1]s"}}]}`
	install.write("persistence.json", fmt.Sprintf(`{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{}}},
		"workspaces":{"Triage":{"schemaVersion":1,
			"appWindows":[{"geometry":{"width":1200,"height":800},"selectedClusterId":"prod.yaml:prod",
				"clusterTabs":[
					{"clusterId":"prod.yaml:prod","viewState":{"clusterId":"prod.yaml:prod","namespace":"team-a","sidebar":null,
						"navigation":{"viewType":"cluster","previousView":"overview","activeNamespaceView":"pods","activeClusterView":"crds"},
						"tables":{"gridtable:v1:3adf21b07320:cluster-nodes":{"version":3,"pageSize":50}}}},
					{"clusterId":"stage.yaml:stage","viewState":{"clusterId":"stage.yaml:stage","navigation":{},"tables":{}}}],
				"globalView":{"view":"global-namespaces","tables":{"gridtable:v1:abc:global-namespaces":
					{"version":3,"filters":{"search":"","clusters":{"mode":"some","values":["prod.yaml:prod"]}}}}},
				"dockedGroups":[{"group":%s,"width":400,"height":300,"maximized":false}]}],
			"panelWindows":[{"geometry":{"width":600,"height":400},"group":%s}]}}}`,
		fmt.Sprintf(panel, "docked"), fmt.Sprintf(panel, "floating")))

	app := install.start()

	workspace := savedNamedWorkspace(t, app.UIState, "Triage")
	window := workspace.AppWindows[0]
	require.Equal(t, prod, window.SelectedClusterID)
	require.Equal(t, prod, window.ClusterTabs[0].ClusterID)
	require.JSONEq(t, fmt.Sprintf(`{"clusterId":%q,"namespace":"team-a","sidebar":null,
		"navigation":{"viewType":"cluster","previousView":"overview","activeNamespaceView":"pods","activeClusterView":"api-resources"},
		"tables":{"gridtable:v1:%s:cluster-nodes":{"version":3,"pageSize":50}}}`, prod, layoutHash(prod)),
		string(window.ClusterTabs[0].ViewState), "the CRDs view was replaced by API Resources")
	require.JSONEq(t, fmt.Sprintf(`{"version":3,"filters":{"search":"","clusters":{"mode":"some","values":[%q]}}}`, prod),
		string(window.GlobalView.Tables["gridtable:v1:abc:global-namespaces"]))
	for name, group := range map[string]panelwindow.WorkspaceGroup{
		"docked": window.DockedGroups[0].Group, "floating": workspace.PanelWindows[0].Group,
	} {
		require.Equal(t, prod, group.ClusterID)
		require.Equal(t, prod, group.Tabs[0].ObjectRef.ClusterID)
		// A panel is found by its ID, so an old one would open the object twice.
		require.Equal(t, "obj:"+prod+":/v1/pod:team-a:"+name, group.Tabs[0].PanelID)
		require.Equal(t, group.Tabs[0].PanelID, group.ActivePanelID)
		require.Equal(t, fmt.Sprintf(`obj:identity:[%q,"User",%q]`, prod, name), group.Tabs[1].PanelID)
		require.Equal(t, fmt.Sprintf(`obj:api-resource:[%q,"apps",%q]`, prod, name), group.Tabs[2].PanelID)
	}
	require.Equal(t, "prod.yaml:prod", workspace.ClusterLabels[prod],
		"a warning that the cluster is missing must name it")
}

// An older version drops the names of a workspace's clusters when it saves. Without
// them, a message that a cluster is missing could only show its internal ID.
func TestWorkspaceGetsItsClusterNamesBackAfterAnOlderVersionRan(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("persistence.json", fmt.Sprintf(`{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{}}},
		"workspaces":{"Triage":{"schemaVersion":1,"appWindows":[{"geometry":{"width":1200,"height":800},"selectedClusterId":%[1]q,
			"clusterTabs":[{"clusterId":%[1]q,"viewState":{"clusterId":%[1]q}},
				{"clusterId":"gone.yaml:gone","viewState":{"clusterId":"gone.yaml:gone"}}]}]}}}`, prod))

	app := install.start()

	require.Equal(t, map[string]string{prod: "prod.yaml:prod"}, savedNamedWorkspace(t, app.UIState, "Triage").ClusterLabels)
}

// Two files with one name and context shared an ID, so neither file's settings
// can be told from the other's. A workspace tab opens the one it opened before.
func TestSameNamedKubeconfigsBothKeepTheSettingsTheyShared(t *testing.T) {
	install := newOldInstall(t)
	first := install.kubeconfig(".kube/config", "prod")
	second := install.kubeconfig("work/config", "prod")
	install.write("settings.json", fmt.Sprintf(`{"schemaVersion":1,"kubeconfig":{"searchPaths":["~/.kube",%q]},
		"clusters":{"config:prod":{"allowedNamespaces":["team-a"],"attention":{"objectFindings":[{"findingType":"x",
			"ref":{"clusterId":"config:prod","version":"v1","kind":"Pod","name":"web"}}]}}}}`, filepath.Join(install.home, "work")))
	install.write("persistence.json", fmt.Sprintf(`{"schemaVersion":1,"clusterTabs":{"order":[]},
		"tables":{"gridtable":{"v1":{"gridtable:v1:%s:cluster-nodes":{"version":3,"pageSize":50}}}},
		"workspaces":{"Triage":{"schemaVersion":1,"appWindows":[{"geometry":{"width":1200,"height":800},"selectedClusterId":"config:prod",
			"clusterTabs":[{"clusterId":"config:prod","viewState":{"clusterId":"config:prod"}}]}]}}}`, layoutHash("config:prod")))
	install.write("favorites.json", `{"schemaVersion":4,"favorites":[{"id":"f","name":"Both","viewType":"global","view":"global-namespaces",
		"filters":{"clusters":{"mode":"some","values":["config:prod"]}}}]}`)

	app := install.start()

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	layouts, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	for _, id := range []string{first, second} {
		require.Equal(t, []string{"team-a"}, settings.Clusters[id].AllowedNamespaces)
		require.Equal(t, id, settings.Clusters[id].Attention.ObjectFindings[0].Ref.ClusterID)
		require.Contains(t, layouts, "gridtable:v1:"+layoutHash(id)+":cluster-nodes")
	}
	require.Equal(t, second, savedNamedWorkspace(t, app.UIState, "Triage").AppWindows[0].SelectedClusterID)
	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, []string{first, second}, favorites[0].Filters.Clusters.Values, "the filter showed both")
}

func TestFavoritesSavedByAnOlderVersionStillOpenTheirView(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("persistence.json", oldEmptyPersistence)
	install.write("favorites.json", `{"schemaVersion":4,"favorites":[
		{"id":"global","name":"Namespaces","viewType":"cluster","view":"global-namespaces",
			"filters":{"clusters":{"mode":"some","values":["prod.yaml:prod","gone.yaml:gone"]}}},
		{"id":"by-scope","name":"By scope","viewType":"cluster","view":"crds",
			"filters":{"search":"cert","includeMetadata":true,"kinds":{"mode":"some","values":["CustomResourceDefinition"]}},
			"tableState":{"sortColumn":"scope","sortDirection":"desc","columnVisibility":{"version":false},"columnOrder":["age"]}},
		{"id":"by-kind","name":"By kind","viewType":"cluster","view":"crds",
			"tableState":{"sortColumn":"kind","sortDirection":"desc"}},
		{"id":"by-name","name":"By name","viewType":"cluster","view":"crds",
			"tableState":{"sortColumn":"name","sortDirection":"desc"}}]}`)

	app := install.start()

	favorites, err := app.Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, "global", favorites[0].ViewType, "Global favorites were once stored as cluster views")
	require.Equal(t, []string{prod, "gone.yaml:gone"}, favorites[0].Filters.Clusters.Values)
	// API Resources replaced the CRDs view. The favorite keeps its search, shows
	// custom kinds, and drops the column settings of the old table.
	custom := FavoriteFilterSelection{Mode: "some", Values: []string{"Custom"}}
	require.Equal(t, "api-resources", favorites[1].View)
	require.Equal(t, "cert", favorites[1].Filters.Search)
	require.True(t, favorites[1].Filters.IncludeMetadata)
	require.Equal(t, "all", favorites[1].Filters.Kinds.Mode)
	require.Equal(t, custom, favorites[1].Filters.QueryFacets["types"])
	require.Equal(t, FavoriteTableState{SortColumn: "scope", SortDirection: "desc", ColumnVisibility: map[string]bool{}},
		favorites[1].TableState)
	// Every CRDs row had the same kind, so that sort ordered nothing.
	require.Equal(t, FavoriteTableState{SortDirection: "asc", ColumnVisibility: map[string]bool{}}, favorites[2].TableState)
	require.Equal(t, "name", favorites[3].TableState.SortColumn)
	require.Equal(t, "desc", favorites[3].TableState.SortDirection)
}

// Many clusters share the names config:default or config:kubernetes-admin@kubernetes.
// A favorite must never open another cluster because its own kubeconfig is on a disk
// that is not there right now.
func TestFavoriteOfAMissingKubeconfigDoesNotMoveToItsNamesake(t *testing.T) {
	install := newOldInstall(t)
	install.kubeconfig(".kube/config", "default")
	usb := filepath.Join(install.home, "usb/config")
	install.write("persistence.json", oldEmptyPersistence)
	install.write("favorites.json", fmt.Sprintf(`{"schemaVersion":4,"favorites":[
		{"id":"usb","name":"USB","clusterSelection":"%s:default","clusterId":"config:default"}]}`, usb))

	favorites, err := install.start().Favorites.GetFavorites()

	require.NoError(t, err)
	require.Equal(t, usb+":default", favorites[0].ClusterSelection)
	require.Equal(t, clusterIDFor(usb, "default"), favorites[0].ClusterID)
}

// Layouts written before filters could mean "none" hold plain lists, where an
// empty list means everything.
func TestLayoutsWithPlainListFiltersKeepTheirMeaning(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("persistence.json", `{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{
		"gridtable:v1:3adf21b07320:cluster-nodes":{"version":1,"pageSize":50,"columnWidths":{"name":{"width":120}},
			"filters":{"search":"api","kinds":["Pod"],"namespaces":[],"clusters":["prod.yaml:prod"],"queryFacets":{"nodes":["n1"],"types":[]}}},
		"gridtable:v1:3adf21b07320:cluster-rbac":{"version":2,"filters":{"kinds":{"mode":"none"}}}}}}}`)

	app := install.start()

	layouts, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{"version":3,"pageSize":50,"columnWidths":{"name":{"width":120}},"filters":{"search":"api",
		"kinds":{"mode":"some","values":["Pod"]},"namespaces":{"mode":"all"},"clusters":{"mode":"some","values":[%q]},
		"queryFacets":{"nodes":{"mode":"some","values":["n1"]},"types":{"mode":"all"}}}}`, prod),
		string(layouts["gridtable:v1:"+layoutHash(prod)+":cluster-nodes"]))
	require.JSONEq(t, `{"version":3,"filters":{"kinds":{"mode":"none"}}}`,
		string(layouts["gridtable:v1:"+layoutHash(prod)+":cluster-rbac"]))
}

// The code that reads older settings can only be deleted once the file no
// longer needs it.
func TestOlderSettingsAreRewrittenInTheCurrentForm(t *testing.T) {
	install := newOldInstall(t)
	install.write("persistence.json", oldEmptyPersistence)
	install.write("settings.json", `{"schemaVersion":1,"preferences":{"theme":"dark","paletteHue":210,"paletteSaturation":40}}`)

	install.start()

	var saved struct {
		Preferences struct {
			AppearanceMode string  `json:"appearanceMode"`
			Themes         []Theme `json:"themes"`
		} `json:"preferences"`
	}
	require.NoError(t, json.Unmarshal([]byte(install.read("settings.json")), &saved))
	require.Equal(t, "dark", saved.Preferences.AppearanceMode)
	require.Equal(t, 210, saved.Preferences.Themes[0].PaletteHueDark)
}

func TestSavedDataIsConvertedOnlyOnce(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	old := `{"schemaVersion":1,"clusters":{"prod.yaml:prod":{"allowedNamespaces":["team-a"]}}}`
	install.write("persistence.json", oldEmptyPersistence)
	install.write("settings.json", old)
	install.start()

	// Whatever a later launch finds is current data, not something to convert.
	install.write("settings.json", old)
	install.start()
	require.Equal(t, old, install.read("settings.json"))

	// Running the older version in between leaves its form behind again.
	install.write("persistence.json", oldEmptyPersistence)
	namespaces, err := install.start().Preferences.clusterAllowedNamespaces(prod)
	require.NoError(t, err)
	require.Equal(t, []string{"team-a"}, namespaces)
}

// An older version does not see what this one saved, so what it saves lands next to
// that, and is newer.
func TestChangesMadeInAnOlderVersionSinceTheUpdateAreKept(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("settings.json", fmt.Sprintf(`{"schemaVersion":1,"clusters":{
		"prod.yaml:prod":{"allowedNamespaces":["since"],"attention":{"findingTypes":["pod-restarts","node-pressure"]}},
		%q:{"allowedNamespaces":["before"],"costProvider":"in-house","attention":{"findingTypes":["pod-restarts","job-failed"],
			"objectFindings":[{"findingType":"x","ref":{"clusterId":%[1]q,"group":"","version":"v1","kind":"Pod","name":"web"}}]}}}}`, prod))
	install.write("persistence.json", oldEmptyPersistence)

	app := install.start()

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Len(t, settings.Clusters, 1)
	require.Equal(t, []string{"since"}, settings.Clusters[prod].AllowedNamespaces)
	require.Equal(t, "in-house", settings.Clusters[prod].CostProvider, "a setting the older version did not touch stays")
	// The older version did not show the rules set before, so nobody dropped them.
	require.ElementsMatch(t, []string{"pod-restarts", "node-pressure", "job-failed"}, settings.Clusters[prod].Attention.FindingTypes)
	require.Len(t, settings.Clusters[prod].Attention.ObjectFindings, 1)
}

// Layout data that cannot be read says nothing about which version ran last. What this
// version saved stays then: an older version would have made the file readable.
func TestSettingsMadeSinceTheUpdateAreKeptBesideUnreadableLayouts(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("settings.json", fmt.Sprintf(`{"schemaVersion":1,"clusters":{
		"prod.yaml:prod":{"allowedNamespaces":["before"]},%q:{"allowedNamespaces":["since"]}}}`, prod))
	install.write("persistence.json", `not JSON`)

	settings, err := install.start().Preferences.loadSettingsFile()

	require.NoError(t, err)
	require.Equal(t, []string{"since"}, settings.Clusters[prod].AllowedNamespaces)
}

// Without the settings file, or without any kubeconfig (a disk that is not mounted
// yet), nothing can be matched to a cluster. That must not count as converted.
func TestDataIsConvertedOnceItsClustersCanBeFound(t *testing.T) {
	settings := `{"schemaVersion":1,"clusters":{"prod.yaml:prod":{"allowedNamespaces":["team-a"]}}}`
	for name, firstLaunch := range map[string]struct {
		settings    string
		kubeconfigs bool
	}{
		"settings that cannot be read": {settings: "not JSON", kubeconfigs: true},
		"no kubeconfig":                {settings: settings},
	} {
		t.Run(name, func(t *testing.T) {
			install := newOldInstall(t)
			if firstLaunch.kubeconfigs {
				install.kubeconfig(".kube/prod.yaml", "prod")
			}
			install.write("settings.json", firstLaunch.settings)
			install.write("favorites.json", `{"schemaVersion":4,"favorites":[{"id":"f","name":"Clusters","viewType":"cluster","view":"fleet"}]}`)

			app := install.start()
			favorites, err := app.Favorites.GetFavorites()
			require.NoError(t, err)
			require.Equal(t, "global", favorites[0].ViewType, "what needs no cluster is converted at once")
			// The session saves its tabs, which writes persistence.json.
			require.NoError(t, app.UIState.SetClusterTabOrder([]string{"/kube/config:prod"}))

			prod := install.kubeconfig(".kube/prod.yaml", "prod")
			install.write("settings.json", settings)
			namespaces, err := install.start().Preferences.clusterAllowedNamespaces(prod)
			require.NoError(t, err)
			require.Equal(t, []string{"team-a"}, namespaces)
		})
	}
}

// One kubeconfig can be missing at the first launch, for example on a disk that is not
// mounted, while others are found. Its cluster must not lose what was saved for it: one
// that is limited to some namespaces would silently be read as a whole.
func TestDataOfAMissingKubeconfigIsConvertedOnceItIsBack(t *testing.T) {
	const layouts = `"tables":{"gridtable":{"v1":{"gridtable:v1:abc:global-namespaces":{"version":3,"filters":{"clusters":{"mode":"some","values":["usb.yaml:usb"]}}}}}}`
	const workspace = `{"schemaVersion":1,"appWindows":[{"geometry":{"width":1200,"height":800},"selectedClusterId":"usb.yaml:usb",
		"clusterTabs":[{"clusterId":"usb.yaml:usb","viewState":{"clusterId":"usb.yaml:usb"}}]}]}`
	const favorite = `{"id":"f","name":"USB","viewType":"global","view":"fleet","filters":{"clusters":{"mode":"some","values":["usb.yaml:usb"]}}}`
	for name, saved := range map[string]struct {
		clusters, favorites, persistence string
		current                          func(*testing.T, *settingsEffectsTestFixture) string
	}{
		"settings": {
			clusters: `"usb.yaml:usb":{"allowedNamespaces":["team-a"]}`,
			current: func(t *testing.T, app *settingsEffectsTestFixture) string {
				settings, err := app.Preferences.loadSettingsFile()
				require.NoError(t, err)
				for id, section := range settings.Clusters {
					if len(section.AllowedNamespaces) > 0 && section.AllowedNamespaces[0] == "team-a" {
						return id
					}
				}
				return ""
			},
		},
		"favorite": {
			favorites: favorite,
			current: func(t *testing.T, app *settingsEffectsTestFixture) string {
				favorites, err := app.Favorites.GetFavorites()
				require.NoError(t, err)
				return favorites[0].Filters.Clusters.Values[0]
			},
		},
		"table filter": {
			persistence: `,` + layouts,
			current: func(t *testing.T, app *settingsEffectsTestFixture) string {
				layouts, err := app.UIState.GetGridTablePersistence()
				require.NoError(t, err)
				var layout struct {
					Filters struct{ Clusters FavoriteFilterSelection }
				}
				require.NoError(t, json.Unmarshal(layouts["gridtable:v1:abc:global-namespaces"], &layout))
				return layout.Filters.Clusters.Values[0]
			},
		},
		"workspace": {
			persistence: `,"workspaces":{"USB":` + workspace + `}`,
			current: func(t *testing.T, app *settingsEffectsTestFixture) string {
				state, err := app.UIState.loadPersistenceFile()
				require.NoError(t, err)
				return state.Workspaces["USB"].AppWindows[0].ClusterTabs[0].ClusterID
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			install := newOldInstall(t)
			prod := install.kubeconfig(".kube/prod.yaml", "prod")
			install.write("settings.json", `{"schemaVersion":1,"clusters":{"prod.yaml:prod":{"allowedNamespaces":["team-b"]}`+
				map[bool]string{true: ",", false: ""}[saved.clusters != ""]+saved.clusters+`}}`)
			install.write("favorites.json", `{"schemaVersion":4,"favorites":[`+saved.favorites+`]}`)
			install.write("persistence.json", `{"schemaVersion":1`+saved.persistence+`}`)

			app := install.start()
			require.Equal(t, "usb.yaml:usb", saved.current(t, app))
			_, err := app.Preferences.saveClusterAllowedNamespaces(prod, []string{"set-since"})
			require.NoError(t, err)
			require.NoError(t, app.UIState.SetClusterTabOrder([]string{"/kube/prod.yaml:prod"}))
			usb := install.kubeconfig(".kube/usb.yaml", "usb")

			app = install.start()
			require.Equal(t, usb, saved.current(t, app))
			namespaces, err := app.Preferences.clusterAllowedNamespaces(prod)
			require.NoError(t, err)
			require.Equal(t, []string{"set-since"}, namespaces)

			// Nothing waits any more, so a later launch leaves the files alone.
			before := install.read("persistence.json")
			install.start()
			require.Equal(t, before, install.read("persistence.json"))
		})
	}
}

// A kubeconfig can appear after a launch that found none. What is set for its
// cluster in that session is newer than the settings still waiting to be converted.
func TestSettingsMadeBeforeTheConversionAreKept(t *testing.T) {
	install := newOldInstall(t)
	install.write("settings.json", `{"schemaVersion":1,"clusters":{"prod.yaml:prod":{
		"allowedNamespaces":["from-old-version"],"costProvider":"in-house","attention":{"findingTypes":["pod-restarts"]}}}}`)
	install.write("persistence.json", oldEmptyPersistence)
	app := install.start()

	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	_, err := app.Preferences.saveClusterAllowedNamespaces(prod, []string{"set-since"})
	require.NoError(t, err)
	app = install.start()

	settings, err := app.Preferences.loadSettingsFile()
	require.NoError(t, err)
	require.Equal(t, map[string]settingsClusterSection{prod: {
		AllowedNamespaces: []string{"set-since"}, CostProvider: "in-house",
		Attention: &settingsClusterAttentionRules{FindingTypes: []string{"pod-restarts"}},
	}}, settings.Clusters, "a setting not made since still comes from the older version")
}

func TestFirstLaunchWritesNoSavedData(t *testing.T) {
	install := newOldInstall(t)
	install.kubeconfig(".kube/prod.yaml", "prod")

	install.start()

	for _, name := range []string{"settings.json", "persistence.json", "favorites.json"} {
		require.NoFileExists(t, install.path(name))
	}
}

// A file that cannot be read must not stop the launch or the conversion of the
// others, and must be converted once it can be read.
func TestUnreadableSavedFileIsConvertedLater(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("persistence.json", `{"schemaVersion":1,"clusterTabs":{"order":[]},"tables":{"gridtable":{"v1":{
		"gridtable:v1:3adf21b07320:cluster-nodes":{"version":3,"pageSize":50}}}}}`)
	install.write("favorites.json", `not JSON`)

	app := install.start()

	layouts, err := app.UIState.GetGridTablePersistence()
	require.NoError(t, err)
	require.Contains(t, layouts, "gridtable:v1:"+layoutHash(prod)+":cluster-nodes")
	require.Contains(t, fmt.Sprint(app.AppLogs.Logger().GetEntries()), "saved by an older version")

	// Saving something else in between must not count as having converted it.
	require.NoError(t, app.UIState.SetClusterTabOrder([]string{"/kube/config:prod"}))
	install.write("favorites.json", `{"schemaVersion":4,"favorites":[{"id":"f","name":"Clusters","viewType":"cluster","view":"fleet"}]}`)
	favorites, err := install.start().Favorites.GetFavorites()
	require.NoError(t, err)
	require.Equal(t, "global", favorites[0].ViewType)
}

// Not every install has a persistence.json: it is written when the first tab
// order or table layout is.
func TestSettingsAreConvertedWithoutSavedLayouts(t *testing.T) {
	install := newOldInstall(t)
	prod := install.kubeconfig(".kube/prod.yaml", "prod")
	install.write("settings.json", `{"schemaVersion":1,"clusters":{"prod.yaml:prod":{"allowedNamespaces":["team-a"]}}}`)

	namespaces, err := install.start().Preferences.clusterAllowedNamespaces(prod)

	require.NoError(t, err)
	require.Equal(t, []string{"team-a"}, namespaces)
}
