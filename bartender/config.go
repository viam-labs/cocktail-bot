package bartender

import (
	"errors"
	"fmt"
	"os"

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
	Arm2Name string `json:"arm2_name,omitempty"`
	// Gripper mounted on arm-2. Required when arm2_held_strainer_geometry is set so the strainer
	// obstacle has a frame to hang off.
	Arm2GripperName string `json:"arm2_gripper_name,omitempty"`
	// Geometry of the strainer rigidly held on arm-2's gripper. When set, attached to arm2_gripper_name
	// at service init so the planner avoids it on every move. Short-term the strainer is always held;
	// a later pickup/place path will swap in attach/detach calls.
	Arm2HeldStrainerGeometry *HeldObjectGeometry `json:"arm2_held_strainer_geometry,omitempty"`
	// Switcher holding the poses the strainer-holding arm-2 moves through for the strainer-during-pour feature
	// (pour-strainer-home, pour-strainer-over-shaker, pour-strainer-on-shaker). component_name must be arm2_name.
	// When set together with arm2_name and shaker_strainer_offset, serveFromShakerAt caps the shaker with the
	// strainer before the pour tilt and lifts it off afterward. Empty disables the feature.
	PourStrainerSwitchName string `json:"pour_strainer_switch_name,omitempty"`
	// Offset of arm-2's end-effector relative to arm-1's end-effector while the strainer is seated on the shaker.
	// Measured once with arm-1 at serve-approach and arm-2 at pour-strainer-on-shaker. Required when
	// pour_strainer_switch_name is set.
	ShakerStrainerOffset  *StrainerOffset     `json:"shaker_strainer_offset,omitempty"`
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
	// Optional two-arm shaking feature. When enabled, the two_arm_shake DoCommand (and later
	// make_cocktail, when wired up) uses arm-2 to cap arm-1's brew shaker and both arms stroke
	// up/down synchronously instead of the mixer. Standalone-DoCommand only for now.
	TwoArmShake *TwoArmShake `json:"two_arm_shake,omitempty"`
}

// StrainerOffset is the pose6 offset of arm-2's end-effector relative to arm-1's end-effector
// while the strainer sits seated on the shaker during the pour tilt.
type StrainerOffset struct {
	XMM      float64 `json:"x_mm"`
	YMM      float64 `json:"y_mm"`
	ZMM      float64 `json:"z_mm"`
	OX       float64 `json:"o_x"`
	OY       float64 `json:"o_y"`
	OZ       float64 `json:"o_z"`
	ThetaDeg float64 `json:"theta_deg"`
	// PositionToleranceMM is the slack the relative-pose constraint allows during planning and execution.
	PositionToleranceMM float64 `json:"position_tolerance_mm,omitempty"`
	// OrientationToleranceDegs is the orientation slack for the same constraint.
	OrientationToleranceDegs float64 `json:"orientation_tolerance_degs,omitempty"`
	// OverShakerLiftMM is the vertical gap (world +Z) between the strainer seated on the shaker
	// and the strainer hovering just above it. Arm-2 descends OverShakerLiftMM at the end of
	// strainerArmCapShaker and lifts the same amount at the start of strainerArmReleaseAndHome.
	// Default is 75mm (~3 inches).
	OverShakerLiftMM float64 `json:"over_shaker_lift_mm,omitempty"`
}

const (
	defaultStrainerPositionToleranceMM      = 3.0
	defaultStrainerOrientationToleranceDegs = 2.0
	defaultStrainerOverShakerLiftMM         = 75.0
)

func (s *StrainerOffset) positionToleranceMM() float64 {
	if s.PositionToleranceMM > 0 {
		return s.PositionToleranceMM
	}
	return defaultStrainerPositionToleranceMM
}

func (s *StrainerOffset) orientationToleranceDegs() float64 {
	if s.OrientationToleranceDegs > 0 {
		return s.OrientationToleranceDegs
	}
	return defaultStrainerOrientationToleranceDegs
}

func (s *StrainerOffset) overShakerLiftMM() float64 {
	if s.OverShakerLiftMM > 0 {
		return s.OverShakerLiftMM
	}
	return defaultStrainerOverShakerLiftMM
}

// TwoArmShake is the optional two-arm shake feature. Arm-1 carries the brew shaker to the
// shake-mount pose; arm-2 descends its cap-shaker onto it; both arms stroke straight up/down
// Cycles times at StrokeVel/Acc. Lock twist is intentionally not here yet — we'll add if the
// cap doesn't stay seated during strokes.
type TwoArmShake struct {
	Enabled bool `json:"enabled"`
	// Switcher with one pose on arm-1 ("mount") where the brew shaker sits during strokes.
	ShakeMountSwitchName string `json:"shake_mount_switch_name,omitempty"`
	// Switcher with one pose on arm-2 ("home") that arm-2 returns to after the shake.
	Arm2ShakeSwitchName string `json:"arm2_shake_switch_name,omitempty"`
	// Pose6 offset of arm-2's EE relative to arm-1's EE when the cap is physically seated on
	// the brew shaker. Measured once with both arms mated; same convention and tolerance
	// semantics as shaker_strainer_offset (reusing the struct).
	ShakerCapOffset *StrainerOffset `json:"shaker_cap_offset,omitempty"`
	// Geometry of the cap-shaker rigidly held on arm-2's gripper. Required when Enabled.
	Arm2HeldCapGeometry *HeldObjectGeometry `json:"arm2_held_cap_geometry,omitempty"`
	// Vertical gap (world +Z) between arm-2's seated-on-shaker pose and its hover pose
	// above. Default 60mm.
	OverMountLiftMM float64 `json:"over_mount_lift_mm,omitempty"`
	// Number of up/down stroke cycles. Default 10.
	Cycles int `json:"cycles,omitempty"`
	// How far up/down each stroke travels (mm). Default 80.
	AmplitudeMM float64 `json:"amplitude_mm,omitempty"`
	// Sync-move speed/accel for each stroke. Default to serve_vel/serve_acc (proven at 20/40
	// for the strainer pour). Bump cautiously — drift scales with speed.
	StrokeVelDegsPerSec  float64 `json:"stroke_vel_degs_per_sec,omitempty"`
	StrokeAccDegsPerSec2 float64 `json:"stroke_acc_degs_per_sec2,omitempty"`
	// DescentVelDegsPerSec is the slow speed for the one arm-2 on-mount linear descent (where
	// arm-2's shaker lowers onto arm-1's). Keeping it slower than the other moves lets the
	// mating be deliberate without slowing the rest of the flow. Default = serve_vel.
	DescentVelDegsPerSec  float64 `json:"descent_vel_degs_per_sec,omitempty"`
	DescentAccDegsPerSec2 float64 `json:"descent_acc_degs_per_sec2,omitempty"`
	// StrokeXShiftMM offsets the TOP of each stroke by this much along world -X. The bottom
	// stays at the mated-and-planned position; the up-stroke becomes a diagonal translation
	// (-X + +Z), which looks more like a real bartender's shaking than pure vertical. Both
	// arms shift equally so the RelativePoseConstraint stays satisfied. Default 0.
	StrokeXShiftMM float64 `json:"stroke_x_shift_mm,omitempty"`
	// StrokeYShiftMM is the same as StrokeXShiftMM but along world -Y (pulls the top of
	// each stroke backward toward the arms). Composes with the X shift. Default 0.
	StrokeYShiftMM float64 `json:"stroke_y_shift_mm,omitempty"`
	// When true, the two_arm_shake flow uses the full arm-1-style staged pickup for arm-2:
	// hover → open → approach → grab → close → attach → carry-hover (and reverse on return).
	// Requires arm2-shake switcher to have hover/approach/grab/carry-hover poses. When true,
	// module init does NOT auto-attach the cap geometry — pickup attaches it, return detaches.
	// Default false keeps the simpler one-shot pickup (physical grab/open at a single pose).
	UsePickupSequence bool `json:"use_pickup_sequence,omitempty"`
}

const (
	defaultTwoArmShakeOverMountLiftMM = 60.0
	defaultTwoArmShakeCycles          = 10
	defaultTwoArmShakeAmplitudeMM     = 80.0
)

func (t *TwoArmShake) overMountLiftMM() float64 {
	if t.OverMountLiftMM > 0 {
		return t.OverMountLiftMM
	}
	return defaultTwoArmShakeOverMountLiftMM
}

func (t *TwoArmShake) cycles() int {
	if t.Cycles > 0 {
		return t.Cycles
	}
	return defaultTwoArmShakeCycles
}

func (t *TwoArmShake) amplitudeMM() float64 {
	if t.AmplitudeMM > 0 {
		return t.AmplitudeMM
	}
	return defaultTwoArmShakeAmplitudeMM
}

func (c *Config) strokeVelDegsPerSec() float64 {
	if c.TwoArmShake != nil && c.TwoArmShake.StrokeVelDegsPerSec > 0 {
		return c.TwoArmShake.StrokeVelDegsPerSec
	}
	return c.ServeVelDegsPerSec
}

func (c *Config) strokeAccDegsPerSec2() float64 {
	if c.TwoArmShake != nil && c.TwoArmShake.StrokeAccDegsPerSec2 > 0 {
		return c.TwoArmShake.StrokeAccDegsPerSec2
	}
	return c.ServeAccDegsPerSec2
}

func (c *Config) descentVelDegsPerSec() float64 {
	if c.TwoArmShake != nil && c.TwoArmShake.DescentVelDegsPerSec > 0 {
		return c.TwoArmShake.DescentVelDegsPerSec
	}
	return c.ServeVelDegsPerSec
}

func (c *Config) descentAccDegsPerSec2() float64 {
	if c.TwoArmShake != nil && c.TwoArmShake.DescentAccDegsPerSec2 > 0 {
		return c.TwoArmShake.DescentAccDegsPerSec2
	}
	return c.ServeAccDegsPerSec2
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
	if err := c.Arm2HeldStrainerGeometry.Validate(path + ".arm2_held_strainer_geometry"); err != nil {
		return nil, nil, err
	}
	if c.Arm2HeldStrainerGeometry != nil {
		if c.Arm2Name == "" {
			return nil, nil, errors.New(path + ": arm2_held_strainer_geometry requires arm2_name")
		}
		if c.Arm2GripperName == "" {
			return nil, nil, errors.New(path + ": arm2_held_strainer_geometry requires arm2_gripper_name")
		}
	}
	// Box geometry is only allowed on arm-2's strainer. Arm-1's held objects rely on the capsule's
	// radial symmetry for the no-spill orientation constraint.
	for _, nmg := range []struct {
		name string
		g    *HeldObjectGeometry
	}{
		{"held_bottle_geometry", c.HeldBottleGeometry},
		{"parked_bottle_geometry", c.ParkedBottleGeometry},
		{"held_shaker_geometry", c.HeldShakerGeometry},
		{"held_stirrer_geometry", c.HeldStirrerGeometry},
	} {
		if nmg.g.isBox() {
			return nil, nil, fmt.Errorf("%s.%s: box geometry is only supported for arm2_held_strainer_geometry", path, nmg.name)
		}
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
		if sc.HeldShakerGeometry.isBox() {
			return nil, nil, fmt.Errorf("%s.shaker_cleaning.held_shaker_geometry: box geometry is only supported for arm2_held_strainer_geometry", path)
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
	if err := c.validateTwoArmShake(path, switcherSet); err != nil {
		return nil, nil, err
	}
	if err := c.validatePourStrainer(path, switcherSet); err != nil {
		return nil, nil, err
	}
	deps := []string{
		framesystem.PublicServiceName.String(),
		arm.Named(c.ArmName).String(),
		gripper.Named(c.GripperName).String(),
	}
	if c.Arm2Name != "" {
		deps = append(deps, arm.Named(c.Arm2Name).String())
	}
	if c.Arm2GripperName != "" {
		deps = append(deps, gripper.Named(c.Arm2GripperName).String())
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
	return deps, optional, nil
}

// validatePourStrainer checks that the strainer-during-pour fields are all set together
// and reference arm-2. All three must be present together or absent together.
func (c *Config) validatePourStrainer(path string, switcherSet map[string]struct{}) error {
	hasSwitch := c.PourStrainerSwitchName != ""
	hasOffset := c.ShakerStrainerOffset != nil
	hasArm2 := c.Arm2Name != ""
	if !hasSwitch && !hasOffset {
		return nil
	}
	if !hasSwitch || !hasOffset {
		return errors.New(path + ": pour_strainer_switch_name and shaker_strainer_offset must be set together")
	}
	if !hasArm2 {
		return errors.New(path + ": pour_strainer_switch_name requires arm2_name")
	}
	if _, ok := switcherSet[c.PourStrainerSwitchName]; !ok {
		return fmt.Errorf("%s: pour_strainer_switch_name %q is not in pose_switcher_names", path, c.PourStrainerSwitchName)
	}
	return nil
}

func (c *Config) pourStrainerEnabled() bool {
	return c.PourStrainerSwitchName != "" && c.ShakerStrainerOffset != nil && c.Arm2Name != ""
}

func (c *Config) twoArmShakeEnabled() bool {
	t := c.TwoArmShake
	return t != nil && t.Enabled && t.ShakeMountSwitchName != "" && t.Arm2ShakeSwitchName != "" &&
		t.ShakerCapOffset != nil && t.Arm2HeldCapGeometry != nil && c.Arm2Name != ""
}

// validateTwoArmShake checks the shake fields are internally consistent when Enabled.
func (c *Config) validateTwoArmShake(path string, switcherSet map[string]struct{}) error {
	t := c.TwoArmShake
	if t == nil || !t.Enabled {
		return nil
	}
	if c.Arm2Name == "" {
		return errors.New(path + ".two_arm_shake: requires arm2_name")
	}
	if t.ShakeMountSwitchName == "" || t.Arm2ShakeSwitchName == "" {
		return errors.New(path + ".two_arm_shake: shake_mount_switch_name and arm2_shake_switch_name are both required when enabled")
	}
	if _, ok := switcherSet[t.ShakeMountSwitchName]; !ok {
		return fmt.Errorf("%s.two_arm_shake: shake_mount_switch_name %q is not in pose_switcher_names", path, t.ShakeMountSwitchName)
	}
	if _, ok := switcherSet[t.Arm2ShakeSwitchName]; !ok {
		return fmt.Errorf("%s.two_arm_shake: arm2_shake_switch_name %q is not in pose_switcher_names", path, t.Arm2ShakeSwitchName)
	}
	if t.ShakerCapOffset == nil {
		return errors.New(path + ".two_arm_shake: shaker_cap_offset is required when enabled")
	}
	if t.Arm2HeldCapGeometry == nil {
		return errors.New(path + ".two_arm_shake: arm2_held_cap_geometry is required when enabled")
	}
	return nil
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
