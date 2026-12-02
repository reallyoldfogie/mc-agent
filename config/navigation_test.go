package config

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNavigationJSONEnvCLIPrecedence(t *testing.T) {
	settingsType := reflect.TypeFor[navconfig.Settings]()
	for index := range settingsType.NumField() {
		field := settingsType.Field(index)
		name := field.Tag.Get("json")
		t.Run(name, func(t *testing.T) {
			jsonValue, envValue, cliValue := any(2), "3", "4"
			if field.Type.Kind() == reflect.Bool {
				jsonValue, envValue, cliValue = true, "true", "false"
			}
			payload, err := json.Marshal(map[string]any{"navigation": map[string]any{name: jsonValue}})
			require.NoError(t, err)
			configPath := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(configPath, payload, 0600))
			settings, err := Load(configPath)
			require.NoError(t, err)
			fieldValue := func() any { return reflect.ValueOf(settings.Navigation).Field(index).Interface() }
			if field.Type.Kind() == reflect.Bool {
				assert.Equal(t, true, fieldValue())
			} else {
				assert.EqualValues(t, 2, fieldValue())
			}
			t.Setenv("TEST_NAVIGATION_"+strings.ToUpper(name), envValue)
			require.NoError(t, ApplyEnv(&settings, "TEST"))
			if field.Type.Kind() != reflect.Bool {
				assert.EqualValues(t, 3, fieldValue())
			}
			flags := flag.NewFlagSet("navigation", flag.ContinueOnError)
			overrides := RegisterNavigationFlags(flags)
			require.NoError(t, flags.Parse(nil))
			before := settings.Navigation
			ApplyNavigationFlags(&settings.Navigation, flags, overrides)
			assert.Equal(t, before, settings.Navigation, "omitted flags preserve lower layers")
			require.NoError(t, flags.Parse([]string{"-navigation-" + strings.ReplaceAll(name, "_", "-") + "=" + cliValue}))
			ApplyNavigationFlags(&settings.Navigation, flags, overrides)
			if field.Type.Kind() == reflect.Bool {
				assert.Equal(t, false, fieldValue(), "explicit false overrides true")
			} else {
				assert.EqualValues(t, 4, fieldValue())
			}
			require.NoError(t, ValidateNavigation(settings.Navigation))
		})
	}
}

func TestNavigationInvalidMergedValues(t *testing.T) {
	for _, raw := range []string{"NaN", "+Inf", "-Inf", "-1", "1e300"} {
		t.Run(raw, func(t *testing.T) {
			settings := Default()
			t.Setenv("TEST_NAVIGATION_WAIT_SECONDS", raw)
			require.NoError(t, ApplyEnv(&settings, "TEST"))
			require.ErrorContains(t, ValidateNavigation(settings.Navigation), "wait_seconds")
			flags := flag.NewFlagSet("navigation", flag.ContinueOnError)
			overrides := RegisterNavigationFlags(flags)
			require.NoError(t, flags.Parse([]string{"-navigation-wait-seconds=2"}))
			ApplyNavigationFlags(&settings.Navigation, flags, overrides)
			require.NoError(t, ValidateNavigation(settings.Navigation), "valid CLI replaces invalid env before final validation")
		})
	}
}

func TestNavigationExplicitZeroAndBadEnv(t *testing.T) {
	settings := Default()
	settings.Navigation.WaitSeconds = 25
	flags := flag.NewFlagSet("navigation", flag.ContinueOnError)
	overrides := RegisterNavigationFlags(flags)
	require.NoError(t, flags.Parse([]string{"-navigation-wait-seconds=0"}))
	ApplyNavigationFlags(&settings.Navigation, flags, overrides)
	assert.Zero(t, settings.Navigation.WaitSeconds)
	assert.Equal(t, 10.0, settings.Navigation.Normalize().WaitSeconds)
	t.Setenv("TEST_NAVIGATION_MAX_SEGMENTS", "not-an-integer")
	require.ErrorContains(t, ApplyEnv(&settings, "TEST"), "TEST_NAVIGATION_MAX_SEGMENTS")
}

func TestNavigationAllFlagsHaveUnitsAndFieldNames(t *testing.T) {
	flags := flag.NewFlagSet("navigation", flag.ContinueOnError)
	RegisterNavigationFlags(flags)
	assert.NotNil(t, flags.Lookup("navigation-poll-milliseconds"))
	assert.NotNil(t, flags.Lookup("navigation-planning-seconds"))
	require.NoError(t, flags.Parse([]string{"-navigation-poll-milliseconds=" + strconv.Itoa(125)}))
}
