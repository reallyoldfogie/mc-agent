package models

// SlotComponentNamer is implemented by every version's ContainerHandler:
// it maps a slot component type id - which differs between protocol
// versions - to its version-independent name ("damage", "enchantments",
// ...). Optional so test doubles of ContainerHandler need not implement
// it.
type SlotComponentNamer interface {
	SlotComponentName(typeID int32) (string, bool)
}
