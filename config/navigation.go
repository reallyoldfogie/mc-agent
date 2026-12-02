package config

import (
	"flag"
	"reflect"
	"strings"

	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
)

// NavigationFlagOverrides holds only explicitly supplied navigation flags.
type NavigationFlagOverrides struct {
	Settings navconfig.Settings
}

// RegisterNavigationFlags registers one explicit flag per shared setting.
// Units match JSON: durations are seconds except poll-milliseconds.
func RegisterNavigationFlags(flags *flag.FlagSet) *NavigationFlagOverrides {
	overrides := &NavigationFlagOverrides{}
	values := reflect.ValueOf(&overrides.Settings).Elem()
	settingsType := values.Type()
	for index := range values.NumField() {
		field := values.Field(index)
		name := "navigation-" + strings.ReplaceAll(settingsType.Field(index).Tag.Get("json"), "_", "-")
		help := "navigation " + strings.ReplaceAll(name, "-", " ") + " (overrides config file/env; zero selects default)"
		switch field.Kind() {
		case reflect.Bool:
			flags.BoolVar(field.Addr().Interface().(*bool), name, false, help)
		case reflect.Int:
			flags.IntVar(field.Addr().Interface().(*int), name, 0, help)
		case reflect.Float64:
			flags.Float64Var(field.Addr().Interface().(*float64), name, 0, help)
		}
	}
	return overrides
}

// ApplyNavigationFlags preserves JSON/ENV values for flags not supplied.
func ApplyNavigationFlags(settings *navconfig.Settings, flags *flag.FlagSet, overrides *NavigationFlagOverrides) {
	source := reflect.ValueOf(overrides.Settings)
	target := reflect.ValueOf(settings).Elem()
	settingsType := target.Type()
	flags.Visit(func(option *flag.Flag) {
		for index := range target.NumField() {
			name := "navigation-" + strings.ReplaceAll(settingsType.Field(index).Tag.Get("json"), "_", "-")
			if option.Name == name {
				target.Field(index).Set(source.Field(index))
				break
			}
		}
	})
}

// ValidateNavigation checks the final merged values before normalization.
// Zero selects defaults. Reject non-finite values and values that cannot be
// converted safely to the shared duration units.
func ValidateNavigation(settings navconfig.Settings) error {
	return settings.Validate()
}
