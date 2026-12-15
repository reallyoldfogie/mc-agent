package agent

import (
	"time"

	pk "github.com/Tnze/go-mc/net/packet"
)

// sculkShriekWorldEventID is the ClientboundWorldEvent effect ID vanilla
// sends for a sculk shrieker's SCULK_SHRIEKS event - docs/plans/
// 29-ancient-city-readiness.md (local to mc-rsi-trainer, untracked) gap
// 1's "Resolved" section, extracted from decompiled source.
const sculkShriekWorldEventID = 3007

// sculkShriekSighting is the position/time/sequence of the most recent
// recognized sculk-shriek world event - see GetLastSculkShriek.
type sculkShriekSighting struct {
	x, y, z float64
	at      time.Time
	seq     uint64
	known   bool
}

// sculkWarningSoundHeard is the warning level/time/sequence of the most
// recent recognized Warden nearby-warning sound - see
// GetLastSculkWarningSound.
type sculkWarningSoundHeard struct {
	level int
	at    time.Time
	seq   uint64
	known bool
}

// sculkWarningSoundLevel maps a recognized sound event name to the
// vanilla warning level (1-4) it directly announces, or 0 if name isn't
// one of the 4 - docs/plans/29-ancient-city-readiness.md (local to
// mc-rsi-trainer, untracked) gap 1's Part 4d, names extracted from
// decompiled source.
func sculkWarningSoundLevel(name string) int {
	switch name {
	case "entity.warden.nearby_close":
		return 1
	case "entity.warden.nearby_closer":
		return 2
	case "entity.warden.nearby_closest":
		return 3
	case "entity.warden.listening_angry":
		return 4
	default:
		return 0
	}
}

// onWorldEvent handles ClientboundWorldEvent (a.k.a. "Level Event" in
// some protocol docs) packets - recognizes eventID 3007 (SCULK_SHRIEKS)
// for the warning-level mirror (docs/plans/29-ancient-city-readiness.md,
// local to mc-rsi-trainer and untracked, gap 1). Every other event ID is
// currently ignored.
func (a *agent) onWorldEvent(p pk.Packet) error {
	if a.versionHandler == nil {
		return nil // silently ignore if no version handler
	}
	eventID, pos, _, _, err := a.versionHandler.Play().World().ParseWorldEvent(p)
	if err != nil {
		return nil // ignore malformed packets
	}
	if eventID != sculkShriekWorldEventID {
		return nil
	}
	a.recordSculkShriek(pos.X, pos.Y, pos.Z)
	a.logf("[onWorldEvent] SCULK_SHRIEKS at (%.2f, %.2f, %.2f)", pos.X, pos.Y, pos.Z)
	return nil
}

// recordSculkShriek stores the position/time of a just-recognized sculk
// shriek and advances its sequence number.
func (a *agent) recordSculkShriek(x, y, z float64) {
	a.lastSculkShriekMu.Lock()
	defer a.lastSculkShriekMu.Unlock()
	a.lastSculkShriekSeq++
	a.lastSculkShriek = sculkShriekSighting{x: x, y: y, z: z, at: time.Now(), seq: a.lastSculkShriekSeq, known: true}
}

// GetLastSculkShriek reports the position, age (seconds since heard),
// and monotonic sequence number of the most recently recognized sculk
// shriek - known is false if none has ever happened this connection.
// seq lets a caller (rlenv.Environment's warning-level mirror) detect a
// new shriek even across several landing within one poll interval,
// without reprocessing the same one twice.
func (a *agent) GetLastSculkShriek() (x, y, z float64, secondsAgo float64, seq uint64, known bool) {
	a.lastSculkShriekMu.Lock()
	defer a.lastSculkShriekMu.Unlock()
	s := a.lastSculkShriek
	if !s.known {
		return 0, 0, 0, 0, 0, false
	}
	return s.x, s.y, s.z, time.Since(s.at).Seconds(), s.seq, true
}

// recordSculkWarningSound stores the level/time of a just-recognized
// Warden nearby-warning sound and advances its sequence number.
func (a *agent) recordSculkWarningSound(level int) {
	a.lastSculkWarningSoundMu.Lock()
	defer a.lastSculkWarningSoundMu.Unlock()
	a.lastSculkWarningSoundSeq++
	a.lastSculkWarningSound = sculkWarningSoundHeard{level: level, at: time.Now(), seq: a.lastSculkWarningSoundSeq, known: true}
}

// GetLastSculkWarningSound reports the level (1-4), age (seconds since
// heard), and monotonic sequence number of the most recently recognized
// Warden nearby-warning sound - known is false if none has ever been
// heard this connection. See sculkWarningSoundLevel for the 4 sound
// names this recognizes.
func (a *agent) GetLastSculkWarningSound() (level int, secondsAgo float64, seq uint64, known bool) {
	a.lastSculkWarningSoundMu.Lock()
	defer a.lastSculkWarningSoundMu.Unlock()
	s := a.lastSculkWarningSound
	if !s.known {
		return 0, 0, 0, false
	}
	return s.level, time.Since(s.at).Seconds(), s.seq, true
}
