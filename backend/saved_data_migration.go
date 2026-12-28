// MIGRATION: delete this file, its test and its wiring (each marked).
// It rewrites what v2.15.0 and earlier saved. persistenceSchemaVersion stays at 3.
package backend

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

// savedDataMigration brings the saved files of an older version up to date once,
// before the first window reads them. Releases up to v2.15.0 named a cluster by
// its kubeconfig's file name and context; since then its ID is a hash
// (clusterIDFor). The files also hold older forms that were only ever converted
// in memory, so they are rewritten here too: the code that reads them can then go
// when this file goes.
type savedDataMigration struct {
	logger         *Logger
	clusterRuntime *ClusterRuntimeManager
	preferences    *PreferencesService
	favorites      *FavoritesService
	uiState        *UIStateStore
}

const (
	// Every save of persistence.json by an older version stamps this.
	olderSavedVersion = 1
	// unfinishedConversionVersion marks one that this version wrote while something was
	// left to convert, as long as a kubeconfig that the files name is missing.
	unfinishedConversionVersion = 2
)

// run converts the files until persistence.json has the current version. Each file
// is converted as far as it can be, whatever happens to the others. That finishes
// the conversion when all of them were and every cluster was found; otherwise the
// next launch converts again. Converting twice changes nothing.
func (m *savedDataMigration) run() {
	version, err := m.savedVersion()
	if err != nil || version >= persistenceSchemaVersion {
		m.report(err)
		return
	}
	ids, err := m.olderClusterIDs()
	ids.savedLast = version == olderSavedVersion
	if err == nil {
		err = m.convertSettings(ids)
	}
	err = errors.Join(err, m.convertFavoritesFile(ids))
	finished := err == nil && len(ids.found.clusters) > 0
	m.report(errors.Join(err, m.convertUIState(ids, finished)))
}

// convertFoundClusters converts the settings of clusters whose kubeconfig came back
// since the launch, because a click can open them now. The windows have read the
// favorites and workspaces already, so those wait for the next launch. An older ID
// holds only a file name and context, so the settings go to the first kubeconfig found
// with both, and one found later gets none.
func (m *savedDataMigration) convertFoundClusters() {
	version, err := m.savedVersion()
	if err != nil || version != unfinishedConversionVersion {
		m.report(err)
		return
	}
	ids, err := m.olderClusterIDs()
	if err == nil {
		err = m.convertSettings(ids)
	}
	m.report(err)
}

func (m *savedDataMigration) report(err error) {
	if err != nil {
		m.logger.Warn(fmt.Sprintf("Could not convert all data saved by an older version: %v", err), logsources.App)
	}
}

func (m *savedDataMigration) savedVersion() (int, error) {
	path, err := m.uiState.getPersistenceFilePath()
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if savedFileExists(m.preferences.getSettingsFilePath) || savedFileExists(m.favorites.getFavoritesFilePath) {
			// Nothing says which version wrote them.
			return 0, nil
		}
		return persistenceSchemaVersion, nil
	}
	if err != nil {
		return 0, err
	}
	var saved struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	// An unreadable file must not keep the others from being converted.
	_ = json.Unmarshal(data, &saved)
	return saved.SchemaVersion, nil
}

func savedFileExists(resolve func() (string, error)) bool {
	path, err := resolve()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// olderClusterIDs says which clusters had an ID that an older version used.
type olderClusterIDs struct {
	found currentClusterIDs
	// opened has only the one of them that a saved workspace opened.
	opened currentClusterIDs
	// savedLast says that an older version saved after this one did. Then an entry
	// under an older ID is newer than the one under the current ID.
	savedLast bool
}

// currentClusterIDs lists clusters under their older ID. Two kubeconfigs with one file
// name and context shared an ID.
type currentClusterIDs struct {
	clusters map[string][]string
	missing  *bool // set once an older ID was asked for whose kubeconfig was not found
}

// of returns nothing for an ID that is current, or whose kubeconfig was not found.
func (c currentClusterIDs) of(clusterID string) []string {
	current := c.clusters[clusterID]
	// Only an older ID has a colon, before its context.
	if len(current) == 0 && strings.Contains(clusterID, ":") {
		*c.missing = true
	}
	return current
}

func (m *savedDataMigration) olderClusterIDs() (olderClusterIDs, error) {
	missing := new(bool)
	ids := olderClusterIDs{
		found:  currentClusterIDs{clusters: map[string][]string{}, missing: missing},
		opened: currentClusterIDs{clusters: map[string][]string{}, missing: missing},
	}
	discovered, err := m.clusterRuntime.GetKubeconfigs()
	if err != nil {
		return ids, err
	}
	for _, config := range discovered.Kubeconfigs {
		older := kubeconfigSelection{Path: config.Path, Context: config.Context}.fileLabel()
		ids.found.clusters[older] = append(ids.found.clusters[older], config.ClusterID)
		// A workspace opened the last usable one that discovery found.
		if !config.Invalid || len(ids.opened.clusters[older]) == 0 {
			ids.opened.clusters[older] = []string{config.ClusterID}
		}
	}
	return ids, nil
}

// convertSettings gives each cluster the settings saved under its older ID. The
// file is saved even without any: loading it reads older preference forms.
func (m *savedDataMigration) convertSettings(ids olderClusterIDs) error {
	if !savedFileExists(m.preferences.getSettingsFilePath) {
		return nil
	}
	m.preferences.settingsMu.Lock()
	defer m.preferences.settingsMu.Unlock()
	settings, err := m.preferences.loadSettingsFile()
	if err != nil {
		return err
	}
	for _, older := range slices.Collect(maps.Keys(settings.Clusters)) {
		clusterIDs, section := ids.found.of(older), settings.Clusters[older]
		if len(clusterIDs) == 0 {
			continue
		}
		for _, id := range clusterIDs {
			older, current := clusterSectionFor(id, section), settings.Clusters[id]
			if ids.savedLast {
				settings.Clusters[id] = mergeClusterSections(older, current)
			} else {
				settings.Clusters[id] = mergeClusterSections(current, older)
			}
		}
		delete(settings.Clusters, older)
	}
	return m.preferences.saveSettingsFile(settings)
}

// mergeClusterSections takes from last what first does not set. Whoever saved one
// did not see the other, so the ignore rules of both still stand.
func mergeClusterSections(first, last settingsClusterSection) settingsClusterSection {
	if len(first.AllowedNamespaces) == 0 {
		first.AllowedNamespaces = last.AllowedNamespaces
	}
	if first.CostProvider == "" {
		first.CostProvider = last.CostProvider
	}
	if first.Attention == nil || last.Attention == nil {
		first.Attention = cmp.Or(first.Attention, last.Attention)
		return first
	}
	first.Attention = &settingsClusterAttentionRules{
		ObjectFindings: union(first.Attention.ObjectFindings, last.Attention.ObjectFindings),
		FindingTypes:   union(first.Attention.FindingTypes, last.Attention.FindingTypes),
	}
	return first
}

func union[T comparable](first, last []T) []T {
	all := slices.Clone(first)
	for _, value := range last {
		if !slices.Contains(all, value) {
			all = append(all, value)
		}
	}
	return all
}

func clusterSectionFor(clusterID string, section settingsClusterSection) settingsClusterSection {
	if section.Attention == nil {
		return section
	}
	attention := *section.Attention
	attention.ObjectFindings = slices.Clone(attention.ObjectFindings)
	for i := range attention.ObjectFindings {
		attention.ObjectFindings[i].Ref.ClusterID = clusterID
	}
	section.Attention = &attention
	return section
}

func (m *savedDataMigration) convertFavoritesFile(ids olderClusterIDs) error {
	if !savedFileExists(m.favorites.getFavoritesFilePath) {
		return nil
	}
	m.favorites.mu.Lock()
	defer m.favorites.mu.Unlock()
	state, err := m.favorites.loadFavoritesFile()
	if err != nil {
		return err
	}
	convertFavorites(state.Favorites, ids)
	return m.favorites.saveFavoritesFile(state)
}

// convertImportedFavorites converts the favorites of an older version's export.
func (m *savedDataMigration) convertImportedFavorites(favorites []Favorite) error {
	ids, err := m.olderClusterIDs()
	if err != nil {
		return err
	}
	convertFavorites(favorites, ids)
	return nil
}

func convertFavorites(favorites []Favorite, ids olderClusterIDs) {
	for i := range favorites {
		favorite := &favorites[i]
		favorite.Filters.Clusters.Values = ids.found.replaceIn(favorite.Filters.Clusters.Values)
		if favorite.ViewType != "cluster" {
			continue
		}
		switch favorite.View {
		case "fleet", "global-namespaces":
			// Global views were once saved as cluster views.
			favorite.ViewType = "global"
		case "crds":
			convertCRDsFavorite(favorite)
		}
	}
}

// convertCRDsFavorite moves a favorite of the CRDs view to API Resources, which
// replaced it, filtered to custom kinds. It keeps its search. Its column settings
// name the old table's columns, so they reset; its sort is kept on a column that
// means the same in both tables. Kind is not one: every CRDs row had the same.
func convertCRDsFavorite(favorite *Favorite) {
	everything := FavoriteFilterSelection{Mode: "all"}
	favorite.View = "api-resources"
	favorite.Filters = FavoriteFilters{
		Search: favorite.Filters.Search, IncludeMetadata: favorite.Filters.IncludeMetadata,
		Kinds: everything, Namespaces: everything, Clusters: everything,
		QueryFacets: map[string]FavoriteFilterSelection{"types": {Mode: "some", Values: []string{"Custom"}}},
	}
	table := FavoriteTableState{SortDirection: "asc", ColumnVisibility: map[string]bool{}}
	if sort := favorite.TableState.SortColumn; sort == "name" || sort == "scope" {
		table.SortColumn, table.SortDirection = sort, favorite.TableState.SortDirection
	}
	favorite.TableState = table
}

// replaceIn replaces older IDs in a list and leaves other values alone.
func (c currentClusterIDs) replaceIn(values []string) []string {
	var current []string
	for _, value := range values {
		if ids := c.of(value); len(ids) > 0 {
			current = append(current, ids...)
			continue
		}
		current = append(current, value)
	}
	return current
}

// convertUIState comes last: only then is known whether a kubeconfig is missing.
func (m *savedDataMigration) convertUIState(ids olderClusterIDs, finished bool) error {
	m.uiState.mu.Lock()
	defer m.uiState.mu.Unlock()
	state, err := m.uiState.loadPersistenceFile()
	if err != nil {
		return err
	}
	layouts := state.Tables.GridTable[gridTablePersistenceVersionKey]
	state.Tables.GridTable[gridTablePersistenceVersionKey] = convertLayouts(layouts, ids.found)
	for name, workspace := range state.Workspaces {
		state.Workspaces[name] = m.convertWorkspace(workspace, ids)
	}
	state.SchemaVersion = persistenceSchemaVersion
	if !finished || *ids.found.missing {
		state.SchemaVersion = unfinishedConversionVersion
	}
	return m.uiState.savePersistenceFile(state)
}

// convertLayouts renames and converts table layouts. Their keys hold a hash of the
// cluster ID: gridtable:v1:<hash>:<view>[:<namespace>]. A table never has a layout
// under both its older and its current key: each version's first window deletes the
// layouts whose key it does not know.
func convertLayouts(layouts map[string]json.RawMessage, ids currentClusterIDs) map[string]json.RawMessage {
	hashes := currentLayoutHashes(ids.clusters)
	converted := make(map[string]json.RawMessage, len(layouts))
	for key, layout := range layouts {
		layout = convertLayout(layout, ids)
		older, view, _ := strings.Cut(strings.TrimPrefix(key, "gridtable:v1:"), ":")
		current, moved := hashes[older]
		if !moved {
			converted[key] = layout
		}
		for _, hash := range current {
			converted["gridtable:v1:"+hash+":"+view] = layout
		}
	}
	return converted
}

// currentLayoutHashes lists the hashes that replace the hash of each older ID.
func currentLayoutHashes(clusters map[string][]string) map[string][]string {
	hashes := map[string][]string{}
	for _, hash := range []func(string) string{layoutHash, layoutFallbackHash} {
		for older, ids := range clusters {
			for _, id := range ids {
				hashes[hash(older)] = append(hashes[hash(older)], hash(id))
			}
		}
	}
	return hashes
}

// layoutHash and layoutFallbackHash are computeClusterHash in
// gridTablePersistence.ts, with and without Web Crypto.
func layoutHash(clusterID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(clusterID)))
	return hex.EncodeToString(sum[:])[:12]
}

func layoutFallbackHash(clusterID string) string {
	input := []rune(strings.TrimSpace(clusterID))
	length := uint32(len(utf16.Encode(input)))
	h1, h2 := 0xdeadbeef^length, 0x41c6ce57^length
	for _, character := range input {
		h1 = (h1 ^ uint32(character)) * 2654435761
		h2 = (h2 ^ uint32(character)) * 1597334677
	}
	h1 = (h1^h1>>16)*2246822507 ^ (h2^h2>>13)*3266489909
	h2 = (h2^h2>>16)*2246822507 ^ (h1^h1>>13)*3266489909
	return fmt.Sprintf("%08x%08x", h2, h1)[:12]
}

// convertLayout converts the filters of one saved table. Versions 1 and 2 saved
// each filter as a plain list, where an empty list meant everything.
func convertLayout(layout json.RawMessage, ids currentClusterIDs) json.RawMessage {
	return editJSONObject(layout, func(fields map[string]json.RawMessage) {
		if version := string(fields["version"]); version == "1" || version == "2" {
			fields["version"] = json.RawMessage("3")
		}
		editJSONField(fields, "filters", func(filters map[string]json.RawMessage) {
			convertLayoutFilter(filters, "kinds", slices.Clone)
			convertLayoutFilter(filters, "namespaces", slices.Clone)
			convertLayoutFilter(filters, "clusters", ids.replaceIn)
			editJSONField(filters, "queryFacets", func(facets map[string]json.RawMessage) {
				for name := range facets {
					convertLayoutFilter(facets, name, slices.Clone)
				}
			})
		})
	})
}

func convertLayoutFilter(filters map[string]json.RawMessage, name string, convert func([]string) []string) {
	var selection FavoriteFilterSelection
	var list []string
	if err := json.Unmarshal(filters[name], &list); err == nil {
		selection = migrateFavoriteFilterSelectionV1(list)
	} else if err := json.Unmarshal(filters[name], &selection); err != nil || selection.Mode != "some" {
		return
	}
	selection.Values = convert(selection.Values)
	filters[name] = mustMarshalJSON(selection)
}

func (m *savedDataMigration) convertWorkspace(workspace NamedWorkspace, ids olderClusterIDs) NamedWorkspace {
	labels := map[string]string{}
	current := func(clusterID string) string {
		if opened := ids.opened.of(clusterID); len(opened) > 0 {
			clusterID = opened[0]
		}
		if label := m.clusterRuntime.clusterLabelForID(clusterID); label != clusterID {
			labels[clusterID] = label
		}
		return clusterID
	}
	for i := range workspace.AppWindows {
		window := &workspace.AppWindows[i]
		window.SelectedClusterID = current(window.SelectedClusterID)
		for j := range window.ClusterTabs {
			tab := &window.ClusterTabs[j]
			tab.ClusterID = current(tab.ClusterID)
			tab.ViewState = convertClusterViewState(tab.ViewState, ids.opened, current)
		}
		if window.GlobalView != nil {
			window.GlobalView.Tables = convertLayouts(window.GlobalView.Tables, ids.opened)
		}
		for j := range window.DockedGroups {
			convertPanelGroup(&window.DockedGroups[j].Group, current)
		}
	}
	for i := range workspace.PanelWindows {
		convertPanelGroup(&workspace.PanelWindows[i].Group, current)
	}
	maps.Copy(labels, workspace.ClusterLabels)
	workspace.ClusterLabels = labels
	return workspace
}

func convertClusterViewState(state json.RawMessage, ids currentClusterIDs, current func(string) string) json.RawMessage {
	return editJSONObject(state, func(fields map[string]json.RawMessage) {
		var clusterID string
		if err := json.Unmarshal(fields["clusterId"], &clusterID); err == nil {
			fields["clusterId"] = mustMarshalJSON(current(clusterID))
		}
		editJSONField(fields, "navigation", func(navigation map[string]json.RawMessage) {
			// API Resources replaced the CRDs view.
			if string(navigation["activeClusterView"]) == `"crds"` {
				navigation["activeClusterView"] = json.RawMessage(`"api-resources"`)
			}
		})
		var tables map[string]json.RawMessage
		if err := json.Unmarshal(fields["tables"], &tables); err == nil && tables != nil {
			fields["tables"] = mustMarshalJSON(convertLayouts(tables, ids))
		}
	})
}

func convertPanelGroup(group *panelwindow.WorkspaceGroup, current func(string) string) {
	older := group.ClusterID
	group.ClusterID = current(older)
	if group.ClusterID == older {
		return
	}
	group.ActivePanelID = convertPanelID(group.ActivePanelID, older, group.ClusterID)
	for i := range group.Tabs {
		tab := &group.Tabs[i]
		tab.PanelID = convertPanelID(tab.PanelID, older, group.ClusterID)
		for _, id := range []*string{&tab.ObjectRef.ClusterID, &tab.IdentityRef.ClusterID, &tab.APIResourceRef.ClusterID} {
			if *id == older {
				*id = group.ClusterID
			}
		}
	}
}

// convertPanelID replaces the cluster in an ID made by panelTargetId in
// panelTarget.ts: obj:<cluster>:… or obj:<target>:["<cluster>",…].
func convertPanelID(panelID, older, current string) string {
	quoted := string(mustMarshalJSON(older))
	for _, prefix := range []struct{ older, current string }{
		{"obj:" + older + ":", "obj:" + current + ":"},
		{"obj:identity:[" + quoted + ",", `obj:identity:["` + current + `",`},
		{"obj:api-resource:[" + quoted + ",", `obj:api-resource:["` + current + `",`},
	} {
		if rest, found := strings.CutPrefix(panelID, prefix.older); found {
			return prefix.current + rest
		}
	}
	return panelID
}

// editJSONObject changes some fields of a saved object and keeps the others,
// whatever they hold. Anything but an object is returned as it is.
func editJSONObject(data json.RawMessage, edit func(map[string]json.RawMessage)) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return data
	}
	edit(fields)
	return mustMarshalJSON(fields)
}

func editJSONField(fields map[string]json.RawMessage, name string, edit func(map[string]json.RawMessage)) {
	if value, exists := fields[name]; exists {
		fields[name] = editJSONObject(value, edit)
	}
}

// mustMarshalJSON writes strings as JavaScript does. Its values always encode.
func mustMarshalJSON(value any) json.RawMessage {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic(err)
	}
	return bytes.TrimSpace(encoded.Bytes())
}
