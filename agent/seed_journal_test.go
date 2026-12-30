package agent

import (
	"context"
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-client-test-go/testenv"
)

// rawRCON is a testenv.RCON that records commands and answers every one.
type rawRCON struct{ cmds []string }

func (r *rawRCON) Exec(_ context.Context, cmd string) (string, error) {
	r.cmds = append(r.cmds, cmd)
	return "Changed the block", nil
}
func (r *rawRCON) Close() error                      { return nil }
func (r *rawRCON) Reconnect(_ context.Context) error { return nil }

func TestSeedBlockAt_DoesNotJournalACellItCannotSee(t *testing.T) {
	raw := &rawRCON{}
	agentInt, err := New(models.AgentConfig{Version: "1.21.5", Address: "127.0.0.1:25565", RCON: testenv.NewRCONHelper(raw, "1.21.5")})
	if err != nil {
		t.Fatal(err)
	}
	a := agentInt.(*agent)
	if err := a.SeedBlockAt(context.Background(), "minecraft:coal_ore", 3, -61, 4); err != nil {
		t.Fatal(err)
	}
	if want := "setblock 3 -61 4 minecraft:coal_ore replace"; len(raw.cmds) != 1 || raw.cmds[0] != want {
		t.Fatalf("commands = %v, want [%s]", raw.cmds, want)
	}
	// No world is loaded, so there is nothing known to put back.
	if got := a.TakeReplacedBlocks(); len(got) != 0 {
		t.Fatalf("journal = %v, want empty for a cell the bot can't see", got)
	}
}

func TestTakeReplacedBlocks_ReturnsOldestFirstAndForgets(t *testing.T) {
	a := &agent{}
	a.seedJournal.entries = []models.ReplacedBlock{{X: 1, Previous: "minecraft:stone"}, {X: 2, Previous: "minecraft:air"}}
	got := a.TakeReplacedBlocks()
	if len(got) != 2 || got[0].X != 1 || got[1].X != 2 {
		t.Fatalf("TakeReplacedBlocks = %v, want both entries oldest first", got)
	}
	if again := a.TakeReplacedBlocks(); len(again) != 0 {
		t.Fatalf("second TakeReplacedBlocks = %v, want empty", again)
	}
}

func TestKnownBlockName(t *testing.T) {
	for name, want := range map[string]bool{
		"minecraft:stone":           true,
		"minecraft:air":             true,
		"unknown":                   false,
		"":                          false,
		"<chunk not loaded>(1,2,3)": false,
	} {
		if got := knownBlockName(name); got != want {
			t.Errorf("knownBlockName(%q) = %v, want %v", name, got, want)
		}
	}
}
