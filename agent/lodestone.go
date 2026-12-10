package agent

import (
	"reflect"

	"github.com/reallyoldfogie/mc-agent/models"
	mcscreen "github.com/reallyoldfogie/mc-bot-go/bot/screen"
)

// lodestoneTrackerGoTypeName is the Go type name every checked
// mc-protocol-go version package gives its own per-version
// SlotComponentDataLodestoneTracker struct (1.21.1 through 1.21.11,
// confirmed identical) - used to recognize a decoded
// minecraft:lodestone_tracker component by its actual decoded shape,
// rather than by resolving ItemComponent.Type back to a name via
// mcscreen.ComponentTypeName/ComponentTypeID. That numeric-ID<->name
// table is live-confirmed wrong for 1.21.11 specifically: mc-bot-go's own
// "post-hash" table is hardcoded to 1.21.5's own component numbering
// (see hashops.go's own doc comment on that representative-version
// approximation), but a real 1.21.11 server's Set-Container-Content for
// a bound compass decodes ItemComponent.Type=65 - 1.21.5's own table
// maps 65 to "pot_decorations", not "lodestone_tracker" (which 1.21.5
// itself numbers 58; 1.21.11's own real mapping separately gives
// lodestone_tracker=65 and moves pot_decorations to 72 - the IDs
// genuinely drifted between those two snapshots, not a copy-paste bug).
// Matching by the decoded Go type's own name sidesteps that drift
// entirely, since Slot.ReadFrom already picked the one, correct,
// per-connected-version generated type to decode into - see
// docs/bugs/mc-bot-go-post-hash-component-table-drift.md (git-ignored,
// local to this repo) for the full writeup; filed as a separate bug
// rather than fixed here, since fixing mc-bot-go's table itself (tracking
// every individual post-1.21.5 version's own numbering, not one
// representative snapshot) is a larger, separately-scoped change.
const lodestoneTrackerGoTypeName = "SlotComponentDataLodestoneTracker"

// GetHeldLodestoneTarget reports the GlobalPos a currently held or
// offhand compass is bound to, if any (docs/plans/
// 27-stealth-avoidance-task-kind.md gap 4, local to mc-rsi-trainer and
// untracked). known is true only when a compass is held/offhand AND its
// minecraft:lodestone_tracker component reports a bound target (an
// ordinary, unbound compass - no component at all, or one with no target
// - leaves known false, matching vanilla's own "falls back to
// spawn-pointing" behavior for that case). tracked is the component's own
// separate boolean field, carried through as-is per the plan's own
// "target.dimension/target.pos/tracked" framing - in practice always true
// alongside a bound target under vanilla's own CompassItem.useOnBlock, but
// not collapsed into known since the plan treats it as its own field.
//
// Deliberately NOT a needle simulation: the compass needle itself is pure
// client-rendering math over whatever position is already known (see
// client/render/item/property/numeric/CompassState.java in the decompiled
// source this gap's own plan section cites) - there is no needle state to
// read, and an agent with the real target position already has strictly
// better information than watching a spinning needle would give it.
//
// No RCON: the data is already local, client-side state - the same
// already-synced Set-Container-Content/Set-Slot slot data
// combatHeldItemName (combat_loop.go) resolves its own held-item name
// from, just reading one more component off it.
func (a *agent) GetHeldLodestoneTarget() (dimension string, x, y, z int64, tracked, known bool) {
	stack, ok := a.heldOrOffhandCompassStack()
	if !ok {
		return "", 0, 0, 0, false, false
	}
	return decodeLodestoneTracker(stack)
}

// heldOrOffhandCompassStack returns the full component payload of a
// currently held (main hand) or offhand minecraft:compass, checking main
// hand first. Cheap item-name check first, same reasoning
// combatHeldItemName's own callers already apply for melee weapon
// classification - only once a compass is confirmed held does the heavier
// per-component decode in decodeLodestoneTracker need to run at all, not
// every tick regardless of what's in hand.
func (a *agent) heldOrOffhandCompassStack() (models.ItemStack, bool) {
	inv := a.GetInventory()
	if inv == nil {
		return models.ItemStack{}, false
	}
	_, itemMgr := a.getSlotInfoDeps()
	if itemMgr == nil {
		return models.ItemStack{}, false
	}
	isCompass := func(slot mcscreen.Slot) bool {
		return slot.Count > 0 && normalizeItemName(itemMgr.GetItemNameByID(int32(slot.ID))) == "minecraft:compass"
	}

	a.heldSlotMu.RLock()
	heldSlot, heldSlotSet := a.heldSlot, a.heldSlotSet
	a.heldSlotMu.RUnlock()
	if heldSlotSet {
		hotbar := inv.Hotbar()
		if int(heldSlot) >= 0 && int(heldSlot) < len(hotbar) && isCompass(hotbar[heldSlot]) {
			return itemStackFromScreenSlot(hotbar[heldSlot]), true
		}
	}

	if offhand := inv.Offhand(); offhand != nil && isCompass(*offhand) {
		return itemStackFromScreenSlot(*offhand), true
	}
	return models.ItemStack{}, false
}

// decodeLodestoneTracker extracts a minecraft:lodestone_tracker
// component's bound GlobalPos (if any) from stack's already-decoded
// component payloads - see GetHeldLodestoneTarget's own doc comment and
// lodestoneTrackerGoTypeName's for why this matches by decoded Go type
// name rather than by ItemComponent.Type.
func decodeLodestoneTracker(stack models.ItemStack) (dimension string, x, y, z int64, tracked, known bool) {
	for _, component := range stack.Components {
		if !isLodestoneTrackerData(component.Data) {
			continue
		}
		return parseLodestoneTrackerData(component.Data)
	}
	return "", 0, 0, 0, false, false
}

// isLodestoneTrackerData reports whether data is (a pointer to) some
// mc-protocol-go version package's own SlotComponentDataLodestoneTracker
// struct - see lodestoneTrackerGoTypeName's own doc comment.
func isLodestoneTrackerData(data any) bool {
	t := reflect.TypeOf(data)
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t != nil && t.Kind() == reflect.Struct && t.Name() == lodestoneTrackerGoTypeName
}

// parseLodestoneTrackerData reflects into data - whichever MC-version
// package's own basetypes.SlotComponentDataLodestoneTracker-shaped struct
// decoded this component - rather than a type switch, since the concrete
// Go type differs per version (mc-protocol-go generates one package per MC
// version), and even the inner GlobalPos-equivalent struct's own field
// names differ between versions (1.21.1's locally-defined global-position
// container names them Dimension/Position; 1.21.11's shared GlobalPos type
// names them DimensionName/Location) even though the outer wrapper's own
// field names (GlobalPosition, Tracked), models.Option[T]'s own field
// names (Has, Val), and the inner Position type's own field names (X, Y,
// Z) are all stable across every version checked. Positional field access
// (Field(0)/Field(1)) covers only the one place names vary, since the
// underlying protodef schema's field order (dimension-like name first,
// position second) is fixed regardless of what that field is named.
func parseLodestoneTrackerData(data any) (dimension string, x, y, z int64, tracked, known bool) {
	v := indirect(reflect.ValueOf(data))
	if v.Kind() != reflect.Struct {
		return "", 0, 0, 0, false, false
	}

	trackedField := v.FieldByName("Tracked")
	if trackedField.IsValid() && trackedField.Kind() == reflect.Bool {
		tracked = trackedField.Bool()
	}

	globalPos := v.FieldByName("GlobalPosition")
	if !globalPos.IsValid() {
		return "", 0, 0, 0, tracked, false
	}
	has := globalPos.FieldByName("Has")
	val := indirect(globalPos.FieldByName("Val"))
	if !has.IsValid() || has.Kind() != reflect.Bool || !has.Bool() {
		return "", 0, 0, 0, tracked, false
	}
	if val.Kind() != reflect.Struct || val.NumField() < 2 {
		return "", 0, 0, 0, tracked, false
	}

	dimensionField := val.Field(0)
	if dimensionField.Kind() != reflect.String {
		return "", 0, 0, 0, tracked, false
	}
	positionField := indirect(val.Field(1))
	if positionField.Kind() != reflect.Struct {
		return "", 0, 0, 0, tracked, false
	}
	xField, yField, zField := positionField.FieldByName("X"), positionField.FieldByName("Y"), positionField.FieldByName("Z")
	if !xField.IsValid() || !yField.IsValid() || !zField.IsValid() {
		return "", 0, 0, 0, tracked, false
	}
	return dimensionField.String(), xField.Int(), yField.Int(), zField.Int(), tracked, true
}

// indirect follows v through any number of pointer indirections, same
// helper shape used anywhere else in this codebase that walks a protocol
// library's own *T wrapping (e.g. models.Option[T].Val). Returns the zero
// Value if a pointer in the chain is nil.
func indirect(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return reflect.Value{}
		}
		v = v.Elem()
	}
	return v
}
