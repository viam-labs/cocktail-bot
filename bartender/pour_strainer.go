package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/components/arm"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
)

const (
	posePourStrainerHome       = "pour-strainer-home"
	posePourStrainerOverShaker = "pour-strainer-over-shaker"
	posePourStrainerOnShaker   = "pour-strainer-on-shaker"
)

// pourStrainerSwitch returns the configured strainer switcher, or an error if the feature is off.
func (b *bartender) pourStrainerSwitch() (toggleswitch.Switch, error) {
	if !b.cfg.pourStrainerEnabled() {
		return nil, errors.New("pour strainer: feature is off (set pour_strainer_switch_name, shaker_strainer_offset and arm2_name)")
	}
	sw, err := b.findSwitch(b.cfg.PourStrainerSwitchName)
	if err != nil {
		return nil, fmt.Errorf("pour strainer: %w", err)
	}
	return sw, nil
}

// strainerArmMoveToResolvedPose plans and executes a move for arm-2 to pd, with arm-1 held still.
// The pose's component_name must be arm2_name — the switcher config is responsible for setting it.
func (b *bartender) strainerArmMoveToResolvedPose(ctx context.Context, pd *poseData, label string, constraints *motionplan.Constraints, opts *arm.MoveOptions) (time.Duration, error) {
	if b.arm2 == nil {
		return 0, errors.New("strainer arm: arm2 is not configured")
	}
	if pd.componentName != "" && pd.componentName != b.cfg.Arm2Name {
		return 0, fmt.Errorf("strainer arm pose %q names component %q, expected %q — fix the pose switcher's component_name", label, pd.componentName, b.cfg.Arm2Name)
	}
	if opts == nil {
		opts = moveOptionsFromCfg(pd.velDegsPerSec, pd.accDegsPerSec2)
	}
	if poseAllowed := b.poseAllowedCollisions(pd); len(poseAllowed) > 0 {
		constraints = b.withAllowedCollisions(constraints, poseAllowed)
	}
	start := time.Now()
	fs, fsInputs, err := b.currentInputs(ctx)
	if err != nil {
		return 0, err
	}
	goalPIF := referenceframe.NewPoseInFrame(pd.refFrame, pd.pose)
	worldTF, err := fs.Transform(fsInputs.ToLinearInputs(), goalPIF, referenceframe.World)
	if err != nil {
		return 0, fmt.Errorf("transform goal to world: %w", err)
	}
	goal := armplanning.NewPlanState(
		referenceframe.FrameSystemPoses{b.cfg.Arm2Name: worldTF.(*referenceframe.PoseInFrame)},
		nil,
	)
	req := &armplanning.PlanRequest{
		FrameSystem: fs,
		StartState:  armplanning.NewPlanState(nil, fsInputs),
		Goals:       []*armplanning.PlanState{goal},
		Constraints: constraints,
	}
	plan, err := b.planMotion(ctx, req, label)
	if err != nil {
		return 0, err
	}
	positions, err := plan.Trajectory().GetFrameInputs(b.cfg.Arm2Name)
	if err != nil {
		return 0, fmt.Errorf("extract arm2 trajectory: %w", err)
	}
	if err := b.arm2.MoveThroughJointPositions(ctx, positions, opts, nil); err != nil {
		return 0, fmt.Errorf("execute %s: %w", label, err)
	}
	return time.Since(start).Round(time.Millisecond), nil
}

// strainerArmToPose fetches the named pose from sw and moves arm-2 to it.
func (b *bartender) strainerArmToPose(ctx context.Context, sw toggleswitch.Switch, poseName string) (time.Duration, error) {
	pd, err := fetchPose(ctx, sw, poseName)
	if err != nil {
		return 0, err
	}
	label := sw.Name().ShortName() + ":" + poseName
	return b.strainerArmMoveToResolvedPose(ctx, pd, label, nil, nil)
}

// strainerArmLinearToPose plans a linear move for arm-2 to the named pose. Use for the final
// descent onto the shaker and the lift off.
func (b *bartender) strainerArmLinearToPose(ctx context.Context, sw toggleswitch.Switch, poseName string, allowed ...AllowedCollision) (time.Duration, error) {
	pd, err := fetchPose(ctx, sw, poseName)
	if err != nil {
		return 0, err
	}
	constraints := &motionplan.Constraints{
		LinearConstraint: []motionplan.LinearConstraint{{
			LineToleranceMm:          pd.linearLineToleranceMm(),
			OrientationToleranceDegs: pd.linearOrientationToleranceDegs(),
		}},
	}
	constraints = b.withAllowedCollisions(constraints, allowed)
	label := sw.Name().ShortName() + ":" + poseName + ":linear"
	return b.strainerArmMoveToResolvedPose(ctx, pd, label, constraints, nil)
}

// strainerOnShakerAllowed lets the arm-2 strainer rest on the arm-1 shaker; required whenever
// pour-strainer-on-shaker is the goal or start of a move, since the two held geometries touch.
func (b *bartender) strainerOnShakerAllowed() []AllowedCollision {
	return []AllowedCollision{{Frame1: arm2HeldObjectFrameName, Frame2: heldObjectFrameName}}
}

// shakerStrainerSeatedPose returns the world-frame EE pose where arm-2 should sit so the
// strainer rests on the shaker arm-1 is holding at `approach`. It's just
// (arm-1 world EE at approach) ∘ ShakerStrainerOffset — the offset is the strainer's physical
// relationship to the shaker, invariant across glasses, so this is how we extend the feature
// from the one taught glass to any station without per-glass arm-2 poses.
func (b *bartender) shakerStrainerSeatedPose(ctx context.Context, approach *poseData) (spatialmath.Pose, error) {
	fs, fsInputs, err := b.currentInputs(ctx)
	if err != nil {
		return nil, err
	}
	linearInputs := fsInputs.ToLinearInputs()
	arm1TF, err := fs.Transform(linearInputs, referenceframe.NewPoseInFrame(approach.refFrame, approach.pose), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform approach to world: %w", err)
	}
	offset := b.cfg.ShakerStrainerOffset
	offsetPose := spatialmath.NewPose(
		r3.Vector{X: offset.XMM, Y: offset.YMM, Z: offset.ZMM},
		&spatialmath.OrientationVectorDegrees{OX: offset.OX, OY: offset.OY, OZ: offset.OZ, Theta: offset.ThetaDeg},
	)
	return spatialmath.Compose(arm1TF.(*referenceframe.PoseInFrame).Pose(), offsetPose), nil
}

// arm2WorldPose wraps a world-frame pose as a poseData for arm-2, using the service's serve
// speeds. For the per-glass strainer moves where we compute goals at runtime.
func (b *bartender) arm2WorldPose(world spatialmath.Pose) *poseData {
	return b.arm2WorldPoseAt(world, b.cfg.ServeVelDegsPerSec, b.cfg.ServeAccDegsPerSec2)
}

// arm2WorldPoseAt is arm2WorldPose with explicit vel/acc for callers that want to deviate
// from serve speed (e.g. the two-arm shake's slower descent for the mating step).
func (b *bartender) arm2WorldPoseAt(world spatialmath.Pose, vel, acc float64) *poseData {
	return &poseData{
		pose:           world,
		refFrame:       referenceframe.World,
		componentName:  b.cfg.Arm2Name,
		velDegsPerSec:  vel,
		accDegsPerSec2: acc,
	}
}

// liftedBy returns a copy of world translated by liftMM along world +Z, orientation unchanged.
func liftedBy(world spatialmath.Pose, liftMM float64) spatialmath.Pose {
	pt := world.Point()
	pt.Z += liftMM
	return spatialmath.NewPose(pt, world.Orientation())
}

// strainerArmCapShaker runs steps 2-3 of the strainer-during-pour sequence: arm-2 moves from its
// current pose to the "over shaker" point (seated pose lifted by OverShakerLiftMM in world +Z),
// then linearly down to the seated-on-shaker point. Both are computed from arm-1's approach pose
// so this works for any glass the serve-approach is taught for.
func (b *bartender) strainerArmCapShaker(ctx context.Context, approach *poseData) error {
	seated, err := b.shakerStrainerSeatedPose(ctx, approach)
	if err != nil {
		return fmt.Errorf("compute strainer-on-shaker pose: %w", err)
	}
	liftMM := b.cfg.ShakerStrainerOffset.overShakerLiftMM()
	overPd := b.arm2WorldPose(liftedBy(seated, liftMM))
	onPd := b.arm2WorldPose(seated)

	if _, err := b.strainerArmMoveToResolvedPose(ctx, overPd, "pour-strainer:over-shaker", nil, nil); err != nil {
		return fmt.Errorf("arm-2 to over-shaker: %w", err)
	}
	linearConstraints := &motionplan.Constraints{
		LinearConstraint: []motionplan.LinearConstraint{{
			LineToleranceMm:          onPd.linearLineToleranceMm(),
			OrientationToleranceDegs: onPd.linearOrientationToleranceDegs(),
		}},
	}
	linearConstraints = b.withAllowedCollisions(linearConstraints, b.strainerOnShakerAllowed())
	if _, err := b.strainerArmMoveToResolvedPose(ctx, onPd, "pour-strainer:on-shaker:linear", linearConstraints, nil); err != nil {
		return fmt.Errorf("arm-2 linear to on-shaker: %w", err)
	}
	return nil
}

// strainerArmReleaseAndHome runs steps 8-9: arm-2 lifts linearly off the shaker rim and returns
// to the static home pose. The over-shaker point is recomputed from arm-1's current approach so
// the lift is exactly reverse of the descent.
func (b *bartender) strainerArmReleaseAndHome(ctx context.Context, sw toggleswitch.Switch, approach *poseData) error {
	seated, err := b.shakerStrainerSeatedPose(ctx, approach)
	if err != nil {
		return fmt.Errorf("compute strainer-on-shaker pose for lift: %w", err)
	}
	liftMM := b.cfg.ShakerStrainerOffset.overShakerLiftMM()
	overPd := b.arm2WorldPose(liftedBy(seated, liftMM))

	linearConstraints := &motionplan.Constraints{
		LinearConstraint: []motionplan.LinearConstraint{{
			LineToleranceMm:          overPd.linearLineToleranceMm(),
			OrientationToleranceDegs: overPd.linearOrientationToleranceDegs(),
		}},
	}
	linearConstraints = b.withAllowedCollisions(linearConstraints, b.strainerOnShakerAllowed())
	if _, err := b.strainerArmMoveToResolvedPose(ctx, overPd, "pour-strainer:over-shaker:linear", linearConstraints, nil); err != nil {
		return fmt.Errorf("arm-2 lift from shaker: %w", err)
	}
	if _, err := b.strainerArmToPose(ctx, sw, posePourStrainerHome); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", posePourStrainerHome, err)
	}
	return nil
}
