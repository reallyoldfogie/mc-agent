package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
)

// vaultUnlockWaitTimeout bounds how long UnlockVaultAt waits, after using
// the held key, for the vault's own vault_state blockstate property to
// move off "inactive"/"active" into "unlocking" - a real, observable
// server-driven transition (data/1.21.7/blocks/minecraft/vault.json,
// plan 28's own "Resolved design" section), not something this method
// itself drives.
var vaultUnlockWaitTimeout = 5 * time.Second

// VaultStateAt reads the vault_state blockstate property of the block at
// pos - "" (ok=false) if it isn't currently a vault or the chunk isn't
// loaded. Thin wrapper over GetBlockPropertiesAt, named for this one
// property the same way other single-field readers in this package are
// (e.g. GetEntityPoseName) - a future trial_spawner_state reader (plan
// 28's gap 1) would read the same free, local way.
func (a *agent) VaultStateAt(pos models.V3) (state string, ok bool) {
	props, loaded := a.GetBlockPropertiesAt(int(pos.X), int(pos.Y), int(pos.Z))
	if !loaded {
		return "", false
	}
	state, ok = props["vault_state"]
	return state, ok
}

// vaultKeySeedItem is what SeedVaultKey gives and equips - the regular
// trial key, not the ominous variant (minecraft:ominous_trial_key), same
// scoping as UnlockVaultAt's own doc comment: ominous vaults are plan 28's
// gap 5, out of scope here.
const vaultKeySeedItem = "minecraft:trial_key"

// SeedVaultKey ensures the bot has a trial key and has it equipped, via
// RCON - training convenience for UnlockVault episode seeding, the
// vault-task analogue of SeedSpearMob/SeedMaceMob's own give-and-equip
// weapon seeding (same "episode is about the approach, not inventory
// management" reasoning those give). Unlike those two, there is no mob to
// seed here - the vault block itself is placed by whatever structure
// Config.CloneAreaFrom/ClearAreaRadius already seeds the episode's area
// from, not by this method.
func (a *agent) SeedVaultKey(ctx context.Context) error {
	if !a.IsEquipped(vaultKeySeedItem) {
		if err := a.SeedGiveItem(ctx, vaultKeySeedItem, 1); err != nil {
			return fmt.Errorf("seed vault key: giving key: %w", err)
		}
		if err := a.Equip(ctx, vaultKeySeedItem); err != nil {
			return fmt.Errorf("seed vault key: equipping key: %w", err)
		}
	}
	return nil
}

// UnlockVaultAt walks within interaction range of the vault at pos (a
// solid block - MoveTo can never get within its own goal radius of pos
// itself, the same reasoning agent.openCraftingTable's own doc comment
// gives for a crafting table) and uses whatever is held in the main hand
// on it - a regular trial key is assumed; ominous vaults (needing
// minecraft:ominous_trial_key, gated on the Bad Omen/Trial Omen status
// effect) are explicitly out of scope here, docs/plans/
// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked) gap
// 5 - then waits for the vault's own vault_state to move off
// "inactive"/"active" into "unlocking," confirming the unlock actually
// registered server-side, not just that the use packet was sent. Does
// not itself check whether a trial key is held - see rlenv's own
// ActionUseVault legality gate (LiveAgent.IsEquipped) for that.
func (a *agent) UnlockVaultAt(ctx context.Context, pos models.V3) error {
	if err := models.ApproachBlock(ctx, a, pos, models.ApproachOptions{RequireSight: true}); err != nil {
		return fmt.Errorf("move to vault at (%.1f, %.1f, %.1f): %w", pos.X, pos.Y, pos.Z, err)
	}
	if err := a.UseItemOnBlock(ctx, pos.X, pos.Y, pos.Z, models.FaceUp, models.MainHand); err != nil {
		return fmt.Errorf("use trial key on vault at (%.1f, %.1f, %.1f): %w", pos.X, pos.Y, pos.Z, err)
	}

	deadline := time.Now().Add(vaultUnlockWaitTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if state, ok := a.VaultStateAt(pos); ok && (state == "unlocking" || state == "ejecting") {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for vault to unlock at (%.1f, %.1f, %.1f)", pos.X, pos.Y, pos.Z)
}
