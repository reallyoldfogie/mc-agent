package models

import (
	"io"
	"log/slog"

	navconfig "github.com/reallyoldfogie/mc-agent/navigation/config"
	"github.com/reallyoldfogie/mc-bot-go/bot"
	"github.com/reallyoldfogie/mc-client-test-go/testenv"
	mc_versions "github.com/reallyoldfogie/mc-protocol-go/data/versions"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
)

// AgentConfig contains all inputs required to construct and run an Agent.
// It is intentionally decoupled from concrete implementations to support testing.
type AgentConfig struct {
	Name string

	// Connection
	Address         string
	Version         string
	ProtocolVersion uint

	// Authentication
	Auth Auth

	// Authenticated reports whether Auth was obtained via a real
	// Microsoft/Mojang login (true) rather than offline mode (false). Gates
	// every code path that would otherwise download a Mojang-owned
	// resource (server/client jars for registries and skin extraction) —
	// see agent.ResolveAuth, utils.EnsureRegistriesPath and
	// utils.MinecraftDataCache.EnsureDataGenerated. Files a prior
	// authenticated run already cached remain usable regardless of this
	// flag; it only blocks fetching ones that aren't cached yet.
	Authenticated bool

	// Optional: external managers. If nil, they can be derived from Version.
	PacketMgr protocol_models.PacketMgr
	BlockMgr  mc_versions.BlockMgr
	SoundMgr  mc_versions.SoundMgr

	// Version-specific packet handler.
	// When set, enables version-aware packet construction and parsing via the versions/ package.
	VersionHandler VersionHandler

	// Optional: prebuilt client (useful for tests). If nil, Agent may construct one.
	Client bot.Client

	// Optional: subsystems
	Chat Chat

	// Optional: movement mode
	EnableClutchAssist   bool               // Enable clutch planning/actions during physics movement
	PathfinderGoalRadius float64            // Treat goals within this radius as reached (defaults to 0.5 when 0)
	Navigation           navconfig.Settings // Bounded unloaded-chunk navigation settings; zero selects defaults.

	// Data paths (optional)
	MCDataGenPath    string // Path to mc-data-gen data (for block collision shapes)
	MCProtocolGoPath string // Path to mc-protocol-go (for state properties)
	RegistriesPath   string // Path to Minecraft registries.json directory (contains data_generator/reports/registries.json)

	// Logging output (optional)
	LogWriter io.Writer

	// LogLevel is the minimum severity this agent's own *slog.Logger emits
	// (see agent/logging.go's newAgentLogger) — the resolved form of
	// config.LoggingSettings.Level (utils.ParseLevel), threaded down into
	// pathfinding/movement/physics/handler_versions along with the logger
	// itself. Zero value is slog.LevelInfo, slog's own default.
	LogLevel slog.Level

	// Graceful shutdown
	StopFilePath string // optional path to stop file; when this file exists, agent shuts down gracefully

	// Replay recording
	EnableReplay     bool   // when true, record clientbound packets to an .mcpr
	ReplayOutput     string // output path, defaults to "session.mcpr" if empty
	ReplayGenerator  string // optional generator string; defaults to "mc-agent"
	ReplayAutoCamera *bool  // when non-nil, overrides default (true) for auto-camera timelines in replays

	// Optional: skins provider for replay embedding (pass NewSkinFetcher result)
	SkinProvider SkinProvider

	// Optional: initial plan to execute after Start.
	InitialPlan Plan

	// Optional: rcon controller for world maniputation (should only be used for debugging)
	RCON testenv.RCONHelper

	// Optional: HPA* debug visualization styling (path steps only)
	HPADebugPathBlock string // Explicit block name to use (expects <color>_stained_glass)
	HPADebugPathColor string // Color name to use when block is not specified

	// Persistent world memory (docs/plans/PERSISTENT_WORLD_MEMORY_PLAN.md):
	// remembered sightings of items/blocks (including container contents)
	// and build-footprint reservations, keyed by Name and surviving process
	// restarts. Both default if left empty — see agent.openWorldMemory.
	MemoryStoreBackend string // Registered memorystore backend name: "none" (default, disabled), "json", or "bbolt"
	MemoryStoreDir     string // Directory holding per-agent store files, one per Name; defaults to "memory"; unused when MemoryStoreBackend is "none"

	// Ambient memory scan (see agent/memory_scan.go): a background loop,
	// running for this agent's whole lifetime whenever MemoryStoreBackend
	// isn't "none", that periodically ray-traces this agent's own visible
	// blocks so the persistent store accumulates sightings from ordinary
	// unattended operation, not only while something else (e.g.
	// cmd/rsi-train's spectator worldstream) happens to be ray-tracing for
	// its own reason. Both default (to memoryScanRadiusDefault/
	// memoryScanIntervalDefault) when left at their zero value - unused
	// when MemoryStoreBackend is "none".
	MemoryScanRadius          int // Ray-trace radius in blocks; defaults to 16
	MemoryScanIntervalSeconds int // Seconds between scans; defaults to 2
}

// Validate performs basic configuration checks.
func (c *AgentConfig) Validate() error {
	if c.Address == "" {
		return ErrInvalidConfig("Address must be set")
	}
	if err := c.Navigation.Validate(); err != nil {
		return ErrInvalidConfig(err.Error())
	}
	return nil
}
