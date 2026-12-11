package rlenv_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reallyoldfogie/mc-agent/rlenv"
)

var errUnlockVaultAtTest = errors.New("simulated: vault never unlocked")

// --- ActionUseVault (docs/plans/28-trial-chamber-readiness.md, local/untracked, gap 3) ---

func TestStepUseVaultWithRadiusZeroIsNoOp(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 5, 0, 0
	agent.heldItem = "minecraft:trial_key"
	env := newTestEnvironment(t, agent, testConfig()) // UnlockVaultSearchRadius unset (0)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionUseVault)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := len(agent.unlockVaultAtCalls); got != 0 {
		t.Fatalf("UnlockVaultAt calls = %d, want 0 (Config.UnlockVaultSearchRadius unset, safe no-op like ActionWait)", got)
	}
	if result.Done {
		t.Fatalf("Done = true, want false")
	}
	if visible := result.Observation.Values[117]; visible != 0 {
		t.Fatalf("vaultVisible = %v, want 0 (no task configured)", visible)
	}
}

func TestStepUseVaultWithNoVisibleVaultDoesNotDispatch(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.heldItem = "minecraft:trial_key"
	cfg := testConfig()
	cfg.UnlockVaultSearchRadius = 8
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	if legal(env, rlenv.ActionUseVault) {
		t.Fatalf("ActionUseVault legal with nothing visible, want illegal (mask=%v)", env.ActionMask())
	}

	result, err := env.Step(context.Background(), rlenv.ActionUseVault)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := len(agent.unlockVaultAtCalls); got != 0 {
		t.Fatalf("UnlockVaultAt calls = %d, want 0 (nothing visible to unlock)", got)
	}
	if result.Done {
		t.Fatalf("Done = true, want false")
	}
}

func TestStepUseVaultWithoutKeyHeldDoesNotDispatch(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 5, 0, 0
	// heldItem deliberately left empty - no trial key held.
	cfg := testConfig()
	cfg.UnlockVaultSearchRadius = 8
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	if legal(env, rlenv.ActionUseVault) {
		t.Fatalf("ActionUseVault legal without a held trial key, want illegal (mask=%v)", env.ActionMask())
	}

	result, err := env.Step(context.Background(), rlenv.ActionUseVault)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := len(agent.unlockVaultAtCalls); got != 0 {
		t.Fatalf("UnlockVaultAt calls = %d, want 0 (no key held)", got)
	}
	if visible := result.Observation.Values[117]; visible != 1 {
		t.Fatalf("vaultVisible = %v, want 1 (visible even without a key held - only legality is gated on the key)", visible)
	}
	if keyHeld := result.Observation.Values[118]; keyHeld != 0 {
		t.Fatalf("vaultKeyHeld = %v, want 0", keyHeld)
	}
}

func TestStepUseVaultDispatchesWithVisibleVaultAndKey(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 5, 0, 0
	agent.heldItem = "minecraft:trial_key"
	cfg := testConfig()
	cfg.UnlockVaultSearchRadius = 8
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	if !legal(env, rlenv.ActionUseVault) {
		t.Fatalf("ActionUseVault illegal with a visible vault and a held key, want legal (mask=%v)", env.ActionMask())
	}

	result, err := env.Step(context.Background(), rlenv.ActionUseVault)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := len(agent.unlockVaultAtCalls); got != 1 {
		t.Fatalf("UnlockVaultAt calls = %d, want 1", got)
	}
	if visible := result.Observation.Values[117]; visible != 1 {
		t.Fatalf("vaultVisible = %v, want 1", visible)
	}
	if keyHeld := result.Observation.Values[118]; keyHeld != 1 {
		t.Fatalf("vaultKeyHeld = %v, want 1", keyHeld)
	}
	// vaultDx/Dy/Dz at indices 114-116: vault is at (5,0,0), agent at (0,0,0).
	if dx := result.Observation.Values[114]; dx != 5 {
		t.Fatalf("vaultDx = %v, want 5", dx)
	}
}

func TestStepUseVaultPropagatesUnlockVaultAtError(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 5, 0, 0
	agent.heldItem = "minecraft:trial_key"
	agent.unlockVaultAtErr = errUnlockVaultAtTest
	cfg := testConfig()
	cfg.UnlockVaultSearchRadius = 8
	env := newTestEnvironment(t, agent, cfg)
	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	result, err := env.Step(context.Background(), rlenv.ActionUseVault)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := len(agent.unlockVaultAtCalls); got != 1 {
		t.Fatalf("UnlockVaultAt calls = %d, want 1 (dispatch still happens; the error is the agent's own)", got)
	}
	if result.Done {
		t.Fatalf("Done = true, want false (vaultRewardBonus is paid on an observed vault_state transition, not on dispatching the action - a failed attempt changes nothing)")
	}
}

// TestStepVaultUnlockedPaysBonusAndEndsEpisode mirrors
// TestStepPortalChangePaysBonusAndEndsEpisode's own shape exactly: mutate
// the fake's tracked vault_state directly between two Step calls
// (simulating the transition being caused by anything - not necessarily
// this step's own dispatched action, matching vaultRewardBonus's own
// "judge from world-state deltas" philosophy) and confirm the bonus pays
// and the episode ends.
func TestStepVaultUnlockedPaysBonusAndEndsEpisode(t *testing.T) {
	agent := newFakeAgent(0, 0, 0)
	agent.vaultBlockFound, agent.vaultBlockX, agent.vaultBlockY, agent.vaultBlockZ = true, 5, 0, 0
	agent.blockProperties = map[[3]int]map[string]string{
		{5, 0, 0}: {"vault_state": "inactive"},
	}
	cfg := testConfig()
	cfg.UnlockVaultSearchRadius = 8
	env := newTestEnvironment(t, agent, cfg)

	if _, err := env.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	// A step where nothing changes: no bonus, no Done.
	result, err := env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if result.Done {
		t.Fatalf("Done = true on an ordinary step, want false")
	}

	// Simulate the vault's own state transitioning (e.g. a real unlock
	// registering server-side) between steps.
	agent.blockProperties[[3]int{5, 0, 0}] = map[string]string{"vault_state": "unlocking"}

	result, err = env.Step(context.Background(), rlenv.ActionWait)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !result.Done {
		t.Fatalf("Done = false after an observed vault_state transition, want true")
	}
	// Allow for the per-step time penalty subtracted from every step
	// regardless of outcome - this just needs to clearly be "the bonus
	// fired," not match it to the exact cent.
	if result.Reward < vaultRewardBonusForTest-1 {
		t.Fatalf("reward = %v, want at least vaultRewardBonus (%v) minus a small time penalty", result.Reward, vaultRewardBonusForTest)
	}
}

// vaultRewardBonusForTest mirrors reward.go's own unexported
// vaultRewardBonus constant (10.0) - duplicated here rather than
// exported, matching this package's existing convention (see
// portalRewardBonusForTest in portal_test.go).
const vaultRewardBonusForTest = 10.0
