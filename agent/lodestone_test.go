package agent

import (
	"testing"

	"github.com/reallyoldfogie/mc-agent/models"
	"github.com/stretchr/testify/require"
)

// SlotComponentDataLodestoneTracker, declared with exactly this name (see
// isLodestoneTrackerData/lodestoneTrackerGoTypeName's own doc comment for
// why the name itself is the discriminator decodeLodestoneTracker uses),
// stands in for whichever real mc-protocol-go version package's own
// identically-named generated type actually decoded a real
// minecraft:lodestone_tracker component - shaped like 1.21.11's own real
// type for these decodeLodestoneTracker-level tests (which exercise the
// component-discovery step, not the per-version field-name variance the
// parseLodestoneTrackerData-level fake*V1/V11 types below exist for).
type SlotComponentDataLodestoneTracker struct {
	GlobalPosition fakeOptionV11
	Tracked        protocol_models_Boolean
}

// fakePositionV1 mirrors every checked mc-protocol-go version's own
// Position struct shape (data/<version>/basetypes/misc_types.go) - X, Y, Z
// int64 fields, confirmed stable across 1.21.1 through 1.21.11.
type fakePositionV1 struct {
	X int64
	Z int64
	Y int64
}

// fakeGlobalPositionV1 mirrors 1.21.1/1.21.2's locally-defined
// SlotComponentDataLodestoneTrackerGlobalPosition - Dimension/Position
// field names, dimension-string-then-position field order.
type fakeGlobalPositionV1 struct {
	Dimension string
	Position  fakePositionV1
}

// fakeOptionV1 mirrors mc-protocol-go's models.Option[T] - Has/Val field
// names, stable regardless of T.
type fakeOptionV1 struct {
	Has protocol_models_Boolean
	Val *fakeGlobalPositionV1
}

// fakeLodestoneTrackerDataV1 mirrors 1.21.1/1.21.2's own
// SlotComponentDataLodestoneTracker shape.
type fakeLodestoneTrackerDataV1 struct {
	GlobalPosition fakeOptionV1
	Tracked        protocol_models_Boolean
}

// fakeGlobalPositionV11 mirrors 1.21.11's shared GlobalPos type -
// DimensionName/Location field names (different names than the V1 shape
// above), same dimension-then-position field order.
type fakeGlobalPositionV11 struct {
	DimensionName string
	Location      fakePositionV1
}

type fakeOptionV11 struct {
	Has protocol_models_Boolean
	Val *fakeGlobalPositionV11
}

// fakeLodestoneTrackerDataV11 mirrors 1.21.11's own
// SlotComponentDataLodestoneTracker shape - same outer field names
// (GlobalPosition, Tracked) as the V1 shape, deliberately different inner
// global-position field names, confirming parseLodestoneTrackerData's
// positional (not name-based) handling of that one variable pair.
type fakeLodestoneTrackerDataV11 struct {
	GlobalPosition fakeOptionV11
	Tracked        protocol_models_Boolean
}

// protocol_models_Boolean is a local stand-in for go-mc's pk.Boolean
// (type Boolean bool) - using the real type would pull a direct
// Tnze/go-mc dependency into this test for no benefit, since
// parseLodestoneTrackerData only relies on reflect.Kind() == Bool, which
// any bool-kinded named type satisfies identically.
type protocol_models_Boolean bool

func TestParseLodestoneTrackerData_V1StyleBoundTarget(t *testing.T) {
	data := fakeLodestoneTrackerDataV1{
		GlobalPosition: fakeOptionV1{
			Has: true,
			Val: &fakeGlobalPositionV1{
				Dimension: "minecraft:overworld",
				Position:  fakePositionV1{X: 100, Y: 64, Z: -200},
			},
		},
		Tracked: true,
	}
	dimension, x, y, z, tracked, known := parseLodestoneTrackerData(data)
	require.True(t, known)
	require.True(t, tracked)
	require.Equal(t, "minecraft:overworld", dimension)
	require.Equal(t, int64(100), x)
	require.Equal(t, int64(64), y)
	require.Equal(t, int64(-200), z)
}

func TestParseLodestoneTrackerData_V11StyleBoundTarget(t *testing.T) {
	data := fakeLodestoneTrackerDataV11{
		GlobalPosition: fakeOptionV11{
			Has: true,
			Val: &fakeGlobalPositionV11{
				DimensionName: "minecraft:the_nether",
				Location:      fakePositionV1{X: 5, Y: 70, Z: 10},
			},
		},
		Tracked: true,
	}
	dimension, x, y, z, tracked, known := parseLodestoneTrackerData(data)
	require.True(t, known)
	require.True(t, tracked)
	require.Equal(t, "minecraft:the_nether", dimension)
	require.Equal(t, int64(5), x)
	require.Equal(t, int64(70), y)
	require.Equal(t, int64(10), z)
}

func TestParseLodestoneTrackerData_UnboundCompassHasNoTarget(t *testing.T) {
	data := fakeLodestoneTrackerDataV11{
		GlobalPosition: fakeOptionV11{Has: false, Val: nil},
		Tracked:        false,
	}
	_, _, _, _, tracked, known := parseLodestoneTrackerData(data)
	require.False(t, known, "Has=false must report known=false, not a zero-value target")
	require.False(t, tracked)
}

func TestParseLodestoneTrackerData_TrackedIsCarriedThroughIndependentlyOfKnown(t *testing.T) {
	// Tracked and the bound-target bit (Has) are the component's own two
	// separate fields per the plan's own "target.dimension/target.pos/
	// tracked" framing - this pins that parseLodestoneTrackerData doesn't
	// collapse one into the other.
	data := fakeLodestoneTrackerDataV1{
		GlobalPosition: fakeOptionV1{
			Has: true,
			Val: &fakeGlobalPositionV1{Dimension: "minecraft:overworld", Position: fakePositionV1{X: 1, Y: 2, Z: 3}},
		},
		Tracked: false,
	}
	_, _, _, _, tracked, known := parseLodestoneTrackerData(data)
	require.True(t, known)
	require.False(t, tracked, "tracked must surface the component's own field value, not be inferred from known")
}

func TestParseLodestoneTrackerData_WrongShapedDataDoesNotPanic(t *testing.T) {
	for _, data := range []any{nil, 42, "not a component", struct{ Foo int }{Foo: 1}} {
		dimension, x, y, z, tracked, known := parseLodestoneTrackerData(data)
		require.False(t, known)
		require.False(t, tracked)
		require.Equal(t, "", dimension)
		require.Zero(t, x)
		require.Zero(t, y)
		require.Zero(t, z)
	}
}

// TestDecodeLodestoneTracker_FindsNamedComponentAmongOthers covers
// decodeLodestoneTracker's own per-stack dispatch responsibility (as
// opposed to parseLodestoneTrackerData's per-component decode, covered
// above): given a models.ItemStack with several unrelated components
// plus a real SlotComponentDataLodestoneTracker-shaped one, only the
// matching one is decoded - matched by decoded Go type name, not by
// ItemComponent.Type (see isLodestoneTrackerData's own doc comment for
// why: that numeric ID is not matched against here at all, deliberately,
// since it's a live-confirmed-unreliable discriminator for this
// component specifically).
func TestDecodeLodestoneTracker_FindsNamedComponentAmongOthers(t *testing.T) {
	stack := models.ItemStack{
		ItemID: 1,
		Count:  1,
		Components: []models.ItemComponent{
			{Type: 999, Data: int32(0)},
			{
				Type: 65,
				Data: SlotComponentDataLodestoneTracker{
					GlobalPosition: fakeOptionV11{
						Has: true,
						Val: &fakeGlobalPositionV11{DimensionName: "minecraft:overworld", Location: fakePositionV1{X: 7, Y: 8, Z: 9}},
					},
					Tracked: true,
				},
			},
		},
	}

	dimension, x, y, z, tracked, known := decodeLodestoneTracker(stack)
	require.True(t, known)
	require.True(t, tracked)
	require.Equal(t, "minecraft:overworld", dimension)
	require.Equal(t, int64(7), x)
	require.Equal(t, int64(8), y)
	require.Equal(t, int64(9), z)
}

func TestDecodeLodestoneTracker_NoMatchingComponentReportsUnknown(t *testing.T) {
	stack := models.ItemStack{
		ItemID:     1,
		Count:      1,
		Components: []models.ItemComponent{{Type: 999, Data: int32(0)}},
	}
	_, _, _, _, _, known := decodeLodestoneTracker(stack)
	require.False(t, known)
}
