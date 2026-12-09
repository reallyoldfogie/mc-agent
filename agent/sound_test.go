package agent

import (
	"bytes"
	"context"
	"testing"

	pk "github.com/Tnze/go-mc/net/packet"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
)

// TestOnSoundPacketRecognizesWardenRoarAndUpdatesHeardState hand-constructs
// a ClientboundSound packet for entity.warden.roar (Phase B2's heard-sound
// feature, docs/plans/27-stealth-avoidance-task-kind.md, local to
// mc-rsi-trainer and untracked) and feeds it straight to onSoundPacket, the
// same way TestOnClientboundPosition_Absolute hand-builds a Position
// packet above. This decoding path is tested directly rather than live,
// because an earlier live attempt - both coaxing a real Warden to roar
// during melee combat, and RCON's own `/playsound` command - never
// reliably produced a decodable packet within any reasonable test budget;
// this test instead pins down the one thing actually in scope here: that a
// correctly-encoded ClientboundSound packet naming one of
// entity.warden.roar/sonic_boom/attack_impact updates
// GetLastHeardWardenSound.
func TestOnSoundPacketRecognizesWardenRoarAndUpdatesHeardState(t *testing.T) {
	agentInt, err := New(models.AgentConfig{Version: "1.21.11", Address: "127.0.0.1:25565"})
	require.NoError(t, err)

	a := agentInt.(*agent)
	err = a.Init(context.Background())
	require.NoError(t, err, "agent.Init failed")

	mockConn := &MockConn{}
	mockPlayer := NewMockPlayer(mockConn)
	a.player = mockPlayer

	require.NotNil(t, a.soundMgr, "soundMgr should be populated for a known version")

	// The wire SoundID is the registry index + 1 (0 is reserved for an
	// inlined custom sound event name) - see ParseSound's own `soundID -
	// 1` decode and this file's onSoundPacket, which already logs other
	// sounds by their post-decode (0-indexed) id. Scanned via the real
	// soundMgr rather than hardcoded, so this test doesn't silently break
	// if the registry's own indices ever shift between versions.
	var roarID protocol_models.SoundID
	found := false
	for id := protocol_models.SoundID(0); id < 4000; id++ {
		if a.soundMgr.GetSoundNameByID(id) == "entity.warden.roar" {
			roarID = id
			found = true
			break
		}
	}
	require.True(t, found, "entity.warden.roar should be a registered sound for 1.21.11")

	_, _, _, _, knownBefore := a.GetLastHeardWardenSound()
	require.False(t, knownBefore, "no Warden sound should be heard yet")

	var (
		soundIDVar  pk.VarInt = pk.VarInt(int32(roarID) + 1)
		categoryVar pk.VarInt = 5 // SoundSource.HOSTILE, matches the live-observed category
		xVar        pk.Int    = pk.Int(260 * 8)
		yVar        pk.Int    = pk.Int(64 * 8)
		zVar        pk.Int    = pk.Int(7 * 8)
		volumeVar   pk.Float  = 4.0
		pitchVar    pk.Float  = 1.0
		seedVar     pk.Long   = 123456789
	)
	var buf bytes.Buffer
	appendField(&buf, soundIDVar)
	appendField(&buf, categoryVar)
	appendField(&buf, xVar)
	appendField(&buf, yVar)
	appendField(&buf, zVar)
	appendField(&buf, volumeVar)
	appendField(&buf, pitchVar)
	appendField(&buf, seedVar)
	p := pk.Packet{ID: int32(a.packetMgr.GetClientboundPacketID("ClientboundSound")), Data: buf.Bytes()}

	require.NoError(t, a.onSoundPacket(p), "onSoundPacket")

	hx, hy, hz, _, known := a.GetLastHeardWardenSound()
	require.True(t, known, "GetLastHeardWardenSound should report known=true after a recognized Warden roar packet")
	if hx != 260 || hy != 64 || hz != 7 {
		t.Fatalf("heard position = (%v, %v, %v), want (260, 64, 7)", hx, hy, hz)
	}
}
