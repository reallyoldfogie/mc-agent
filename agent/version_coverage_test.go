package agent

import (
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
	"github.com/stretchr/testify/require"
)

// TestEveryStandardVersionHasAKnownSlotComponentTable guards against the
// exact gap that let a real decode bug through once already (docs/bugs/
// mc-bot-go-post-hash-component-table-drift.md in this repo, git-ignored):
// mc-bot-go's slot-component ID table used to bucket every post-1.21.5
// version under one representative version's own numbering, so a newly
// added MC version could be fully wired up here (a handler_versions
// package, an entry in models.FullStandardVersionTests) while silently
// resolving the *wrong* component names/IDs under the hood - nothing
// failed loudly, it just decoded garbage for any component whose ID
// happened to drift.
//
// mc-bot-go now tracks a real table per version (see its own hashops.go),
// but nothing stops the two repos' version lists drifting apart again the
// same way. This test is that stop: for every version
// models.FullStandardVersionTests says mc-agent supports,
// mcscreen.IsKnownSlotComponentVersion must also say yes - if it doesn't,
// mc-bot-go needs a new entry in its own componentTablesByVersion before
// this version can be trusted for anything that reads slot components
// (e.g. GetHeldLodestoneTarget). See docs/ADDING_NEW_VERSION.md's own
// note on this exact step.
func TestEveryStandardVersionHasAKnownSlotComponentTable(t *testing.T) {
	for _, v := range models.FullStandardVersionTests {
		t.Run(v.MCVersion, func(t *testing.T) {
			require.True(t, mcscreen.IsKnownSlotComponentVersion(v.MCVersion),
				"mc-bot-go has no slot-component ID table for %s - add one to "+
					"bot/screen/hashops.go's componentTablesByVersion (see "+
					"docs/ADDING_NEW_VERSION.md), then bump mc-agent's mc-bot-go "+
					"pin, before trusting any decoded slot component on this version",
				v.MCVersion)
		})
	}
}
