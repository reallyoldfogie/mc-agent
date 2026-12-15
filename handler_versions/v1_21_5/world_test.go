package v1_21_5

import (
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-protocol-go/data/1.21.5/basetypes"
	cb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.5/play/clientbound"
)

// TestWorldHandler_ParseSetTickingState covers the ClientboundSetTickingState
// parser added so onSetTickingState (agent/handlers.go) can keep this
// agent's physics executor in sync with a server tick rate changed via
// the vanilla /tick command (added 1.20.5).
func TestWorldHandler_ParseSetTickingState(t *testing.T) {
	pkt := cb.NewSetTickingState()
	pkt.TickRate = pk.Float(40.0)
	pkt.IsFrozen = pk.Boolean(false)

	handler := &worldHandler{}
	tickRate, isFrozen, err := handler.ParseSetTickingState(pkt.Marshal())
	if err != nil {
		t.Fatalf("ParseSetTickingState failed: %v", err)
	}
	if tickRate != 40.0 {
		t.Errorf("tickRate = %v, want 40.0", tickRate)
	}
	if isFrozen {
		t.Errorf("isFrozen = true, want false")
	}
}

// TestWorldHandler_ParseSetTickingState_Frozen covers the /tick freeze
// case (isFrozen=true), separately from the rate itself.
func TestWorldHandler_ParseSetTickingState_Frozen(t *testing.T) {
	pkt := cb.NewSetTickingState()
	pkt.TickRate = pk.Float(20.0)
	pkt.IsFrozen = pk.Boolean(true)

	handler := &worldHandler{}
	tickRate, isFrozen, err := handler.ParseSetTickingState(pkt.Marshal())
	if err != nil {
		t.Fatalf("ParseSetTickingState failed: %v", err)
	}
	if tickRate != 20.0 {
		t.Errorf("tickRate = %v, want 20.0", tickRate)
	}
	if !isFrozen {
		t.Errorf("isFrozen = false, want true")
	}
}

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
