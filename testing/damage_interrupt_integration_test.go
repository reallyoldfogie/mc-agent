package testing

import (
	"fmt"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// DamageInterruptFlatSuite is a single-version smoke-test suite for plan
// 34's sudden-damage signal and mid-Step interrupt
// (docs/plans/34-sudden-damage-interrupt.md, local to mc-rsi-trainer and
// untracked). Single-version (not models.StandardVersionTests' full set),
// matching AvoidFlatSuite's own reasoning: this confirms the new wiring
// is live-correct against real packet timing, not unit-correct — the
// ClientboundDamageEvent decode path itself is already exercised by every
// knockback test.
type DamageInterruptFlatSuite struct {
	VersionWorldSuite
}

func TestDamageInterruptFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &DamageInterruptFlatSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

// TestJustTookDamageResolvesRealAttackerPositionAndHostileFlag confirms,
// against a real server, that a real ClientboundDamageEvent attributed to
// a tracked zombie (RCON's /damage ... by, the same mechanically-correct
// shape knockback_test.go's TestAttackFromEntity already uses) resolves
// into the justTookDamage observation indices (129-134) with the correct
// position and hostile classification - Part 1 of the plan.
func (s *DamageInterruptFlatSuite) TestJustTookDamageResolvesRealAttackerPositionAndHostileFlag() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("DamageSignalBot", "damage_signal_smoke")
	require.NoError(t, err, "spawn bot")

	botPos, posInitialized := bot.Agent.GetPositionSimple()
	require.True(t, posInitialized, "bot position initialized")

	// NoAI (not attacking via its own AI) so the hit is deterministic and
	// attributed by the RCON /damage command below, not by however long
	// real zombie AI happens to take to close in and swing.
	const zombieOffsetX = 5.0
	spawnCmd := fmt.Sprintf(`summon minecraft:zombie %.1f %.1f %.1f {NoAI:1b}`, botPos.X+zombieOffsetX, botPos.Y, botPos.Z)
	_, err = s.Inst.RCON.Exec(s.Ctx, spawnCmd)
	require.NoError(t, err, "spawn zombie")
	// Let the client receive the SpawnEntity packet before the damage
	// command - agent.SeedEntity's own doc comment describes the same
	// RCON-summon client-sync consideration.
	time.Sleep(1 * time.Second)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		TargetOffset:       [3]float64{0, 0, 0},
		ArrivalThreshold:   0.5,
		StepTimeout:        4 * time.Second,
		GoToTargetDisabled: true,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	_, err = rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")

	damageCmd := fmt.Sprintf(`damage %s 3 minecraft:mob_attack by @e[type=zombie,limit=1,sort=nearest]`, bot.Name)
	resp, err := s.Inst.RCON.Exec(s.Ctx, damageCmd)
	require.NoError(t, err, "deal damage to agent")
	t.Logf("damage command response: %s", resp)
	// Let the real ClientboundDamageEvent packet actually arrive before
	// the next Step reads it.
	time.Sleep(500 * time.Millisecond)

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step")

	// Indices 129-134 (justTookDamageDx/Dz/HasPosition/Hostile/Age/Known)
	// - see rlenv/observation.go's own doc comment on observationSize.
	require.Equal(t, float32(1), result.Observation.Values[134], "justTookDamageKnown should be set after a real damage event")
	require.Equal(t, float32(1), result.Observation.Values[131], "justTookDamageHasPosition should resolve a tracked zombie's position")
	require.Equal(t, float32(1), result.Observation.Values[132], "justTookDamageHostile should be true for minecraft:mob_attack")
	// Not a tight InDelta against the ~5 block summon offset: the real
	// /damage command also applies real knockback (onDamageEvent's own
	// physics, same packet), which keeps displacing the bot via the
	// continuous physics executor for a while after the hit lands,
	// independent of whatever action Step dispatches (ActionWait here) -
	// live-observed drift of several blocks by the time this Step
	// returns. Checked directionally instead: the attacker was spawned
	// due +X of the bot, so the resolved delta must still point
	// positively enough in +X, and not implausibly far given the
	// summon offset plus plausible knockback drift.
	dx := result.Observation.Values[129]
	require.Greater(t, dx, float32(1), "justTookDamageDx should point toward +X (the attacker's side), got %v", dx)
	require.Less(t, dx, float32(zombieOffsetX+10), "justTookDamageDx implausibly large for a ~5 block summon offset plus knockback drift, got %v", dx)
}

// TestStepReturnsWellBeforeStepTimeoutWhenDamagedMidDispatch is Part 2's
// core claim (docs/plans/34-sudden-damage-interrupt.md): a real hit
// landing while a real, genuinely long-running dispatch (a far
// ActionGoToTarget, on an otherwise-empty flat world) is still in
// flight must make Step() return almost immediately, not wait out the
// rest of Config.StepTimeout - provable only against real packet timing,
// not the fake-agent harness alone.
func (s *DamageInterruptFlatSuite) TestStepReturnsWellBeforeStepTimeoutWhenDamagedMidDispatch() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("DamageInterruptBot", "damage_interrupt_smoke")
	require.NoError(t, err, "spawn bot")

	botPos, posInitialized := bot.Agent.GetPositionSimple()
	require.True(t, posInitialized, "bot position initialized")

	spawnCmd := fmt.Sprintf(`summon minecraft:zombie %.1f %.1f %.1f {NoAI:1b}`, botPos.X+3, botPos.Y, botPos.Z)
	_, err = s.Inst.RCON.Exec(s.Ctx, spawnCmd)
	require.NoError(t, err, "spawn zombie")
	time.Sleep(1 * time.Second)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	const stepTimeout = 20 * time.Second
	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		// Far enough that a real MoveTo genuinely takes several seconds
		// to arrive - at ordinary walking speed, ~40 blocks is well
		// over a minute to actually finish, far longer than the
		// interrupt (expected within ~1s of the damage landing) or even
		// this test's own generous stepTimeout.
		TargetOffset:     [3]float64{40, 0, 0},
		ArrivalThreshold: 0.5,
		StepTimeout:      stepTimeout,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	_, err = rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset")

	go func() {
		time.Sleep(1 * time.Second)
		damageCmd := fmt.Sprintf(`damage %s 3 minecraft:mob_attack by @e[type=zombie,limit=1,sort=nearest]`, bot.Name)
		if _, err := s.Inst.RCON.Exec(s.Ctx, damageCmd); err != nil {
			t.Logf("warning: mid-dispatch damage command failed: %v", err)
		}
	}()

	start := time.Now()
	result, err := rlEnv.Step(s.Ctx, rlenv.ActionGoToTarget)
	elapsed := time.Since(start)
	require.NoError(t, err, "Step")

	t.Logf("Step returned after %v (StepTimeout=%v)", elapsed, stepTimeout)
	require.Less(t, elapsed, 5*time.Second, "a damage event mid-dispatch should interrupt the wait well within a few seconds, not require the full StepTimeout")
	require.False(t, result.Done, "a damage-interrupted step must not itself end the episode")
}
