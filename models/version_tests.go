package models

import "os"

// VersionTest represents a Minecraft version to test against.
// This is used by both integration and unit tests.
type VersionTest struct {
	Name      string
	MCVersion string
}

// StandardVersionTests provides the standard set of Minecraft versions to test against.
// default to minimal set of versions for faster testing.  Set TEST_ALL_VERSIONS=1 to test all versions.
var StandardVersionTests = minimalStandardVersionTests

// FullStandardVersionTests is the full set of versions mc-agent supports,
// for comprehensive testing. Add new versions here - this is also the
// list agent's component-table coverage check (agent/version_coverage_test.go)
// walks to confirm mc-bot-go's slot-component ID table
// (mcscreen.IsKnownSlotComponentVersion) has a real entry for every
// version added here, not a silent fallback (see docs/
// ADDING_NEW_VERSION.md's own note on this, and
// docs/bugs/mc-bot-go-post-hash-component-table-drift.md, git-ignored,
// for the live bug this exists to catch next time).
var FullStandardVersionTests = fullStandardVersionTests

var fullStandardVersionTests = []VersionTest{
	{
		Name:      "1.21.1",
		MCVersion: "1.21.1",
	},
	{
		Name:      "1.21.2",
		MCVersion: "1.21.2",
	},
	{
		Name:      "1.21.3",
		MCVersion: "1.21.3",
	},
	{
		Name:      "1.21.4",
		MCVersion: "1.21.4",
	},
	{
		Name:      "1.21.5",
		MCVersion: "1.21.5",
	},
	{
		Name:      "1.21.6",
		MCVersion: "1.21.6",
	},
	{
		Name:      "1.21.7",
		MCVersion: "1.21.7",
	},
	{
		Name:      "1.21.8",
		MCVersion: "1.21.8",
	},
	{
		Name:      "1.21.9",
		MCVersion: "1.21.9",
	},
	{
		Name:      "1.21.10",
		MCVersion: "1.21.10",
	},
	{
		Name:      "1.21.11",
		MCVersion: "1.21.11",
	},
	{
		Name:      "26.1",
		MCVersion: "26.1",
	},
}

// use minimal set of versions for faster testing. If you add a new version, change the latest version to it.
// If major changes in a protocol happen, consider adding more versions to this minimal set.
var minimalStandardVersionTests = []VersionTest{
	{
		Name:      "1.21.1",
		MCVersion: "1.21.1",
	},
	{
		Name:      "1.21.5",
		MCVersion: "1.21.5",
	},
	{
		Name:      "1.21.8",
		MCVersion: "1.21.8",
	},
	{
		Name:      "1.21.9",
		MCVersion: "1.21.9",
	},
	{
		Name:      "1.21.10",
		MCVersion: "1.21.10",
	},
	{
		Name:      "1.21.11",
		MCVersion: "1.21.11",
	}, {
		Name:      "26.1",
		MCVersion: "26.1",
	},
}

func init() {
	if os.Getenv("TEST_ALL_VERSIONS") != "" {
		StandardVersionTests = fullStandardVersionTests
	}
}
