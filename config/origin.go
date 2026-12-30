package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// SurfaceYMarker is the JSON value that, in place of an Origin's Y, asks
// for the world's ground height at the origin's X/Z: [22, "#", -54].
// Changing a superflat world's layers then needs no config change.
const SurfaceYMarker = "#"

// Origin is a block position in a config file whose Y may be left for the
// caller to detect from the world (SurfaceYMarker). An unresolved Y is NaN
// in memory; callers resolve it with WithY before using the position.
type Origin [3]float64

// SurfaceY reports whether Y was given as SurfaceYMarker and is still
// unresolved.
func (o Origin) SurfaceY() bool { return math.IsNaN(o[1]) }

// WithY returns o with Y set to y.
func (o Origin) WithY(y float64) Origin {
	o[1] = y
	return o
}

// UnmarshalJSON accepts three numbers, or SurfaceYMarker in place of Y.
func (o *Origin) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("origin: want [x, y, z]: %w", err)
	}
	if len(raw) != 3 {
		return fmt.Errorf("origin: want 3 coordinates [x, y, z], got %d", len(raw))
	}
	var out Origin
	for i, r := range raw {
		if i == 1 && bytes.Equal(bytes.TrimSpace(r), []byte(`"`+SurfaceYMarker+`"`)) {
			out[i] = math.NaN()
			continue
		}
		if err := json.Unmarshal(r, &out[i]); err != nil {
			return fmt.Errorf("origin: coordinate %d must be a number%s: %w", i, surfaceYHint(i), err)
		}
	}
	*o = out
	return nil
}

func surfaceYHint(i int) string {
	if i == 1 {
		return ` or "` + SurfaceYMarker + `"`
	}
	return ""
}

// MarshalJSON writes an unresolved Y back as SurfaceYMarker (encoding/json
// can't write NaN).
func (o Origin) MarshalJSON() ([]byte, error) {
	if o.SurfaceY() {
		return []byte(fmt.Sprintf("[%s,%q,%s]", formatCoord(o[0]), SurfaceYMarker, formatCoord(o[2]))), nil
	}
	return json.Marshal([3]float64(o))
}

func formatCoord(v float64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
