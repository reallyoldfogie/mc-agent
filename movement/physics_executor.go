package movement

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/reallyoldfogie/mc-agent/pathfinding"
	"github.com/reallyoldfogie/mc-agent/physics"
	"github.com/reallyoldfogie/mc-agent/utils"
	"github.com/reallyoldfogie/mc-bot-go/bot"
	protocol_models "github.com/reallyoldfogie/mc-protocol-go/models"
)

// PhysicsMode represents the operational mode of the physics executor.
type PhysicsMode int

const (
	// PhysicsModeIdle - Agent is idle, just simulate physics (gravity, forces)
	PhysicsModeIdle PhysicsMode = iota
	// PhysicsModeNavigating - Agent is following a path
	PhysicsModeNavigating
	// PhysicsModeManual - Agent is under external control (for special actions)
	PhysicsModeManual
)

// String returns the name of the physics mode.
func (pm PhysicsMode) String() string {
	switch pm {
	case PhysicsModeIdle:
		return "Idle"
	case PhysicsModeNavigating:
		return "Navigating"
	case PhysicsModeManual:
		return "Manual"
	default:
		return "Unknown"
	}
}

// airborneTraceThreshold is how many consecutive onGround=false ticks in
// a row before continuousTickLoop starts logging a per-tick diagnostic
// trace (traceAirborneStreak) - temporary instrumentation added
// 2026-11-20 chasing a live, intermittent "Disconnected: Flying is not
// enabled on this server" kick (three in one run, each immediately
// preceded by a jump or mine-to-descend step). Static reading of
// physics_executor.go/input_generator.go ruled out the jump-velocity
// math and a stale Abilities packet as causes, and confirmed the tick
// loop never pauses during mining, but couldn't settle whether onGround
// is ever wrongly reported false during an otherwise-ordinary jump, or
// whether the preceding idle/mining stretch was already most of the way
// toward vanilla's own threshold before the jump ever happened - that
// needs a live per-tick trace to answer, not more code reading.
//
// 20 ticks (1s at 20 TPS) is comfortably above how long an ordinary
// one- or two-block AscendJump keeps a bot airborne (roughly 6-15 ticks
// observed), but well short of vanilla's own ~80-tick disconnect
// threshold - giving ~3 seconds of trace before a kick would actually
// land. Logged at Info (not the usual Debug for per-tick detail - see
// utils.DebugVerboseEnabled's other call sites in this file) specifically
// so it's visible in the live run's existing "info" level without
// needing a restart to raise verbosity - but still bounded, not
// blanket-logged-every-tick-for-every-agent, which is exactly the
// training.log-growth mistake found live 2026-11-14 (see mc-rsi-trainer's
// docs/examples/README.md's own "_comment_logging"): an ordinary jump
// never crosses this threshold, so this costs nothing in the
// overwhelmingly common case, and even a real incident is capped at
// roughly 80 log lines before it resolves (grounded again) or the kick
// happens. Remove this whole mechanism once the live trace answers the
// question above.
const airborneTraceThreshold = 20

// mineStallTraceMaxTicks bounds a second temporary diagnostic trace, added
// 2026-11-22 chasing a different live pattern than airborneTraceThreshold
// above: after a MineThrough/MineDown/etc. step's own mine targets are
// confirmed cleared, the executor is supposed to fall through to ordinary
// walking (GenerateInputs) toward the step's Position - but live logs
// showed a bot sit for the full stuckThreshold (3s) with zero movement,
// immediately after cleanly finishing a run of blocks, before
// stuck-recovery fired a re-pathfind to resume it. Static reading of
// tick()/input_generator.go didn't turn up an obvious place GenerateInputs
// would be skipped or produce a no-op input for this case - this traces
// exactly what GenerateInputs returns, tick by tick, for the one window
// that matters (mining just cleared, step not yet complete), to tell
// "inputs look fine but physics/collision isn't applying them" apart from
// "the inputs themselves are near-zero or wrong".
//
// Bounded past stuckThreshold's own tick count (3s * 20 TPS = 60) with a
// safety margin, same reasoning as airborneTraceThreshold: an ordinary
// MineThrough step that walks forward normally never comes close to this
// many ticks before isComplete fires, so this costs nothing in the common
// case, and even a real stall is capped well before it could repeat the
// training.log-growth mistake found live 2026-11-14 (see mc-rsi-trainer's
// docs/examples/README.md's own "_comment_logging"). Remove this whole
// mechanism once the live trace answers the question above.
const mineStallTraceMaxTicks = 80

// jumpSettleGap is the minimum time the bot must have been continuously
// grounded (see groundedSince) before a fresh jump-type step
// (isJumpStep) is allowed to actually assert Jump, instead of pausing
// in place until the gap elapses. Found live, 2026-11-29/30: two
// otherwise-ordinary jumps (each one individually landing correctly,
// with real ground support both times - not a bounce trap) fired back
// to back with under half a second between the first one's landing and
// the second one's own liftoff, no walking/settling step in between,
// and got the bot kicked by the server's own anti-fly check
// (multiplayer.disconnect.flying) - repeatedly, one bot 5 times in
// ~2.25 hours. Vanilla's own fly-check isn't public, so this value is
// an estimate, not confirmed against live telemetry the way e.g.
// physics.JumpVelocity was: large enough to clearly break the
// back-to-back pattern that triggered the kick, small enough (a third
// of a second) to cost nothing meaningful against the alternative of
// losing 12+ minutes to mc-rsi-trainer's own disconnect-recovery
// cascade (see that repo's docs/bugs/disconnect-recovery-nested-retries-slow.md)
// every time it fires. Revisit if kicks keep happening with this in
// place, or if it turns out to be bigger than it needs to be.
const jumpSettleGap = 300 * time.Millisecond

// StuckRecoveryFn is a callback function for stuck recovery.
// It receives the current position, the remaining goal position, and the
// movement type of the step the agent was stuck on ("<none>" if no path
// step was active - see attemptRepathRecovery's own stepDesc) purely for
// the caller's own diagnostics (e.g. a breakdown of which movement types
// actually trigger recovery most - added 2026-11-20 chasing why
// mine_buried epochs run so long/variably); it has no effect on recovery
// behavior itself.
// It should attempt to re-pathfind from the current position to the goal.
// Returns the new path if recovery succeeded, nil if recovery failed.
type StuckRecoveryFn func(currentPos models.V3, goalPos models.V3, movement string) *pathfinding.Path

// PhysicsMovementExecutor implements MovementExecutor using physics simulation.
// It runs continuously at 20 TPS, always simulating physics (gravity, forces, etc.)
// and sending position updates to the server.
type PhysicsMovementExecutor struct {
	// Base executor for packet sending
	movementPacketSender *movementPacketSender

	// Physics simulation
	physicsState  models.PhysicsState
	inputGen      models.InputGenerator
	world         models.World
	shapeProvider physics.BlockShapeProvider

	// Continuous operation state
	mode      PhysicsMode
	modeMu    sync.RWMutex
	running   bool
	runningMu sync.RWMutex
	isDead    atomic.Bool // True while the player is dead; suppresses position updates
	// standingSneak is the durable "sneak as a standing stance" intent set
	// by SetStandingSneak - see that method's own doc comment (and
	// models.MovementExecutor.SetStandingSneak's) for why this has to be
	// independent of movementPacketSender's own isSneaking, which
	// StartSneaking/StopSneaking (the per-tick actuator every mode's
	// input generator drives through applyMovementState) can legitimately
	// flip to false for a single tick for an unrelated reason.
	standingSneak atomic.Bool
	stopChan      chan struct{}
	ctx           context.Context
	cancel        context.CancelFunc

	// Path navigation state
	currentPath *pathfinding.Path
	currentStep int
	pathMu      sync.RWMutex
	// pathDone signals when the current path stops being driven: nil means
	// it genuinely reached its goal, non-nil carries why it didn't (stale -
	// superseded by a new SetPath, or whatever clearPathLocked's caller
	// passed - death, cancellation, a stuck-recovery giveup). A waiter must
	// not treat every signal as success - see WaitForPathCompletion.
	pathDone chan error
	// navigationMu serializes tick-side path work with command transitions.
	// pathMu protects published session snapshots; acquire navigationMu first.
	navigationMu   sync.Mutex
	pathEpoch      uint64
	nextSessionID  uint64
	segmentSession *segmentSession

	// Timing
	tickRate time.Duration // Time per tick (default: 50ms for 20 TPS)
	// tickRateNanos is the actual live source of truth for
	// continuousTickLoop once it's running — seeded from tickRate at
	// loop start, then updated by SetTickRate (see that method's own
	// doc comment for why this needs to be atomic rather than plain
	// tickRate: the loop's own goroutine and whichever goroutine calls
	// SetTickRate — a packet handler — are different goroutines).
	// tickRate itself is left untouched by SetTickRate so it keeps
	// meaning "the rate this executor was constructed with," matching
	// existing callers/tests that read it directly.
	tickRateNanos atomic.Int64

	// Server correction tracking
	predictionErrors []float64 // Recent prediction errors for logging
	maxErrorHistory  int       // Max errors to track (default: 100)

	// Optional clutch handling
	clutchCallback func(physics.ClutchPlan)
	lastClutchTime time.Time
	clutchCooldown time.Duration

	// Optional telemetry recording for testing
	telemetryRecorder models.MovementTelemetryRecorder

	// airborneStreak/airborneStreakStartY support the temporary
	// flying-kick diagnostic trace - see airborneTraceThreshold's own
	// doc comment. Touched only from tick()'s own goroutine, same as
	// every other tick-loop-local field in this struct.
	airborneStreak       int
	airborneStreakStartY float64

	// mineStallTraceTick supports the temporary MineThrough-stall
	// diagnostic trace - see mineStallTraceMaxTicks's own doc comment.
	// 0 = not currently tracing; otherwise counts ticks since the
	// current step's mine targets were confirmed cleared. Touched only
	// from tick()'s own goroutine, same as every other tick-loop-local
	// field in this struct.
	mineStallTraceTick int

	// groundedSince is the start of the bot's current unbroken onGround
	// streak - the zero Time while airborne, set to time.Now() the
	// instant onGround transitions false->true, and left unchanged on
	// every subsequent grounded tick so time.Since(groundedSince) always
	// reads "how long have I been continuously grounded." See
	// jumpSettleGap's own doc comment for what this backs.
	groundedSince time.Time

	// Stuck detection and recovery
	stepStartTime     time.Time       // When current step started
	stepStartPos      models.V3       // Position when current step started
	pathStartPos      models.V3       // Position when the current path began executing - see generateSidewaysRecoveryInputs' own doc comment for why sideways recovery is biased away from retreating toward this
	lastProgressPos   models.V3       // Last position where meaningful progress was made
	lastProgressTime  time.Time       // Time of last progress
	stuckThreshold    time.Duration   // How long without progress before considered stuck
	stuckRecovery     StuckRecoveryFn // Callback for recovery when stuck
	stuckRecoveryLock sync.Mutex      // Prevent concurrent recovery attempts
	isRecovering      bool            // Whether we're currently in recovery

	// Mounted/riding state
	mountedEntityMu      sync.RWMutex
	mountedEntityID      int32 // -1 = not mounted
	entityPositionGetter models.MountedEntityPositionGetter
	versionHandler       models.VersionHandler
	recoveryAttempt      int           // Which recovery stage we're on (0=none, 1=sideways, 2=repath)
	sidewaysDirection    int           // Which sideways direction to try (-1=left, 1=right)
	sidewaysStartTime    time.Time     // When sideways recovery started
	sidewaysTimeout      time.Duration // How long to try sideways before giving up

	// repeatedRepathTarget/repeatedRepathCount track whether consecutive
	// repath-recovery calls are retrying the same step - see
	// repathRecoveryStart's own doc comment for why this matters. Reset
	// whenever recoveryAttempt itself resets on genuine progress (same
	// line that resets recoveryAttempt there), so an unrelated later
	// stuck episode at this same step - long after this one resolved -
	// starts fresh rather than inheriting a stale count.
	repeatedRepathTarget models.V3
	repeatedRepathCount  int

	// ledgeRecoveryMu/ledgeRecoveryUntil/ledgeRecoveryAwayX/Z back
	// TriggerLedgeRecovery's own short priority-retreat window (docs/
	// plans/28-trial-chamber-readiness.md, local to mc-rsi-trainer and
	// untracked, gap 2) - a separate mutex from navigationMu/pathMu
	// above since this is a cross-cutting override checked every tick
	// regardless of mode, not navigation-specific state. ledgeRecoveryUntil
	// zero means "not active" - see activeLedgeRecoveryInputs' own doc
	// comment for how tick() consults this ahead of its own mode switch.
	ledgeRecoveryMu    sync.Mutex
	ledgeRecoveryUntil time.Time
	ledgeRecoveryAwayX float64
	ledgeRecoveryAwayZ float64

	// Manual input state (thread-safe)
	manualInputsMu sync.RWMutex  // Protects manual inputs
	manualInputs   models.Inputs // Current manual inputs for PhysicsModeManual

	// dismountRequested is set when the agent sends a dismount (PRESS_SHIFT_KEY)
	// and cleared when the server acknowledges via SetPassengers (SetDismounted).
	// While true, every SendVehicleInput forces sneak=true to prevent the
	// server's tickRiding() from seeing isSneaking()=false due to a race
	// with updateInput() clearing the sneaking flag.
	dismountRequested bool

	// Riding velocity state (reset on mount/dismount).
	// Maintained across ticks so the server sees smooth acceleration rather
	// than an immediate jump to full speed every tick.
	ridingVelX float64
	ridingVelZ float64
	ridingVelY float64 // Y velocity for gravity accumulation (minecart off-rail, camel dash)

	// ridingGroundY records the entity's Y position the last time it was on the
	// ground. Used to detect landing after a camel dash lunge: when the entity
	// falls back to or below this Y, it has landed.
	ridingGroundY float64

	// minecartCoyoteTicks counts consecutive ticks a ridden minecart has gone
	// without a detected rail while still near the last rail height. It lets a
	// brief detection gap at a rail-segment transition (or a not-yet-loaded rail
	// block) coast on the last rail height for a few ticks instead of immediately
	// free-falling; once the grace window is exceeded the cart falls normally.
	minecartCoyoteTicks int
	// minecartLastRailGroundY is the Y a ridden minecart last rested on a rail,
	// used as the coast height during the coyote grace window above.
	minecartLastRailGroundY float64

	// lastRidingJumpState tracks the jump input from the previous tick to detect
	// jump transitions. Used for camel dash charging.
	lastRidingJumpState bool

	// sentVehicleMoves is a ring buffer of the most recent VehicleMove positions
	// we sent while controlling a vehicle. Some server versions (observed on
	// 1.21.9/1.21.10) re-broadcast the controlling passenger's own moves back as
	// RelEntityMove packets a few ticks late; applying those stale echoes as
	// corrections snaps the vehicle backwards mid-motion (worst during a camel
	// dash at ~2 blocks/tick). SyncMountedPosition drops any sync that matches a
	// position in this buffer. Guarded by sentVehicleMovesMu.
	sentVehicleMovesMu   sync.Mutex
	sentVehicleMoves     [sentVehicleMovesSize]models.V3
	sentVehicleMovesTime [sentVehicleMovesSize]time.Time
	sentVehicleMovesLen  int
	sentVehicleMovesIdx  int

	// firstVehicleMoveAt/firstVehicleMovePos record the very first VehicleMove
	// position sent after mounting, kept outside the ring buffer above (which
	// only covers ~1s of history) purely for diagnostics: if a later
	// server-side entity sync fails to match anything in the ring buffer but
	// matches this mount-time snapshot, isVehicleMoveEcho logs exactly how
	// stale that echo is, distinguishing a genuinely (if unusually) late
	// server echo from an unrelated correction. See
	// docs/PIG_MOUNT_SYNC_SNAPBACK_INVESTIGATION.md.
	firstVehicleMoveAt  time.Time
	firstVehicleMovePos models.V3

	// Horse (and other JumpingMount) charge-on-hold / release-to-fire jump state.
	// Mirrors the vanilla client (ClientPlayerEntity.tickMovement) where holding the
	// jump key accumulates charge via the MountJumpStrength ramp and releasing fires
	// the jump. The handler arms pendingJumpStrength on release; tickControlled
	// (here, the on-ground check in handleRidingModeHorse) applies the velocity on
	// the next on-ground tick, matching AbstractHorseEntity.tickControlled.
	horseCharging            bool    // true while the jump key is held and accumulating charge
	horseJumpChargeTicks     int     // ticks the jump key has been held (for the ramp)
	horsePendingJumpStrength float64 // strength armed by a release; applied on next on-ground tick

	// camelState holds the camel-specific pose, dash, and charge state.
	// Non-nil only when mounted on a camel or camel_husk; nil for other vehicles.
	camelState *models.CamelState

	// nautilusState holds the nautilus-specific eased vehicle yaw and dash state.
	// Non-nil only when mounted on a nautilus or zombie_nautilus; nil otherwise.
	nautilusState *models.NautilusState

	// happyGhastState holds the happy-ghast-specific eased vehicle yaw.
	// Non-nil only when mounted on a happy ghast; nil otherwise.
	happyGhastState *models.HappyGhastState

	// onDashReady is an optional callback invoked when the camel's dash cooldown
	// reaches zero and a new dash can be initiated. Clients use this to know
	// when they can trigger a lunge/jump again.
	onDashReady func()

	// Strider/pig SaddledComponent boost state. Mirrors Java SaddledComponent:
	// boost is triggered by "using" (right-click) the warped_fungus_on_a_stick /
	// carrot_on_a_stick, providing a temporary sinusoidal speed multiplier.
	saddleBoosted    bool // Whether a boost is currently active
	saddleBoostTime  int  // Current tick within the boost
	saddleBoostTotal int  // Total boost duration in ticks

	// Boat-only: angular velocity (degrees/tick) preserved between ticks so
	// turning has momentum, mirroring vanilla AbstractBoatEntity.yawVelocity
	// (extractedSrc 1.21.10/net/minecraft/entity/vehicle/AbstractBoatEntity.java).
	boatYawVelocity float64

	// lastVelMultiplier records the per-tick drag constant used on the most
	// recent riding tick (boat or horse). Exposed via GetRidingDragMultiplier
	// so tests can read the actual value instead of guessing.
	lastVelMultiplier float64

	// onPositionUpdate is an optional callback invoked after every position
	// update sent to the server. Used by the replay mirror to record position
	// snapshots for auto-camera timeline generation.
	onPositionUpdate func(x, y, z float64, yaw, pitch float64)

	// Mount/dismount callbacks for vehicle pathfinding
	onMountRequired    func(ctx context.Context, entityID int32) error
	onDismountRequired func(ctx context.Context) error
	waitingForMount    bool
	waitingForDismount bool

	// onPlaceVehicleRequired handles a PlaceVehicle step (see
	// pathfinding.PlaceVehicle): place a carried boat at the step's Position
	// and mount it. Unlike onMountRequired, there's no known entity ID to
	// wait for in advance - handlePlaceVehicleStep completes once
	// mountedEntityID transitions to any mounted state (>= 0), the same
	// "isMounted" signal used elsewhere (see e.g. IsRiding).
	onPlaceVehicleRequired func(ctx context.Context, waterPos models.V3) error
	waitingForPlacement    bool

	// onMineRequired handles a MineThrough/MineDown step (see
	// pathfinding.MineThrough/MineDown): break the block(s) at
	// step.MineTargets. Completion is judged from the block's own world
	// state (mineTargetsCleared), the same "ask the world, not a flag the
	// callback sets" pattern CanDescend/CanTraverse already use elsewhere -
	// not polled against a separate success flag the way isMounted is for
	// the vehicle callbacks above. waitingForMine records that the current
	// step has been waiting on a dig (for the stuck-clock reset and
	// MineStallTrace once it clears); only generateNavigationInputs' own
	// tick-loop goroutine writes it.
	//
	// mineRunning is whether a dig goroutine is actually still running, set
	// by triggerMineRequest and cleared by the goroutine itself when it
	// returns; it alone decides whether a new dig may start. Until
	// 2026-12-29 waitingForMine did both jobs, which failed two ways, found
	// live (mc-rsi-trainer mine_buried step_timeouts):
	//   - A tick could see the step's targets clear (mineStepTargets is
	//     recomputed from the current position each tick) while the
	//     goroutine was still digging a leftover corner from its own list.
	//     The next step then started a second, overlapping dig. A player
	//     breaks one block at a time, so the server dropped one of them,
	//     and that MineBlockAt failed after its 10 s confirmation wait.
	//   - A failed dig left waitingForMine true for good, and a new segment
	//     (BeginSegmentNavigation) never cleared it, so every later dig step
	//     sat idle without retrying until some path started with a plain
	//     walking step. The bot froze for minutes, re-planning every goto.
	// mineRetryAt (unix nanos) holds a retry back briefly after a failed
	// dig, so an immediate failure can't spin a new goroutine every tick.
	onMineRequired func(ctx context.Context, blockPos models.V3) error
	waitingForMine bool
	mineRunning    atomic.Bool
	mineRetryAt    atomic.Int64

	logger *slog.Logger
}

// NewPhysicsMovementExecutor creates a new physics-based movement executor.
func NewPhysicsMovementExecutor(
	ctx context.Context,
	client bot.Client,
	packetMgr protocol_models.PacketMgr,
	getBotPos func() (models.V3, float64, float64, bool),
	setBotPos func(models.V3, float64, float64),
	getBotEntityID func() int32,
	world physics.World,
	shapeProvider physics.BlockShapeProvider,
	logger *slog.Logger,
) *PhysicsMovementExecutor {
	logger = utils.SafeLogger(logger)

	// Create movement packet sender
	movementPacketSender := &movementPacketSender{
		client:         client,
		packetMgr:      packetMgr,
		getBotPosition: getBotPos,
		setBotPosition: setBotPos,
		getBotEntityID: getBotEntityID,
		isSprinting:    false,
		isSneaking:     false,
		onPacketSent:   nil,
		logger:         logger,
	}

	// Create physics state
	physicsState := physics.NewState(shapeProvider, logger)

	// Initialize physics state from current bot position
	botPos, yaw, pitch, initialized := getBotPos()
	if initialized {
		physicsState.SetPosition(
			botPos,
			yaw,
			pitch,
			true, // Assume on ground initially
		)
	}

	childCtx, cancel := context.WithCancel(ctx)

	return &PhysicsMovementExecutor{
		movementPacketSender: movementPacketSender,
		physicsState:         physicsState,
		inputGen:             pathfinding.NewInputGenerator(),
		world:                world,
		shapeProvider:        shapeProvider,
		mode:                 PhysicsModeIdle,
		running:              false,
		stopChan:             make(chan struct{}),
		ctx:                  childCtx,
		cancel:               cancel,
		currentPath:          nil,
		currentStep:          0,
		pathDone:             nil,
		tickRate:             50 * time.Millisecond, // 20 TPS
		predictionErrors:     make([]float64, 0, 100),
		maxErrorHistory:      100,
		clutchCooldown:       500 * time.Millisecond,
		stuckThreshold:       3 * time.Second, // Default: stuck if no progress for 3 seconds
		sidewaysTimeout:      2 * time.Second, // Try sideways recovery for 2 seconds before re-pathing
		sidewaysDirection:    1,               // Start with right
		mountedEntityID:      -1,              // Not mounted initially
		logger:               logger,
	}
}

func (pe *PhysicsMovementExecutor) SetVelocity(x, y, z float64) error {
	// Directly set the velocity in the physics state
	pe.physicsState.SetVelocity(models.V3{X: x, Y: y, Z: z})
	return nil
}

// GetVelocity returns the physics state's current velocity.
func (pe *PhysicsMovementExecutor) GetVelocity() (x, y, z float64) {
	vel := pe.physicsState.Velocity()
	return vel.X, vel.Y, vel.Z
}

// IsGliding returns the physics state's current gliding status.
func (pe *PhysicsMovementExecutor) IsGliding() bool {
	return pe.physicsState.IsGliding()
}

// SetMounted transitions the executor to mounted/riding mode.
// The executor will then send vehicle movement packets instead of player position packets.
func (pe *PhysicsMovementExecutor) SetMounted(vehicleEntityID int32) error {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.mountedEntityID = vehicleEntityID
	pe.ridingVelX = 0
	pe.ridingVelZ = 0
	pe.ridingVelY = 0
	pe.boatYawVelocity = 0
	pe.minecartCoyoteTicks = 0
	pe.minecartLastRailGroundY = 0

	// Seed the physics state with the entity's current tracked position (and yaw
	// for boats) so that the very first handleRidingMode tick sends a VehicleMove
	// that matches the vehicle's actual location. Without this, the first tick
	// would use the agent's pre-mount walking position, which the server would
	// reject by sending an empty SetPassengers (dismounting the agent).
	// For boats specifically, vanilla also syncs the player's yaw to the boat's
	// yaw on first mount so the initial VehicleMove carries the correct heading.
	if pe.entityPositionGetter != nil {
		if entX, entY, entZ, found := pe.entityPositionGetter.GetMountedEntityPosition(vehicleEntityID); found {
			_, yaw, pitch, _ := pe.physicsState.GetPosition()
			// Align yaw to the vehicle's facing direction on initial mount.
			// This is especially important for boats: the server validates that
			// the first VehicleMove heading matches the boat's orientation.
			if entYaw, yawFound := pe.entityPositionGetter.GetMountedEntityYaw(vehicleEntityID); yawFound {
				yaw = entYaw
			}
			pe.physicsState.SetPosition(models.V3{X: entX, Y: entY, Z: entZ}, yaw, pitch, false)
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Physics state seeded from entity %d at (%.2f, %.2f, %.2f) yaw=%.2f", vehicleEntityID, entX, entY, entZ, yaw))

			// For minecarts, initialize velocity from the server's entity velocity.
			if et, typeFound := pe.entityPositionGetter.GetMountedEntityType(vehicleEntityID); typeFound {
				if pe.entityPositionGetter.IsMountedEntityMinecart(et) {
					// Get server velocity (encoded in protocol units, 1 unit = 1/8000 blocks/tick)
					velX, _, velZ, velFound := pe.entityPositionGetter.GetEntityVelocity(vehicleEntityID)
					if velFound {
						pe.ridingVelX = velX / 8000.0
						pe.ridingVelZ = velZ / 8000.0
						utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Minecart velocity initialized from server: (%.4f, %.4f) blocks/tick", pe.ridingVelX, pe.ridingVelZ))
					}
				}
			}
		}
	}

	pe.lastRidingJumpState = false // Reset jump state on mount
	pe.clearSentVehicleMoves()     // Fresh echo-detection history for the new vehicle
	pe.saddleBoosted = false       // Reset boost state on mount
	pe.saddleBoostTime = 0
	pe.saddleBoostTotal = 0

	// Reset horse charge state on mount.
	pe.horseCharging = false
	pe.horseJumpChargeTicks = 0
	pe.horsePendingJumpStrength = 0

	// Initialize camel state if mounted on a camel/camel_husk
	pe.camelState = nil
	if pe.entityPositionGetter != nil {
		if entityTypeID, found := pe.entityPositionGetter.GetMountedEntityType(vehicleEntityID); found {
			if pe.entityPositionGetter.IsMountedEntityCamel(entityTypeID) {
				// Get actual world time from server; falls back to 0 if not yet synchronized
				worldTime := int64(0)
				if pe.world != nil {
					if age, ok := pe.world.GetWorldAge(); ok {
						worldTime = age
					}
				}
				isCamelHusk := false
				if huskChecker, ok := pe.entityPositionGetter.(interface{ IsMountedEntityCamelHusk(int32) bool }); ok {
					isCamelHusk = huskChecker.IsMountedEntityCamelHusk(entityTypeID)
				}
				pe.camelState = models.NewCamelState(worldTime, isCamelHusk)
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Camel state initialized (husk=%v, worldTime=%d) for entity %d", isCamelHusk, worldTime, vehicleEntityID))
			}
		}
	}

	// Initialize nautilus state if mounted on a nautilus/zombie_nautilus. The
	// nautilus's own yaw is seeded from the tracked entity yaw (it eases toward
	// the rider's look yaw each tick), and the zombie flag selects the default
	// movement speed (1.1 vs 1.0) used when the server omits movement_speed.
	pe.nautilusState = nil
	if pe.entityPositionGetter != nil {
		if entityTypeID, found := pe.entityPositionGetter.GetMountedEntityType(vehicleEntityID); found {
			if pe.entityPositionGetter.IsMountedEntityNautilus(entityTypeID) {
				var initialYaw float64
				if entYaw, yawFound := pe.entityPositionGetter.GetMountedEntityYaw(vehicleEntityID); yawFound {
					initialYaw = entYaw
				} else {
					_, stateYaw, _, _ := pe.physicsState.GetPosition()
					initialYaw = stateYaw
				}
				isZombie := pe.entityPositionGetter.IsMountedEntityZombieNautilus(entityTypeID)
				pe.nautilusState = models.NewNautilusState(initialYaw, isZombie)
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Nautilus state initialized (zombie=%v, yaw=%.1f) for entity %d", isZombie, initialYaw, vehicleEntityID))
			}
		}
	}

	// Initialize happy ghast state if mounted on one. Its own yaw is seeded
	// from the tracked entity yaw the same way nautilus's is; it has no
	// dash/charge state to seed.
	pe.happyGhastState = nil
	if pe.entityPositionGetter != nil {
		if entityTypeID, found := pe.entityPositionGetter.GetMountedEntityType(vehicleEntityID); found {
			if pe.entityPositionGetter.IsMountedEntityHappyGhast(entityTypeID) {
				var initialYaw float64
				if entYaw, yawFound := pe.entityPositionGetter.GetMountedEntityYaw(vehicleEntityID); yawFound {
					initialYaw = entYaw
				} else {
					_, stateYaw, _, _ := pe.physicsState.GetPosition()
					initialYaw = stateYaw
				}
				pe.happyGhastState = models.NewHappyGhastState(initialYaw)
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Happy ghast state initialized (yaw=%.1f) for entity %d", initialYaw, vehicleEntityID))
			}
		}
	}

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMounted] Agent mounted on entity %d (mode stays %s)", vehicleEntityID, pe.GetMode()))
	return nil
}

// NotifyVehiclePose applies a server-reported EntityPose change to whatever
// vehicle-specific state the executor maintains. Today this only affects the
// camel pose machinery; other vehicle kinds are silently no-op.
//
// Callers (typically the agent's metadata handler) invoke this whenever the
// mounted entity emits a Pose metadata update, and once at mount time so the
// camel's CamelState reflects the actual server-side pose instead of the
// hardcoded "standing" assumption in NewCamelState.
//
// poseName is the lowercased EntityPose enum name resolved from the loaded
// poses.json registry; ordinal is the raw wire varint and is kept for logging.
func (pe *PhysicsMovementExecutor) NotifyVehiclePose(entityID int32, poseName string, ordinal int32) {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()

	if pe.mountedEntityID != entityID {
		return
	}
	if pe.camelState == nil {
		return
	}

	worldTime := int64(0)
	if pe.world != nil {
		if age, ok := pe.world.GetWorldAge(); ok {
			worldTime = age
		}
	}

	switch poseName {
	case "sitting":
		if !pe.camelState.IsSitting() {
			pe.camelState.StartSitting(worldTime)
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[NotifyVehiclePose] Camel %d: server reports SITTING (ord=%d), applied StartSitting", entityID, ordinal))
		}
	case "standing":
		if pe.camelState.IsSitting() {
			pe.camelState.StartStanding(worldTime)
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[NotifyVehiclePose] Camel %d: server reports STANDING (ord=%d), applied StartStanding", entityID, ordinal))
		}
	default:
		// Camels only ever report sitting/standing for our purposes. Other
		// poses (e.g. dying, swimming) we leave alone — Java treats those
		// as orthogonal to the sit/stand state machine.
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[NotifyVehiclePose] Camel %d: ignoring non-sit/stand pose %q (ord=%d)", entityID, poseName, ordinal))
	}
}

// SetDismounted transitions the executor back from mounted mode to normal movement mode.
// The executor will resume sending player position packets.
func (pe *PhysicsMovementExecutor) SetDismounted() error {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.mountedEntityID = -1
	pe.ridingVelX = 0
	pe.ridingVelZ = 0
	pe.ridingVelY = 0
	pe.boatYawVelocity = 0
	pe.minecartCoyoteTicks = 0
	pe.minecartLastRailGroundY = 0
	pe.dismountRequested = false
	pe.lastRidingJumpState = false // Reset jump state on dismount
	pe.clearSentVehicleMoves()     // Clear echo-detection history on dismount
	pe.camelState = nil            // Clear camel state on dismount
	pe.nautilusState = nil         // Clear nautilus state on dismount
	pe.happyGhastState = nil       // Clear happy ghast state on dismount
	pe.saddleBoosted = false       // Clear boost state on dismount
	pe.saddleBoostTime = 0
	pe.saddleBoostTotal = 0

	// Clear horse charge state on dismount.
	pe.horseCharging = false
	pe.horseJumpChargeTicks = 0
	pe.horsePendingJumpStrength = 0
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetDismounted] Agent dismounted from vehicle (mode stays %s)", pe.GetMode()))
	return nil
}

// NotifyDismountRequested marks that a dismount has been requested but not yet
// acknowledged by the server. While set, handleRidingMode forces sneak=true in
// every SendVehicleInput to prevent the server's updateInput() from clearing
// the sneaking flag before tickRiding() can process the dismount.
func (pe *PhysicsMovementExecutor) NotifyDismountRequested() {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.dismountRequested = true
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[NotifyDismountRequested] Dismount flag set — sneak will be forced until server acknowledges"))
}

// SetPacketCallback sets an optional callback for packet interception.
func (pe *PhysicsMovementExecutor) SetPacketCallback(callback func(pkt interface{})) {
	pe.movementPacketSender.SetPacketCallback(callback)
}

// SetMovementHandler sets an optional version-specific movement handler.
// This forwards to the base executor for version-aware packet construction.
func (pe *PhysicsMovementExecutor) SetMovementHandler(handler models.MovementHandler) {
	pe.movementPacketSender.SetMovementHandler(handler)
}

// SetVersionHandler sets the version handler for sending version-specific packets (used for riding).
func (pe *PhysicsMovementExecutor) SetVersionHandler(handler models.VersionHandler) {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.versionHandler = handler
}

// SetMountedEntityPositionGetter sets the interface for retrieving mounted entity positions.
func (pe *PhysicsMovementExecutor) SetMountedEntityPositionGetter(getter models.MountedEntityPositionGetter) {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.entityPositionGetter = getter
}

// GetMountedEntityID returns the entity ID of the currently mounted vehicle, or -1 if not mounted.
func (pe *PhysicsMovementExecutor) GetMountedEntityID() int32 {
	pe.mountedEntityMu.RLock()
	defer pe.mountedEntityMu.RUnlock()
	return pe.mountedEntityID
}

// SetMountedVelocity updates the riding velocity from a server velocity packet.
// Call when ClientboundEntityVelocity is received for the mounted entity.
// velocity is in protocol units (1/8000 blocks per tick), and is converted to blocks/tick.
func (pe *PhysicsMovementExecutor) SetMountedVelocity(velX, velY, velZ float64) {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()

	// Only update if mounted
	if pe.mountedEntityID < 0 {
		return
	}

	// Convert from protocol units (1/8000) to blocks/tick
	pe.ridingVelX = velX / 8000.0
	pe.ridingVelZ = velZ / 8000.0

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SetMountedVelocity] Server velocity for entity %d: (%.4f, %.4f) blocks/tick",
		pe.mountedEntityID, pe.ridingVelX, pe.ridingVelZ))
}

// TriggerSaddleBoost activates the SaddledComponent speed boost for striders/pigs.
// Mirrors Java SaddledComponent.boost(Random): sets a random boost duration and
// enables the sinusoidal speed multiplier. Returns false if a boost is already active.
// Called when the player "uses" (right-clicks) a warped_fungus_on_a_stick or
// carrot_on_a_stick while riding.
func (pe *PhysicsMovementExecutor) TriggerSaddleBoost() bool {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()

	if pe.saddleBoosted {
		return false
	}

	pe.saddleBoosted = true
	pe.saddleBoostTime = 0
	// Java: random.nextInt(841) + 140
	// We use a fixed midpoint value for deterministic behavior on the client side.
	// The actual server-side duration may differ, but the client does not receive it.
	pe.saddleBoostTotal = physics.StriderBoostMinDuration + physics.StriderBoostRandomRange/2
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[TriggerSaddleBoost] Boost activated: duration=%d ticks", pe.saddleBoostTotal))
	return true
}

// SetDashReadyCallback sets an optional callback invoked when the camel's dash
// cooldown reaches zero and a new dash/lunge can be initiated.
// This allows clients to know when they can trigger a jump again.
func (pe *PhysicsMovementExecutor) SetDashReadyCallback(callback func()) {
	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()
	pe.onDashReady = callback
}

// SetClutchCallback sets an optional callback for clutch planning signals.
func (pe *PhysicsMovementExecutor) SetClutchCallback(callback func(plan physics.ClutchPlan)) {
	pe.clutchCallback = callback
}

// SetTelemetryRecorder sets an optional telemetry recorder for testing.
func (pe *PhysicsMovementExecutor) SetTelemetryRecorder(recorder models.MovementTelemetryRecorder) {
	pe.telemetryRecorder = recorder
}

// ledgeRecoveryDuration bounds how long TriggerLedgeRecovery's retreat
// window overrides tick()'s own mode-based input generation - long
// enough to clear a typical knockback's own ledgeDangerLookahead travel
// distance (agent.checkLedgeDangerAfterKnockback's own constant) at
// Sneak-reduced speed, short enough that a false-positive trigger (the
// drop prediction turning out wrong once the bot actually gets there)
// doesn't stall whatever task was active for long. Docs/plans/
// 28-trial-chamber-readiness.md (local to mc-rsi-trainer, untracked)
// gap 2's own "Resolved design."
const ledgeRecoveryDuration = 600 * time.Millisecond

// TriggerLedgeRecovery starts a short, priority retreat: for
// ledgeRecoveryDuration, tick() overrides whatever mode-specific inputs
// would normally be generated with a plain "walk directly away, sneaking"
// input (awayX, awayZ - a world-absolute horizontal direction vector,
// not necessarily normalized; see tickPosition/applyMovementInput's own
// "Throttle is in world-absolute coordinates" doc comment), then lets
// whichever mode was previously active resume exactly where it left off
// - no path/target state is touched while the override is in effect, so
// there is nothing to restore. Safe to call from any goroutine (e.g. a
// packet handler reacting to a just-applied explosion knockback) since
// it only ever writes ledgeRecoveryMu-guarded state, never drives
// movement synchronously itself. See agent.checkLedgeDangerAfterKnockback
// for the one real caller and the drop-prediction check that decides
// whether to call this at all.
func (pe *PhysicsMovementExecutor) TriggerLedgeRecovery(awayX, awayZ float64) {
	pe.ledgeRecoveryMu.Lock()
	defer pe.ledgeRecoveryMu.Unlock()
	pe.ledgeRecoveryUntil = time.Now().Add(ledgeRecoveryDuration)
	pe.ledgeRecoveryAwayX = awayX
	pe.ledgeRecoveryAwayZ = awayZ
}

// activeLedgeRecoveryInputs reports the retreat inputs TriggerLedgeRecovery
// last set, and whether its window is still open - tick() consults this
// ahead of its own mode switch (PhysicsModeIdle/Navigating/Manual) each
// tick, so a ledge-danger retreat always takes priority over whatever the
// active task would otherwise have the bot do, without needing a new
// PhysicsMode of its own or touching any mode's own path/target state.
// Sneak:true mirrors FollowManager's own "close in, slow down" choice at
// SneakDistance - a controlled retreat, not a sprint that could carry the
// bot past the very edge it's retreating from. Yaw is left unset
// (math.NaN(), "don't change") since this is a world-absolute-direction
// retreat, not a look-direction-relative one - see TriggerLedgeRecovery's
// own doc comment on the throttle convention.
func (pe *PhysicsMovementExecutor) activeLedgeRecoveryInputs() (physics.Inputs, bool) {
	pe.ledgeRecoveryMu.Lock()
	defer pe.ledgeRecoveryMu.Unlock()
	if pe.ledgeRecoveryUntil.IsZero() || time.Now().After(pe.ledgeRecoveryUntil) {
		return physics.Inputs{}, false
	}
	_, _, pitch, _ := pe.physicsState.GetPosition()
	return physics.Inputs{
		ThrottleX: pe.ledgeRecoveryAwayX,
		ThrottleZ: pe.ledgeRecoveryAwayZ,
		Yaw:       math.NaN(),
		Pitch:     pitch,
		Sneak:     true,
	}, true
}

// SetStuckRecoveryCallback sets a callback for stuck recovery.
// When the executor detects the agent is stuck (no progress for stuckThreshold),
// it will call this callback with the current position and goal position.
// The callback should attempt to re-pathfind and return the new path, or nil if recovery failed.
func (pe *PhysicsMovementExecutor) SetStuckRecoveryCallback(callback StuckRecoveryFn) {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	pe.stuckRecovery = callback
}

// SetStuckThreshold sets how long without progress before the agent is considered stuck.
func (pe *PhysicsMovementExecutor) SetStuckThreshold(threshold time.Duration) {
	pe.stuckThreshold = threshold
}

// SetMountCallbacks sets the callbacks for mount/dismount actions during vehicle pathfinding.
func (pe *PhysicsMovementExecutor) SetMountCallbacks(
	onMount func(ctx context.Context, entityID int32) error,
	onDismount func(ctx context.Context) error,
) {
	pe.onMountRequired = onMount
	pe.onDismountRequired = onDismount
}

// SetMineCallback sets the callback for a MineThrough/MineDown step (see
// pathfinding.MineThrough/MineDown and onMineRequired's own doc comment):
// break the real block at the given position.
func (pe *PhysicsMovementExecutor) SetMineCallback(onMine func(ctx context.Context, blockPos models.V3) error) {
	pe.onMineRequired = onMine
}

// SetPlaceVehicleCallback sets the callback for a PlaceVehicle step (place a
// carried boat and mount it) during vehicle pathfinding. Optional — a nil
// callback simply means PlaceVehicle steps can't be executed, which matches
// pathfinding.VehicleAwarePathFinder never generating one without
// SetBoatInventoryChecker also being set.
func (pe *PhysicsMovementExecutor) SetPlaceVehicleCallback(
	onPlaceVehicle func(ctx context.Context, waterPos models.V3) error,
) {
	pe.onPlaceVehicleRequired = onPlaceVehicle
}

// SendPosition sends a position update to the server.
// Also syncs the physics state to prevent the tick loop from sending stale positions.
func (pe *PhysicsMovementExecutor) SendPosition(x, y, z float64, onGround bool) error {
	// Sync physics state FIRST so tick loop doesn't send stale position
	_, currentYaw, currentPitch, _ := pe.physicsState.GetPosition()
	pe.physicsState.SetPosition(
		models.V3{X: x, Y: y, Z: z},
		currentYaw,
		currentPitch,
		onGround,
	)
	return pe.movementPacketSender.SendPosition(x, y, z, onGround)
}

// SendPositionAndRotation sends a combined position and rotation update.
// Also syncs the physics state to prevent the tick loop from sending stale positions.
func (pe *PhysicsMovementExecutor) SendPositionAndRotation(x, y, z float64, yaw, pitch float64, onGround bool) error {
	// Sync physics state FIRST so tick loop doesn't send stale position.
	// mountedEntityMu serializes this write with a riding tick's
	// read-compute-write cycle: a handler holds the lock from reading the
	// rotation through applyRidingTickState's write-back, so without it a
	// mid-tick external rotation change (e.g. TurnTowards) would be clobbered
	// by the tick's stale write-back. Released before any network I/O.
	pe.mountedEntityMu.Lock()
	mounted := pe.mountedEntityID >= 0
	pe.physicsState.SetPosition(
		models.V3{X: x, Y: y, Z: z},
		yaw,
		pitch,
		onGround,
	)
	pe.mountedEntityMu.Unlock()

	pe.syncManualRotation(yaw, pitch)

	if mounted {
		// A passenger must not send player position packets (the server ignores
		// or rejects them). Send rotation only, like a vanilla riding client;
		// the riding tick carries the new heading in its per-tick Look and
		// VehicleMove packets.
		return pe.movementPacketSender.SendRotation(yaw, pitch, onGround)
	}
	return pe.movementPacketSender.SendPositionAndRotation(x, y, z, yaw, pitch, onGround)
}

// SendRotation sends a rotation update.
// Also syncs the physics state to prevent the tick loop from sending stale rotation.
func (pe *PhysicsMovementExecutor) SendRotation(yaw, pitch float64, onGround bool) error {
	// Sync physics state FIRST so tick loop doesn't send stale rotation.
	// mountedEntityMu guards against a riding tick writing back a stale
	// rotation (see SendPositionAndRotation); released before network I/O.
	pe.mountedEntityMu.Lock()
	pos, _, _, _ := pe.physicsState.GetPosition()
	pe.physicsState.SetPosition(
		pos,
		yaw,
		pitch,
		onGround,
	)
	pe.mountedEntityMu.Unlock()

	pe.syncManualRotation(yaw, pitch)

	return pe.movementPacketSender.SendRotation(yaw, pitch, onGround)
}

// syncManualRotation mirrors an externally set rotation into the manual-mode
// look inputs. ResetManualInputs captures a concrete yaw/pitch on entering
// manual mode, so without this a later external rotation change would be
// rate-limited back toward the stale value by applyLookInputs on every
// manual walking tick.
func (pe *PhysicsMovementExecutor) syncManualRotation(yaw, pitch float64) {
	pe.manualInputsMu.Lock()
	pe.manualInputs.Yaw = yaw
	pe.manualInputs.Pitch = pitch
	pe.manualInputsMu.Unlock()
}

// MoveTowards is not used by physics executor (use ExecutePath instead).
func (pe *PhysicsMovementExecutor) MoveTowards(targetX, targetY, targetZ float64, distance float64, onGround bool) (newX, newY, newZ float64, err error) {
	return 0, 0, 0, fmt.Errorf("MoveTowards not supported by physics executor, use ExecutePath instead")
}

// LookAt rotates the bot to look at target coordinates.
// Computes yaw/pitch itself and sends them via pe.SendRotation (rather than
// delegating to movementPacketSender.LookAt) so the result is written into
// pe.physicsState/manualInputs before the packet goes out. Otherwise the
// tick loop's next iteration re-sends whatever rotation was cached before
// this call and silently overwrites the look-at within one tick (~50ms).
func (pe *PhysicsMovementExecutor) LookAt(targetX, targetY, targetZ float64, onGround bool) error {
	botPos, _, _, _ := pe.physicsState.GetPosition()

	var eyeHeight float64
	if pe.IsSneaking() {
		eyeHeight = models.PlayerEyeHeightSneaking
	} else {
		eyeHeight = models.PlayerEyeHeight
	}
	yaw, pitch := calculateLookAngles(botPos.X, botPos.Y+eyeHeight, botPos.Z, targetX, targetY+eyeHeight, targetZ)

	return pe.SendRotation(yaw, pitch, onGround)
}

// StartSprinting sends a command to start sprinting.
func (pe *PhysicsMovementExecutor) StartSprinting() error {
	return pe.movementPacketSender.StartSprinting()
}

// StopSprinting sends a command to stop sprinting.
func (pe *PhysicsMovementExecutor) StopSprinting() error {
	return pe.movementPacketSender.StopSprinting()
}

// IsSprinting returns true if the bot is currently sprinting.
func (pe *PhysicsMovementExecutor) IsSprinting() bool {
	return pe.movementPacketSender.IsSprinting()
}

// StartGliding sends the start_elytra_flying player-command packet. See
// movementPacketSender.StartGliding.
func (pe *PhysicsMovementExecutor) StartGliding() error {
	return pe.movementPacketSender.StartGliding()
}

// StartSneaking sends a command to start sneaking.
func (pe *PhysicsMovementExecutor) StartSneaking() error {
	return pe.movementPacketSender.StartSneaking()
}

// StopSneaking sends a command to stop sneaking.
func (pe *PhysicsMovementExecutor) StopSneaking() error {
	return pe.movementPacketSender.StopSneaking()
}

// IsSneaking returns true if the bot is currently sneaking.
func (pe *PhysicsMovementExecutor) IsSneaking() bool {
	return pe.movementPacketSender.IsSneaking()
}

// SetStandingSneak records a durable standing-sneak intent - see the
// standingSneak field's own doc comment for why this is a separate flag
// from StartSneaking/StopSneaking's own moment-to-moment effect.
// generateNavigationInputsLocked/generateSidewaysRecoveryInputs/
// generateIdleInputs all consult standingSneakRequested() (not
// IsSneaking()) when deciding whether to re-assert Sneak=true, so the
// request self-heals every tick instead of being a one-shot action that
// any single tick's unrelated Sneak=false can silently and permanently
// cancel.
func (pe *PhysicsMovementExecutor) SetStandingSneak(enabled bool) {
	pe.standingSneak.Store(enabled)
}

// standingSneakRequested reports the current standing-sneak intent set by
// SetStandingSneak.
func (pe *PhysicsMovementExecutor) standingSneakRequested() bool {
	return pe.standingSneak.Load()
}

// StandingSneakRequested is standingSneakRequested for callers that must
// lift the stance briefly and restore it (agent.openContainerAimed).
func (pe *PhysicsMovementExecutor) StandingSneakRequested() bool {
	return pe.standingSneakRequested()
}

// HandleServerCorrection updates physics state from server position correction.
// This should be called when receiving ClientboundPosition packets from the server.
func (pe *PhysicsMovementExecutor) HandleServerCorrection(x, y, z float64, yaw, pitch float64, onGround bool) {
	// Calculate prediction error before syncing
	currentPos, currentYaw, currentPitch, _ := pe.physicsState.GetPosition()
	deltaX := x - currentPos.X
	deltaY := y - currentPos.Y
	deltaZ := z - currentPos.Z
	deltaYaw := yaw - currentYaw
	deltaPitch := pitch - currentPitch
	predictionError := deltaX*deltaX + deltaY*deltaY + deltaZ*deltaZ

	// Track prediction error
	pe.trackPredictionError(predictionError)

	// Sync physics state with server
	pe.physicsState.SetPosition(
		models.V3{X: x, Y: y, Z: z},
		yaw,
		pitch,
		onGround,
	)

	// Log significant corrections
	if predictionError > 0.01 || math.Abs(deltaYaw) > 1.0 || math.Abs(deltaPitch) > 1.0 {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Server correction: pos Δ(%.3f, %.3f, %.3f) yaw Δ%.2f pitch Δ%.2f error²=%.6f",
			deltaX, deltaY, deltaZ, deltaYaw, deltaPitch, predictionError))
	}
}

// SyncWithServer is an alias for HandleServerCorrection for backward compatibility.
func (pe *PhysicsMovementExecutor) SyncWithServer(x, y, z float64, yaw, pitch float64, onGround bool) {
	pe.HandleServerCorrection(x, y, z, yaw, pitch, onGround)
}

// ridingCorrectionVelocityResetThresholdSq is the squared horizontal distance
// (blocks²) between the server's authoritative vehicle position and our
// predicted position beyond which SyncRidingPosition discards accumulated
// riding velocity. Routine corrections are a small fraction of a block; only a
// large divergence indicates our prediction is genuinely wrong. Zeroing
// velocity on every routine correction prevents slow mounts (e.g. a camel) from
// ever ramping up to terminal speed, leaving them effectively stuck a fraction
// of a block short of where they were headed. 0.25 = 0.5² comfortably preserves
// per-tick corrections while still resetting on a genuine desync.
const ridingCorrectionVelocityResetThresholdSq = 0.25

// ridingCorrectionVerticalResetThreshold is the vertical distance (blocks)
// between the server's authoritative vehicle height and our predicted height
// beyond which a riding correction discards accumulated vertical velocity.
// A large vertical gap means our height prediction is wrong (e.g. we free-fell
// off a ledge while the server rests the vehicle on a block); keeping the stale
// downward velocity would make the next tick dive again and thrash against the
// correction. Routine per-tick syncs are well under this threshold.
const ridingCorrectionVerticalResetThreshold = 0.5

// sentVehicleMovesSize is how many recent VehicleMove positions are kept for
// echo detection — one second of history at 20 TPS, comfortably more than the
// few-tick latency of observed server echoes.
const sentVehicleMovesSize = 20

// vehicleMoveEchoEpsilon is the per-axis tolerance when matching an incoming
// mounted-entity sync against recently sent VehicleMove positions.
// RelEntityMove deltas are quantized to 1/4096 blocks and the entity tracker
// accumulates them, so an echo can drift slightly from the exact doubles we
// sent. A genuine server correction this close to a position we just sent
// would be inconsequential to apply anyway.
const vehicleMoveEchoEpsilon = 0.05

// recordSentVehicleMove remembers a VehicleMove position we sent so later
// server echoes of it can be recognized and ignored.
func (pe *PhysicsMovementExecutor) recordSentVehicleMove(pos models.V3) {
	pe.sentVehicleMovesMu.Lock()
	defer pe.sentVehicleMovesMu.Unlock()
	now := time.Now()
	if pe.firstVehicleMoveAt.IsZero() {
		pe.firstVehicleMoveAt = now
		pe.firstVehicleMovePos = pos
	}
	pe.sentVehicleMoves[pe.sentVehicleMovesIdx] = pos
	pe.sentVehicleMovesTime[pe.sentVehicleMovesIdx] = now
	pe.sentVehicleMovesIdx = (pe.sentVehicleMovesIdx + 1) % sentVehicleMovesSize
	if pe.sentVehicleMovesLen < sentVehicleMovesSize {
		pe.sentVehicleMovesLen++
	}
}

// isVehicleMoveEcho reports whether an incoming mounted-entity position matches
// a VehicleMove we recently sent (i.e. the server relaying our own movement
// back to us rather than issuing a correction).
func (pe *PhysicsMovementExecutor) isVehicleMoveEcho(x, y, z float64) bool {
	pe.sentVehicleMovesMu.Lock()
	defer pe.sentVehicleMovesMu.Unlock()
	for i := 0; i < pe.sentVehicleMovesLen; i++ {
		sent := pe.sentVehicleMoves[i]
		if math.Abs(x-sent.X) <= vehicleMoveEchoEpsilon &&
			math.Abs(y-sent.Y) <= vehicleMoveEchoEpsilon &&
			math.Abs(z-sent.Z) <= vehicleMoveEchoEpsilon {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[isVehicleMoveEcho] Matched ring-buffer entry age=%s pos=(%.2f,%.2f,%.2f)",
				time.Since(pe.sentVehicleMovesTime[i]), sent.X, sent.Y, sent.Z))
			return true
		}
	}
	// Diagnostic: no match in the ~1s ring buffer. Check whether this is a
	// late echo of the very first VehicleMove we sent after mounting (the
	// mount-time snapshot never expires from this check, unlike the ring
	// buffer) so we can measure exactly how stale a non-matching packet is.
	// See docs/PIG_MOUNT_SYNC_SNAPBACK_INVESTIGATION.md next step #1.
	if !pe.firstVehicleMoveAt.IsZero() &&
		math.Abs(x-pe.firstVehicleMovePos.X) <= vehicleMoveEchoEpsilon &&
		math.Abs(y-pe.firstVehicleMovePos.Y) <= vehicleMoveEchoEpsilon &&
		math.Abs(z-pe.firstVehicleMovePos.Z) <= vehicleMoveEchoEpsilon {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[isVehicleMoveEcho] NOT recognized as echo, but matches mount-time snapshot from %s ago (pos=(%.2f,%.2f,%.2f)); ring buffer holds %d entries spanning %s",
			time.Since(pe.firstVehicleMoveAt), pe.firstVehicleMovePos.X, pe.firstVehicleMovePos.Y, pe.firstVehicleMovePos.Z,
			pe.sentVehicleMovesLen, pe.sentVehicleMovesHistorySpanLocked()))
	} else if pe.sentVehicleMovesLen > 0 {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[isVehicleMoveEcho] NOT recognized as echo: pos=(%.2f,%.2f,%.2f), ring buffer holds %d entries spanning %s (oldest=%s ago, newest=%s ago)",
			x, y, z, pe.sentVehicleMovesLen, pe.sentVehicleMovesHistorySpanLocked(),
			time.Since(pe.oldestSentVehicleMoveTimeLocked()), time.Since(pe.newestSentVehicleMoveTimeLocked())))
	}
	return false
}

// oldestSentVehicleMoveTimeLocked returns the timestamp of the oldest entry
// currently in the ring buffer. Callers must hold sentVehicleMovesMu.
func (pe *PhysicsMovementExecutor) oldestSentVehicleMoveTimeLocked() time.Time {
	if pe.sentVehicleMovesLen == 0 {
		return time.Time{}
	}
	oldestIdx := pe.sentVehicleMovesIdx
	if pe.sentVehicleMovesLen == sentVehicleMovesSize {
		// Buffer is full; the slot the next write will land on holds the oldest entry.
		return pe.sentVehicleMovesTime[oldestIdx]
	}
	// Buffer not yet full; the oldest entry is at index 0.
	return pe.sentVehicleMovesTime[0]
}

// newestSentVehicleMoveTimeLocked returns the timestamp of the most recently
// recorded entry. Callers must hold sentVehicleMovesMu.
func (pe *PhysicsMovementExecutor) newestSentVehicleMoveTimeLocked() time.Time {
	if pe.sentVehicleMovesLen == 0 {
		return time.Time{}
	}
	newestIdx := (pe.sentVehicleMovesIdx - 1 + sentVehicleMovesSize) % sentVehicleMovesSize
	return pe.sentVehicleMovesTime[newestIdx]
}

// sentVehicleMovesHistorySpanLocked reports how much wall-clock time the
// current ring-buffer contents cover. Callers must hold sentVehicleMovesMu.
func (pe *PhysicsMovementExecutor) sentVehicleMovesHistorySpanLocked() time.Duration {
	if pe.sentVehicleMovesLen == 0 {
		return 0
	}
	return pe.newestSentVehicleMoveTimeLocked().Sub(pe.oldestSentVehicleMoveTimeLocked())
}

// clearSentVehicleMoves empties the echo-detection history (on mount/dismount).
func (pe *PhysicsMovementExecutor) clearSentVehicleMoves() {
	pe.sentVehicleMovesMu.Lock()
	defer pe.sentVehicleMovesMu.Unlock()
	pe.sentVehicleMovesLen = 0
	pe.sentVehicleMovesIdx = 0
	pe.firstVehicleMoveAt = time.Time{}
	pe.firstVehicleMovePos = models.V3{}
}

// SyncRidingPosition applies a server-authoritative vehicle position correction
// while the executor is in riding mode. The corrected position is always
// synced, but accumulated horizontal riding velocity is preserved across
// routine corrections — momentum is physical and independent of the position
// fix, and if our prediction really is heading into a wall the next tick's
// collision resolution will clamp it. Velocity (and boat yaw velocity) is only
// discarded on a large divergence (see ridingCorrectionVelocityResetThresholdSq),
// which indicates the prediction is genuinely wrong (e.g. a teleport).
// Should be called when a ClientboundMoveVehicle packet is received.
func (pe *PhysicsMovementExecutor) SyncRidingPosition(x, y, z float64, yaw, pitch float64) {
	currentPos, currentYaw, currentPitch, _ := pe.physicsState.GetPosition()

	// Horizontal divergence between the server's authoritative position and our
	// prediction. Only a large gap should cost us our accumulated momentum.
	deltaX := x - currentPos.X
	deltaZ := z - currentPos.Z
	horizontalDivergenceSq := deltaX*deltaX + deltaZ*deltaZ

	pe.mountedEntityMu.Lock()
	if horizontalDivergenceSq > ridingCorrectionVelocityResetThresholdSq {
		pe.ridingVelX = 0
		pe.ridingVelZ = 0
		pe.boatYawVelocity = 0
	}
	// A large vertical divergence means our height prediction disagrees with the
	// server (e.g. we free-fell while it rests the vehicle on a block). Discard
	// the stale vertical velocity and rail coyote state so the next tick settles
	// at the corrected height instead of immediately re-applying the fall.
	if math.Abs(y-currentPos.Y) > ridingCorrectionVerticalResetThreshold {
		pe.ridingVelY = 0
		pe.minecartCoyoteTicks = 0
		pe.minecartLastRailGroundY = y
	}
	pe.mountedEntityMu.Unlock()

	// Use corrected yaw/pitch if non-zero, otherwise preserve current rotation
	newYaw := currentYaw
	newPitch := currentPitch
	if yaw != 0 || pitch != 0 {
		newYaw = yaw
		newPitch = pitch
	}

	pos := models.V3{X: x, Y: y, Z: z}
	pe.physicsState.SetPosition(
		pos,
		newYaw,
		newPitch,
		false,
	)
	pe.movementPacketSender.setBotPosition(pos, newYaw, newPitch)
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SyncRidingPosition] Vehicle position corrected by server to %s yaw=%.2f (divergence²=%.4f)", pos, newYaw, horizontalDivergenceSq))
}

// SyncMountedPosition applies a server-authoritative mounted entity position correction.
// Called when entity movement packets (RelEntityMove, MoveEntityPosRot) arrive for the mounted entity.
// Unlike SyncRidingPosition, this preserves riding velocity (it's a passive sync, not a full reset).
// The position comes from the entity tracker which aggregates server move packets.
func (pe *PhysicsMovementExecutor) SyncMountedPosition(x, y, z float64) {
	// Ignore stale echoes of our own VehicleMove packets (see sentVehicleMoves).
	if pe.isVehicleMoveEcho(x, y, z) {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SyncMountedPosition] Ignoring echo of our own vehicle move: (%.2f, %.2f, %.2f)", x, y, z))
		return
	}

	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()

	// Only sync if mounted
	if pe.mountedEntityID < 0 {
		return
	}

	pos := models.V3{X: x, Y: y, Z: z}
	currentPos, currentYaw, currentPitch, _ := pe.physicsState.GetPosition()

	// If the server's authoritative height diverges sharply from our prediction,
	// discard the stale vertical riding velocity (and rail coyote state) so the
	// next tick settles at the corrected height instead of re-applying the
	// accumulated fall and thrashing against the server. This keeps a cart that
	// has run off the end of a track from oscillating between the server's
	// resting height and the client's free-fall.
	if math.Abs(y-currentPos.Y) > ridingCorrectionVerticalResetThreshold {
		pe.ridingVelY = 0
		pe.minecartCoyoteTicks = 0
		pe.minecartLastRailGroundY = y
	}

	pe.physicsState.SetPosition(
		pos,
		currentYaw,
		currentPitch,
		false,
	)

	pe.movementPacketSender.setBotPosition(pos, currentYaw, currentPitch)
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SyncMountedPosition] Mounted entity %d position synced to %s", pe.mountedEntityID, pos))
}

// SyncMountedPositionWithRotation applies a server-authoritative mounted entity position and rotation correction.
// Called when entity movement packets with rotation (MoveEntityPosRot) arrive for the mounted entity.
func (pe *PhysicsMovementExecutor) SyncMountedPositionWithRotation(x, y, z, yaw, pitch float64) {
	// Ignore stale echoes of our own VehicleMove packets (see sentVehicleMoves).
	if pe.isVehicleMoveEcho(x, y, z) {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SyncMountedPositionWithRotation] Ignoring echo of our own vehicle move: (%.2f, %.2f, %.2f)", x, y, z))
		return
	}

	pe.mountedEntityMu.Lock()
	defer pe.mountedEntityMu.Unlock()

	// Only sync if mounted
	if pe.mountedEntityID < 0 {
		return
	}

	pos := models.V3{X: x, Y: y, Z: z}
	pe.physicsState.SetPosition(
		pos,
		yaw,
		pitch,
		false,
	)
	pe.movementPacketSender.setBotPosition(pos, yaw, pitch)
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[SyncMountedPositionWithRotation] Mounted entity %d position synced to %s yaw=%.1f° pitch=%.1f°", pe.mountedEntityID, pos, yaw, pitch))
}

// NotifyDead pauses position updates to the server.
// Call when the player dies to prevent sending invalid falling positions that corrupt playerdata.
func (pe *PhysicsMovementExecutor) NotifyDead() {
	pe.isDead.Store(true)
	pe.ClearPath()
}

// NotifyRespawned resumes position updates to the server.
// Call when the server confirms the respawn position via onClientboundPosition.
func (pe *PhysicsMovementExecutor) NotifyRespawned() {
	pe.isDead.Store(false)
}

// trackPredictionError records a prediction error for monitoring.
func (pe *PhysicsMovementExecutor) trackPredictionError(error float64) {
	if len(pe.predictionErrors) >= pe.maxErrorHistory {
		// Remove oldest error
		pe.predictionErrors = pe.predictionErrors[1:]
	}
	pe.predictionErrors = append(pe.predictionErrors, error)
}

// GetAveragePredictionError returns the average squared prediction error.
func (pe *PhysicsMovementExecutor) GetAveragePredictionError() float64 {
	if len(pe.predictionErrors) == 0 {
		return 0.0
	}
	sum := 0.0
	for _, err := range pe.predictionErrors {
		sum += err
	}
	return sum / float64(len(pe.predictionErrors))
}

// ExecutePath executes a complete path using the continuous physics system.
// The executor must be started with Start() before calling this method.
// Deprecated: Use ExecutePathWithContext instead to pass a parent context.
func (pe *PhysicsMovementExecutor) ExecutePath(path *pathfinding.Path) error {
	return pe.ExecutePathWithContext(context.Background(), path)
}

// ExecutePathWithContext executes a complete path using the continuous physics system,
// respecting the parent context's deadline. This allows callers with time constraints
// to interrupt path execution.
func (pe *PhysicsMovementExecutor) ExecutePathWithContext(ctx context.Context, path *pathfinding.Path) error {
	if err := pe.SetPath(path); err != nil {
		return err
	}
	pe.pathMu.RLock()
	epoch := pe.pathEpoch
	pe.pathMu.RUnlock()

	timeout := time.Duration(len(path.Steps)) * 30 * time.Second

	// Wait for path completion, respecting the parent context's deadline.
	// If the parent context has a tighter deadline than our calculated timeout,
	// context.WithTimeout will use the earlier deadline.
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	completed, err := pe.WaitForPathCompletion(execCtx, 0)
	if !completed {
		// This call is giving up on the path it set (our own timeout below,
		// or the caller's ctx was cancelled/deadlined - see err's branch).
		// Without this, the always-on physics tick loop keeps driving the
		// bot along this path regardless: nothing else ever stops it short
		// of a future SetPath happening to overwrite it, which can leave a
		// stale path being pursued straight through a Reset, a death, or a
		// whole Step-less pause (e.g. a PPO update) - found live 2026-12-04
		// as a bot rubberbanding between its pre-death path target and the
		// server's post-respawn position corrections. ClearPathIfEpoch
		// no-ops if a newer dispatch already took over in the meantime.
		pe.ClearPathIfEpoch(epoch)
	}
	if !completed && err == nil {
		// Found live, 2026-11-08/09 (docs/plans/21-buried-mining-success.md):
		// this used to return nil here ("treat as success for backward
		// compatibility"), silently reporting success for a path that
		// never actually completed - WaitForPathCompletion only takes this
		// branch when its own context.DeadlineExceeded fired (a real
		// cancellation returns the ctx error instead, see its own doc
		// comment), i.e. exactly timeout's own duration
		// (len(path.Steps)*30s - 30s for the single-step Descend/MineDown
		// retries a repath produces) elapsed with the bot never reaching
		// its target. A bot wedged on one unreachable step kept
		// "succeeding" this way every ~30s, forever: nothing downstream
		// of this (not rlenv's StuckTimeout, not its
		// MaxConsecutiveStepTimeouts budget - both already fixed for
		// every OTHER way a step can fail to make real progress) ever
		// saw an error to count against either safety net, because this
		// one kept resetting them back to a clean success. A timeout is
		// not a success; every caller up the stack (MoveTo,
		// pathfindAndFollow, movetoquiet's own dispatch) already
		// propagates a real error correctly - this was the one
		// remaining place in the chain still swallowing one.
		return fmt.Errorf("path execution timed out after %v (%d step(s))", timeout, len(path.Steps))
	}
	return err
}

// GetCurrentPosition returns the current physics state position.
func (pe *PhysicsMovementExecutor) GetCurrentPosition() (x, y, z float64) {
	pos, _, _, _ := pe.physicsState.GetPosition()
	return pos.X, pos.Y, pos.Z
}

// GetPhysicsState returns the internal physics state for advanced usage.
func (pe *PhysicsMovementExecutor) GetPhysicsState() models.PhysicsState {
	return pe.physicsState
}

// Start begins the continuous physics simulation loop.
// This should be called once during agent initialization.
func (pe *PhysicsMovementExecutor) Start() {
	pe.runningMu.Lock()
	if pe.running {
		pe.runningMu.Unlock()
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Already running, ignoring Start()"))
		return
	}
	pe.running = true
	pe.runningMu.Unlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Starting continuous physics loop at 20 TPS"))

	go pe.continuousTickLoop()
}

// Stop halts the continuous physics simulation loop.
// This should be called during agent shutdown.
func (pe *PhysicsMovementExecutor) Stop() {
	pe.ClearPath()
	pe.runningMu.Lock()
	if !pe.running {
		pe.runningMu.Unlock()
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Not running, ignoring Stop()"))
		return
	}
	pe.running = false
	pe.runningMu.Unlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Stopping continuous physics loop"))

	// Signal stop and cancel context
	close(pe.stopChan)
	pe.cancel()
}

// GetMode returns the current operational mode.
func (pe *PhysicsMovementExecutor) GetMode() PhysicsMode {
	pe.modeMu.RLock()
	defer pe.modeMu.RUnlock()
	return pe.mode
}

// SetMode sets the operational mode.
func (pe *PhysicsMovementExecutor) SetMode(mode PhysicsMode) {
	pe.modeMu.Lock()
	defer pe.modeMu.Unlock()

	if pe.mode != mode {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mode changed: %s → %s", pe.mode, mode))
		pe.mode = mode
	}
}

// EnterManualMode switches executor to manual input control mode.
// Manual mode allows frame-by-frame control via SetManual* methods.
// If already in manual mode, this is a no-op.
// Preserves current sprint and sneak state from the previous mode.
func (pe *PhysicsMovementExecutor) EnterManualMode() error {
	pe.modeMu.Lock()
	defer pe.modeMu.Unlock()

	if pe.mode == PhysicsModeManual {
		// Already in manual mode - no-op
		return nil
	}

	oldMode := pe.mode
	pe.mode = PhysicsModeManual
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mode changed: %s → Manual", oldMode))

	// Initialize manual inputs with current state
	// Preserve sprint/sneak state from movementPacketSender, get rotation from physics state
	_, yaw, pitch, _ := pe.physicsState.GetPosition()

	pe.manualInputsMu.Lock()
	pe.manualInputs = models.Inputs{
		ThrottleX:      0.0,
		ThrottleZ:      0.0,
		Yaw:            yaw,
		Pitch:          pitch,
		Jump:           false,
		Sprint:         pe.movementPacketSender.IsSprinting(),
		Sneak:          pe.movementPacketSender.IsSneaking(),
		ClimbDirection: 0.0,
	}
	pe.manualInputsMu.Unlock()

	return nil
}

// ExitManualMode switches executor to idle mode from manual mode.
// If not in manual mode, this is a no-op.
// Preserves current sprint and sneak state to maintain agent stability.
func (pe *PhysicsMovementExecutor) ExitManualMode() error {
	pe.modeMu.Lock()
	defer pe.modeMu.Unlock()

	if pe.mode != PhysicsModeManual {
		// Not in manual mode - no-op
		return nil
	}

	pe.mode = PhysicsModeIdle
	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mode changed: Manual → Idle"))

	// Apply final manual inputs state to movementPacketSender to preserve sprint/sneak state
	pe.manualInputsMu.RLock()
	shouldSprint := pe.manualInputs.Sprint
	shouldSneak := pe.manualInputs.Sneak
	pe.manualInputsMu.RUnlock()

	// Apply sprint state
	if shouldSprint && !pe.movementPacketSender.IsSprinting() {
		if err := pe.StartSprinting(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to start sprinting on exit: %v", err))
		}
	} else if !shouldSprint && pe.movementPacketSender.IsSprinting() {
		if err := pe.StopSprinting(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to stop sprinting on exit: %v", err))
		}
	}

	// Apply sneak state
	if shouldSneak && !pe.movementPacketSender.IsSneaking() {
		if err := pe.StartSneaking(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to start sneaking on exit: %v", err))
		}
	} else if !shouldSneak && pe.movementPacketSender.IsSneaking() {
		if err := pe.StopSneaking(); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to stop sneaking on exit: %v", err))
		}
	}

	// Clear manual inputs
	pe.manualInputsMu.Lock()
	pe.manualInputs = models.Inputs{}
	pe.manualInputsMu.Unlock()

	return nil
}

// IsManualMode returns whether currently in manual mode.
func (pe *PhysicsMovementExecutor) IsManualMode() bool {
	pe.modeMu.RLock()
	defer pe.modeMu.RUnlock()
	return pe.mode == PhysicsModeManual
}

// SetManualInputs sets all manual inputs at once.
// Works in manual mode and while mounted (for vehicle control).
func (pe *PhysicsMovementExecutor) SetManualInputs(inputs models.Inputs) error {
	pe.manualInputsMu.Lock()
	pe.manualInputs = inputs
	pe.manualInputsMu.Unlock()

	return nil
}

// GetManualInputs returns current manual inputs.
func (pe *PhysicsMovementExecutor) GetManualInputs() models.Inputs {
	pe.manualInputsMu.RLock()
	defer pe.manualInputsMu.RUnlock()
	return pe.manualInputs
}

// SetManualThrottle sets the movement direction for next tick.
// westEastThrottle: X-axis movement (-1.0 to +1.0, negative=west, positive=east)
// northSouthThrottle: Z-axis movement (-1.0 to +1.0, negative=north, positive=south)
// Works in manual mode and while mounted (for vehicle steering).
func (pe *PhysicsMovementExecutor) SetManualThrottle(westEastThrottle, northSouthThrottle float64) error {
	// Clamp values to [-1.0, 1.0]
	westEastThrottle = math.Max(-1.0, math.Min(1.0, westEastThrottle))
	northSouthThrottle = math.Max(-1.0, math.Min(1.0, northSouthThrottle))

	pe.manualInputsMu.Lock()
	pe.manualInputs.ThrottleX = westEastThrottle
	pe.manualInputs.ThrottleZ = northSouthThrottle
	pe.manualInputsMu.Unlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Manual throttle set: X=%.2f Z=%.2f", westEastThrottle, northSouthThrottle))

	return nil
}

// SetManualRotation sets yaw and pitch for looking direction.
// yaw: horizontal look direction (degrees, 0=south, 90=west, 180=north, 270=east)
// pitch: vertical look direction (degrees, -90=up, 0=forward, 90=down)
// Pass math.NaN() for yaw or pitch to keep current value.
// Only effective in manual walking mode: riding handlers derive their heading
// from the physics state, not from these inputs. To steer while mounted, use
// SendRotation/SendPositionAndRotation (e.g. via the agent's TurnTowards),
// which write the rotation into the physics state under mountedEntityMu.
func (pe *PhysicsMovementExecutor) SetManualRotation(yaw, pitch float64) error {
	pe.manualInputsMu.Lock()
	// Only update yaw if not NaN (allows "don't change" semantics)
	if !math.IsNaN(yaw) {
		pe.manualInputs.Yaw = yaw
	}
	// Only update pitch if not NaN
	if !math.IsNaN(pitch) {
		pe.manualInputs.Pitch = pitch
	}
	pe.manualInputsMu.Unlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Manual rotation set: yaw=%.2f pitch=%.2f", yaw, pitch))

	return nil
}

// SetManualJump sets whether jump button is pressed.
// Works in manual mode and while mounted.
func (pe *PhysicsMovementExecutor) SetManualJump(enabled bool) error {
	pe.manualInputsMu.Lock()
	pe.manualInputs.Jump = enabled
	pe.manualInputsMu.Unlock()

	return nil
}

// SetManualSprint sets whether sprint button is pressed.
// Works in manual mode and while mounted.
func (pe *PhysicsMovementExecutor) SetManualSprint(enabled bool) error {
	pe.manualInputsMu.Lock()
	pe.manualInputs.Sprint = enabled
	pe.manualInputsMu.Unlock()

	return nil
}

// SetManualSneak sets whether sneak button is pressed.
// Works in manual mode and while mounted.
func (pe *PhysicsMovementExecutor) SetManualSneak(enabled bool) error {
	pe.manualInputsMu.Lock()
	pe.manualInputs.Sneak = enabled
	pe.manualInputsMu.Unlock()

	return nil
}

// SetManualClimbDirection sets the ladder/vine climb direction.
// direction: +1.0=climb up, -1.0=climb down, 0.0=no climb
// Clamps to valid range [-1.0, 1.0].
// Works in manual mode (ladder/vine climbing).
func (pe *PhysicsMovementExecutor) SetManualClimbDirection(direction float64) error {
	// Clamp to valid range
	direction = math.Max(-1.0, math.Min(1.0, direction))

	pe.manualInputsMu.Lock()
	pe.manualInputs.ClimbDirection = direction
	pe.manualInputsMu.Unlock()

	return nil
}

// ResetManualInputs clears all manual inputs to zero.
// Sets yaw/pitch to current position state to preserve look direction.
// Works in manual mode and while mounted.
func (pe *PhysicsMovementExecutor) ResetManualInputs() error {
	// Get current rotation from physics state
	_, yaw, pitch, _ := pe.physicsState.GetPosition()

	pe.manualInputsMu.Lock()
	pe.manualInputs = models.Inputs{
		ThrottleX:      0.0,
		ThrottleZ:      0.0,
		Yaw:            yaw,
		Pitch:          pitch,
		Jump:           false,
		Sprint:         false,
		Sneak:          false,
		ClimbDirection: 0.0,
	}
	pe.manualInputsMu.Unlock()

	return nil
}

// continuousTickLoop is the main physics simulation loop, at pe.tickRate
// (20 TPS) by default — but see SetTickRate: a server that changes its
// own tick rate via the vanilla /tick command (added 1.20.5) can change
// how often this loop should actually fire, at any time, for as long as
// this executor runs.
func (pe *PhysicsMovementExecutor) continuousTickLoop() {
	pe.tickRateNanos.Store(int64(pe.tickRate))
	ticker := time.NewTicker(pe.tickRate)
	defer ticker.Stop()
	currentNanos := int64(pe.tickRate)

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Continuous tick loop started"))

	for {
		select {
		case <-pe.stopChan:
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Continuous tick loop stopped"))
			return

		case <-pe.ctx.Done():
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Continuous tick loop stopped (context cancelled)"))
			return

		case <-ticker.C:
			// Picked up right before the tick it applies to, not
			// immediately when SetTickRate is called from another
			// goroutine — a ticker can only be reconfigured from the
			// goroutine that owns it, matching time.Ticker's own
			// documented contract.
			if newNanos := pe.tickRateNanos.Load(); newNanos != currentNanos && newNanos > 0 {
				ticker.Reset(time.Duration(newNanos))
				currentNanos = newNanos
			}
			pe.tick()
		}
	}
}

// SetTickRate updates the rate continuousTickLoop calls tick() at, to
// match a server-reported tick rate change (see agent.onSetTickingState,
// the ClientboundSetTickingState handler wired to call this). The
// vanilla /tick command (added 1.20.5) lets an operator change the
// server's own tick rate — and therefore how many real seconds one game
// tick takes — at any time; each tick() call already applies exactly one
// game tick's worth of physics (gravity, movement) regardless of how
// often it's invoked, matching vanilla's own tick-based (not
// continuous-time) physics model, so keeping this loop's firing interval
// in sync with the server's actual pacing is what keeps this executor's
// local prediction from drifting against server-authoritative state as
// the server speeds up or slows down — not any change to the physics math
// itself.
//
// A no-op for ticksPerSecond <= 0 (a malformed or not-yet-meaningful
// report) rather than dividing by zero or spinning the loop unbounded.
func (pe *PhysicsMovementExecutor) SetTickRate(ticksPerSecond float32) {
	if ticksPerSecond <= 0 {
		return
	}
	nanos := int64(float64(time.Second) / float64(ticksPerSecond))
	if nanos <= 0 {
		return
	}
	pe.tickRateNanos.Store(nanos)
}

// tick performs one physics simulation tick.
// Riding (mounted) state is orthogonal to mode: mode generates inputs, then
// the mounted flag decides whether those inputs drive vehicle packets or
// walking physics.
func (pe *PhysicsMovementExecutor) tick() {
	// Check mounted state (orthogonal to mode)
	pe.mountedEntityMu.RLock()
	isMounted := pe.mountedEntityID >= 0
	pe.mountedEntityMu.RUnlock()

	// Get current mode
	pe.modeMu.RLock()
	mode := pe.mode
	pe.modeMu.RUnlock()

	// (A) Generate inputs based on mode — identical whether mounted or not.
	// A still-open ledge-recovery window (TriggerLedgeRecovery) takes
	// priority over every mode while walking: whatever the active task
	// was doing resumes untouched once the window closes, since nothing
	// below mutates path/target state while this override is in effect.
	// Not honored while mounted - riding inputs translate completely
	// differently (handleRidingTick below), and a mount isn't what a
	// knockback-driven ledge check is reasoning about.
	var inputs physics.Inputs
	if recoveryInputs, active := pe.activeLedgeRecoveryInputs(); active && !isMounted {
		inputs = recoveryInputs
	} else {
		switch mode {
		case PhysicsModeIdle:
			inputs = pe.generateIdleInputs()
		case PhysicsModeNavigating:
			inputs = pe.generateNavigationInputs()
		case PhysicsModeManual:
			inputs = pe.generateManualInputs()
		default:
			inputs = physics.Inputs{} // Zero inputs
		}
	}

	if isMounted {
		// (B) Riding: translate mode-generated inputs into vehicle packets.
		// Gated: fires every physics tick (20/sec) during any riding
		// movement — see utils.DebugVerboseEnabled's own doc comment.
		if utils.DebugVerboseEnabled(pe.logger) {
			utils.DebugVerbose(pe.logger, "[PhysicsExecutor][tick] tick inputs (mounted)",
				"mode", mode, "throttleX", inputs.ThrottleX, "throttleZ", inputs.ThrottleZ,
				"yaw", inputs.Yaw, "pitch", inputs.Pitch, "jump", inputs.Jump, "sneak", inputs.Sneak)
		}
		pe.handleRidingTick(inputs)
	} else {
		// (C) Walking: run physics sim + send player position. Gated: fires
		// every physics tick during any (non-riding) movement.
		if utils.DebugVerboseEnabled(pe.logger) {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor][tick] Tick inputs: mode=%s throttle=(%.2f, %.2f) yaw=%.2f pitch=%.2f jump=%t sprint=%t sneak=%t climbDir=%.2f",
				mode, inputs.ThrottleX, inputs.ThrottleZ, inputs.Yaw, inputs.Pitch, inputs.Jump, inputs.Sprint, inputs.Sneak, inputs.ClimbDirection))
		}

		pe.applyMovementState(inputs)
		pe.syncActiveEffects()
		pe.syncEquipment()
		pe.syncFireworkBoost()
		pe.syncFlying()
		pe.syncNoClip()

		wasGliding := pe.physicsState.IsGliding()

		if err := pe.physicsState.Tick(inputs, pe.world); err != nil {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Physics tick error: %v", err))
			return
		}

		// physics.State decides the glide-start transition internally
		// (mirroring vanilla's client-predicted checkGliding()); confirm it
		// to the server the instant it happens, matching
		// ClientPlayerEntity.tick()'s own send-right-after-predicting order.
		if !wasGliding && pe.physicsState.IsGliding() {
			if err := pe.StartGliding(); err != nil {
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Failed to send start-gliding packet: %v", err))
			}
		}

		pe.recordTelemetry(inputs)
		pe.checkClutch()
		pe.traceAirborneStreak(mode, inputs)
		pe.sendPositionUpdate()
	}
}

// traceAirborneStreak is airborneTraceThreshold's own logging half - see
// that constant's doc comment for why this exists and why it's safe to
// leave logging at Info. Reads physicsState fresh (not inputs/mode
// alone) since onGround/Y are what this is actually trying to pin down,
// not what was requested.
func (pe *PhysicsMovementExecutor) traceAirborneStreak(mode PhysicsMode, inputs physics.Inputs) {
	pos, _, _, onGround := pe.physicsState.GetPosition()

	if onGround {
		if pe.airborneStreak >= airborneTraceThreshold {
			utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[FlyKickTrace] grounded again after %d airborne ticks: y %.4f -> %.4f (net %.4f)",
				pe.airborneStreak, pe.airborneStreakStartY, pos.Y, pos.Y-pe.airborneStreakStartY))
		}
		pe.airborneStreak = 0
		return
	}

	if pe.airborneStreak == 0 {
		pe.airborneStreakStartY = pos.Y
	}
	pe.airborneStreak++

	if pe.airborneStreak < airborneTraceThreshold {
		return
	}
	if pe.airborneStreak == airborneTraceThreshold {
		utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[FlyKickTrace] %d consecutive ticks airborne without the kick threshold catching it yet - starting per-tick trace: mode=%s jump=%t y=%.4f",
			pe.airborneStreak, mode, inputs.Jump, pos.Y))
		return
	}
	utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[FlyKickTrace] tick %d airborne: mode=%s jump=%t y=%.4f dY_since_start=%.4f",
		pe.airborneStreak, mode, inputs.Jump, pos.Y, pos.Y-pe.airborneStreakStartY))
}

// isVehicleActionStep reports whether m is one of the vehicle-action step
// types (MountVehicle/DismountVehicle/PlaceVehicle) whose completion is
// signaled by their own async handler, not by distance-to-target - see the
// stuck-detection exclusion in tick()'s step-processing loop.
func isVehicleActionStep(m pathfinding.MovementType) bool {
	return m == pathfinding.MountVehicle || m == pathfinding.DismountVehicle || m == pathfinding.PlaceVehicle
}

// isMineActionStep reports whether m is one of the mining movement types -
// handled by its own early branch in generateNavigationInputs (see there),
// not by isVehicleActionStep's switch/stuck-detection path: unlike a
// vehicle action, a mine step still needs an ordinary walk/jump/fall into
// Position once its obstruction is cleared, so it can't just be dispatched
// to a single handler and left alone. MineUpDiagonal (2026-11-28) follows
// this same shape exactly - clear the targets, then walk/jump into
// Position like any other step. MineNeighborRoof is also in this list
// (its own targets still need clearing the same way) but has no
// subsequent walk/jump at all once cleared (fixed 2026-11-29 - see its
// own doc comment in models/path_types.go): Position == from, so the
// ordinary isComplete/input-generation pipeline below is immediately
// satisfied with zero inputs, not a real movement. Unlike pillaring
// (mine, jump, place a block underfoot, repeat), which isn't one of
// these at all since it needs a block PLACED, not just removed, and
// isn't implemented yet.
func isMineActionStep(m pathfinding.MovementType) bool {
	return m == pathfinding.MineThrough || m == pathfinding.MineDown || m == pathfinding.MineDownDiagonal || m == pathfinding.MineNeighborFloor ||
		m == pathfinding.MineUpDiagonal || m == pathfinding.MineNeighborRoof
}

// isJumpStep reports whether m is one of the movement types whose
// GenerateInputs case can assert Jump to leave the ground under its own
// power (AscendJump/DiagonalAscend/MineUpDiagonal's shared jump-timing
// case, Jump2's gap jump, JumpToClimb/Jump2ToClimb's jump-to-grab) - see
// jumpSettleGap's own doc comment for what this gates. Deliberately
// scoped to this overland ascend/gap-jump family, not every Jump=true
// case in input_generator.go (SwimUp/ExitWater's water-exit jumps,
// ExitClimb's step-up-off-a-ladder jump): those weren't implicated in
// the live kicks this exists to prevent, and gating them too would cost
// real time on paths that never actually needed it.
func isJumpStep(m pathfinding.MovementType) bool {
	return m == pathfinding.AscendJump || m == pathfinding.DiagonalAscend || m == pathfinding.MineUpDiagonal ||
		m == pathfinding.Jump2 || m == pathfinding.JumpToClimb || m == pathfinding.Jump2ToClimb
}

// isClimbStepKind reports whether m is one of the pathfinder's ladder/vine
// step kinds, where GenerateInputs' own sneak decision must stay
// authoritative and never be overridden by an externally-requested standing
// sneak (StartSneaking/StopSneaking - see generateNavigationInputsLocked's
// own call site below). Sneaking holds a player in place on a ladder and
// prevents descent; the previous unconditional `OR pe.IsSneaking()` this
// replaces got removed entirely (2026-11 commit, see the comment still
// above GenerateInputs' call below) specifically because it fought that
// and left agents stuck on ladders. Scoping the external request to exclude
// just these kinds - rather than dropping it everywhere - fixes that
// without losing the ability to sneak during ordinary navigation.
func isClimbStepKind(m pathfinding.MovementType) bool {
	switch m {
	case pathfinding.Climb, pathfinding.EnterClimb, pathfinding.ExitClimb,
		pathfinding.JumpToClimb, pathfinding.Jump2ToClimb:
		return true
	default:
		return false
	}
}

// mineStallTraceBlockState reports this bot's own CLIENT-SIDE belief
// (same source mineTargetsCleared itself checks - pe.world/
// pe.shapeProvider, never the live server directly) about this bot's own
// current cell plus whichever adjacent cell(s) it actually needs to
// cross into to reach target - added 2026-11-22 chasing a live incident
// where the trace showed position and velocity frozen bit-for-bit
// identical for 60+ ticks despite a strong, consistent throttle every
// tick, which already rules out "the inputs are wrong" and points at
// either an un-cleared obstruction the client doesn't know about, or a
// collision/sliding bug that doesn't apply the inputs even when the
// client's own model says the way is clear.
//
// Deliberately derives direction from floor(target)-floor(pos), NOT
// from the sign of ThrottleX/ThrottleZ: a first version of this used
// throttle's sign directly and, on its first live catch, reported a
// cell a whole block past where the bot even needed to go - throttle
// can (and very often does) point toward a target the bot is already
// standing inside the same cell as, fine-tuning position rather than
// crossing a cell boundary at all, and treating that as "ahead" checks
// the wrong cell entirely. Comparing floored target vs floored current
// position instead only ever reports a direction when a cell boundary
// genuinely still needs crossing.
func (pe *PhysicsMovementExecutor) mineStallTraceBlockState(pos, target models.V3) string {
	feetY := int(math.Floor(pos.Y))
	baseX := int(math.Floor(pos.X))
	baseZ := int(math.Floor(pos.Z))
	dx := int(math.Floor(target.X)) - baseX
	dz := int(math.Floor(target.Z)) - baseZ
	if dx > 1 {
		dx = 1
	} else if dx < -1 {
		dx = -1
	}
	if dz > 1 {
		dz = 1
	} else if dz < -1 {
		dz = -1
	}

	describe := func(x, y, z int) string {
		stateID, loaded := pe.world.GetBlockStatus(x, y, z)
		switch {
		case !loaded:
			return "unloaded"
		case stateID == 0:
			return "air"
		case pe.shapeProvider.IsPassable(stateID):
			return "passable"
		default:
			return fmt.Sprintf("SOLID(state=%d)", stateID)
		}
	}

	cell := func(label string, ox, oz int) string {
		return fmt.Sprintf("%s=[feet:%s head:%s]", label, describe(baseX+ox, feetY, baseZ+oz), describe(baseX+ox, feetY+1, baseZ+oz))
	}

	parts := []string{cell("current", 0, 0)}
	if dx != 0 {
		parts = append(parts, cell("aheadX", dx, 0))
	}
	if dz != 0 {
		parts = append(parts, cell("aheadZ", 0, dz))
	}
	if dx != 0 && dz != 0 {
		parts = append(parts, cell("aheadDiag", dx, dz))
	}
	return strings.Join(parts, " ")
}

// mineThroughCornerTargets returns live-computed corner cell(s) a
// MineThrough step's own A*-time validator (tryMineThrough,
// pathfinding/movement.go) could never have known to clear - found live,
// 2026-11-22, chasing MineStallTrace's own corner-clip incidents (see its
// own doc comment for the full live trace). tryMineThrough only ever
// clears the straight-line destination cell (feet+head at step.Position);
// it has no visibility into execution-time drift, because A* works
// against clean grid cells while the bot's actual position when a step
// starts can be off-axis by however much IsComplete's own tolerance let
// the PREVIOUS step finish short by. When that happens, the walk to THIS
// step's target cuts diagonally across the grid rather than arriving
// cardinally, and can clip an un-mined cell at the corner - confirmed
// live: two steps that were both pure cardinal moves at the same Y, one
// stalled for 60+ ticks wedged against a corner cell neither step's own
// MineTargets had ever named.
//
// Returns nil whenever the bot is still aligned with the step's target on
// at least one axis (baseX==targetX or baseZ==targetZ) - a genuinely
// cardinal approach has no corner to clip, so this only ever does extra
// work in the diagonal-drift case that actually needs it. When drift
// exists, checks BOTH candidate corners ((targetX, baseZ) and (baseX,
// targetZ)) rather than trying to guess which axis the bot will cross
// first - cheap (at most 2 extra world-state reads per axis-pair, and
// only in the uncommon drift case), and correct regardless of which axis
// the previous step's imprecision happened to land on.
func (pe *PhysicsMovementExecutor) mineThroughCornerTargets(step pathfinding.PathStep, currentPos models.V3) []models.V3 {
	baseX := math.Floor(currentPos.X)
	baseZ := math.Floor(currentPos.Z)
	targetX := math.Floor(step.Position.X)
	targetZ := math.Floor(step.Position.Z)
	if baseX == targetX || baseZ == targetZ {
		return nil
	}

	feetY := step.Position.Y
	headY := feetY + 1
	var corners []models.V3
	for _, corner := range [][2]float64{{targetX, baseZ}, {baseX, targetZ}} {
		for _, y := range [2]float64{feetY, headY} {
			pos := models.V3{X: corner[0], Y: y, Z: corner[1]}
			stateID, loaded := pe.world.GetBlockStatus(int(pos.X), int(pos.Y), int(pos.Z))
			if !loaded || stateID == 0 || pe.shapeProvider.IsPassable(stateID) {
				continue // already clear - nothing to mine here
			}
			if _, _, diggable := pe.shapeProvider.GetMiningInfo(stateID); !diggable {
				// Solid but undiggable (obsidian, bedrock, ...) - never add
				// this as a mine target, or mineTargetsCleared would wait on
				// it forever. Leaving it as a real obstruction is correct:
				// generateSidewaysRecoveryInputs is the fallback for exactly
				// this case (see skipSideways' own doc comment).
				continue
			}
			corners = append(corners, pos)
		}
	}
	return corners
}

// mineStepTargets is step.MineTargets, extended with mineThroughCornerTargets
// for a MineThrough step specifically - see that function's own doc comment.
// Every other mine-action movement (MineDown/MineDownDiagonal/
// MineNeighborFloor) keeps its own validator-time targets unchanged: their
// corner geometry also involves a Y change, which this isn't scoped to
// handle, and skipSideways's own doc comment already covers them with
// sideways recovery as a fallback for the same class of small clipping.
func (pe *PhysicsMovementExecutor) mineStepTargets(step pathfinding.PathStep, currentPos models.V3) []models.V3 {
	if step.Movement != pathfinding.MineThrough {
		return step.MineTargets
	}
	corners := pe.mineThroughCornerTargets(step, currentPos)
	if len(corners) == 0 {
		return step.MineTargets
	}
	return append(append([]models.V3{}, step.MineTargets...), corners...)
}

// allTargetsCleared reports whether every block in targets is no longer
// solid - the real completion signal for a mine step (see
// onMineRequired's own doc comment), checked directly against current
// world state rather than a flag set by the callback. targets is
// whatever mineStepTargets resolved it to, not necessarily just
// step.MineTargets.
func (pe *PhysicsMovementExecutor) allTargetsCleared(targets []models.V3) bool {
	for _, target := range targets {
		stateID, loaded := pe.world.GetBlockStatus(int(target.X), int(target.Y), int(target.Z))
		if loaded && stateID != 0 && !pe.shapeProvider.IsPassable(stateID) {
			return false
		}
	}
	return true
}

// mineRetryDelay is how long triggerMineRequest waits after a failed dig
// before starting another one for targets that are still solid.
const mineRetryDelay = 500 * time.Millisecond

// triggerMineRequest starts breaking targets unless a dig is still running
// (from this step or an earlier one) or a failed dig's retry delay hasn't
// passed - see mineRunning's own doc comment. Called every tick while a
// mine step's targets are solid, so a dig that ended without clearing them
// is simply started again.
func (pe *PhysicsMovementExecutor) triggerMineRequest(targets []models.V3) {
	pe.waitingForMine = true
	if pe.onMineRequired == nil {
		return
	}
	if pe.mineRunning.Load() || time.Now().UnixNano() < pe.mineRetryAt.Load() {
		return
	}
	pe.pathMu.RLock()
	miningCtx := pe.ctx
	if pe.segmentSession != nil && pe.segmentSession.status.Err == nil {
		miningCtx = pe.segmentSession.ctx
	}
	pe.pathMu.RUnlock()
	pe.mineRunning.Store(true)
	go func() {
		defer pe.mineRunning.Store(false)
		for _, target := range targets {
			if miningCtx.Err() != nil {
				return
			}
			if err := pe.onMineRequired(miningCtx, target); err != nil {
				if miningCtx.Err() != nil {
					return // the navigation was cancelled, not the dig refused
				}
				pe.mineRetryAt.Store(time.Now().Add(mineRetryDelay).UnixNano())
				utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] mine failed at %s, will retry: %v", target, err))
				return
			}
		}
	}()
}

// generateIdleInputs generates inputs for idle mode (just physics, no movement).
func (pe *PhysicsMovementExecutor) generateIdleInputs() physics.Inputs {
	// Get current position for pitch
	pos, _, pitch, _ := pe.physicsState.GetPosition()

	// Preserve the durable standing-sneak intent (not IsSneaking() itself -
	// see standingSneakRequested's own doc comment for why those two
	// differ). This is different from the navigation mode feedback loop
	// issue - in idle mode, we WANT to preserve explicit sneak commands so
	// the agent holds position.
	shouldSneak := pe.standingSneakRequested()

	// Also auto-sneak if on a climbable block (ladder/vine) to hold position
	if !shouldSneak {
		blockAtPlayer, _ := pe.world.GetBlockStatus(
			int(pos.X),
			int(pos.Y),
			int(pos.Z),
		)
		if pe.shapeProvider.IsClimbable(blockAtPlayer) {
			shouldSneak = true
		}
	}

	// Return zero throttle - agent just stands still and is affected by physics
	return physics.Inputs{
		ThrottleX: 0.0,
		ThrottleZ: 0.0,
		Yaw:       math.NaN(), // Don't change yaw
		Pitch:     pitch,      // Keep current pitch
		Jump:      false,
		Sprint:    false,
		Sneak:     shouldSneak,
	}
}

// generateNavigationInputs generates inputs for navigation mode (path following).
func (pe *PhysicsMovementExecutor) generateNavigationInputs() physics.Inputs {
	pe.navigationMu.Lock()
	defer pe.navigationMu.Unlock()
	return pe.generateNavigationInputsLocked()
}

func (pe *PhysicsMovementExecutor) generateNavigationInputsLocked() physics.Inputs {
	if pe.streamingStoppedLocked() {
		return pe.generateIdleInputs()
	}
	pe.pathMu.RLock()

	// Check if we have a path
	if pe.currentPath == nil || pe.currentStep >= len(pe.currentPath.Steps) {
		pe.pathMu.RUnlock()
		if pe.finishSegmentLocked() {
			return pe.generateNavigationInputsLocked()
		}
		// Path complete, switch to idle
		pe.modeMu.Lock()
		oldMode := pe.mode
		pe.mode = PhysicsModeIdle
		pe.modeMu.Unlock()

		if oldMode != PhysicsModeIdle {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mode changed: %s → Idle (path complete)", oldMode))
		}

		// Signal genuine path completion (nil = reached the goal).
		if pe.pathDone != nil {
			select {
			case pe.pathDone <- nil:
			default: // Don't block if already signaled
			}
		}

		return pe.generateIdleInputs()
	}

	// Get current step and goal
	step := pe.currentPath.Steps[pe.currentStep]
	stepNum := pe.currentStep
	totalSteps := len(pe.currentPath.Steps)
	goalPos := pe.currentPath.GoalPos
	pe.pathMu.RUnlock()

	pos, _, _, onGround := pe.physicsState.GetPosition()
	currentPos := models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
	if !pe.streamingStepAvailableLocked(currentPos, step) {
		return pe.generateIdleInputs()
	}

	// Track the current unbroken onGround streak once per tick, right
	// here at the top - see groundedSince's and jumpSettleGap's own doc
	// comments for what this backs (suppressing a fresh jump that would
	// otherwise fire too soon after the bot's last landing).
	if onGround {
		if pe.groundedSince.IsZero() {
			pe.groundedSince = time.Now()
		}
	} else {
		pe.groundedSince = time.Time{}
	}

	// MineThrough/MineDown: stay idle and (re)trigger the real mine until
	// every target block is actually gone - see isMineActionStep's own doc
	// comment for why this can't just be dispatched like a vehicle action
	// step below. Once cleared, fall through to the ordinary isComplete/
	// stuck-detection/input-generation pipeline below exactly as if this
	// had been a plain Traverse/Descend step all along.
	if isMineActionStep(step.Movement) {
		targets := pe.mineStepTargets(step, currentPos)
		if !pe.allTargetsCleared(targets) {
			pe.triggerMineRequest(targets)
			return pe.generateIdleInputs()
		}
	}
	if pe.waitingForMine {
		// Mining just finished this tick. The stuck-detection clock below
		// (lastProgressTime/stepStartTime) was last reset when this step
		// started, which can be many seconds (or minutes, for a hard block)
		// before the dig actually completed - without this reset, the very
		// next stuck check sees a stale timestamp and fires immediately,
		// tearing down the in-flight path via attemptRepathRecovery before
		// the bot has taken a single step toward the now-cleared target.
		pe.lastProgressPos = currentPos
		pe.lastProgressTime = time.Now()
		pe.stepStartTime = time.Now()
		pe.stepStartPos = currentPos
		pe.mineStallTraceTick = 1
		utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] mine targets cleared for %s step %d, starting walk toward (%.2f, %.2f, %.2f) from (%.2f, %.2f, %.2f)",
			step.Movement, stepNum+1, step.Position.X, step.Position.Y, step.Position.Z, currentPos.X, currentPos.Y, currentPos.Z))
	}
	pe.waitingForMine = false

	// Check if current step is complete
	// For JumpToClimb, also verify the agent actually grabbed the climbable
	// (not just passed through the completion zone while falling)
	isComplete := pathfinding.IsComplete(pos, step)
	if isComplete && step.Movement == pathfinding.JumpToClimb {
		vel := pe.physicsState.GetVelocity()
		// If Y velocity is significantly negative (falling), don't mark complete
		// Agent must be stable or moving upward to have grabbed the climbable
		if vel.Y < -0.1 {
			isComplete = false
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] JumpToClimb completion deferred: Y velocity %.3f < -0.1 (falling)", vel.Y))
		}
	}

	if isComplete && pe.mineStallTraceTick > 0 {
		utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] step completed normally after %d tick(s) since mine targets cleared", pe.mineStallTraceTick))
		pe.mineStallTraceTick = 0
	}

	if isComplete {
		// Log step completion with agent name
		agentName := "<unknown>"
		if pe.movementPacketSender != nil && pe.movementPacketSender.client != nil {
			agentName = pe.movementPacketSender.client.Name()
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Step %d/%d complete: %s to (%.0f, %.0f, %.0f)",
			agentName, stepNum+1, totalSteps, step.Movement, step.Position.X, step.Position.Y, step.Position.Z))

		// Record step completion in telemetry
		if pe.telemetryRecorder != nil {
			pe.telemetryRecorder.RecordStep(step.Movement.String())
		}

		// Advance to next step - reset progress tracking
		pe.pathMu.Lock()
		pe.currentStep++
		pe.stepStartTime = time.Now()
		pe.stepStartPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
		pe.lastProgressPos = pe.stepStartPos
		pe.lastProgressTime = time.Now()

		// Check if path is complete
		if pe.currentStep >= len(pe.currentPath.Steps) {
			pe.pathMu.Unlock()
			if pe.finishSegmentLocked() {
				return pe.generateNavigationInputsLocked()
			}
			pe.modeMu.Lock()
			pe.mode = PhysicsModeIdle
			pe.modeMu.Unlock()

			agentName := "<unknown>"
			if pe.movementPacketSender != nil && pe.movementPacketSender.client != nil {
				agentName = pe.movementPacketSender.client.Name()
			}
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor %s] Path complete!", agentName))

			// Signal genuine path completion (nil = reached the goal).
			if pe.pathDone != nil {
				select {
				case pe.pathDone <- nil:
				default:
				}
			}

			return pe.generateIdleInputs()
		}

		step = pe.currentPath.Steps[pe.currentStep]
		pe.pathMu.Unlock()
		// The next step can require different chunks, including mining targets.
		// Dispatch it through the same validation/mining branch on this tick.
		return pe.generateNavigationInputsLocked()
	} else if isVehicleActionStep(step.Movement) {
		// MountVehicle/DismountVehicle/PlaceVehicle don't represent directed
		// movement toward step.Position - the player is expected to sit
		// still (idle inputs, see handleMountStep/handlePlaceVehicleStep)
		// while an async action completes, sometimes taking several seconds
		// (PlaceVehicle's boatPlacementDetectTimeout, agent/boat_placement.go,
		// matches the default stuckThreshold below almost exactly). Distance-
		// based progress/stuck detection has no meaningful signal here and
		// would otherwise risk firing mid-wait and abandoning a
		// still-in-flight placement/mount. These steps' own handlers are the
		// only completion signal that matters.
	} else {
		// Check for progress - are we getting closer to the target?
		distToTarget := currentPos.DistanceTo(step.Position)
		lastDistToTarget := models.V3{X: pe.lastProgressPos.X, Y: pe.lastProgressPos.Y, Z: pe.lastProgressPos.Z}.DistanceTo(step.Position)

		// If we've made meaningful progress (moved at least 0.1 blocks closer), update tracking and reset recovery
		if lastDistToTarget-distToTarget > 0.1 {
			pe.lastProgressPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
			pe.lastProgressTime = time.Now()
			// Progress made - reset recovery state
			if pe.recoveryAttempt > 0 {
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Progress made during recovery - resuming normal navigation"))
				pe.recoveryAttempt = 0
			}
			pe.repeatedRepathCount = 0
		}

		// Check for stuck condition
		if pe.stuckThreshold > 0 && time.Since(pe.lastProgressTime) > pe.stuckThreshold {
			// TODO: Add forward jump up attempt as part of recovery (make sure the agent is facing the direction of travel, so we don't jump off un-necessarily).
			// TODO: If we fall back to pathfinding, we need to not completely abandon the current path, maybe?
			//       path following validation can fail when we replace the current path because we loose the
			//       telemetry (i.e. if jumps are required, and we jumped but got stuck, and the new path doesn't
			//       have/need jumps, the telemetry check fails)

			// Are we already in sideways recovery?
			switch pe.recoveryAttempt {
			case 1:
				// Check if sideways recovery has timed out
				if time.Since(pe.sidewaysStartTime) > pe.sidewaysTimeout {
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Sideways recovery timed out after %v - attempting re-pathfind",
						pe.sidewaysTimeout))
					pe.recoveryAttempt = 2
					pe.startRepathRecovery(pe.repathRecoveryStart(step.Position, currentPos, goalPos), goalPos)
				}
				// Still in sideways recovery - generate sideways inputs below
			case 0:
				// First stuck detection
				utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] STUCK DETECTED at step %d/%d: no progress for %v (pos: %.2f, %.2f, %.2f -> target: %.0f, %.0f, %.0f)",
					stepNum+1, totalSteps, pe.stuckThreshold,
					pos.X, pos.Y, pos.Z, step.Position.X, step.Position.Y, step.Position.Z))

				// For vertical movements (climbing, swimming up, stairs), skip sideways recovery
				// Sideways movement on these surfaces causes the agent to fall off
				// THIS SHOULD BE IMPROVED TO CHECK FOR THE ABILITY TO MOVE SIDEWAYS SAFELY, RATHER THAN JUST SKIPPING IT.
				//
				// MineThrough/MineDownDiagonal/MineNeighborFloor were added
				// here 2026-11-14 on the reasoning that "shuffling sideways
				// against a solid wall obviously can't make progress, any
				// more than it can against a solid floor" - but found live,
				// 2026-11-22, chasing the MineStallTrace diagnostic's own
				// corner-clip incidents: by construction, the stuck-check
				// above can only ever run for these three movements AFTER
				// isMineActionStep's own early-return branch has already
				// confirmed mineTargetsCleared(step) - there is no solid
				// wall left to shuffle against by the time this code runs
				// at all, mining is already done. What was actually
				// stalling in those incidents was a bot physically clipped
				// on an un-mined corner cell from residual drift between
				// steps (see tryMineThrough's own corner-mining fix in
				// movement.go's caller) - exactly the kind of small
				// clipping generateSidewaysRecoveryInputs below already
				// exists to nudge around, and exactly the fallback that
				// still matters if that corner cell turns out to be
				// undiggable (obsidian, bedrock) and never gets mined at
				// all. MineDown itself stays skipped - a straight vertical
				// drop has no horizontal component for "sideways" to mean
				// anything for in the first place.
				skipSideways := step.Movement == pathfinding.Climb ||
					step.Movement == pathfinding.SwimUp ||
					step.Movement == pathfinding.AscendStairs ||
					step.Movement == pathfinding.DescendStairs ||
					step.Movement == pathfinding.Descend ||
					step.Movement == pathfinding.AscendJump ||
					step.Movement == pathfinding.DiagonalAscend ||
					step.Movement == pathfinding.MineDown
				if skipSideways {
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] %s movement - skipping sideways recovery, going straight to re-pathfind", step.Movement))
					if pe.mineStallTraceTick > 0 {
						utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] stuck-recovery fired after %d tick(s) since mine targets cleared - step never reached its target", pe.mineStallTraceTick))
						pe.mineStallTraceTick = 0
					}
					pe.recoveryAttempt = 2
					pe.startRepathRecovery(pe.repathRecoveryStart(step.Position, currentPos, goalPos), goalPos)
				} else {
					// Start sideways recovery for non-climbing movements
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Starting sideways recovery (attempt 1)"))
					pe.recoveryAttempt = 1
					pe.pathMu.Lock()
					if session := pe.segmentSession; session != nil && session.status.Err == nil {
						session.status.Revision++
						session.status.Queued = false
						session.queued = nil
					}
					pe.pathMu.Unlock()
					pe.sidewaysStartTime = time.Now()
					// Alternate sideways direction each time we get stuck
					pe.sidewaysDirection = -pe.sidewaysDirection
				}
			}
			// recoveryAttempt == 2 means we already tried re-pathing, don't keep retrying
		}
	}

	// Handle vehicle mounting/dismounting
	switch step.Movement {
	case pathfinding.MountVehicle:
		return pe.handleMountStep(step)
	case pathfinding.DismountVehicle:
		return pe.handleDismountStep(step)
	case pathfinding.PlaceVehicle:
		return pe.handlePlaceVehicleStep(step)
	}

	// Generate inputs - either normal navigation or sideways recovery
	if pe.recoveryAttempt == 1 {
		if !pe.streamingRecoveryAvailableLocked(currentPos) {
			return pe.generateIdleInputs()
		}
		return pe.generateSidewaysRecoveryInputs(step)
	}

	// Normal navigation or post-repath
	// The input generator is authoritative on sneaking state for
	// climb-related steps (ladders/vines) - the previous unconditional OR
	// with pe.IsSneaking() created a feedback loop where sneaking could
	// never be disabled once enabled (e.g., from sideways recovery), which
	// caused agents to get stuck on ladders since sneaking prevents
	// descent. For every other step kind, though, an explicitly-requested
	// standing sneak (StartSneaking/StopSneaking - e.g. from the
	// ActionStartSneak/ActionStopSneak RL actions or following/manager.go)
	// is safe to honor: sneaking doesn't hold a player in place on stairs,
	// diagonals, or any other step kind the way it does on a ladder. See
	// isClimbStepKind's own doc comment.
	inputs := pe.inputGen.GenerateInputs(pe.physicsState, step, 0)
	if pe.standingSneakRequested() && !isClimbStepKind(step.Movement) {
		inputs.Sneak = true
	}

	// Suppress a fresh jump that would otherwise fire too soon after the
	// bot's last landing - see jumpSettleGap's own doc comment for why.
	// Zeroing throttle too, not just Jump: letting the bot keep walking
	// toward the target while withholding only the jump risks bumping it
	// into whatever it was about to jump onto/over instead of just
	// pausing in place.
	if inputs.Jump && onGround && isJumpStep(step.Movement) && time.Since(pe.groundedSince) < jumpSettleGap {
		inputs.Jump = false
		inputs.ThrottleX, inputs.ThrottleZ = 0, 0
	}

	if pe.mineStallTraceTick > 0 {
		_, _, _, onGround := pe.physicsState.GetPosition()
		vel := pe.physicsState.GetVelocity()
		utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] tick %d: pos=(%.3f, %.3f, %.3f) onGround=%v vel=(%.3f, %.3f, %.3f) throttle=(%.2f, %.2f) jump=%v sneak=%v sprint=%v %s",
			pe.mineStallTraceTick, pos.X, pos.Y, pos.Z, onGround, vel.X, vel.Y, vel.Z,
			inputs.ThrottleX, inputs.ThrottleZ, inputs.Jump, inputs.Sneak, inputs.Sprint,
			pe.mineStallTraceBlockState(currentPos, step.Position)))
		pe.mineStallTraceTick++
		if pe.mineStallTraceTick > mineStallTraceMaxTicks {
			utils.SafeLogger(pe.logger).Info(fmt.Sprintf("[MineStallTrace] safety cap (%d ticks) hit without completing or escalating - stopping trace", mineStallTraceMaxTicks))
			pe.mineStallTraceTick = 0
		}
	}
	if inputs.Jump {
		_, _, _, onGround := pe.physicsState.GetPosition()
		if !onGround {
			utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Jump input while not onGround at step %d/%d (%s) pos=(%.2f, %.2f, %.2f) target=(%.2f, %.2f, %.2f)",
				stepNum+1, totalSteps, step.Movement,
				pos.X, pos.Y, pos.Z, step.Position.X, step.Position.Y, step.Position.Z))
		}
	}
	return inputs
}

// generateSidewaysRecoveryInputs generates inputs to move sideways (perpendicular to movement direction)
// to try to clear an obstacle and resume the current path.
// It intelligently chooses which side to move toward based on which direction brings us closer to the target.
func (pe *PhysicsMovementExecutor) generateSidewaysRecoveryInputs(step pathfinding.PathStep) physics.Inputs {
	pos, _, pitch, _ := pe.physicsState.GetPosition()

	// Calculate direction to target
	deltaX := step.Position.X - pos.X
	deltaZ := step.Position.Z - pos.Z
	dist := math.Sqrt(deltaX*deltaX + deltaZ*deltaZ)

	if dist < 0.01 {
		// Very close to target, use normal inputs
		return pe.inputGen.GenerateInputs(pe.physicsState, step, 0)
	}

	// Normalize direction to target
	dirX := deltaX / dist
	dirZ := deltaZ / dist

	// Calculate both perpendicular directions (sideways)
	// Rotate 90 degrees: (x, z) -> (-z, x) for right, (z, -x) for left
	rightX := -dirZ
	rightZ := dirX
	leftX := dirZ
	leftZ := -dirX

	// Use random offset between 0.1 and 0.5 to break ties when rightDist == leftDist
	offset := 0.1 + rand.Float64()*0.4

	// Calculate potential positions after moving sideways
	rightPosX := pos.X + rightX*offset
	rightPosZ := pos.Z + rightZ*offset
	leftPosX := pos.X + leftX*offset
	leftPosZ := pos.Z + leftZ*offset

	// Check if sideways blocks have ground - don't move toward air
	// This prevents falling off narrow paths during recovery
	rightBlockX := int(math.Floor(pos.X + rightX))
	rightBlockZ := int(math.Floor(pos.Z + rightZ))
	leftBlockX := int(math.Floor(pos.X + leftX))
	leftBlockZ := int(math.Floor(pos.Z + leftZ))

	rightHasGround := pe.hasSolidBlockAt(rightBlockX, int(pos.Y)-1, rightBlockZ)
	leftHasGround := pe.hasSolidBlockAt(leftBlockX, int(pos.Y)-1, leftBlockZ)

	// Current block bounds (with safety margin)
	currentBlockMinX := math.Floor(pos.X) + 0.3
	currentBlockMaxX := math.Floor(pos.X) + 0.7
	currentBlockMinZ := math.Floor(pos.Z) + 0.3
	currentBlockMaxZ := math.Floor(pos.Z) + 0.7

	// If sideways direction leads to air, clamp movement to stay within current block
	if !rightHasGround {
		rightPosX = math.Max(currentBlockMinX, math.Min(currentBlockMaxX, rightPosX))
		rightPosZ = math.Max(currentBlockMinZ, math.Min(currentBlockMaxZ, rightPosZ))
	}
	if !leftHasGround {
		leftPosX = math.Max(currentBlockMinX, math.Min(currentBlockMaxX, leftPosX))
		leftPosZ = math.Max(currentBlockMinZ, math.Min(currentBlockMaxZ, leftPosZ))
	}

	// Check which sideways direction brings us closer to the target
	rightDistToTarget := math.Sqrt((step.Position.X-rightPosX)*(step.Position.X-rightPosX) +
		(step.Position.Z-rightPosZ)*(step.Position.Z-rightPosZ))
	leftDistToTarget := math.Sqrt((step.Position.X-leftPosX)*(step.Position.X-leftPosX) +
		(step.Position.Z-leftPosZ)*(step.Position.Z-leftPosZ))

	// Choose the direction that gets us closer to the target.
	// Prefer whichever side still has ground (don't walk off the edge of a
	// narrow path); if both or neither do, commit to pe.sidewaysDirection -
	// the direction already chosen once for this whole recovery attempt
	// (see the stuck-detection switch's own "Alternate sideways direction
	// each time we get stuck" comment) - rather than recomputing a
	// distance-based preference on every tick this function is called.
	//
	// Found live, 2026-11-07 (docs/plans/21-buried-mining-success.md):
	// rightDistToTarget and leftDistToTarget are symmetric by construction
	// whenever the bot sits near the direct line to the target - the
	// common case for a bot stuck going straight at an obstacle - so
	// re-comparing them every tick just chases sub-centimeter
	// floating-point noise in the bot's own current position. That made
	// the bot flip-flop between RIGHT and LEFT almost every single tick
	// (both distances printed identically to 2 decimal places, the chosen
	// side alternating anyway), never committing to either side long
	// enough to actually clear whatever was blocking the direct path -
	// seen live as an otherwise-ordinary 2-step jump+descend move stuck
	// retrying forever, identically, across every parallel environment at
	// once (not a world-content issue - a generic locomotion one).
	// rightDistToTarget/leftDistToTarget are still computed above and
	// logged below for diagnosis; they just no longer drive the decision.
	var sidewaysX, sidewaysZ float64
	var chooseRight bool
	// useSneak starts from edge safety alone (its own original reasoning,
	// unchanged) but must also honor an externally-requested standing
	// sneak the same way generateNavigationInputsLocked's own call to
	// GenerateInputs does - found live, 2026-12-08: without this, a bot
	// that happened to trigger sideways recovery (e.g. hit a corner)
	// while under ActionStartSneak/the startSneak chat command had its
	// sneak silently and permanently cleared, with nothing afterward ever
	// setting it back to true, since this was the one path in the
	// executor that computed a fresh Sneak value instead of either
	// consulting or deferring to standingSneakRequested(). Same
	// isClimbStepKind exclusion as the main path, for the same reason.
	useSneak := !rightHasGround || !leftHasGround || (pe.standingSneakRequested() && !isClimbStepKind(step.Movement))

	if rightHasGround && !leftHasGround {
		chooseRight = true
	} else if leftHasGround && !rightHasGround {
		chooseRight = false
	} else {
		// Both have ground or both don't, so ground safety doesn't decide
		// it either. Prefer whichever side doesn't retreat toward
		// pe.pathStartPos - the position where this path attempt began -
		// over the old plain alternation (pe.sidewaysDirection flipping
		// every new recovery attempt, irrespective of which world
		// direction that sign actually points to right now).
		//
		// Found live, 2026-11-07/08 (docs/plans/21-buried-mining-success.md):
		// right after a direction change in the path (e.g. finishing an
		// X-ward traverse and starting a Z-ward one at a corner),
		// rightDistToTarget/leftDistToTarget above are symmetric by
		// construction - "sideways" relative to the new, now-almost-pure-Z
		// target vector is almost pure ±X, the exact axis just walked - so
		// this tie happens on essentially every corner. The alternation
		// then has even odds of picking the direction that retraces the
		// corridor just dug, and because the chosen direction is sticky
		// for the whole sidewaysTimeout (2s) rather than a single tick, a
		// bad pick walked the bot several blocks back the way it came,
		// erasing real progress and forcing a near-complete re-path from
		// almost where this attempt started - repeatably, since nothing
		// about the alternation is informed by which direction is
		// actually safe to retreat into.
		rightDistFromPathStart := (models.V3{X: rightPosX, Y: pos.Y, Z: rightPosZ}).DistanceTo(pe.pathStartPos)
		leftDistFromPathStart := (models.V3{X: leftPosX, Y: pos.Y, Z: leftPosZ}).DistanceTo(pe.pathStartPos)
		switch {
		case rightDistFromPathStart > leftDistFromPathStart:
			chooseRight = true
		case leftDistFromPathStart > rightDistFromPathStart:
			chooseRight = false
		default:
			// Truly symmetric even against pathStartPos (e.g. right at
			// the start of a fresh path attempt with no progress yet) -
			// fall back to the existing alternation.
			chooseRight = pe.sidewaysDirection > 0
		}
	}

	if chooseRight {
		sidewaysX = rightX
		sidewaysZ = rightZ
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Sideways recovery: moving RIGHT toward target (right dist=%.2f, left dist=%.2f, rightGround=%v, leftGround=%v)",
			rightDistToTarget, leftDistToTarget, rightHasGround, leftHasGround))
	} else {
		sidewaysX = leftX
		sidewaysZ = leftZ
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Sideways recovery: moving LEFT toward target (right dist=%.2f, left dist=%.2f, rightGround=%v, leftGround=%v)",
			rightDistToTarget, leftDistToTarget, rightHasGround, leftHasGround))
	}

	// Combine: move mostly sideways with minimal forward momentum
	// Reduced forward momentum (0.1) to prevent falling off during recovery
	throttleX := sidewaysX*0.9 + dirX*0.1
	throttleZ := sidewaysZ*0.9 + dirZ*0.1

	// Normalize throttle
	throttleMag := math.Sqrt(throttleX*throttleX + throttleZ*throttleZ)
	if throttleMag > 0.01 {
		throttleX /= throttleMag
		throttleZ /= throttleMag
	}

	// Calculate yaw to face the combined direction
	// NOTE: Trajectory is simulated in local space with Z=forward, X=0
	// Yaw formula must convert from world delta to firing direction
	// atan2(-dx, dz) accounts for the coordinate system rotation
	yaw := math.Atan2(-throttleX, throttleZ) * 180.0 / math.Pi

	return physics.Inputs{
		ThrottleX: throttleX,
		ThrottleZ: throttleZ,
		Yaw:       yaw,
		Pitch:     pitch,
		Jump:      false, // Could add jump for step-up situations
		Sprint:    false,
		Sneak:     useSneak, // edge safety, or an external standing-sneak request (see useSneak's own comment above)
	}
}

// hasSolidBlockAt checks if there's a solid block at the given position.
func (pe *PhysicsMovementExecutor) hasSolidBlockAt(x, y, z int) bool {
	stateID, exists := pe.world.GetBlockStatus(x, y, z)
	if !exists {
		return false // Unknown block treated as no ground
	}
	return pe.shapeProvider.IsSolid(stateID)
}

// repathBackupDistance is how far repathRecoveryStart backs away from
// goalPos, horizontally, on a repeated repath failure - see that
// function's own doc comment. 2 blocks reliably lands in a different
// floored block than the stuck position in every direction (a single
// block isn't quite enough right at a block boundary, where the stuck
// position itself can be within 0.0x of the edge), while staying short
// enough that the backed-up position is still plausibly reachable/safe
// in the immediate vicinity rather than wandering into unrelated terrain.
const repathBackupDistance = 2.0

// repathRecoveryStart decides which position to repath FROM for the
// current stuck step - see repeatedRepathTarget/repeatedRepathCount's
// own doc comment for why this isn't always just the bot's own current
// position. A* (pathfinding/) is a pure, deterministic function of
// (start block, goal block, static world state) with no memory of a
// previous attempt's physical execution failure, so repathing from the
// exact same stuck position, for the exact same step, finds the exact
// same path every time - found live, 2026-11-11: a Jump2 (2-block
// sprint-jump) step kept failing its narrow approach-timing window and
// re-pathing to the identical edge forever, burning the full external
// step-timeout budget every single episode it happened in.
//
// On the SECOND consecutive repath attempt for the same step, this
// backs away from goalPos by repathBackupDistance, horizontally, from
// the bot's own current position (same Y - a horizontal move is what a
// gap-jump's own approach run-up needs, and changing Y risks landing the
// backed-up position inside solid ground with no validity check between
// here and A* - see agent.go's stuck-recovery callback, which floors
// whatever it's given with no solidity check at all). A first version of
// this fix instead repathed from pe.lastProgressPos (the last position
// actually confirmed to be making progress toward this step) - found
// live, 2026-11-11, that this doesn't reliably help: lastProgressPos can
// floor to the IDENTICAL block as the stuck position whenever the bot
// stalls within a fraction of a block of wherever it last made progress
// (confirmed live: a repeat loop continued identically, snapping to the
// same block, even with that version of this fix deployed). A fixed
// geometric backup doesn't depend on how close progress happened to
// stall - it's guaranteed to change the floored start block regardless,
// which either gives a timing-sensitive move like Jump2 a longer/
// different approach, or routes A* through a genuinely different edge
// from that different block. Falls back to the plain current position on
// the first attempt, matching the exact previous behavior when this
// isn't yet a repeat.
func (pe *PhysicsMovementExecutor) repathRecoveryStart(stepTarget, currentPos, goalPos models.V3) models.V3 {
	if stepTarget == pe.repeatedRepathTarget {
		pe.repeatedRepathCount++
	} else {
		pe.repeatedRepathTarget = stepTarget
		pe.repeatedRepathCount = 1
	}
	if pe.repeatedRepathCount <= 1 {
		return currentPos
	}
	dx, dz := goalPos.X-currentPos.X, goalPos.Z-currentPos.Z
	horizDist := math.Sqrt(dx*dx + dz*dz)
	if horizDist < 0.01 {
		// goalPos is (horizontally) right where the bot already is -
		// nothing meaningful to back away from; repathing again from the
		// same position can't do worse than the current position already
		// does, so just fall back to it rather than dividing by ~0.
		return currentPos
	}
	scale := repathBackupDistance / horizDist
	return models.V3{X: currentPos.X - dx*scale, Y: currentPos.Y, Z: currentPos.Z - dz*scale}
}

// attemptRepathRecovery attempts to recover from a stuck situation by re-pathfinding.
// This is called after sideways recovery has failed.
func (pe *PhysicsMovementExecutor) attemptRepathRecovery(currentPos, goalPos models.V3) {
	pe.pathMu.RLock()
	epoch := pe.pathEpoch
	pe.pathMu.RUnlock()
	pe.recoverOwnedPath(currentPos, goalPos, epoch)
}

// generateManualInputs generates inputs for manual mode (external control).
func (pe *PhysicsMovementExecutor) generateManualInputs() physics.Inputs {
	pe.manualInputsMu.RLock()
	inputs := pe.manualInputs
	pe.manualInputsMu.RUnlock()

	// If yaw is NaN, preserve current yaw from physics state
	if math.IsNaN(inputs.Yaw) {
		_, yaw, _, _ := pe.physicsState.GetPosition()
		inputs.Yaw = yaw
	}

	// If pitch is NaN, preserve current pitch from physics state
	if math.IsNaN(inputs.Pitch) {
		_, _, pitch, _ := pe.physicsState.GetPosition()
		inputs.Pitch = pitch
	}

	// Sanitize NaN yaw/pitch that may have come from physics state
	// This can happen in rare cases where physics state is corrupted or uninitialized
	if math.IsNaN(inputs.Yaw) {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor][generateManualInputs] WARNING: yaw is NaN, defaulting to 0. This may indicate a physics state initialization issue."))
		inputs.Yaw = 0
	}
	if math.IsNaN(inputs.Pitch) {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor][generateManualInputs] WARNING: pitch is NaN, defaulting to 0. This may indicate a physics state initialization issue."))
		inputs.Pitch = 0
	}

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor][generateManualInputs] Manual inputs: throttleX=%.2f throttleZ=%.2f yaw=%.2f pitch=%.2f jump=%v sprint=%v sneak=%v climbDir=%.2f",
		inputs.ThrottleX, inputs.ThrottleZ, inputs.Yaw, inputs.Pitch,
		inputs.Jump, inputs.Sprint, inputs.Sneak, inputs.ClimbDirection))

	return inputs
}

// handleMountStep handles a MountVehicle step - triggers the mount action and waits for completion.
func (pe *PhysicsMovementExecutor) handleMountStep(step pathfinding.PathStep) physics.Inputs {
	// If not yet waiting, trigger the mount action
	if !pe.waitingForMount {
		pe.waitingForMount = true
		if pe.onMountRequired != nil {
			go func() {
				err := pe.onMountRequired(pe.ctx, step.VehicleEntityID)
				if err != nil {
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mount failed: %v", err))
				}
			}()
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mounting vehicle (entityID=%d)...", step.VehicleEntityID))
		return pe.generateIdleInputs() // No movement while mounting
	}

	// Check if mount is complete
	pe.mountedEntityMu.RLock()
	isMounted := pe.mountedEntityID == step.VehicleEntityID
	pe.mountedEntityMu.RUnlock()

	if isMounted {
		// Mount complete, advance to next step
		pe.waitingForMount = false
		pe.pathMu.Lock()
		pe.currentStep++
		pe.stepStartTime = time.Now()
		pos, _, _, _ := pe.physicsState.GetPosition()
		pe.stepStartPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
		pe.lastProgressPos = pe.stepStartPos
		pe.lastProgressTime = time.Now()
		pe.pathMu.Unlock()

		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Mount complete, advancing to next step"))
		return pe.generateIdleInputs()
	}

	// Still waiting for mount
	return pe.generateIdleInputs()
}

// handlePlaceVehicleStep handles a PlaceVehicle step - triggers placing a
// carried boat (at step.Position) and mounting it, then waits for
// completion. Unlike handleMountStep, there's no entity ID known in advance
// to compare against - agent.PlaceAndMountBoat discovers it at runtime and
// mounts directly, so completion here is "became mounted on anything",
// matching the mountedEntityID >= 0 "isMounted" convention used elsewhere
// (e.g. IsRiding) rather than an exact-ID match.
func (pe *PhysicsMovementExecutor) handlePlaceVehicleStep(step pathfinding.PathStep) physics.Inputs {
	// If not yet waiting, trigger the place-and-mount action
	if !pe.waitingForPlacement {
		pe.waitingForPlacement = true
		if pe.onPlaceVehicleRequired != nil {
			go func() {
				err := pe.onPlaceVehicleRequired(pe.ctx, step.Position)
				if err != nil {
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Place vehicle failed: %v", err))
				}
			}()
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Placing vehicle at %s...", step.Position))
		return pe.generateIdleInputs() // No movement while placing
	}

	// Check if mount is complete (any vehicle, not a specific ID - see doc comment above)
	pe.mountedEntityMu.RLock()
	isMounted := pe.mountedEntityID >= 0
	pe.mountedEntityMu.RUnlock()

	if isMounted {
		// Placement + mount complete, advance to next step
		pe.waitingForPlacement = false
		pe.pathMu.Lock()
		pe.currentStep++
		pe.stepStartTime = time.Now()
		pos, _, _, _ := pe.physicsState.GetPosition()
		pe.stepStartPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
		pe.lastProgressPos = pe.stepStartPos
		pe.lastProgressTime = time.Now()
		pe.pathMu.Unlock()

		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Place vehicle complete, advancing to next step"))
		return pe.generateIdleInputs()
	}

	// Still waiting for placement/mount
	return pe.generateIdleInputs()
}

// handleDismountStep handles a DismountVehicle step - triggers the dismount action and waits for completion.
func (pe *PhysicsMovementExecutor) handleDismountStep(step pathfinding.PathStep) physics.Inputs {
	// If not yet waiting, trigger the dismount action
	if !pe.waitingForDismount {
		pe.waitingForDismount = true
		if pe.onDismountRequired != nil {
			go func() {
				err := pe.onDismountRequired(pe.ctx)
				if err != nil {
					utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Dismount failed: %v", err))
				}
			}()
		}
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Dismounting vehicle..."))
		return pe.generateIdleInputs() // No movement while dismounting
	}

	// Check if dismount is complete
	pe.mountedEntityMu.RLock()
	isDismounted := pe.mountedEntityID == -1
	pe.mountedEntityMu.RUnlock()

	if isDismounted {
		// Dismount complete, advance to next step
		pe.waitingForDismount = false
		pe.pathMu.Lock()
		pe.currentStep++
		pe.stepStartTime = time.Now()
		pos, _, _, _ := pe.physicsState.GetPosition()
		pe.stepStartPos = models.V3{X: pos.X, Y: pos.Y, Z: pos.Z}
		pe.lastProgressPos = pe.stepStartPos
		pe.lastProgressTime = time.Now()
		pe.pathMu.Unlock()

		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[PhysicsExecutor] Dismount complete, advancing to next step"))
		return pe.generateIdleInputs()
	}

	// Still waiting for dismount
	return pe.generateIdleInputs()
}

// handleRidingTick handles one tick while the agent is mounted on a vehicle.
// It receives mode-generated inputs from tick() and translates them into
// vehicle control packets. Riding is orthogonal to PhysicsMode — the mode
// determines how inputs are generated (idle=zero, manual=user, navigating=path)
// and this function consumes them to drive the vehicle.
//
// Vanilla protocol flow (per ClientPlayerEntity.tick in extractedSrc 1.21.10/
// net/minecraft/client/network/ClientPlayerEntity.java:209-235):
//
//	if (this.hasVehicle()) {
//	  this.networkHandler.sendPacket(new PlayerMoveC2SPacket.LookAndOnGround(
//	      this.getYaw(), this.getPitch(), ...));
//	  Entity entity = this.getRootVehicle();
//	  if (entity != this && entity.isLogicalSideForUpdatingMovement()) {
//	      this.networkHandler.sendPacket(VehicleMoveC2SPacket.fromVehicle(entity));
//	      this.sendSprintingPacket();
//	  }
//	}
//
// For boats, left/right (ThrottleX) rotates the boat via angular velocity
// matching vanilla AbstractBoatEntity.yawVelocity, and forward/backward
// (ThrottleZ) thrusts along the boat's current heading.
//
// For horses/camels/donkeys, ThrottleX rotates the entity's yaw by
// horseTurnDegsPerTick per tick, and ThrottleZ thrusts forward.
//
// For pigs and striders, the entity's yaw equals the player's yaw directly
// (Java setRotation); the agent steers by changing its own look direction
// via TurnTowards. ThrottleZ>0 (forward=true) applies full forward
// acceleration; ThrottleX is not used for yaw in these entities.
func (pe *PhysicsMovementExecutor) handleRidingTick(inputs models.Inputs) {
	// Get mounted entity ID and version handler
	pe.mountedEntityMu.RLock()
	mountedEntityID := pe.mountedEntityID
	versionHandler := pe.versionHandler
	pe.mountedEntityMu.RUnlock()

	if versionHandler == nil {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[handleRidingTick] Version handler not set"))
		return
	}

	if pe.entityPositionGetter == nil {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[handleRidingTick] Entity position getter not set, cannot send vehicle updates"))
		return
	}

	// Verify the mounted entity is still tracked.
	_, _, _, found := pe.entityPositionGetter.GetMountedEntityPosition(mountedEntityID)
	if !found {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[handleRidingTick] Mounted entity %d not found", mountedEntityID))
		return
	}

	// Determine vehicle type to dispatch to the appropriate handler.
	var isBoat, isMinecart, isCamel, isNautilus, isPig, isStrider, isDonkey, isMule, isLlama, isHappyGhast bool
	if et, found := pe.entityPositionGetter.GetMountedEntityType(mountedEntityID); found {
		isBoat = pe.entityPositionGetter.IsMountedEntityBoat(et)
		isMinecart = pe.entityPositionGetter.IsMountedEntityMinecart(et)
		isCamel = pe.entityPositionGetter.IsMountedEntityCamel(et)
		isNautilus = pe.entityPositionGetter.IsMountedEntityNautilus(et)
		isPig = pe.entityPositionGetter.IsMountedEntityPig(et)
		isStrider = pe.entityPositionGetter.IsMountedEntityStrider(et)
		isDonkey = pe.entityPositionGetter.IsMountedEntityDonkey(et)
		isMule = pe.entityPositionGetter.IsMountedEntityMule(et)
		isLlama = pe.entityPositionGetter.IsMountedEntityLlama(et)
		isHappyGhast = pe.entityPositionGetter.IsMountedEntityHappyGhast(et)
	}

	// Only the passenger at index 0 is the controlling passenger. On a
	// multi-seat vehicle (boat and camel seat two; a happy ghast seats four)
	// every later seat is a passive rider whose input the server ignores, so
	// predicting movement and shipping VehicleMove from those seats would
	// contradict the real driver. Treat an unknown index (-1) as the driver so
	// a server that never reports ordering keeps the previous behaviour.
	passengerIndex := pe.entityPositionGetter.GetMountedPassengerIndex()
	isPassiveRider := passengerIndex > 0

	// A saddleable mount only obeys its rider while it is actually saddled
	// (Java AbstractHorseEntity.isSaddled gates getControllingPassenger). An
	// unsaddled horse, camel, donkey or mule therefore has to be ridden
	// passively too. Boats, minecarts and llamas take no saddle at all, so they
	// are exempt from the check.
	//
	// Saddle state is unknowable before 1.21.5, where the saddle lived in the
	// mount's NBT inventory rather than an equipment slot. IsMountedEntitySaddled
	// reports that as known=false and we keep driving, preserving the previous
	// behaviour on those versions instead of losing control of every mount.
	//
	// The happy ghast never carries a saddle at all (it needs a harness in
	// the body slot instead, checked separately below), so it must be
	// excluded here — leaving it in would make IsMountedEntitySaddled report
	// "known, not saddled" for every happy ghast and silently route every
	// one of them, harnessed or not, to the passive-rider handler. This is
	// the exact bug class the 2026-08-02 unsaddled-horse fix caught for a
	// different vehicle; see PHASE_6_PLAN.md §4.5.
	needsSaddle := isCamel || isDonkey || isMule || (!isBoat && !isMinecart && !isNautilus && !isPig && !isStrider && !isLlama && !isHappyGhast)
	unsaddled := false
	if needsSaddle {
		if saddled, known := pe.entityPositionGetter.IsMountedEntitySaddled(mountedEntityID); known && !saddled {
			unsaddled = true
		}
	}

	// A happy ghast needs a harness (body equipment slot) instead of a
	// saddle. An unharnessed happy ghast cannot normally be mounted at all
	// (vanilla refuses the interaction server-side), so this is a
	// defense-in-depth backstop for edge cases like the /ride command,
	// mirroring the saddle check's shape rather than the primary gate.
	unharnessed := false
	if isHappyGhast {
		if harnessed, known := pe.entityPositionGetter.IsMountedEntityHarnessed(mountedEntityID); known && !harnessed {
			unharnessed = true
		}
	}

	// A happy ghast has NO controlling passenger at all — not even the
	// pilot in seat 0 — while it's "staying still" (a player standing on
	// top of it, or the settle window after a mount/dismount change). The
	// client must not predict movement or send VehicleMove during that
	// window, so this routes through the same passive-rider path as an
	// unsaddled mount. See models.EntityMetadataKeyHappyGhastStayingStill.
	happyGhastStayingStill := false
	if isHappyGhast {
		if stayingStill, known := pe.entityPositionGetter.IsMountedEntityHappyGhastStayingStill(mountedEntityID); known && stayingStill {
			happyGhastStayingStill = true
		}
	}

	// Use any non-zero throttle to determine direction.
	forward := inputs.ThrottleZ > 0.01
	backward := inputs.ThrottleZ < -0.01
	right := inputs.ThrottleX > 0.01
	left := inputs.ThrottleX < -0.01
	jump := inputs.Jump
	sneak := inputs.Sneak

	// If a dismount has been requested, force sneak=true in every packet
	// until the server acknowledges.
	pe.mountedEntityMu.RLock()
	if pe.dismountRequested {
		sneak = true
	}
	pe.mountedEntityMu.RUnlock()

	utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[handleRidingTick] Vehicle input: forward=%v backward=%v left=%v right=%v jump=%v sneak=%v (throttle: X=%.2f Z=%.2f)",
		forward, backward, left, right, jump, sneak, inputs.ThrottleX, inputs.ThrottleZ))

	// Vanilla ClientPlayerEntity.tick() always sends a LookAndOnGround packet
	// before VehicleMove while riding.
	_, currentYaw, currentPitch, _ := pe.physicsState.GetPosition()
	if err := versionHandler.Play().Movement().SendRotation(
		pe.movementPacketSender.client.Conn(),
		currentYaw, currentPitch,
		false,
	); err != nil {
		utils.SafeLogger(pe.logger).Debug(fmt.Sprintf("[handleRidingTick] Failed to send player look packet: %v", err))
	}

	// Dispatch to vehicle-type-specific handler.
	// Each handler is in its own file (riding_*.go) for isolation.
	// All handlers return a ridingTickResult so that syncRidingPhysicsState
	// can be called once here, preventing future handlers from accidentally
	// skipping the sync.
	var result ridingTickResult
	switch {
	case isPassiveRider:
		// Not the driver: follow the server, whatever the vehicle type is.
		result = pe.handleRidingModePassenger(versionHandler, mountedEntityID, passengerIndex, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case unsaddled:
		// Saddleable mount with no saddle: the server ignores our input.
		result = pe.handleRidingModePassiveRider(versionHandler, mountedEntityID, "mount is not saddled", forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case unharnessed:
		// Happy ghast with no harness: the server ignores our input.
		result = pe.handleRidingModePassiveRider(versionHandler, mountedEntityID, "happy ghast has no harness", forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case happyGhastStayingStill:
		// Happy ghast is "staying still": vanilla has no controlling
		// passenger at all in this state, not even seat 0.
		result = pe.handleRidingModePassiveRider(versionHandler, mountedEntityID, "happy ghast is staying still", forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isBoat:
		result = pe.handleRidingModeBoat(versionHandler, forward, backward, left, right, sneak)
	case isMinecart:
		result = pe.handleRidingModeMinecart(versionHandler, forward, backward, sneak)
	case isCamel:
		result = pe.handleRidingModeCamel(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isNautilus:
		result = pe.handleRidingModeNautilus(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isPig:
		result = pe.handleRidingModePig(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isStrider:
		result = pe.handleRidingModeStrider(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isDonkey:
		result = pe.handleRidingModeDonkey(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isMule:
		result = pe.handleRidingModeMule(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isLlama:
		result = pe.handleRidingModeLlama(versionHandler, mountedEntityID, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	case isHappyGhast:
		result = pe.handleRidingModeHappyGhast(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	default:
		// Horse and any unknown rideable entity
		result = pe.handleRidingModeHorse(versionHandler, mountedEntityID, inputs, forward, backward, left, right, jump, sneak, pe.entityPositionGetter)
	}

	// Publish the computed result (physics state + VehicleMove packet) here,
	// AFTER the handler has returned and released mountedEntityMu, so the
	// executor never holds the lock across a network send.
	//
	// Passive passengers (llamas, and any non-driver seat) skip the send: the
	// server owns the entity's movement, so a client-authored VehicleMove would
	// contradict it.
	if !result.SuppressVehicleMove {
		sendRidingMove(pe, versionHandler, result)
	}

	// Sync physics state fields that would normally be maintained by Tick()
	// but are skipped during riding because handlers bypass Tick().
	syncRidingPhysicsState(pe, result.NewPos, result.OnGround, result.Sneak)
}

// ── Riding handler methods are in separate files: ──
// riding_boat.go      — handleRidingModeBoat + boat helpers
// riding_minecart.go  — handleRidingModeMinecart + rail helpers
// riding_camel.go     — handleRidingModeCamel (camel-specific physics)
// riding_horse.go     — handleRidingModeHorse (horse/donkey/mule/fallback)
// riding_llama.go     — handleRidingModeLlama (passive, non-steerable passenger)
// riding_pig.go       — handleRidingModePig (stub)
// riding_strider.go   — handleRidingModeStrider (stub)
// riding_nautilus.go  — handleRidingModeNautilus (stub)
// riding_common.go    — shared helpers (sendRidingMove, water physics, etc.)

// GetRidingVelocity returns the executor's current horizontal riding velocity
// (blocks/tick). Returns (0, 0) when not mounted.
func (pe *PhysicsMovementExecutor) GetRidingVelocity() (float64, float64) {
	pe.mountedEntityMu.RLock()
	defer pe.mountedEntityMu.RUnlock()
	return pe.ridingVelX, pe.ridingVelZ
}

// GetRidingDragMultiplier returns the per-tick velocity multiplier used on
// the most recent riding tick.
func (pe *PhysicsMovementExecutor) GetRidingDragMultiplier() float64 {
	pe.mountedEntityMu.RLock()
	defer pe.mountedEntityMu.RUnlock()
	return pe.lastVelMultiplier
}

// GetCamelState returns the current camel state if mounted on a camel,
// or (nil, false) if not mounted or mounted on a different vehicle type.
func (pe *PhysicsMovementExecutor) GetCamelState() (*models.CamelState, bool) {
	pe.mountedEntityMu.RLock()
	defer pe.mountedEntityMu.RUnlock()
	if pe.camelState == nil {
		return nil, false
	}
	return pe.camelState, true
}
