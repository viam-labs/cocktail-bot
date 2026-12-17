package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.viam.com/rdk/components/arm"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/referenceframe"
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

// strainerArmCapShaker runs steps 2-3 of the strainer-during-pour sequence: arm-2 moves from its
// current pose to pour-strainer-over-shaker, then linearly down to pour-strainer-on-shaker.
func (b *bartender) strainerArmCapShaker(ctx context.Context, sw toggleswitch.Switch) error {
	if _, err := b.strainerArmToPose(ctx, sw, posePourStrainerOverShaker); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", posePourStrainerOverShaker, err)
	}
	if _, err := b.strainerArmLinearToPose(ctx, sw, posePourStrainerOnShaker, b.strainerOnShakerAllowed()...); err != nil {
		return fmt.Errorf("arm-2 linear to %s: %w", posePourStrainerOnShaker, err)
	}
	return nil
}

// strainerArmReleaseAndHome runs steps 8-9: arm-2 lifts linearly from the shaker rim and returns home.
func (b *bartender) strainerArmReleaseAndHome(ctx context.Context, sw toggleswitch.Switch) error {
	if _, err := b.strainerArmLinearToPose(ctx, sw, posePourStrainerOverShaker, b.strainerOnShakerAllowed()...); err != nil {
		return fmt.Errorf("arm-2 lift from shaker: %w", err)
	}
	if _, err := b.strainerArmToPose(ctx, sw, posePourStrainerHome); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", posePourStrainerHome, err)
	}
	return nil
}
