package testing

import (
	"fmt"
	"testing"
	"time"

	"github.com/reallyoldfogie/cRL-go/pkg/rl"
	"github.com/reallyoldfogie/mc-agent/actions"
	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/rlenv"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// MixedEpisodeFlatSuite is docs/plans/31-cross-task-mob-reactivity.md's
// (local to mc-rsi-trainer and untracked) Part 6 live confirmation: both
// of that plan's mixed-episode scenarios, against a real server, using
// the same single-version/flat-world/no-policy-in-the-loop pattern
// AvoidFlatSuite and AncientCityPrimitivesFlatSuite already established
// for this kind of narrow live-wiring confirmation (not new
// protocol-handling surface - every primitive these tests exercise,
// FindNearestVisibleEntityOfType/RunCombatWithPolicy/SeedAvoidMob/
// mine_buried's own FindVisibleBlock, is already live-tested by some
// other suite on its own). DifficultyEasy mirrors both of those suites
// too, for the same reason: Peaceful would despawn the summoned hostile
// mob outright.
type MixedEpisodeFlatSuite struct {
	VersionWorldSuite
}

func TestMixedEpisodeFlatSuite(t *testing.T) {
	RunVersionWorldSuite(t, []models.VersionTest{{Name: "1.21.11", MCVersion: "1.21.11"}}, func() suite.TestingSuite {
		s := &MixedEpisodeFlatSuite{}
		s.WorldGen = WorldGenFlat
		s.Difficulty = DifficultyEasy
		return s
	})
}

// TestCombatSecondaryKillDuringMineBuriedDoesNotEndTheEpisode is Part 6's
// first scenario: a mine_buried episode (Config.MineTargetBlock set, the
// primary task) with a secondary Fight-classified mob layered on top
// (Config.CombatTargetMobType + CombatSecondary=true, exactly what
// rlenvadapter.ApplyMixedEpisode produces for a Fight draw) - confirming
// combatVisible/ActionCombat engage the live mob despite this being a
// mine_buried-named episode (the actual cross-task gap this plan is
// about), the kill pays combatRewardBonus without ending the episode
// (Part 2's CombatSecondary guard), and the mining task's own fields
// (mineVisible, buried and therefore still 0 right after the kill) are
// completely unaffected by any of this.
func (s *MixedEpisodeFlatSuite) TestCombatSecondaryKillDuringMineBuriedDoesNotEndTheEpisode() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("MixedCombatBot", "mixed_combat")
	require.NoError(t, err, "spawn bot")

	const searchRadius = 10
	half := searchRadius / 2
	oreX := int(bot.Origin.X) + half
	oreY := int(bot.Origin.Y) - half
	oreZ := int(bot.Origin.Z) - half
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:coal_ore", oreX, oreY, oreZ))
	require.NoError(t, err, "place buried ore")

	const mobType = "minecraft:zombie"
	spawnX, spawnY, spawnZ := bot.Origin.X+4, bot.Origin.Y, bot.Origin.Z
	// NoAI:1b, matching CombatFlatSuite's own established default for
	// every one of its tests except the one whose whole point is
	// managing a live threat (TestRunCombatCreeperKillsAndCollectsGunpowder's
	// own doc comment) - this test is about CombatSecondary's
	// done-suppression wiring, not about surviving a live opponent, so a
	// stationary target keeps it deterministic.
	// Health:20f (full health), not a one-hit-kill value: a flat test
	// world defaults to daytime, and an exposed zombie starts burning
	// (found live - an earlier Health:1f version of this test died to
	// sunlight fire-tick damage during Reset's own seeding/equip delay,
	// well before any ActionCombat step ran at all). Full health survives
	// that incidental chip damage; the actual kill below is landed
	// deterministically via an explicit RCON /damage bringing it down to
	// a known-survivable 2 HP first, not by relying on the first hit's
	// own damage roll.
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf(
		`summon %s %.1f %.1f %.1f {Health:20f,NoAI:1b,PersistenceRequired:1b}`, mobType, spawnX, spawnY, spawnZ))
	require.NoError(t, err, "summon secondary combat target")
	time.Sleep(1 * time.Second)

	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		ArrivalThreshold:    1.5,
		StepTimeout:         10 * time.Second,
		MineTargetBlock:     "minecraft:coal_ore",
		MineSearchRadius:    searchRadius,
		MineRequiredTool:    "minecraft:netherite_pickaxe",
		MineTargetBuried:    true,
		CombatTargetMobType: mobType,
		CombatRadius:        20,
		CombatSecondary:     true,
		// DefaultEpisodeSeeder's own SeedCombatMob (rlenv/seed.go) gives
		// and equips combatSeedWeapon (an iron_sword) as part of seeding
		// a CombatTargetMobType episode - no separate manual equip
		// needed here, same production code path a live mixed episode
		// would use.
		Seeder: rlenv.DefaultEpisodeSeeder,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset (includes RCON tool seeding + SeedCombatMob's weapon equip)")
	require.Equal(t, float32(0), obs.Values[12], "mineVisible should be 0 right after Reset - the primary task's ore is buried")

	typeID, found := bot.Agent.GetEntityTypeID(mobType)
	require.True(t, found, "zombie type should be registered")
	zombieID, _, found := bot.Agent.FindNearestEntityByType(typeID, bot.Origin.X, bot.Origin.Y, bot.Origin.Z, false)
	require.True(t, found, "secondary combat target should be tracked")
	// Index 54, not 44 (rideDx) - see observation.go's own index-comment
	// block for the full layout.
	require.Equal(t, float32(1), obs.Values[54], "combatVisible should resolve the live secondary mob despite this being a mine_buried-named episode - the actual cross-task gap")

	// Bring it down to a known-survivable 2 HP so the finishing blow
	// below is unambiguously landed by this test's own ActionCombat
	// Step, not by any more fire-tick chip damage that happened to
	// finish it off first.
	current, tracked := bot.GetTrackedEntities()[zombieID]
	require.True(t, tracked, "secondary combat target health should be tracked before the finishing blow")
	require.Greater(t, current.Health, float32(2), "target should still have health margin above the 2 HP floor before the finishing blow")
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("damage @e[type=%s,limit=1,sort=nearest] %.1f minecraft:generic", mobType, current.Health-2))
	require.NoError(t, err, "bring target down to a known 2 HP")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := bot.GetTrackedEntities()[zombieID]; ok && info.Health <= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	result, err := rlEnv.Step(s.Ctx, rlenv.ActionCombat)
	require.NoError(t, err, "Step (ActionCombat)")

	require.False(t, result.Done, "a secondary-combat kill must not end a CombatSecondary=true episode - Part 2's whole point")
	// >= combatRewardBonus - timePenalty (10.0 - 0.01, rlenv/reward.go):
	// every step pays a flat per-step timePenalty regardless of outcome,
	// so the kill step's net reward is never quite the bare bonus value.
	require.GreaterOrEqual(t, result.Reward, float32(combatRewardBonusForTest-0.01),
		"reward should include combatRewardBonus on the kill step, stacked on top of whatever the primary task's own step reward already was")

	// The episode must still be perfectly ordinary mine_buried afterward -
	// confirms the secondary layer didn't leave the environment in some
	// half-combat state that blocks the primary task from continuing.
	followUp, err := rlEnv.Step(s.Ctx, rlenv.ActionWait)
	require.NoError(t, err, "Step (follow-up ActionWait)")
	require.False(t, followUp.Done, "the mining episode should still be ongoing one step after the kill")
}

// combatRewardBonusForTest mirrors rlenv's own unexported
// combatRewardBonus constant (10.0, rlenv/reward.go) - duplicated here
// rather than exported solely for this test, since every other
// reward-bonus assertion in this package (e.g. combat_integration_test.go)
// already checks behavior (health deltas, Done/DoneReason), not the
// literal constant value; this one test needs the literal because
// CombatSecondary's entire premise is "the bonus pays without the episode
// ending," which a Done-only assertion wouldn't distinguish from "the
// kill was never detected at all."
const combatRewardBonusForTest = 10.0

// TestAvoidWardenFailureDuringMineBuriedStillEndsTheEpisode is Part 6's
// second scenario: the same mine_buried primary task, this time with a
// secondary Flee-classified mob (Config.AvoidTargetMobType="minecraft:
// warden", the mixed-episode layer rlenvadapter.ApplyMixedEpisode
// produces for a Flee draw - no CombatSecondary-equivalent field, per
// Part 3's decision). Confirms avoidWardenAngerNorm resolves correctly
// under a mine_buried-named episode the same cross-task way combatVisible
// did above, and that reaching AngrinessAngry still ends the episode via
// avoid_failure - unlike CombatSecondary, Part 3 deliberately did not add
// a suppression guard here, so this must NOT behave like the first test.
// Uses testing/ancient_city_primitives_integration_test.go's own
// source-confirmed shortcut (WardenEntity.damage() jumps anger to
// ANGRY+20 on any damage at all) rather than guessing at live AI
// behavior - see that test's doc comment for the full citation.
func (s *MixedEpisodeFlatSuite) TestAvoidWardenFailureDuringMineBuriedStillEndsTheEpisode() {
	t := s.T()

	bot, err := s.SpawnWorkingAreaAgentNoCam("MixedAvoidBot", "mixed_avoid")
	require.NoError(t, err, "spawn bot")

	const searchRadius = 10
	half := searchRadius / 2
	oreX := int(bot.Origin.X) + half
	oreY := int(bot.Origin.Y) - half
	oreZ := int(bot.Origin.Z) - half
	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("setblock %d %d %d minecraft:coal_ore", oreX, oreY, oreZ))
	require.NoError(t, err, "place buried ore")

	const mobType = "minecraft:warden"
	liveAgent, ok := bot.Agent.(rlenv.LiveAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.LiveAgent")
	_, ok = bot.Agent.(rlenv.SeedAgent)
	require.True(t, ok, "spawned test agent must satisfy rlenv.SeedAgent (RCON already wired into every spawned agent's config)")

	rlEnv, err := rlenv.New(liveAgent, actions.NewRegistry(), rlenv.Config{
		ArrivalThreshold:   1.5,
		StepTimeout:        10 * time.Second,
		MineTargetBlock:    "minecraft:coal_ore",
		MineSearchRadius:   searchRadius,
		MineRequiredTool:   "minecraft:netherite_pickaxe",
		MineTargetBuried:   true,
		AvoidTargetMobType: mobType,
		AvoidRadius:        30,
		// SeedAvoidMob (agent/rl_seed.go) summons a real, AI-enabled
		// Warden via RCON as part of Reset, same as
		// TestWardenAngerFailureOnThreatStateIsLiveCorrect.
		Seeder: rlenv.DefaultEpisodeSeeder,
	})
	require.NoError(t, err, "construct rlenv.Environment")

	obs, err := rlEnv.Reset(s.Ctx)
	require.NoError(t, err, "Reset (includes RCON tool seeding + SeedAvoidMob's real Warden summon)")
	require.Equal(t, float32(0), obs.Values[12], "mineVisible should be 0 right after Reset - the primary task's ore is buried")
	require.Equal(t, float32(1), obs.Values[100], "avoidVisible should resolve the SeedAvoidMob-summoned Warden despite this being a mine_buried-named episode")
	require.Equal(t, float32(0), obs.Values[102], "avoidWardenAngerNorm should start at 0 before any damage")

	_, err = s.Inst.RCON.Exec(s.Ctx, fmt.Sprintf("damage @e[type=%s,limit=1,sort=nearest] 1 minecraft:mob_attack by %s", mobType, bot.Name))
	require.NoError(t, err, "damage the Warden, attributing the attack to the bot")

	var result rl.StepResult
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		result, err = rlEnv.Step(s.Ctx, rlenv.ActionWait)
		require.NoError(t, err, "Step")
		if result.Done {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	require.True(t, result.Done, "the episode should end once the Warden's real anger crosses AngrinessAngry, even though mine_buried is the primary task")
	require.Equal(t, "avoid_failure", rlEnv.DoneReason(), "Part 3: no suppression guard exists for Flee - a mixed episode's Warden encounter must fail exactly like a plain avoid episode's would")
}
