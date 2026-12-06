package backend

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
)

// themeFieldDescriptor binds one theme color field declared in preferenceschema
// to the Theme field that holds it. The schema owns the default, bounds, and
// validation; themes are the only stored colors, so every saved theme is
// validated on save and repaired on read with the same rules as preferences.
type themeFieldDescriptor struct {
	spec    preferenceschema.Preference
	current func(*Theme) any
	set     func(*Theme, any)
}

// bindThemeField binds key to a Theme field of type T; T must match the spec's type.
func bindThemeField[T any](key string, field func(*Theme) *T) themeFieldDescriptor {
	return themeFieldDescriptor{
		spec:    preferenceschema.MustLookupThemeField(key),
		current: func(theme *Theme) any { return *field(theme) },
		set:     func(theme *Theme, value any) { *field(theme) = value.(T) },
	}
}

var themeFieldTable = []themeFieldDescriptor{
	bindThemeField(preferenceschema.ThemeFieldPaletteHueLight,
		func(t *Theme) *int { return &t.PaletteHueLight }),
	bindThemeField(preferenceschema.ThemeFieldPaletteSaturationLight,
		func(t *Theme) *int { return &t.PaletteSaturationLight }),
	bindThemeField(preferenceschema.ThemeFieldPaletteBrightnessLight,
		func(t *Theme) *int { return &t.PaletteBrightnessLight }),
	bindThemeField(preferenceschema.ThemeFieldPalettePreserveBackgroundLight,
		func(t *Theme) *bool { return &t.PalettePreserveBackgroundLight }),
	bindThemeField(preferenceschema.ThemeFieldPaletteHueDark,
		func(t *Theme) *int { return &t.PaletteHueDark }),
	bindThemeField(preferenceschema.ThemeFieldPaletteSaturationDark,
		func(t *Theme) *int { return &t.PaletteSaturationDark }),
	bindThemeField(preferenceschema.ThemeFieldPaletteBrightnessDark,
		func(t *Theme) *int { return &t.PaletteBrightnessDark }),
	bindThemeField(preferenceschema.ThemeFieldPalettePreserveBackgroundDark,
		func(t *Theme) *bool { return &t.PalettePreserveBackgroundDark }),
	bindThemeField(preferenceschema.ThemeFieldAccentColorLight,
		func(t *Theme) *string { return &t.AccentColorLight }),
	bindThemeField(preferenceschema.ThemeFieldAccentColorDark,
		func(t *Theme) *string { return &t.AccentColorDark }),
	bindThemeField(preferenceschema.ThemeFieldLinkColorLight,
		func(t *Theme) *string { return &t.LinkColorLight }),
	bindThemeField(preferenceschema.ThemeFieldLinkColorDark,
		func(t *Theme) *string { return &t.LinkColorDark }),
}

// defaultThemeValues is a theme with no identity holding every field's default.
func defaultThemeValues() Theme {
	var theme Theme
	for _, field := range themeFieldTable {
		field.set(&theme, field.spec.Default)
	}
	return theme
}

// repairThemeValues settles a theme read back from settings.json: anything the
// schema rejects becomes the field's default.
func repairThemeValues(theme Theme) Theme {
	for _, field := range themeFieldTable {
		field.set(&theme, field.spec.Repair(field.current(&theme)))
	}
	return theme
}

// applyThemeChange sets the field a theme change names. The value must have
// the field's type; validateTheme checks the result before it is stored.
func applyThemeChange(theme *Theme, change ThemeChange) error {
	switch change.Key {
	case "name":
		return setThemeText(&theme.Name, change)
	case "clusterPattern":
		return setThemeText(&theme.ClusterPattern, change)
	}
	for _, field := range themeFieldTable {
		if field.spec.Key == change.Key {
			value, err := field.spec.Validate(change.Value)
			if err != nil {
				return err
			}
			field.set(theme, value)
			return nil
		}
	}
	return fmt.Errorf("unknown theme field: %s", change.Key)
}

func setThemeText(target *string, change ThemeChange) error {
	value, ok := change.Value.(string)
	if !ok {
		return fmt.Errorf("%s: expected string value", change.Key)
	}
	*target = value
	return nil
}

// validateThemeValues checks a theme being saved: a malformed color is an
// error, and numbers are settled into their bounds.
func validateThemeValues(theme Theme) (Theme, error) {
	for _, field := range themeFieldTable {
		value, err := field.spec.Validate(field.current(&theme))
		if err != nil {
			return Theme{}, err
		}
		field.set(&theme, value)
	}
	return theme, nil
}
