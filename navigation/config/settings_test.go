package config

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingsDefaultsAndDurationUnits(t *testing.T) {
	empty := Settings{}
	require.NoError(t, empty.Validate())
	normalized := empty.Normalize()
	assert.Equal(t, Settings{
		WaitSeconds: 10, PollMilliseconds: 100, UnchangedRetries: 3,
		MaxSegments: 256, AbstractExpansions: 4096, CorridorMargin: 1,
		UncertaintyPenalty: 1, LowLevelExpansions: 20000,
		PlanningSeconds: 3, TimeoutSeconds: 600,
	}, normalized)
	assert.Equal(t, normalized, normalized.Normalize())
	assert.Equal(t, Settings{}, empty, "normalization does not mutate caller")
	custom := Settings{WaitSeconds: 1.25, PollMilliseconds: 25, PlanningSeconds: 0.5, TimeoutSeconds: 3.75}
	require.NoError(t, custom.Validate())
	assert.Equal(t, 1250*time.Millisecond, custom.WaitTimeout())
	assert.Equal(t, 25*time.Millisecond, custom.PollInterval())
	assert.Equal(t, 500*time.Millisecond, custom.PlanningTimeout())
	assert.Equal(t, 3750*time.Millisecond, custom.Timeout())
}

func TestSettingsRejectAndNormalizeInvalidValues(t *testing.T) {
	settingsType := reflect.TypeFor[Settings]()
	for index := range settingsType.NumField() {
		field := settingsType.Field(index)
		if field.Type.Kind() == reflect.Bool {
			continue
		}
		t.Run(field.Name, func(t *testing.T) {
			for _, invalid := range []float64{-1, math.MaxFloat64, math.NaN(), math.Inf(1), math.Inf(-1)} {
				settings := Settings{}
				target := reflect.ValueOf(&settings).Elem().Field(index)
				if target.Kind() == reflect.Int {
					if invalid == -1 {
						target.SetInt(-1)
					} else {
						target.SetInt(math.MaxInt)
					}
				} else {
					target.SetFloat(invalid)
				}
				require.ErrorContains(t, settings.Validate(), field.Tag.Get("json"))
				normalized := settings.Normalize()
				require.NoError(t, normalized.Validate())
				assert.Equal(t, (Settings{}).Normalize(), normalized)
				assert.Positive(t, normalized.WaitTimeout())
				assert.Positive(t, normalized.PollInterval())
				assert.Positive(t, normalized.PlanningTimeout())
				assert.Positive(t, normalized.Timeout())
			}
		})
	}
}

func TestSettingsRejectSubNanosecondDurations(t *testing.T) {
	for _, settings := range []Settings{
		{WaitSeconds: 1e-300}, {PlanningSeconds: 1e-300}, {TimeoutSeconds: 1e-300},
	} {
		require.Error(t, settings.Validate())
		assert.Equal(t, (Settings{}).Normalize(), settings.Normalize())
	}
}

func TestSettingsPreserveValidOptions(t *testing.T) {
	settings := Settings{
		Disabled: true, DisableProactive: true, WaitSeconds: 30,
		PollMilliseconds: 50, UnchangedRetries: 5, MaxSegments: 300,
		AbstractExpansions: 8192, CorridorMargin: 2, UncertaintyPenalty: 0.25,
		LowLevelExpansions: 30000, PlanningSeconds: 5, TimeoutSeconds: 900,
	}
	require.NoError(t, settings.Validate())
	assert.Equal(t, settings, settings.Normalize())
}
