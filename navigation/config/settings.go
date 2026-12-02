// Package config defines bounded streaming-navigation settings.
package config

import (
	"fmt"
	"math"
	"time"
)

// Settings is shared by the planner and coordinator without importing the CLI.
// Zero values select defaults (including uncertainty_penalty=0 selecting 1).
// Disabled preserves complete-path-only navigation.
type Settings struct {
	Disabled           bool    `json:"disabled"`
	DisableProactive   bool    `json:"disable_proactive"`
	WaitSeconds        float64 `json:"wait_seconds"`
	PollMilliseconds   int     `json:"poll_milliseconds"`
	UnchangedRetries   int     `json:"unchanged_retries"`
	MaxSegments        int     `json:"max_segments"`
	AbstractExpansions int     `json:"abstract_expansions"`
	CorridorMargin     int     `json:"corridor_margin"`
	UncertaintyPenalty float64 `json:"uncertainty_penalty"`
	LowLevelExpansions int     `json:"low_level_expansions"`
	PlanningSeconds    float64 `json:"planning_seconds"`
	TimeoutSeconds     float64 `json:"timeout_seconds"`
}

// Normalize returns a concrete, independently owned set of bounded settings.
func (settings Settings) Normalize() Settings {
	settings.WaitSeconds = boundedFloat(settings.WaitSeconds, 10, maxDurationSeconds)
	settings.PollMilliseconds = boundedInt(settings.PollMilliseconds, 100, maxPollMilliseconds)
	settings.UnchangedRetries = boundedInt(settings.UnchangedRetries, 3, maxWorkBudget)
	settings.MaxSegments = boundedInt(settings.MaxSegments, 256, maxWorkBudget)
	settings.AbstractExpansions = boundedInt(settings.AbstractExpansions, 4096, maxWorkBudget)
	settings.CorridorMargin = boundedInt(settings.CorridorMargin, 1, maxCorridorMargin)
	settings.UncertaintyPenalty = boundedFloat(settings.UncertaintyPenalty, 1, maxUncertaintyPenalty)
	settings.LowLevelExpansions = boundedInt(settings.LowLevelExpansions, 20000, maxWorkBudget)
	settings.PlanningSeconds = boundedFloat(settings.PlanningSeconds, 3, maxDurationSeconds)
	settings.TimeoutSeconds = boundedFloat(settings.TimeoutSeconds, 600, maxDurationSeconds)
	return settings
}

type settingLimit int

const (
	maxDurationSeconds    settingLimit = 86400 // One day also prevents time.Duration overflow.
	maxPollMilliseconds   settingLimit = 3600000
	maxWorkBudget         settingLimit = 10000000
	maxCorridorMargin     settingLimit = 1024
	maxUncertaintyPenalty settingLimit = 1000000
)

func boundedFloat(value, fallback float64, maximum settingLimit) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > float64(maximum) {
		return fallback
	}
	if maximum == maxDurationSeconds && value < 1/float64(time.Second) {
		return fallback
	}
	return value
}

func boundedInt(value, fallback int, maximum settingLimit) int {
	if value <= 0 || value > int(maximum) {
		return fallback
	}
	return value
}

// Validate rejects invalid explicitly supplied values before normalization.
// Runtime callers may still safely Normalize untrusted values independently.
func (settings Settings) Validate() error {
	for _, check := range []struct {
		name    string
		value   float64
		maximum settingLimit
	}{
		{name: "wait_seconds", value: settings.WaitSeconds, maximum: maxDurationSeconds},
		{name: "planning_seconds", value: settings.PlanningSeconds, maximum: maxDurationSeconds},
		{name: "timeout_seconds", value: settings.TimeoutSeconds, maximum: maxDurationSeconds},
		{name: "uncertainty_penalty", value: settings.UncertaintyPenalty, maximum: maxUncertaintyPenalty},
		{name: "poll_milliseconds", value: float64(settings.PollMilliseconds), maximum: maxPollMilliseconds},
		{name: "unchanged_retries", value: float64(settings.UnchangedRetries), maximum: maxWorkBudget},
		{name: "max_segments", value: float64(settings.MaxSegments), maximum: maxWorkBudget},
		{name: "abstract_expansions", value: float64(settings.AbstractExpansions), maximum: maxWorkBudget},
		{name: "corridor_margin", value: float64(settings.CorridorMargin), maximum: maxCorridorMargin},
		{name: "low_level_expansions", value: float64(settings.LowLevelExpansions), maximum: maxWorkBudget},
	} {
		if math.IsNaN(check.value) || math.IsInf(check.value, 0) || check.value < 0 || check.value > float64(check.maximum) {
			return fmt.Errorf("navigation.%s must be finite and between 0 and %d (0 selects default)", check.name, check.maximum)
		}
		if check.maximum == maxDurationSeconds && check.value > 0 && check.value < 1/float64(time.Second) {
			return fmt.Errorf("navigation.%s must be at least one nanosecond or zero for default", check.name)
		}
	}
	return nil
}

func (settings Settings) WaitTimeout() time.Duration {
	return time.Duration(settings.Normalize().WaitSeconds * float64(time.Second))
}
func (settings Settings) PollInterval() time.Duration {
	return time.Duration(settings.Normalize().PollMilliseconds) * time.Millisecond
}
func (settings Settings) PlanningTimeout() time.Duration {
	return time.Duration(settings.Normalize().PlanningSeconds * float64(time.Second))
}
func (settings Settings) Timeout() time.Duration {
	return time.Duration(settings.Normalize().TimeoutSeconds * float64(time.Second))
}
