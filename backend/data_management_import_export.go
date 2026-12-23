package backend

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

const (
	settingsDataFormat           = "luxury-yacht-settings"
	settingsDataSchemaVersion    = 1
	favoritesDataFormat          = "luxury-yacht-favorites"
	favoritesDataSchemaVersion   = 2
	maximumDataImportFileBytes   = 10 << 20
	settingsDataDefaultFilename  = "luxury-yacht-settings.json"
	favoritesDataDefaultFilename = "luxury-yacht-favorites.json"
)

type DataManagementResult struct {
	Path     string `json:"path"`
	Canceled bool   `json:"canceled"`
	Imported int    `json:"imported,omitempty"`
}

type settingsDataFile struct {
	Format                string              `json:"format"`
	SchemaVersion         int                 `json:"schemaVersion"`
	ExportedAt            time.Time           `json:"exportedAt"`
	Preferences           settingsPreferences `json:"preferences"`
	KubeconfigSearchPaths []string            `json:"kubeconfigSearchPaths"`
}

type favoritesDataFile struct {
	Format        string     `json:"format"`
	SchemaVersion int        `json:"schemaVersion"`
	ExportedAt    time.Time  `json:"exportedAt"`
	Favorites     []Favorite `json:"favorites"`
	// Clusters are favorite kubeconfig selections; exports made before
	// favorite clusters existed omit them.
	Clusters []string `json:"clusters,omitempty"`
}

func (c *DataManagementCoordinator) ExportSettings() (DataManagementResult, error) {
	if err := c.requireDataManagementContext(); err != nil {
		return DataManagementResult{}, err
	}

	settings, err := c.preferences.exportSettingsDocument()
	if err == nil {
		settings = normalizeSettingsFile(settings)
	}
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("load settings for export: %w", err)
	}

	document := settingsDataFile{
		Format:                settingsDataFormat,
		SchemaVersion:         settingsDataSchemaVersion,
		ExportedAt:            time.Now().UTC(),
		Preferences:           settings.Preferences,
		KubeconfigSearchPaths: append([]string(nil), settings.Kubeconfig.SearchPaths...),
	}
	return c.exportDataFile("Export Settings", settingsDataDefaultFilename, document)
}

func (c *DataManagementCoordinator) ImportSettings() (DataManagementResult, error) {
	if err := c.requireDataManagementContext(); err != nil {
		return DataManagementResult{}, err
	}
	path, canceled, err := c.chooseDataImportFile("Import Settings")
	if err != nil || canceled {
		return DataManagementResult{Canceled: canceled}, err
	}
	data, err := readDataImportFile(path)
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("read settings import: %w", err)
	}
	document, effects, err := decodeSettingsDataFile(data)
	if err != nil {
		return DataManagementResult{}, err
	}
	if err := c.runWorkspaceMutation("import-settings", func() error {
		if err := c.preferences.importSettingsDocument(document, effects); err != nil {
			return fmt.Errorf("save imported settings: %w", err)
		}
		if c.searchPathsChanged != nil {
			c.searchPathsChanged()
		}
		return nil
	}); err != nil {
		return DataManagementResult{}, err
	}
	return DataManagementResult{Path: path, Imported: 1}, nil
}

func (c *DataManagementCoordinator) ExportFavorites() (DataManagementResult, error) {
	if err := c.requireDataManagementContext(); err != nil {
		return DataManagementResult{}, err
	}
	favorites, clusters, err := c.favorites.exportSnapshot()
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("load favorites for export: %w", err)
	}
	document := favoritesDataFile{
		Format:        favoritesDataFormat,
		SchemaVersion: favoritesDataSchemaVersion,
		ExportedAt:    time.Now().UTC(),
		Favorites:     favorites,
		Clusters:      clusters,
	}
	return c.exportDataFile("Export Favorites", favoritesDataDefaultFilename, document)
}

func (c *DataManagementCoordinator) ImportFavorites() (DataManagementResult, error) {
	if err := c.requireDataManagementContext(); err != nil {
		return DataManagementResult{}, err
	}
	path, canceled, err := c.chooseDataImportFile("Import Favorites")
	if err != nil || canceled {
		return DataManagementResult{Canceled: canceled}, err
	}
	data, err := readDataImportFile(path)
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("read favorites import: %w", err)
	}
	document, err := decodeFavoritesDataFile(data)
	if err != nil {
		return DataManagementResult{}, err
	}
	// MIGRATION: delete with the migrateFavorites field and dependency.
	if c.migrateFavorites != nil {
		if err := c.migrateFavorites(document.Favorites); err != nil {
			return DataManagementResult{}, fmt.Errorf("convert imported favorites: %w", err)
		}
	}

	err = c.favorites.importSnapshot(document.Favorites, document.Clusters)
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("save imported favorites: %w", err)
	}
	return DataManagementResult{Path: path, Imported: len(document.Favorites)}, nil
}

func (c *DataManagementCoordinator) exportDataFile(title, defaultFilename string, document any) (DataManagementResult, error) {
	path, err := c.desktopShell.promptForSaveFile(&application.SaveFileDialogOptions{
		Title:                title,
		Directory:            dataManagementDefaultDirectory(),
		Filename:             defaultFilename,
		Filters:              []application.FileFilter{{DisplayName: "JSON files (*.json)", Pattern: "*.json"}},
		CanCreateDirectories: true,
	})
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("select export file: %w", err)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return DataManagementResult{Canceled: true}, nil
	}

	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return DataManagementResult{}, fmt.Errorf("encode export: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return DataManagementResult{}, fmt.Errorf("write export: %w", err)
	}
	return DataManagementResult{Path: path}, nil
}

func (c *DataManagementCoordinator) chooseDataImportFile(title string) (path string, canceled bool, err error) {
	path, err = c.desktopShell.promptForOpenFile(&application.OpenFileDialogOptions{
		CanChooseFiles: true,
		Title:          title,
		Directory:      dataManagementDefaultDirectory(),
		Filters:        []application.FileFilter{{DisplayName: "JSON files (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return "", false, fmt.Errorf("select import file: %w", err)
	}
	path = strings.TrimSpace(path)
	return path, path == "", nil
}

func dataManagementDefaultDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func readDataImportFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maximumDataImportFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maximumDataImportFileBytes {
		return nil, fmt.Errorf("import file exceeds %d bytes", maximumDataImportFileBytes)
	}
	return data, nil
}

func decodeSettingsDataFile(data []byte) (*settingsDataFile, settingsSideEffects, error) {
	var document settingsDataFile
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, settingsSideEffects{}, fmt.Errorf("parse settings import: %w", err)
	}
	if document.Format != settingsDataFormat {
		return nil, settingsSideEffects{}, fmt.Errorf("selected file is not a Luxury Yacht settings export")
	}
	if document.SchemaVersion != settingsDataSchemaVersion {
		return nil, settingsSideEffects{}, fmt.Errorf("unsupported settings export schema version %d", document.SchemaVersion)
	}
	document.KubeconfigSearchPaths = normalizeKubeconfigSearchPaths(document.KubeconfigSearchPaths)
	if len(document.KubeconfigSearchPaths) == 0 {
		return nil, settingsSideEffects{}, fmt.Errorf("settings import must contain at least one kubeconfig search path")
	}

	imported := &settingsFile{
		SchemaVersion: settingsSchemaVersion,
		Preferences:   document.Preferences,
		Kubeconfig:    settingsKubeconfig{SearchPaths: document.KubeconfigSearchPaths},
	}
	effects, err := validateImportedPreferences(imported)
	if err != nil {
		return nil, settingsSideEffects{}, err
	}
	// Normalizing repairs theme colors, so check them as written first.
	if err := validateImportedThemeColors(document.Preferences.Themes); err != nil {
		return nil, settingsSideEffects{}, err
	}
	document.Preferences = normalizeSettingsFile(imported).Preferences
	if err := validateImportedThemes(document.Preferences.Themes); err != nil {
		return nil, settingsSideEffects{}, err
	}
	return &document, effects, nil
}

// validateImportedPreferences checks the imported values as written, after only
// filling what is absent, so an unknown enum or malformed color rejects the
// import instead of being repaired away. It returns every effect the import
// must apply.
func validateImportedPreferences(imported *settingsFile) (settingsSideEffects, error) {
	completeSettingsFile(imported)
	values := &AppSettings{}
	readAppPreferences(&imported.Preferences, values)
	validated := getDefaultAppSettings()
	effects := settingsSideEffects{}
	for _, descriptor := range appPreferenceDescriptors() {
		if err := descriptor.apply(validated, descriptor.current(values), &effects); err != nil {
			return settingsSideEffects{}, fmt.Errorf("validate settings import: %w", err)
		}
	}
	return effects, nil
}

// validateImportedThemeColors rejects a malformed theme color instead of
// letting normalization repair it away.
func validateImportedThemeColors(themes []Theme) error {
	for _, theme := range themes {
		if _, err := validateThemeValues(theme); err != nil {
			return errorstatus.BadRequest(fmt.Errorf("validate settings import: theme %q: %w", theme.Name, err))
		}
	}
	return nil
}

func validateImportedThemes(themes []Theme) error {
	seen := make(map[string]struct{}, len(themes))
	for _, theme := range themes {
		if strings.TrimSpace(theme.ID) == "" {
			return errorstatus.BadRequest(fmt.Errorf("validate settings import: theme ID is required"))
		}
		if strings.TrimSpace(theme.Name) == "" {
			return errorstatus.BadRequest(fmt.Errorf("validate settings import: theme name is required"))
		}
		if _, exists := seen[theme.ID]; exists {
			return errorstatus.BadRequest(fmt.Errorf("validate settings import: duplicate theme ID %q", theme.ID))
		}
		seen[theme.ID] = struct{}{}
		if theme.ID != defaultThemeID {
			if err := validateThemeClusterPattern(theme.ClusterPattern); err != nil {
				return errorstatus.BadRequest(fmt.Errorf("validate settings import: theme %q: %w", theme.Name, err))
			}
		}
	}
	return nil
}

// MIGRATION: delete with decodeFavoritesDataV1 and its case in decodeFavoritesDataFile.
// favoritesDataFileV1 is the version 1 export: schema v3 favorites with one
// table state per split-view pane.
type favoritesDataFileV1 struct {
	Favorites []json.RawMessage `json:"favorites"`
}

func decodeFavoritesDataFile(data []byte) (*favoritesDataFile, error) {
	var document favoritesDataFile
	header := struct {
		Format        string `json:"format"`
		SchemaVersion int    `json:"schemaVersion"`
	}{}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("parse favorites import: %w", err)
	}
	if header.Format != favoritesDataFormat {
		return nil, fmt.Errorf("selected file is not a Luxury Yacht favorites export")
	}
	switch header.SchemaVersion {
	case 1:
		favorites, err := decodeFavoritesDataV1(data)
		if err != nil {
			return nil, err
		}
		document = favoritesDataFile{Format: header.Format, SchemaVersion: favoritesDataSchemaVersion, Favorites: favorites}
	case favoritesDataSchemaVersion:
		if err := json.Unmarshal(data, &document); err != nil {
			return nil, fmt.Errorf("parse favorites import: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported favorites export schema version %d", header.SchemaVersion)
	}
	seenIDs := make(map[string]struct{}, len(document.Favorites))
	seenNames := make(map[string]struct{}, len(document.Favorites))
	for index := range document.Favorites {
		if err := normalizeImportedFavorite(&document.Favorites[index], index, seenIDs, seenNames); err != nil {
			return nil, err
		}
	}
	return &document, nil
}

func decodeFavoritesDataV1(data []byte) ([]Favorite, error) {
	var legacy favoritesDataFileV1
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, fmt.Errorf("parse favorites import: %w", err)
	}
	favorites := make([]Favorite, 0, len(legacy.Favorites))
	for _, raw := range legacy.Favorites {
		favorite, err := migrateFavoriteV3(raw)
		if err != nil {
			return nil, err
		}
		favorites = append(favorites, favorite)
	}
	return favorites, nil
}

// normalizeImportedFavorite validates one imported favorite against the ones
// before it and normalizes its filters.
func normalizeImportedFavorite(favorite *Favorite, index int, seenIDs, seenNames map[string]struct{}) error {
	favorite.ID = strings.TrimSpace(favorite.ID)
	favorite.Name = strings.TrimSpace(favorite.Name)
	if favorite.ID == "" {
		return fmt.Errorf("favorite at index %d is missing an ID", index)
	}
	if favorite.Name == "" {
		return fmt.Errorf("favorite %q is missing a name", favorite.ID)
	}
	if _, exists := seenIDs[favorite.ID]; exists {
		return fmt.Errorf("duplicate favorite ID %q", favorite.ID)
	}
	seenIDs[favorite.ID] = struct{}{}
	if _, exists := seenNames[favorite.Name]; exists {
		return fmt.Errorf("duplicate favorite name %q", favorite.Name)
	}
	seenNames[favorite.Name] = struct{}{}
	normalizeFavoriteFilters(&favorite.Filters)
	favorite.Order = index
	return nil
}

func cloneFavorites(favorites []Favorite) []Favorite {
	data, err := json.Marshal(favorites)
	if err != nil {
		return append([]Favorite(nil), favorites...)
	}
	var cloned []Favorite
	if err := json.Unmarshal(data, &cloned); err != nil {
		return append([]Favorite(nil), favorites...)
	}
	return cloned
}
