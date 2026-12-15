package v1_21_10

import (
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/reallyoldfogie/mc-protocol-go/data/1.21.10/basetypes"
	cb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.10/play/clientbound"
)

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
