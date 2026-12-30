package config

import (
	"encoding/json"
	"math"
	"testing"
)

func TestOrigin_UnmarshalNumbers(t *testing.T) {
	var o Origin
	if err := json.Unmarshal([]byte(`[22, 0, -54.5]`), &o); err != nil {
		t.Fatal(err)
	}
	if o != (Origin{22, 0, -54.5}) || o.SurfaceY() {
		t.Fatalf("got %v (SurfaceY=%v)", o, o.SurfaceY())
	}
}

func TestOrigin_UnmarshalSurfaceMarkerForY(t *testing.T) {
	var o Origin
	if err := json.Unmarshal([]byte(`[22, "#", -54]`), &o); err != nil {
		t.Fatal(err)
	}
	if !o.SurfaceY() || o[0] != 22 || o[2] != -54 {
		t.Fatalf("got %v, want X/Z kept and Y unresolved", o)
	}
	if r := o.WithY(60); r != (Origin{22, 60, -54}) || r.SurfaceY() {
		t.Fatalf("WithY(60) = %v", r)
	}
}

func TestOrigin_RejectsMarkerOutsideYAndBadShapes(t *testing.T) {
	for _, in := range []string{`["#", 0, 0]`, `[0, 0, "#"]`, `[0, "x", 0]`, `[1, 2]`, `[1, 2, 3, 4]`, `"#"`} {
		var o Origin
		if err := json.Unmarshal([]byte(in), &o); err == nil {
			t.Errorf("%s: want an error, got %v", in, o)
		}
	}
}

func TestOrigin_MarshalRoundTripsTheMarker(t *testing.T) {
	b, err := json.Marshal(Origin{22, math.NaN(), -54})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `[22,"#",-54]` {
		t.Fatalf("marshal = %s", b)
	}
	b, err = json.Marshal(Origin{22, 60, -54})
	if err != nil || string(b) != `[22,60,-54]` {
		t.Fatalf("marshal = %s, %v", b, err)
	}
}

func TestLoad_ResetOriginSurfaceY(t *testing.T) {
	var s Settings
	if err := json.Unmarshal([]byte(`{"env":{"use_reset_origin":true,"reset_origin":[22,"#",-54]}}`), &s); err != nil {
		t.Fatal(err)
	}
	if !s.Env.ResetOrigin.SurfaceY() {
		t.Fatalf("reset_origin = %v, want an unresolved Y", s.Env.ResetOrigin)
	}
	cfg := s.Env.ToRlenvConfig()
	if cfg.ResetOrigin == nil || !math.IsNaN(cfg.ResetOrigin[1]) {
		t.Fatalf("ToRlenvConfig ResetOrigin = %v, want NaN Y passed through for rlenv.New to refuse", cfg.ResetOrigin)
	}
	if _, err := json.Marshal(s); err != nil {
		t.Fatalf("Settings with an unresolved reset_origin must still marshal: %v", err)
	}
}
