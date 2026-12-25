package versions

import (
	"testing"

	v1_21_1 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_1"
	v1_21_10 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_10"
	v1_21_11 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_11"
	v1_21_2 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_2"
	v1_21_3 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_3"
	v1_21_4 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_4"
	v1_21_5 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_5"
	v1_21_6 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_6"
	v1_21_7 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_7"
	v1_21_8 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_8"
	v1_21_9 "github.com/reallyoldfogie/mc-agent/handler_versions/v1_21_9"
	v26_1 "github.com/reallyoldfogie/mc-agent/handler_versions/v26_1"
	"github.com/reallyoldfogie/mc-agent/models"
)

// TestEverySupportedVersionNamesSlotComponents: inventory observation
// (inventoryobs) decodes slot components by name, so every version's
// container handler must implement models.SlotComponentNamer and know
// the components it reads.
func TestEverySupportedVersionNamesSlotComponents(t *testing.T) {
	for _, tt := range []struct {
		version string
		handler models.VersionHandler
	}{
		{"1.21.1", v1_21_1.NewHandler(nil, nil)},
		{"1.21.2", v1_21_2.NewHandler(nil, nil)},
		{"1.21.3", v1_21_3.NewHandler(nil, nil)},
		{"1.21.4", v1_21_4.NewHandler(nil, nil)},
		{"1.21.5", v1_21_5.NewHandler(nil, nil)},
		{"1.21.6", v1_21_6.NewHandler(nil, nil)},
		{"1.21.7", v1_21_7.NewHandler(nil, nil)},
		{"1.21.8", v1_21_8.NewHandler(nil, nil)},
		{"1.21.9", v1_21_9.NewHandler(nil, nil)},
		{"1.21.10", v1_21_10.NewHandler(nil, nil)},
		{"1.21.11", v1_21_11.NewHandler(nil, nil)},
		{"26.1", v26_1.NewHandler(nil, nil)},
	} {
		namer, ok := tt.handler.Play().Containers().(models.SlotComponentNamer)
		if !ok {
			t.Fatalf("%s: container handler does not implement models.SlotComponentNamer", tt.version)
		}
		found := map[string]bool{}
		for id := int32(0); id < 256; id++ {
			if name, ok := namer.SlotComponentName(id); ok {
				found[name] = true
			}
		}
		for _, want := range []string{"damage", "max_damage", "enchantments", "stored_enchantments", "max_stack_size"} {
			if !found[want] {
				t.Errorf("%s: no slot component type named %q", tt.version, want)
			}
		}
	}
}
