package agent

import "sync"

// SessionEvents counts what happened to the bot's session that a caller
// running a policy on a server it doesn't own has to react to (a death, a
// kick, the server pulling the bot back), which the agent otherwise only
// logs. Counts are cumulative over the agent's life; a caller compares
// two snapshots to see what happened in between.
type SessionEvents struct {
	// Deaths counts the bot's deaths.
	Deaths int
	// PositionCorrections counts the player positions the server sent:
	// corrections of movement it rejected, but also the login position,
	// respawns and explicit teleports, so it means "repeated corrections"
	// only where nothing else teleports the bot.
	PositionCorrections int
	// DisconnectReason is the reason the server gave for the last
	// disconnect or kick, "" if there was none.
	DisconnectReason string
}

// SessionEventReporter is implemented by the agent.
type SessionEventReporter interface {
	SessionEvents() SessionEvents
}

// sessionEventLog is the agent's SessionEvents, updated from its packet
// handlers.
type sessionEventLog struct {
	mu sync.Mutex
	ev SessionEvents
}

func (l *sessionEventLog) died() {
	l.mu.Lock()
	l.ev.Deaths++
	l.mu.Unlock()
}

func (l *sessionEventLog) positionCorrected() {
	l.mu.Lock()
	l.ev.PositionCorrections++
	l.mu.Unlock()
}

func (l *sessionEventLog) disconnected(reason string) {
	l.mu.Lock()
	l.ev.DisconnectReason = reason
	l.mu.Unlock()
}

func (l *sessionEventLog) snapshot() SessionEvents {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ev
}

// SessionEvents returns the session's event counts so far.
func (a *agent) SessionEvents() SessionEvents { return a.sessionEvents.snapshot() }
