package agent

import "testing"

func TestSessionEventsCountDeathsAndKeepTheLastDisconnectReason(t *testing.T) {
	a := &agent{}
	if got := a.SessionEvents(); got != (SessionEvents{}) {
		t.Fatalf("fresh agent events = %+v, want zero", got)
	}
	a.onDeath()
	a.onDeath()
	a.sessionEvents.positionCorrected()
	a.onDisconnect("Flying is not enabled on this server")
	want := SessionEvents{Deaths: 2, PositionCorrections: 1, DisconnectReason: "Flying is not enabled on this server"}
	if got := a.SessionEvents(); got != want {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	var _ SessionEventReporter = a
}
