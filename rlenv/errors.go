package rlenv

import "errors"

var (
	errArrivalThreshold                = errors.New("rlenv: ArrivalThreshold must be > 0")
	errTimePenalty                     = errors.New("rlenv: TimePenalty must not be negative")
	errBuriedReward                    = errors.New("rlenv: BuriedDigBonus, BuriedDigBonusCap and BuriedMineSuccessBonus must not be negative")
	errChainSeedRequiresChainSeedAgent = errors.New("rlenv: a chain episode needs an agent implementing ChainSeedAgent (and FarSeedAgent)")
	errChainStage                      = errors.New("rlenv: Config.ChainStage must be 0 (off) or 1-4")
	errStepTimeout                     = errors.New("rlenv: StepTimeout must be > 0")
	errNilAgent                        = errors.New("rlenv: agent must not be nil")
	errNilRegistry                     = errors.New("rlenv: registry must not be nil")
	errPositionUnknown                 = errors.New("rlenv: agent position not yet initialized")
	errSeederRequiresSeedAgent         = errors.New("rlenv: Config.Seeder is set but agent does not implement SeedAgent")
	errFarSeedRequiresFarSeedAgent     = errors.New("rlenv: a go-there-then-mine/craft episode was posed but agent does not implement FarSeedAgent")
	errResetOriginRequiresResetAgent   = errors.New("rlenv: Config.ResetOrigin is set but agent does not implement ResetAgent")
	errResetOriginNotANumber           = errors.New(`rlenv: Config.ResetOrigin has a coordinate that is not a number (a reset_origin Y of "#" must be replaced with the detected ground height before the environment is built)`)
	errNoWorldEditsConflict            = errors.New("rlenv: Config.NoWorldEdits is set alongside settings that edit the world")
	errNoWorldEditsResetOrigin         = errors.New("rlenv: Config.NoWorldEdits is set but this episode's TaskSelector override sets a ResetOrigin")
)
