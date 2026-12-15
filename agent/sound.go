package agent

import (
	"time"

	pk "github.com/Tnze/go-mc/net/packet"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
)

// heardWardenSound is the position/time of the most recent recognized
// Warden roar/sonic-boom/attack-impact sound - see GetLastHeardWardenSound.
type heardWardenSound struct {
	x, y, z float64
	at      time.Time
	known   bool
}

// onSoundPacket parses the sound packet and logs it using the sound manager when available.
// Also identifies arrow-specific sounds for projectile tracking.
func (a *agent) onSoundPacket(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil // silently ignore if no version handler
	}

	soundID, category, x, y, z, volume, pitch, seed, err := a.versionHandler.Play().ParseSound(p)
	if err != nil {
		return nil // ignore malformed packets
	}

	// Convert fixed-point positions to block coordinates (x8 scaling)
	fx := float64(x) / 8.0
	fy := float64(y) / 8.0
	fz := float64(z) / 8.0

	// Sound IDs from the packet are 1-indexed; convert to 0-indexed for lookup
	id := protocol_models.SoundID(soundID - 1)
	name := ""
	subtitle := ""
	if a.soundMgr != nil {
		name = a.soundMgr.GetSoundNameByID(id)
		subtitle = a.soundMgr.GetSubtitleKeyByID(id)
	}
	if a.packetMgr != nil {
		a.logf("[%s soundid]: %d => %s => %s at (%.2f, %.2f, %.2f) vol=%.1f pitch=%.2f cat=%d seed=%d", a.packetMgr.Name(), id, name, subtitle, fx, fy, fz, volume, pitch, category, seed)
	} else {
		a.logf("[soundid]: %d => %s => %s at (%.2f, %.2f, %.2f) vol=%.1f pitch=%.2f cat=%d seed=%d", id, name, subtitle, fx, fy, fz, volume, pitch, category, seed)
	}

	// Identify arrow-specific sounds
	if name != "" {
		switch {
		case name == "entity.arrow.shoot":
			a.logf("[onSoundPacket] ARROW_SHOOT sound at (%.2f, %.2f, %.2f) pitch=%.2f", fx, fy, fz, pitch)
		case name == "entity.arrow.hit":
			a.logf("[onSoundPacket] ARROW_HIT sound at (%.2f, %.2f, %.2f) pitch=%.2f", fx, fy, fz, pitch)
		case name == "entity.item.pickup":
			a.logf("[onSoundPacket] ITEM_PICKUP sound (possible arrow) at (%.2f, %.2f, %.2f) pitch=%.2f", fx, fy, fz, pitch)
		case name == "entity.warden.roar" || name == "entity.warden.sonic_boom" || name == "entity.warden.attack_impact":
			// A real player hears this through a wall and can roughly tell
			// which way it came from - docs/plans/27-stealth-avoidance-task-kind.md
			// (local to mc-rsi-trainer, untracked) Phase B2's gap-3
			// resolution. One-time directional "fix," not continuous
			// tracking - see GetLastHeardWardenSound.
			a.recordHeardWardenSound(fx, fy, fz)
			a.logf("[onSoundPacket] Warden sound %q heard at (%.2f, %.2f, %.2f)", name, fx, fy, fz)
		case sculkWarningSoundLevel(name) > 0:
			// A direct, authoritative read of the bot's own
			// vanilla warning level (1-4) - docs/plans/
			// 29-ancient-city-readiness.md (local to mc-rsi-trainer and
			// untracked) gap 1's Part 4d. See GetLastSculkWarningSound.
			level := sculkWarningSoundLevel(name)
			a.recordSculkWarningSound(level)
			a.logf("[onSoundPacket] sculk warning sound %q heard -> level %d", name, level)
		}
	}

	return nil
}

// recordHeardWardenSound stores the position/time of a just-recognized
// Warden roar/sonic-boom/attack-impact sound for GetLastHeardWardenSound.
func (a *agent) recordHeardWardenSound(x, y, z float64) {
	a.lastHeardWardenSoundMu.Lock()
	defer a.lastHeardWardenSoundMu.Unlock()
	a.lastHeardWardenSound = heardWardenSound{x: x, y: y, z: z, at: time.Now(), known: true}
}

// GetLastHeardWardenSound reports the position and age (seconds since
// heard) of the most recent recognized Warden roar/sonic-boom/
// attack-impact sound - known is false if none has ever been heard. age is
// computed fresh from time.Now() each call, not stored, so it keeps
// advancing between sounds without needing a stored tick counter.
func (a *agent) GetLastHeardWardenSound() (x, y, z float64, secondsAgo float64, known bool) {
	a.lastHeardWardenSoundMu.Lock()
	defer a.lastHeardWardenSoundMu.Unlock()
	s := a.lastHeardWardenSound
	if !s.known {
		return 0, 0, 0, 0, false
	}
	return s.x, s.y, s.z, time.Since(s.at).Seconds(), true
}
