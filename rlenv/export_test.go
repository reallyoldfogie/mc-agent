package rlenv

// GoToTargetForTest exposes the resolved goto target (targetX/Y/Z) to the
// external rlenv_test package, for BeginSubgoalActivation's tests.
func (e *Environment) GoToTargetForTest() (x, y, z float64) {
	return e.targetX, e.targetY, e.targetZ
}

// StuckStepsForTest exposes Config.StuckTimeout's running count.
func (e *Environment) StuckStepsForTest() int {
	return e.stepsWithoutObservationChange
}

// MineSearchAnchorForTest exposes the buried-mining search anchor.
func (e *Environment) MineSearchAnchorForTest() (x, y, z float64) {
	return e.mineSearchAnchorX, e.mineSearchAnchorY, e.mineSearchAnchorZ
}

// BuriedExploreRadiusForTest exposes buriedExploreRadius.
func (e *Environment) BuriedExploreRadiusForTest() float64 {
	return e.buriedExploreRadius()
}
