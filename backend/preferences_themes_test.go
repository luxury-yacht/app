package backend

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
)

// themeColorKeys are the theme color fields. Settings files written before
// per-window themes also held them as shared active colors.
var themeColorKeys = []string{
	"paletteHueLight", "paletteSaturationLight", "paletteBrightnessLight", "palettePreserveBackgroundLight",
	"paletteHueDark", "paletteSaturationDark", "paletteBrightnessDark", "palettePreserveBackgroundDark",
	"accentColorLight", "accentColorDark", "linkColorLight", "linkColorDark",
}

// savedPreferenceKeys reads the keys of settings.json's preferences object.
func savedPreferenceKeys(t *testing.T, preferences *PreferencesService) map[string]json.RawMessage {
	t.Helper()
	path, err := preferences.getSettingsFilePath()
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var file struct {
		Preferences map[string]json.RawMessage `json:"preferences"`
	}
	require.NoError(t, json.Unmarshal(data, &file))
	return file.Preferences
}

// Every schema theme field is bound, in schema order, to the Theme field the
// frontend reads under the same JSON name, and Theme has no color field the
// schema leaves out, so saving validates and reading repairs every color a
// theme holds. Every field is sent even at its empty default, because the
// frontend reads each one as present.
func TestEveryThemeFieldIsBoundToItsThemeField(t *testing.T) {
	specs := preferenceschema.ThemeFields()
	specKeys := make([]string, 0, len(specs))
	for _, spec := range specs {
		specKeys = append(specKeys, spec.Key)
	}
	boundKeys := make([]string, 0, len(themeFieldTable))
	for _, field := range themeFieldTable {
		boundKeys = append(boundKeys, field.spec.Key)
	}
	require.Equal(t, specKeys, boundKeys)

	identity := map[string]bool{"id": true, "name": true, "clusterPattern": true}
	fields := reflect.TypeFor[Theme]()
	var tagged []string
	for index := range fields.NumField() {
		name := strings.Split(fields.Field(index).Tag.Get("json"), ",")[0]
		if !identity[name] {
			tagged = append(tagged, name)
		}
	}
	require.ElementsMatch(t, specKeys, tagged)

	defaults, err := json.Marshal(defaultThemeValues())
	require.NoError(t, err)
	var sent map[string]any
	require.NoError(t, json.Unmarshal(defaults, &sent))
	for _, key := range specKeys {
		require.Contains(t, sent, key)
	}

	for _, field := range themeFieldTable {
		theme := defaultThemeValues()
		value := nonDefaultValue(field.spec)
		field.set(&theme, value)
		data, err := json.Marshal(theme)
		require.NoError(t, err)
		var encoded map[string]any
		require.NoError(t, json.Unmarshal(data, &encoded))
		require.EqualValues(t, value, encoded[field.spec.Key], field.spec.Key)
	}
}

// TestGetThemes_Default verifies that GetThemes always returns the protected
// default theme.
func TestGetThemes_Default(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	assert.Equal(t, "default", themes[0].ID)
	assert.Equal(t, "default", themes[0].Name)
	assert.Empty(t, themes[0].ClusterPattern)
}

// MIGRATION: delete this test.
// TestLoadSettingsFileSeedsDefaultThemeFromActivePreferences verifies that
// upgrades from settings files without a saved default theme preserve the
// user's old shared active colors as the new default theme, and the next save
// drops the old keys: saved themes are the only stored colors.
func TestLoadSettingsFileSeedsDefaultThemeFromActivePreferences(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	configPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, configPath, []byte(`{
		"schemaVersion": 1,
		"preferences": {
			"appearanceMode": "dark",
			"paletteHueLight": 18,
			"paletteSaturationLight": 22,
			"paletteBrightnessLight": 4,
			"paletteHueDark": 210,
			"paletteSaturationDark": 35,
			"paletteBrightnessDark": -7,
			"palettePreserveBackgroundDark": false,
			"accentColorLight": "#123456",
			"accentColorDark": "#abcdef",
			"linkColorLight": "#654321",
			"linkColorDark": "#fedcba"
		}
	}`), 0o644)

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	defaultTheme := themes[0]
	assert.Equal(t, "default", defaultTheme.ID)
	assert.Equal(t, 18, defaultTheme.PaletteHueLight)
	assert.Equal(t, 22, defaultTheme.PaletteSaturationLight)
	assert.Equal(t, 4, defaultTheme.PaletteBrightnessLight)
	assert.Equal(t, 210, defaultTheme.PaletteHueDark)
	assert.Equal(t, 35, defaultTheme.PaletteSaturationDark)
	assert.Equal(t, -7, defaultTheme.PaletteBrightnessDark)
	// Absent from the file, so the preference default (on).
	assert.True(t, defaultTheme.PalettePreserveBackgroundLight)
	assert.False(t, defaultTheme.PalettePreserveBackgroundDark)
	assert.Equal(t, "#123456", defaultTheme.AccentColorLight)
	assert.Equal(t, "#abcdef", defaultTheme.AccentColorDark)
	assert.Equal(t, "#654321", defaultTheme.LinkColorLight)
	assert.Equal(t, "#fedcba", defaultTheme.LinkColorDark)

	require.NoError(t, updatePreference(app.Preferences, preferenceschema.KeyUseShortResourceNames, true))
	saved := savedPreferenceKeys(t, app.Preferences)
	var kept []string
	for _, key := range themeColorKeys {
		if _, ok := saved[key]; ok {
			kept = append(kept, key)
		}
	}
	assert.Empty(t, kept)
	themes, err = app.Preferences.GetThemes()
	require.NoError(t, err)
	assert.Equal(t, 18, themes[0].PaletteHueLight)
	assert.Equal(t, "#fedcba", themes[0].LinkColorDark)
}

// MIGRATION: delete this test.
// Settings files from before per-mode palettes held one hue, saturation, and
// brightness; they seed both modes of the default theme.
func TestLoadSettingsFileSeedsDefaultThemeFromSingleValuePalette(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	configPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, configPath, []byte(`{
		"schemaVersion": 1,
		"preferences": {"paletteHue": 180, "paletteSaturation": 65, "paletteBrightness": -10}
	}`), 0o644)

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	tint := func(theme Theme) [6]int {
		return [6]int{
			theme.PaletteHueLight, theme.PaletteSaturationLight, theme.PaletteBrightnessLight,
			theme.PaletteHueDark, theme.PaletteSaturationDark, theme.PaletteBrightnessDark,
		}
	}
	assert.Equal(t, [6]int{180, 65, -10, 180, 65, -10}, tint(themes[0]))
}

// Themes hold the only stored colors, so a theme read from settings.json is
// repaired like any stored value: out-of-range numbers clamp and a malformed
// color falls back to the default.
func TestSavedThemesAreRepairedWhenRead(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	configPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, configPath, []byte(`{
		"schemaVersion": 1,
		"preferences": {
			"themes": [
				{"id": "loud", "name": "Loud", "clusterPattern": "dev*",
					"paletteHueLight": 999, "paletteSaturationLight": 150,
					"paletteBrightnessLight": -80, "accentColorLight": "#zzz"},
				{"id": "default", "name": "default", "clusterPattern": ""}
			]
		}
	}`), 0o644)

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 2)
	loud := themes[0]
	assert.Equal(t, []any{360, 100, -50, ""}, []any{
		loud.PaletteHueLight, loud.PaletteSaturationLight, loud.PaletteBrightnessLight, loud.AccentColorLight,
	})
}

// CreateTheme checks each color field the way a preference write is checked: a
// malformed color is rejected and an out-of-range number is clamped.
func TestCreateThemeValidatesColorFields(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	err := app.Preferences.CreateTheme(Theme{
		ID: "t-1", Name: "Broken", ClusterPattern: "dev*", AccentColorLight: "#zzz",
	})
	require.Error(t, err)

	require.NoError(t, app.Preferences.CreateTheme(Theme{
		ID: "t-1", Name: "Loud", ClusterPattern: "dev*", PaletteSaturationDark: 150,
	}))
	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 2)
	assert.Equal(t, 100, themes[0].PaletteSaturationDark)
}

// A fresh install's default theme preserves the background (the option's
// default), so windows painting it keep the background untinted.
func TestDefaultThemePreservesBackgroundOnFreshInstall(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	assert.True(t, themes[0].PalettePreserveBackgroundLight)
	assert.True(t, themes[0].PalettePreserveBackgroundDark)
}

// Themes saved before the preserve-background option read its default (on)
// for the keys they lack; a saved false stays false.
func TestSettingsSavedWithoutPreserveBackgroundReadTheDefault(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	configPath, err := app.Preferences.getSettingsFilePath()
	require.NoError(t, err)
	writeTestFileWithParents(t, configPath, []byte(`{
		"schemaVersion": 1,
		"preferences": {
			"themes": [
				{"id": "ocean", "name": "Ocean", "clusterPattern": "prod*", "paletteHueLight": 210},
				{"id": "paper", "name": "Paper", "clusterPattern": "dev*", "palettePreserveBackgroundLight": false},
				{"id": "default", "name": "default", "clusterPattern": ""}
			]
		}
	}`), 0o644)
	preserved := func(theme Theme) [2]bool {
		return [2]bool{theme.PalettePreserveBackgroundLight, theme.PalettePreserveBackgroundDark}
	}

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 3)
	assert.Equal(t, 210, themes[0].PaletteHueLight)
	assert.Equal(t, [2]bool{true, true}, preserved(themes[0]))
	assert.Equal(t, [2]bool{false, true}, preserved(themes[1]))
	assert.Equal(t, [2]bool{true, true}, preserved(themes[2]))
}

// A created theme joins the library just before the default theme; an ID
// already in the library, the default theme's included, is rejected rather
// than overwriting the saved theme.
func TestCreateThemeAddsANewThemeOnly(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	require.NoError(t, app.Preferences.CreateTheme(Theme{
		ID: "t-1", Name: "Danger Red", ClusterPattern: "prod*", PaletteHueLight: 5,
	}))

	for _, id := range []string{"t-1", "default"} {
		err := app.Preferences.CreateTheme(Theme{ID: id, Name: "Replacement", PaletteHueLight: 99})
		require.Error(t, err)
		assert.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason, id)
	}
	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 2)
	assert.Equal(t, []string{"t-1", "Danger Red", "prod*"}, []string{themes[0].ID, themes[0].Name, themes[0].ClusterPattern})
	assert.Equal(t, 5, themes[0].PaletteHueLight)
	assert.Equal(t, "default", themes[1].ID)
	assert.NotEqual(t, 99, themes[1].PaletteHueLight)
}

// Each update writes only the fields it names onto the saved theme, so a color
// edit made from a copy taken before a rename cannot undo the rename (or move
// a cluster to another theme by restoring the old pattern).
func TestUpdateThemeChangesOnlyTheNamedFields(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	require.NoError(t, app.Preferences.CreateTheme(Theme{
		ID: "t-1", Name: "Red", ClusterPattern: "prod*", PaletteHueLight: 10, AccentColorLight: "#112233",
	}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-2", Name: "Blue", ClusterPattern: "dev*"}))

	require.NoError(t, app.Preferences.UpdateTheme(UpdateThemeRequest{ID: "t-1", Changes: []ThemeChange{
		{Key: "name", Value: "Production"},
		{Key: "clusterPattern", Value: "prod-*"},
	}}))
	// Values arrive from the frontend as JSON numbers.
	require.NoError(t, app.Preferences.UpdateTheme(UpdateThemeRequest{ID: "t-1", Changes: []ThemeChange{
		{Key: "paletteHueLight", Value: float64(200)},
	}}))

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 3)
	updated := themes[0]
	assert.Equal(t, []string{"t-1", "Production", "prod-*", "#112233"},
		[]string{updated.ID, updated.Name, updated.ClusterPattern, updated.AccentColorLight})
	assert.Equal(t, 200, updated.PaletteHueLight)
	assert.Equal(t, []string{"t-2", "Blue", "dev*"}, []string{themes[1].ID, themes[1].Name, themes[1].ClusterPattern})
	matched, err := app.Preferences.MatchThemeForCluster("prod-east")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-1", matched.ID)
}

// An update of a theme that is gone (deleted here or in another window) fails
// instead of bringing the theme back.
func TestUpdateThemeNeverRecreatesADeletedTheme(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-1", Name: "Red", ClusterPattern: "prod*"}))
	require.NoError(t, app.Preferences.DeleteTheme("t-1"))

	err := app.Preferences.UpdateTheme(UpdateThemeRequest{ID: "t-1", Changes: []ThemeChange{
		{Key: "paletteHueLight", Value: float64(40)},
	}})

	assert.Equal(t, errorstatus.ReasonNotFound, errorstatus.Classify(err).Reason)
	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	assert.Equal(t, "default", themes[0].ID)
}

// A batch with any change the theme rules reject is the caller's bad request
// and saves none of it.
func TestUpdateThemeRejectsAnInvalidBatchWhole(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-1", Name: "Red", ClusterPattern: "prod*"}))
	before, err := app.Preferences.GetThemes()
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		change ThemeChange
	}{
		{"unknown field", ThemeChange{Key: "id", Value: "t-2"}},
		{"malformed color", ThemeChange{Key: "accentColorLight", Value: "#zzz"}},
		{"wrong type", ThemeChange{Key: "paletteHueLight", Value: "red"}},
		{"empty name", ThemeChange{Key: "name", Value: ""}},
		{"name not text", ThemeChange{Key: "name", Value: float64(3)}},
		{"invalid pattern", ThemeChange{Key: "clusterPattern", Value: "prod-["}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := app.Preferences.UpdateTheme(UpdateThemeRequest{ID: "t-1", Changes: []ThemeChange{
				{Key: "paletteHueLight", Value: float64(90)},
				tc.change,
			}})
			assert.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason)
			after, err := app.Preferences.GetThemes()
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}

	err = app.Preferences.UpdateTheme(UpdateThemeRequest{Changes: []ThemeChange{{Key: "name", Value: "X"}}})
	assert.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason)
}

// TestCreateTheme_Validation verifies that CreateTheme rejects themes without
// required fields.
func TestCreateTheme_Validation(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	for name, theme := range map[string]Theme{
		"missing ID":              {Name: "No ID"},
		"missing name":            {ID: "t-1"},
		"invalid cluster pattern": {ID: "t-1", Name: "Bad Pattern", ClusterPattern: "prod-["},
	} {
		err := app.Preferences.CreateTheme(theme)
		assert.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason, name)
	}
	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	assert.Len(t, themes, 1)
}

func TestAppValidateThemeClusterPattern(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	result := app.Preferences.ValidateThemeClusterPattern("prod-[a-z]*")
	require.True(t, result.Valid)
	assert.Empty(t, result.Message)

	result = app.Preferences.ValidateThemeClusterPattern("prod-[")
	require.False(t, result.Valid)
	assert.Equal(t, "Invalid cluster pattern: missing closing bracket.", result.Message)

	result = app.Preferences.ValidateThemeClusterPattern(`prod-\`)
	require.False(t, result.Valid)
	assert.Equal(t, "Invalid cluster pattern: trailing escape.", result.Message)
}

// The default theme's colors can be updated, but it cannot be renamed or
// given a pattern: it stays the catch-all.
func TestUpdateThemeKeepsTheDefaultThemeIdentity(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	require.NoError(t, app.Preferences.UpdateTheme(UpdateThemeRequest{ID: "default", Changes: []ThemeChange{
		{Key: "name", Value: "Renamed"},
		{Key: "clusterPattern", Value: "prod-*"},
		{Key: "paletteHueLight", Value: float64(25)},
		{Key: "paletteSaturationLight", Value: float64(50)},
		{Key: "paletteBrightnessLight", Value: float64(10)},
	}}))

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 1)
	assert.Equal(t, "default", themes[0].ID)
	assert.Equal(t, "default", themes[0].Name)
	assert.Empty(t, themes[0].ClusterPattern)
	assert.Equal(t, 25, themes[0].PaletteHueLight)
	assert.Equal(t, 50, themes[0].PaletteSaturationLight)
	assert.Equal(t, 10, themes[0].PaletteBrightnessLight)
}

// TestDeleteTheme verifies that DeleteTheme removes a theme by ID.
func TestDeleteTheme(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// Seed two themes.
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-1", Name: "Red"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-2", Name: "Blue"}))

	// Delete the first.
	require.NoError(t, app.Preferences.DeleteTheme("t-1"))

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 2)
	assert.Equal(t, "t-2", themes[0].ID)
	assert.Equal(t, "default", themes[1].ID)
}

// Deleting a theme that is not in the library (another window deleted it
// first) reports it as not found, so the caller can treat it as done.
func TestDeleteTheme_NotFound(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	err := app.Preferences.DeleteTheme("non-existent")
	assert.Equal(t, errorstatus.ReasonNotFound, errorstatus.Classify(err).Reason)
}

// TestDeleteTheme_DefaultProtected verifies that the default theme cannot be
// deleted.
func TestDeleteTheme_DefaultProtected(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	err := app.Preferences.DeleteTheme("default")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default theme cannot be deleted")
}

// TestReorderThemes verifies that ReorderThemes rearranges themes according to
// the supplied ID list.
func TestReorderThemes(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// Seed three themes in order.
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-1", Name: "Red"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-2", Name: "Blue"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-3", Name: "Green"}))

	// Reorder: reverse the list.
	require.NoError(t, app.Preferences.ReorderThemes([]string{"t-3", "t-2", "t-1", "default"}))

	themes, err := app.Preferences.GetThemes()
	require.NoError(t, err)
	require.Len(t, themes, 4)
	assert.Equal(t, "t-3", themes[0].ID)
	assert.Equal(t, "t-2", themes[1].ID)
	assert.Equal(t, "t-1", themes[2].ID)
	assert.Equal(t, "default", themes[3].ID)
	// Verify full theme data survived the reorder.
	assert.Equal(t, "Green", themes[0].Name)
	assert.Equal(t, "Blue", themes[1].Name)
	assert.Equal(t, "Red", themes[2].Name)
}

// TestReorderThemes_InvalidIDs verifies that ReorderThemes returns errors for
// mismatched ID lists.
func TestReorderThemes_InvalidIDs(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-1", Name: "Red"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-2", Name: "Blue"}))

	// Wrong count (too few IDs).
	err := app.Preferences.ReorderThemes([]string{"t-1", "default"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id count mismatch")

	// Wrong count (too many IDs).
	err = app.Preferences.ReorderThemes([]string{"t-1", "t-2", "t-3", "default"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id count mismatch")

	// Correct count but unknown ID.
	err = app.Preferences.ReorderThemes([]string{"t-1", "unknown", "default"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown theme ID: unknown")

	// Correct IDs but default moved away from the bottom.
	err = app.Preferences.ReorderThemes([]string{"default", "t-2", "t-1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default theme must remain last")
}

// TestMatchThemeForCluster_Match verifies that MatchThemeForCluster returns the
// correct theme when a pattern matches the given context name.
func TestMatchThemeForCluster_Match(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// Save themes with patterns.
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-dev", Name: "Dev Green", ClusterPattern: "dev-*"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-prod", Name: "Prod Red", ClusterPattern: "prod-*"}))

	// Match a dev context.
	matched, err := app.Preferences.MatchThemeForCluster("dev-us-east-1")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-dev", matched.ID)
	assert.Equal(t, "Dev Green", matched.Name)

	// Match a prod context.
	matched, err = app.Preferences.MatchThemeForCluster("prod-eu-west-1")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-prod", matched.ID)
	assert.Equal(t, "Prod Red", matched.Name)
}

// TestMatchThemeForCluster_DefaultFallback verifies that MatchThemeForCluster
// returns the protected default theme when no other pattern matches.
func TestMatchThemeForCluster_DefaultFallback(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-prod", Name: "Prod Red", ClusterPattern: "prod-*"}))

	matched, err := app.Preferences.MatchThemeForCluster("staging-us-east-1")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "default", matched.ID)
}

// TestMatchThemeForCluster_FirstMatchWins verifies that when multiple themes
// match a context name, the first one in list order is returned.
func TestMatchThemeForCluster_FirstMatchWins(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// Both patterns match "dev-cluster".
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-first", Name: "First Match", ClusterPattern: "dev-*"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-second", Name: "Second Match", ClusterPattern: "dev-cluster"}))

	matched, err := app.Preferences.MatchThemeForCluster("dev-cluster")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-first", matched.ID, "expected the first matching theme in list order")
}

// TestMatchThemeForCluster_EmptyPattern verifies that themes with an empty
// ClusterPattern are treated as a catch-all "*" pattern.
func TestMatchThemeForCluster_EmptyPattern(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// First theme has no pattern, so it behaves like "*".
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-catchall", Name: "Catch All", ClusterPattern: ""}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-dev", Name: "Dev", ClusterPattern: "dev-*"}))

	matched, err := app.Preferences.MatchThemeForCluster("dev-cluster")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-catchall", matched.ID, "empty pattern should match and preserve first-match ordering")

	// Empty pattern also matches a context name no explicit pattern covers.
	matched, err = app.Preferences.MatchThemeForCluster("random-cluster")
	require.NoError(t, err)
	require.NotNil(t, matched)
	assert.Equal(t, "t-catchall", matched.ID)
}

// TestMatchThemeForCluster_Wildcards tests the app glob patterns supported by
// saved themes: star (*), question mark (?), and character classes.
func TestMatchThemeForCluster_Wildcards(t *testing.T) {
	setTestConfigEnv(t)
	app := newClusterRuntimeTestFixture(t)

	// Save themes with different wildcard patterns.
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-star", Name: "Star", ClusterPattern: "*dev*"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-question", Name: "Question", ClusterPattern: "stg-?"}))
	require.NoError(t, app.Preferences.CreateTheme(Theme{ID: "t-prefix", Name: "Prefix", ClusterPattern: "prod*"}))

	tests := []struct {
		contextName string
		expectID    string
		expectNil   bool
	}{
		// *dev* matches anything containing "dev".
		{"my-dev-cluster", "t-star", false},
		{"dev-east", "t-star", false},
		{"development", "t-star", false},

		// stg-? matches "stg-" followed by exactly one character.
		{"stg-1", "t-question", false},
		{"stg-a", "t-question", false},
		// stg-? does NOT match "stg-12" (two chars after dash), so default wins.
		{"stg-12", "default", false},

		// prod* matches anything starting with "prod".
		{"prod-us-east-1", "t-prefix", false},
		{"production", "t-prefix", false},

		// No explicit match, so default wins.
		{"local-cluster", "default", false},
		{"arn:aws:eks:us-east-1:123456789012:cluster/local", "default", false},
	}

	for _, tc := range tests {
		t.Run(tc.contextName, func(t *testing.T) {
			matched, err := app.Preferences.MatchThemeForCluster(tc.contextName)
			require.NoError(t, err)
			if tc.expectNil {
				assert.Nil(t, matched, "expected no match for %q", tc.contextName)
			} else {
				require.NotNil(t, matched, "expected a match for %q", tc.contextName)
				assert.Equal(t, tc.expectID, matched.ID)
			}
		})
	}
}

// A failed theme write must not leak into the cache that later preference writes persist.
func TestThemeLibraryMutationsPublishOnlyAfterPersistence(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete", "reorder"} {
		t.Run(operation, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newClusterRuntimeTestFixture(t)
			preferences := app.Preferences
			require.NoError(t, preferences.CreateTheme(Theme{ID: "one", Name: "One"}))
			require.NoError(t, preferences.CreateTheme(Theme{ID: "two", Name: "Two"}))
			ensurePreferencesLoaded(t, preferences)
			before, err := preferences.GetAppSettings()
			require.NoError(t, err)
			path, err := preferences.getSettingsFilePath()
			require.NoError(t, err)
			diskBefore, err := os.ReadFile(path)
			require.NoError(t, err)
			mutate := func() error {
				switch operation {
				case "create":
					return preferences.CreateTheme(Theme{ID: "three", Name: "Three"})
				case "update":
					return preferences.UpdateTheme(UpdateThemeRequest{ID: "one", Changes: []ThemeChange{
						{Key: "name", Value: "Updated"},
					}})
				case "delete":
					return preferences.DeleteTheme("one")
				default:
					return preferences.ReorderThemes([]string{"two", "one", "default"})
				}
			}
			originalWrite := writeSettingsFileAtomic
			t.Cleanup(func() { writeSettingsFileAtomic = originalWrite })
			failure := errors.New("forced theme write failure")
			writeSettingsFileAtomic = func(string, []byte, os.FileMode) error { return failure }
			require.ErrorIs(t, mutate(), failure)
			afterFailure, err := preferences.GetAppSettings()
			require.NoError(t, err)
			assert.Equal(t, before.Themes, afterFailure.Themes)
			diskAfter, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, diskBefore, diskAfter)

			writeSettingsFileAtomic = originalWrite
			require.NoError(t, mutate())
			saved, err := preferences.GetThemes()
			require.NoError(t, err)
			assert.NotEqual(t, before.Themes, saved)
			cached, err := preferences.GetAppSettings()
			require.NoError(t, err)
			assert.Equal(t, saved, cached.Themes)
			require.NoError(t, updatePreference(preferences, preferenceschema.KeyAppearanceMode, "dark"))
			afterPreferenceWrite, err := preferences.GetThemes()
			require.NoError(t, err)
			assert.Equal(t, saved, afterPreferenceWrite)
		})
	}
}

// nonDefaultValue picks a valid value other than the preference's default.
func nonDefaultValue(p preferenceschema.Preference) any {
	switch p.Type {
	case preferenceschema.Boolean:
		return !p.Default.(bool)
	case preferenceschema.Enum:
		for _, option := range p.Options {
			if option != p.Default {
				return option
			}
		}
	case preferenceschema.Color:
		return "#123456"
	case preferenceschema.String:
		return "HH:mm"
	case preferenceschema.Integer:
		for _, option := range p.IntOptions {
			if option != p.Default {
				return option
			}
		}
		if p.Max != nil {
			return *p.Max
		}
		return p.Default.(int) + 1
	}
	panic("no non-default value for " + p.Key)
}
