package bartender

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"go.viam.com/rdk/components/arm"
	"go.viam.com/rdk/components/gripper"
	"go.viam.com/rdk/components/sensor"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/robot/framesystem"
	"go.viam.com/rdk/services/vision"
)

type Config struct {
	ArmName string `json:"arm_name"`
	// Optional second arm. When set, it is treated as a stationary obstacle in the frame system —
	// its real joint positions are seeded into planning, but no motion is ever issued to it.
	// Reserved for the upcoming linked two-arm moves.
	Arm2Name              string              `json:"arm2_name,omitempty"`
	GripperName           string              `json:"gripper_name"`
	PoseSwitcherNames     []string            `json:"pose_switcher_names"`
	HeldBottleGeometry    *HeldObjectGeometry `json:"held_bottle_geometry,omitempty"`
	ParkedBottleGeometry  *HeldObjectGeometry `json:"parked_bottle_geometry,omitempty"`
	HeldShakerGeometry    *HeldObjectGeometry `json:"held_shaker_geometry,omitempty"`
	HeldStirrerGeometry   *HeldObjectGeometry `json:"held_stirrer_geometry,omitempty"`
	OrderSensorName       string              `json:"order_sensor_name,omitempty"`
	SaveMotionRequestsDir string              `json:"save_motion_requests_dir,omitempty"`
	PourVelDegsPerSec     float64             `json:"pour_vel_degs_per_sec,omitempty"`
	PourAccDegsPerSec2    float64             `json:"pour_acc_degs_per_sec2,omitempty"`
	ServeVelDegsPerSec    float64             `json:"serve_vel_degs_per_sec,omitempty"`
	ServeAccDegsPerSec2   float64             `json:"serve_acc_degs_per_sec2,omitempty"`
	// Horizontal distance (mm) from the gripper to the bottle mouth while pouring, toward the side the
	// top of the bottle tips (default 100). Negative flips the side.
	PourMouthOffsetMM *float64 `json:"pour_mouth_offset_mm,omitempty"`
	MaxPourOffsetMM   float64  `json:"max_pour_offset_mm,omitempty"`
	// Switch holding the shaker and serve-approach/serve-tilt poses used by find_and_pour_from_shaker
	// (default "serving-glass-center").
	ServingStation string `json:"serving_station,omitempty"`
	// Vision service returning world-frame glass point clouds, e.g. viam:cocktail-bot:glass-finder on the wrist camera.
	GlassFinderName string `json:"glass_finder_name,omitempty"`
	// World z (mm) of the table surface (default 0); the search keeps the camera aimed where its glass-look view meets it.
	GlassTableZMM       float64   `json:"glass_table_z_mm,omitempty"`
	GlassSearchLowerMM  []float64 `json:"glass_search_lower_mm,omitempty"`
	GlassSearchPanDeg   []float64 `json:"glass_search_pan_deg,omitempty"`
	GlassSearchSettleMs int       `json:"glass_search_settle_ms,omitempty"`
	// Detections whose centroids are closer than this in x, y count as one glass (default 50).
	GlassMinSeparationMM   float64           `json:"glass_min_separation_mm,omitempty"`
	DataDir                string            `json:"data_dir,omitempty"`
	PickupObstacles        map[string]string `json:"pickup_obstacles,omitempty"`
	RecipeDefaults         *RecipeDefaults   `json:"recipe_defaults,omitempty"`
	Glasses                []Glass           `json:"glasses,omitempty"`
	DefaultGlassObstacle   string            `json:"default_glass_obstacle,omitempty"`
	PourIntoShakerDwellMs  int               `json:"pour_into_shaker_dwell_ms,omitempty"`
	MixerProtectorObstacle string            `json:"mixer_protector_obstacle,omitempty"`
	// Switch powering the mixer (e.g. a smart plug); mix turns it on only while the shaker is
	// seated. Empty leaves the mixer to be switched by hand.
	MixerPowerSwitchName     string   `json:"mixer_power_switch_name,omitempty"`
	BottlesProtectorObstacle string   `json:"bottles_protector_obstacle,omitempty"`
	IceProtectorObstacle     string   `json:"ice_protector_obstacle,omitempty"`
	SlotNames                []string `json:"slot_names,omitempty"`
	ParkingSwitchName        string   `json:"parking_switch_name,omitempty"`
	LoadingSpotSwitchName    string   `json:"loading_spot_switch_name,omitempty"`
	// The hand strainer, which rides on the shaker from strainer-seat until it is back on its mount.
	StrainerObstacle string `json:"strainer_obstacle,omitempty"`
	// Only the carried strainer may touch the mount, while it seats into or leaves it.
	StrainerMountObstacle string `json:"strainer_mount_obstacle,omitempty"`
	// Arm, gripper, shaker and strainer may enter the shield only on the strainer-* moves.
	StrainerMountShieldObstacle string `json:"strainer_mount_shield_obstacle,omitempty"`
	// Incoming webhook URL for order outcome alerts; empty disables.
	SlackWebhookURL string `json:"slack_webhook_url,omitempty"`
	// Viam machine id; when set, failure alerts include a deep-link to app.viam.com machine logs.
	MachineID      string          `json:"machine_id,omitempty"`
	ShakerCleaning *ShakerCleaning `json:"shaker_cleaning,omitempty"`
	// Pourer oz (string key, e.g. "1.5") → dwell ms at the tilt; sizes not listed use pour_into_shaker_dwell_ms.
	PourDwellMsByPourerOz map[string]int `json:"pour_dwell_ms_by_pourer_oz,omitempty"`
	Fridge                *Fridge        `json:"fridge,omitempty"`
	PourScale             *PourScale     `json:"pour_scale,omitempty"`
}

// PourScale turns bottle pours into closed-loop pours: the bartender watches a load cell under the
// vessel while the bottle is tilted and brings it upright once the target weight has arrived.
// Scales must report "weight" in grams. A vessel with no scale gets timed pours.
type PourScale struct {
	ShakerSensorName string `json:"shaker_sensor_name,omitempty"`
	// Scale under the serving glass, for glasses that name no scale of their own.
	GlassSensorName string `json:"glass_sensor_name,omitempty"`
	// Weight of one fluid oz (default 28, an 80-proof spirit).
	GramsPerOz             float64            `json:"grams_per_oz,omitempty"`
	GramsPerOzByIngredient map[string]float64 `json:"grams_per_oz_by_ingredient,omitempty"`
	// Grams short of the target at which the bottle starts back upright, to cover what still
	// flows while it un-tilts (default 0).
	StopEarlyG float64 `json:"stop_early_g,omitempty"`
	// A settled shortfall larger than this gets another tilt (default 2).
	ToleranceG float64 `json:"tolerance_g,omitempty"`
	// A tilt ends once the weight has stopped rising for this long (default 1500).
	StallMs int `json:"stall_ms,omitempty"`
	// Wait after the bottle is upright before the settled reading (default 500).
	SettleMs  int `json:"settle_ms,omitempty"`
	MaxTiltMs int `json:"max_tilt_ms,omitempty"`
	MaxTilts  int `json:"max_tilts,omitempty"`
}

const (
	defaultGramsPerOz      = 28.0
	defaultPourToleranceG  = 2.0
	defaultPourStallMs     = 1500
	defaultPourSettleMs    = 500
	defaultPourMaxTiltMs   = 15000
	defaultPourMaxTilts    = 8
	pourScaleConfigSection = "pour_scale"
)

func (p *PourScale) validate(path string) error {
	if p == nil {
		return nil
	}
	path += "." + pourScaleConfigSection
	if p.GramsPerOz < 0 {
		return errors.New(path + ": grams_per_oz must be > 0 if set")
	}
	for ing, g := range p.GramsPerOzByIngredient {
		if g <= 0 {
			return fmt.Errorf("%s: grams_per_oz_by_ingredient[%q] must be > 0", path, ing)
		}
	}
	if p.StopEarlyG < 0 {
		return errors.New(path + ": stop_early_g must be >= 0")
	}
	if p.ToleranceG < 0 {
		return errors.New(path + ": tolerance_g must be > 0 if set")
	}
	if p.StallMs < 0 || p.SettleMs < 0 || p.MaxTiltMs < 0 || p.MaxTilts < 0 {
		return errors.New(path + ": stall_ms, settle_ms, max_tilt_ms and max_tilts must be > 0 if set")
	}
	return nil
}

func (p *PourScale) gramsPerOz(ingredient string) float64 {
	if p != nil {
		if g, ok := p.GramsPerOzByIngredient[ingredient]; ok {
			return g
		}
		if p.GramsPerOz > 0 {
			return p.GramsPerOz
		}
	}
	return defaultGramsPerOz
}

func (p *PourScale) params() pourParams {
	out := pourParams{
		toleranceG: defaultPourToleranceG,
		stall:      defaultPourStallMs * time.Millisecond,
		settle:     defaultPourSettleMs * time.Millisecond,
		maxTilt:    defaultPourMaxTiltMs * time.Millisecond,
		maxTilts:   defaultPourMaxTilts,
	}
	if p == nil {
		return out
	}
	out.stopEarlyG = p.StopEarlyG
	if p.ToleranceG > 0 {
		out.toleranceG = p.ToleranceG
	}
	if p.StallMs > 0 {
		out.stall = time.Duration(p.StallMs) * time.Millisecond
	}
	if p.SettleMs > 0 {
		out.settle = time.Duration(p.SettleMs) * time.Millisecond
	}
	if p.MaxTiltMs > 0 {
		out.maxTilt = time.Duration(p.MaxTiltMs) * time.Millisecond
	}
	if p.MaxTilts > 0 {
		out.maxTilts = p.MaxTilts
	}
	return out
}

func (c *Config) shakerScaleName() string {
	if c == nil || c.PourScale == nil {
		return ""
	}
	return c.PourScale.ShakerSensorName
}

// glassScaleName is the scale under glass's spot; a nil glass, or one naming no scale, uses the default.
func (c *Config) glassScaleName(glass *Glass) string {
	if glass != nil && glass.Scale != "" {
		return glass.Scale
	}
	if c == nil || c.PourScale == nil {
		return ""
	}
	return c.PourScale.GlassSensorName
}

// pourScaleNames lists every scale sensor the config names, sorted.
func (c *Config) pourScaleNames() []string {
	seen := map[string]bool{}
	for _, name := range []string{c.shakerScaleName(), c.glassScaleName(nil)} {
		if name != "" {
			seen[name] = true
		}
	}
	for _, g := range c.Glasses {
		if g.Scale != "" {
			seen[g.Scale] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ShakerCleaning is the v1 feature flag for rinsing the shaker on the cleaner
// after make_cocktail serves it.
type ShakerCleaning struct {
	Enabled         bool   `json:"enabled"`
	Station         string `json:"station,omitempty"`
	DwellMs         int    `json:"dwell_ms,omitempty"`
	Obstacle        string `json:"obstacle,omitempty"`
	PowerSwitchName string `json:"power_switch_name,omitempty"`
	// Pause after pressing the shaker onto the cleaner before turning cleaner power on.
	PowerOnDelayMs int `json:"power_on_delay_ms,omitempty"`
	// Pause after cutting cleaner power before lifting the shaker, so water can drip off.
	DrainMs int `json:"drain_ms,omitempty"`
	// Held shaker cylinder for the cleaner's lower grip; defaults to held_shaker_geometry.
	HeldShakerGeometry *HeldObjectGeometry `json:"held_shaker_geometry,omitempty"`
}

func (s *ShakerCleaning) enabled() bool {
	return s != nil && s.Enabled
}

type RecipeDefaults struct {
	ShakerSource string `json:"shaker_source,omitempty"`
	IceStation   string `json:"ice_station,omitempty"`
	MixerStation string `json:"mixer_station,omitempty"`
	StrainFlow   string `json:"strain_flow,omitempty"`
	ServeStation string `json:"serve_station,omitempty"`
	IceDwellMs   int    `json:"ice_dwell_ms,omitempty"`
	MixDwellMs   int    `json:"mix_dwell_ms,omitempty"`
	StirStation  string `json:"stir_station,omitempty"`
	StirDwellMs  int    `json:"stir_dwell_ms,omitempty"`
	ServeMs      int    `json:"serve_ms,omitempty"`
	StrainDumpMs int    `json:"strain_dump_ms,omitempty"`
}

func (c *Config) Validate(path string) ([]string, []string, error) {
	if c.ArmName == "" {
		return nil, nil, errors.New(path + ": arm_name is required")
	}
	if c.GripperName == "" {
		return nil, nil, errors.New(path + ": gripper_name is required")
	}
	if len(c.PoseSwitcherNames) == 0 {
		return nil, nil, errors.New(path + ": pose_switcher_names must list at least one switch")
	}
	if err := c.HeldBottleGeometry.Validate(path + ".held_bottle_geometry"); err != nil {
		return nil, nil, err
	}
	if err := c.ParkedBottleGeometry.Validate(path + ".parked_bottle_geometry"); err != nil {
		return nil, nil, err
	}
	if err := c.HeldShakerGeometry.Validate(path + ".held_shaker_geometry"); err != nil {
		return nil, nil, err
	}
	if err := c.HeldStirrerGeometry.Validate(path + ".held_stirrer_geometry"); err != nil {
		return nil, nil, err
	}
	if c.PourVelDegsPerSec < 0 {
		return nil, nil, errors.New(path + ": pour_vel_degs_per_sec must be > 0 if set")
	}
	if c.PourAccDegsPerSec2 < 0 {
		return nil, nil, errors.New(path + ": pour_acc_degs_per_sec2 must be > 0 if set")
	}
	if c.ServeVelDegsPerSec < 0 {
		return nil, nil, errors.New(path + ": serve_vel_degs_per_sec must be > 0 if set")
	}
	if c.ServeAccDegsPerSec2 < 0 {
		return nil, nil, errors.New(path + ": serve_acc_degs_per_sec2 must be > 0 if set")
	}
	if _, err := parsePourDwells(c.PourDwellMsByPourerOz); err != nil {
		return nil, nil, fmt.Errorf("%s: pour_dwell_ms_by_pourer_oz: %w", path, err)
	}
	if err := c.PourScale.validate(path); err != nil {
		return nil, nil, err
	}
	if c.MaxPourOffsetMM < 0 {
		return nil, nil, errors.New(path + ": max_pour_offset_mm must be > 0 if set")
	}
	if c.GlassMinSeparationMM < 0 {
		return nil, nil, errors.New(path + ": glass_min_separation_mm must be >= 0")
	}
	if c.GlassSearchSettleMs < 0 {
		return nil, nil, errors.New(path + ": glass_search_settle_ms must be >= 0")
	}
	for _, l := range c.GlassSearchLowerMM {
		if l < 0 {
			return nil, nil, errors.New(path + ": glass_search_lower_mm entries must be >= 0 (mm below glass-look)")
		}
	}
	switcherSet := make(map[string]struct{}, len(c.PoseSwitcherNames))
	for _, n := range c.PoseSwitcherNames {
		switcherSet[n] = struct{}{}
	}
	seenSlot := make(map[string]struct{}, len(c.SlotNames))
	for _, slot := range c.SlotNames {
		if slot == "" {
			return nil, nil, errors.New(path + ": slot_names contains an empty entry")
		}
		if _, dup := seenSlot[slot]; dup {
			return nil, nil, fmt.Errorf("%s: slot_names has duplicate %q", path, slot)
		}
		if _, ok := switcherSet[slot]; !ok {
			return nil, nil, fmt.Errorf("%s: slot_names[%q] is not in pose_switcher_names", path, slot)
		}
		seenSlot[slot] = struct{}{}
	}
	if err := validateGlasses(path, c.Glasses, switcherSet); err != nil {
		return nil, nil, err
	}
	if sc := c.ShakerCleaning; sc != nil {
		if err := sc.HeldShakerGeometry.Validate(path + ".shaker_cleaning.held_shaker_geometry"); err != nil {
			return nil, nil, err
		}
	}
	if sc := c.ShakerCleaning; sc.enabled() {
		if sc.Station == "" {
			return nil, nil, errors.New(path + ": shaker_cleaning.station is required when enabled")
		}
		if _, ok := switcherSet[sc.Station]; !ok {
			return nil, nil, fmt.Errorf("%s: shaker_cleaning.station %q is not in pose_switcher_names", path, sc.Station)
		}
		if sc.DwellMs < 0 {
			return nil, nil, errors.New(path + ": shaker_cleaning.dwell_ms must be >= 0")
		}
		if sc.PowerOnDelayMs < 0 {
			return nil, nil, errors.New(path + ": shaker_cleaning.power_on_delay_ms must be >= 0")
		}
		if sc.DrainMs < 0 {
			return nil, nil, errors.New(path + ": shaker_cleaning.drain_ms must be >= 0")
		}
	}
	if c.Fridge != nil {
		if err := c.Fridge.validate(path+".fridge", switcherSet, seenSlot); err != nil {
			return nil, nil, err
		}
	}
	deps := []string{
		framesystem.PublicServiceName.String(),
		arm.Named(c.ArmName).String(),
		gripper.Named(c.GripperName).String(),
	}
	if c.Arm2Name != "" {
		deps = append(deps, arm.Named(c.Arm2Name).String())
	}
	for _, name := range c.PoseSwitcherNames {
		if name == "" {
			return nil, nil, errors.New(path + ": pose_switcher_names contains an empty entry")
		}
		deps = append(deps, toggleswitch.Named(name).String())
	}
	if c.MixerPowerSwitchName != "" {
		deps = append(deps, toggleswitch.Named(c.MixerPowerSwitchName).String())
	}
	if sc := c.ShakerCleaning; sc != nil && sc.PowerSwitchName != "" {
		deps = append(deps, toggleswitch.Named(sc.PowerSwitchName).String())
	}
	for _, name := range c.glassObstacleNames() {
		deps = append(deps, gripper.Named(name).String())
	}
	if c.Fridge != nil {
		deps = append(deps, gripper.Named(c.Fridge.DoorObstacle).String())
	}

	var optional []string
	if c.OrderSensorName != "" {
		optional = append(optional, sensor.Named(c.OrderSensorName).String())
	}
	if c.GlassFinderName != "" {
		optional = append(optional, vision.Named(c.GlassFinderName).String())
	}
	for _, name := range c.pourScaleNames() {
		optional = append(optional, sensor.Named(name).String())
	}
	return deps, optional, nil
}

func (c *Config) dataDir() string {
	if c.DataDir != "" {
		return c.DataDir
	}
	return os.Getenv("VIAM_MODULE_DATA")
}

func (c *Config) pourMouthOffsetMM() float64 {
	if c.PourMouthOffsetMM == nil {
		return defaultPourMouthOffsetMM
	}
	return *c.PourMouthOffsetMM
}

func (c *Config) servingStation() string {
	if c.ServingStation == "" {
		return defaultServingStation
	}
	return c.ServingStation
}

func (c *Config) maxPourOffsetMM() float64 {
	if c.MaxPourOffsetMM == 0 {
		return defaultMaxPourOffsetMM
	}
	return c.MaxPourOffsetMM
}

func (c *Config) glassSearchLowerMM() []float64 {
	if len(c.GlassSearchLowerMM) == 0 {
		return defaultGlassSearchLowerMM
	}
	return c.GlassSearchLowerMM
}

func (c *Config) glassSearchPanDeg() []float64 {
	if len(c.GlassSearchPanDeg) == 0 {
		return defaultGlassSearchPanDeg
	}
	return c.GlassSearchPanDeg
}

func (c *Config) glassMinSeparationMM() float64 {
	if c.GlassMinSeparationMM == 0 {
		return defaultGlassMinSeparationMM
	}
	return c.GlassMinSeparationMM
}

func (c *Config) glassSearchSettleMs() int {
	if c.GlassSearchSettleMs == 0 {
		return defaultGlassSearchSettleMs
	}
	return c.GlassSearchSettleMs
}

func (d *RecipeDefaults) stirStation() string {
	if d.StirStation == "" {
		return defaultStirStation
	}
	return d.StirStation
}

func (d *RecipeDefaults) stirDwellMs() int {
	if d.StirDwellMs == 0 {
		return d.MixDwellMs
	}
	return d.StirDwellMs
}
