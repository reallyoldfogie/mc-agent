package v1_21_11

import (
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-agent/models"

	"github.com/reallyoldfogie/mc-protocol-go/data/1.21.11/basetypes"
	cb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.11/play/clientbound"
)

// TestWorldHandler_ParseExplosion_WithPlayerKnockback covers PHASE_4_PLAN.md
// §2.2's generic explosion-knockback handling: 1.21.2+ delivers player
// knockback via an optional PlayerKnockback field (see 1.21.1's own
// separate test for the older always-present PlayerMotionX/Y/Z format).
func TestWorldHandler_ParseExplosion_WithPlayerKnockback(t *testing.T) {
	pkt := cb.NewExplosion()
	pkt.Center = basetypes.Vec3f64{X: pk.Double(10), Y: pk.Double(64), Z: pk.Double(-5)}
	pkt.Radius = pk.Float(4.0)
	pkt.PlayerKnockback.Has = pk.Boolean(true)
	pkt.PlayerKnockback.Val = &basetypes.Vec3f64{X: pk.Double(0.4), Y: pk.Double(0.6), Z: pk.Double(-1.0)}
	pkt.ExplosionParticle.Type = basetypes.ParticleType{Value: "angry_villager"}
	pkt.Sound = basetypes.ItemSoundHolder{IsRegistryID: true, RegistryID: 0}
	pkt.BlockParticles.Set([]cb.ExplosionParticleEntry{})

	handler := &worldHandler{}
	marshaled := pkt.Marshal()

	hasKnockback, x, y, z, err := handler.ParseExplosion(marshaled)
	if err != nil {
		t.Fatalf("ParseExplosion failed: %v", err)
	}
	if !hasKnockback {
		t.Fatal("expected hasKnockback=true when PlayerKnockback.Has is set")
	}
	if x != 0.4 || y != 0.6 || z != -1.0 {
		t.Errorf("expected knockback (0.4, 0.6, -1.0), got (%v, %v, %v)", x, y, z)
	}
}

// TestWorldHandler_ParseExplosion_NoPlayerKnockback verifies that an
// explosion the receiving player wasn't pushed by (PlayerKnockback.Has ==
// false) reports hasKnockback=false rather than a spurious (0,0,0) add.
func TestWorldHandler_ParseExplosion_NoPlayerKnockback(t *testing.T) {
	pkt := cb.NewExplosion()
	pkt.Center = basetypes.Vec3f64{X: pk.Double(0), Y: pk.Double(0), Z: pk.Double(0)}
	pkt.Radius = pk.Float(4.0)
	pkt.ExplosionParticle.Type = basetypes.ParticleType{Value: "angry_villager"}
	pkt.Sound = basetypes.ItemSoundHolder{IsRegistryID: true, RegistryID: 0}
	pkt.BlockParticles.Set([]cb.ExplosionParticleEntry{})
	// PlayerKnockback left at its zero value: Has=false.

	handler := &worldHandler{}
	marshaled := pkt.Marshal()

	hasKnockback, _, _, _, err := handler.ParseExplosion(marshaled)
	if err != nil {
		t.Fatalf("ParseExplosion failed: %v", err)
	}
	if hasKnockback {
		t.Fatal("expected hasKnockback=false when PlayerKnockback is absent")
	}
}

var _ models.WorldHandler = (*worldHandler)(nil)

// TestWorldHandler_ParseWorldEvent covers the ClientboundWorldEvent
// parser (docs/plans/29-ancient-city-readiness.md, local to
// mc-rsi-trainer and untracked, gap 1) - eventID 3007 is SCULK_SHRIEKS,
// the warning-level mirror's own input.
func TestWorldHandler_ParseWorldEvent(t *testing.T) {
	pkt := cb.NewWorldEvent()
	pkt.EffectId = pk.Int(3007)
	pkt.Location = basetypes.Position{X: 10, Y: 64, Z: -5}
	pkt.Data = pk.Int(0)
	pkt.Global = pk.Boolean(false)

	handler := &worldHandler{}
	marshaled := pkt.Marshal()

	eventID, pos, data, global, err := handler.ParseWorldEvent(marshaled)
	if err != nil {
		t.Fatalf("ParseWorldEvent failed: %v", err)
	}
	if eventID != 3007 {
		t.Errorf("eventID = %d, want 3007", eventID)
	}
	if pos.X != 10 || pos.Y != 64 || pos.Z != -5 {
		t.Errorf("pos = %+v, want (10, 64, -5)", pos)
	}
	if data != 0 {
		t.Errorf("data = %d, want 0", data)
	}
	if global {
		t.Error("global = true, want false")
	}
}
