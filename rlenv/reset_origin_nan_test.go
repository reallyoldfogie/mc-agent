package rlenv_test

import (
	"math"
	"strings"
	"testing"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/rlenv"
)

// A config's reset_origin Y of "#" arrives as NaN until the caller detects
// the ground height; New must refuse it rather than teleport to NaN.
func TestNewRejectsAnUnresolvedResetOrigin(t *testing.T) {
	for _, bad := range [][3]float64{{22, math.NaN(), -54}, {math.Inf(1), 0, 0}} {
		cfg := testConfig()
		origin := bad
		cfg.ResetOrigin = &origin
		_, err := rlenv.New(newFakeAgent(0, 0, 0), actions.NewRegistry(), cfg)
		if err == nil || !strings.Contains(err.Error(), "not a number") {
			t.Errorf("ResetOrigin %v: err = %v, want the not-a-number refusal", bad, err)
		}
	}
	cfg := testConfig()
	cfg.ResetOrigin = &[3]float64{22, 60, -54}
	if _, err := rlenv.New(newFakeAgent(0, 0, 0), actions.NewRegistry(), cfg); err != nil {
		t.Fatalf("a resolved ResetOrigin was refused: %v", err)
	}
}
