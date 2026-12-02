# Navigation into unloaded chunks
`MoveTo`, quiet movement, and `MoveToAndSneak` can travel beyond the bot's current chunk window. The existing version-specific packet handlers and world manager remain the only source of block data and loaded status. No RCON, teleportation, terrain generation, or second chunk store is used by navigation.
## Planning and execution
The optional `models.SegmentPathFinder` returns a `PathSegment`: an ordinary executable `Path` ending in known terrain, plus an optional `PathContinuation`. The continuation records the original destination, unknown locations, and a tentative abstract corridor. It is not a movement step.
HPA* uses its existing 32-block clusters and known graph together with a request-local overlay of unknown regions. Region footprints follow 16-block chunk columns and 32-block height bands, so a frontier can lie inside a partially loaded HPA* cluster. Unknown-region connections are geometric estimates, not claims about ground, headroom, mining, or a walkable destination.
The planner discovers reachable safe frontier stances, chooses a bounded abstract corridor, and refines the loaded approach with HPA*/the existing low-level movement validators. Only the observed contiguous prefix becomes physical movement. The complete-route `FindPath` API retains its original semantics; neither following nor RL reachability checks receive speculative paths.
While a continuation-bearing path executes, relevant chunk callbacks wake one background extension worker. It plans from the committed segment's endpoint and queues at most one immutable validated extension. The executor changes segments atomically without signalling final arrival. Chunks arriving before monitoring starts are covered by an immediate query; a bounded timer covers coalesced events.
If planning or chunk data is late, the bot stops safely at the endpoint. New searches use fresh block-query caches. Context cancellation, death, disconnect, and respawn invalidate request ownership and pending work. Recovery remains segment-local; a late recovery or extension cannot overwrite a newer movement command. Upcoming movement and mining dependencies are checked for loaded data before dispatch.
Only verified final arrival completes navigation or enables destination sneaking. An initially unknown goal may turn out to be unreachable after travel; this produces a real error rather than treating a boundary or executor wakeup as arrival.
## Configuration
Navigation settings live in the top-level `navigation` section of `configs/config.example.json`. Precedence is JSON, then `MCAGENT_NAVIGATION_*` environment variables, then explicitly supplied `-navigation-*` CLI flags.
- `disabled`: use only the existing complete-path navigation.
- `disable_proactive`: retain segmented navigation but plan extensions only after stopping.
- `wait_seconds`: frontier wait limit, default 10.
- `poll_milliseconds`: availability/status recheck interval, default 100.
- `unchanged_retries`: repeated-failure limit, default 3.
- `max_segments`: segment count limit, default 256.
- `abstract_expansions`: unknown-overlay search budget, default 4096.
- `corridor_margin`: horizontal search padding in HPA* clusters, default 1.
- `uncertainty_penalty`: additional estimated cost per unit of unknown travel, default 1.
- `low_level_expansions`: aggregate nested low-level expansion budget per segment search, default 20000.
- `planning_seconds`: per foreground/background planning deadline, default 3.
- `timeout_seconds`: overall request limit, default 600.
Numeric zero values select defaults, including zero uncertainty penalty. Invalid negative, nonfinite, or excessive CLI/config values are rejected. Parent deadlines always take precedence. For example, `-navigation-wait-seconds=20` overrides `navigation.wait_seconds`, and `MCAGENT_NAVIGATION_DISABLE_PROACTIVE=true` disables background extension without disabling segmented travel.
## Performance and diagnostics
Abstract graph search is distinct from boundary construction, attachment, and low-level refinement. Known graph state and detailed routes are reused where valid; unknown terrain gets lightweight overlay nodes rather than detailed preprocessing. Graph-dependent HPA* operations use a context-cancellable gate to protect reusable topology; low-level-only searches remain independent.
The concrete agent optionally exposes `NavigationStats() models.NavigationStatistics`, a synchronized snapshot of the latest request: planning calls/time, proactive plans, queued extensions, handoffs, executed segments, and stopped boundary waits. Debug logs include endpoint/goal, detailed and abstract expansions, planning time, and queued handoffs.
Chunk/block updates invalidate affected known topology through the existing handlers. Because existing low-level refinement can leave its nominal cluster, detailed edge caches are conservatively discarded after updates even outside directly affected clusters. This favors correctness over maximum cache retention.
## Validation
Unit coverage includes simulated streaming windows, an already-reached frontier, a known goal beyond an unknown gap, negative coordinates, cancellation, swept footprints, proactive handoff, late-extension fallback, notification filtering, and stale execution/recovery.
The live `TestUnloadedNavigationSuite` uses a low-view-distance flat server, asserts that the destination is initially absent from the bot's world, then checks a 160-block route with a bedrock detour and a destination revealed as unreachable. Test fixture generation may briefly load server-side columns; it does not populate the travelling client's world. No teleport occurs during the navigation request.
From the module directory, run the focused suite with `go test ./testing -run '^TestUnloadedNavigationSuite$/^1.21.5$' -count=1 -timeout=8m`. Use the repository's existing Docker/authenticated-data setup from `testing/README.md`. Remove the version filter to run `models.StandardVersionTests`, or set `TEST_ALL_VERSIONS=1` for the full version list. In a local worktree, select a Go workspace that includes that worktree instead of the main checkout.
The synthetic `BenchmarkStreamingSegment` measures bounded unknown-region segment planning. Compare cold/warm caches and proactive-enabled/disabled runs separately; no fixed wall-clock speedup is promised.
## Scope limits
Unknown-terrain routing is bounded and speculative: it is not globally complete exploration and does not prove global unreachability when a budget expires. Initial unknown segments are on foot; mounted continuation is rejected rather than silently dismounting. Complete known vehicle routes retain the existing execution path.
Asynchronous following continuations, multi-extension lookahead pipelines, persistent exploration memory, changing cluster size, and speculative block generation are not included. Safe frontier selection is conservative, including rejecting submerged or unsupported floating waiting stances; shallow-water waiting requires solid support.
