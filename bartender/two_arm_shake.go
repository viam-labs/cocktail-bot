package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/motionplan/multiarm"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
)

const (
	poseShakeMount    = "mount"
	poseArm2ShakeHome = "home"
	poseArm2ShakeGrab = "grab"
)

// twoArmShake runs the full two-arm shake sequence end-to-end, assuming arm-1 already holds
// the brew shaker and arm-2 already holds the cap-shaker. Standalone DoCommand only for now;
// make_cocktail integration is a follow-up.
//
// Steps: arm-1 → shake-mount, arm-2 over-mount → descend, N synced up/down strokes,
// arm-2 lift → home. No lock twist in v1 — add if the cap slips off during strokes.
func (b *bartender) twoArmShake(ctx context.Context, cyclesOverride int) error {
	if !b.cfg.twoArmShakeEnabled() {
		return errors.New("two_arm_shake: disabled or not fully configured (needs two_arm_shake block with enabled=true, shake_mount/arm2_shake switchers, shaker_cap_offset, arm2_held_cap_geometry, arm2_name)")
	}
	if b.arm2 == nil {
		return errors.New("two_arm_shake: arm-2 is not available")
	}
	if b.heldGeomFrame == nil {
		return errors.New("two_arm_shake: arm-1 must be holding the brew shaker (call grab_shaker first)")
	}
	if b.arm2HeldGeomFrame == nil {
		return errors.New("two_arm_shake: arm-2 must have its cap-shaker attached (reconfigure with two_arm_shake.arm2_held_cap_geometry)")
	}

	cycles := b.cfg.TwoArmShake.cycles()
	if cyclesOverride > 0 {
		cycles = cyclesOverride
	}

	if err := b.shakeArm2PickupCap(ctx); err != nil {
		return err
	}
	if err := b.shakeArm1ToMount(ctx); err != nil {
		return err
	}
	if err := b.shakeArm2CapOn(ctx); err != nil {
		return err
	}
	if err := b.shakeStrokes(ctx, cycles); err != nil {
		return err
	}
	if err := b.shakeArm2OffAndHome(ctx); err != nil {
		return err
	}
	return b.shakeArm2ReturnCap(ctx)
}

// shakeArm2PickupCap is the "arm-2 picks up its cap-shaker" step. No-op if the arm2-shake
// switcher has no "grab" pose — lets this live alongside existing dry-run flows that assume
// arm-2 starts with the cap already in-hand. Virtual attach stays as-is (reconfigure-time).
func (b *bartender) shakeArm2PickupCap(ctx context.Context) error {
	sw, err := b.findSwitch(b.cfg.TwoArmShake.Arm2ShakeSwitchName)
	if err != nil {
		return err
	}
	pd, err := fetchOptionalPose(ctx, sw, poseArm2ShakeGrab)
	if err != nil {
		return err
	}
	if pd == nil {
		return nil
	}
	if b.arm2Gripper == nil {
		return errors.New("shakeArm2PickupCap: arm2_gripper_name not configured")
	}
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeGrab); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeGrab, err)
	}
	if _, err := b.arm2Gripper.Grab(ctx, nil); err != nil {
		return fmt.Errorf("arm-2 grab cap-shaker: %w", err)
	}
	return nil
}

// shakeArm2ReturnCap is the reverse of pickup: back to the grab pose, open the gripper.
// Also no-op if the grab pose isn't configured.
func (b *bartender) shakeArm2ReturnCap(ctx context.Context) error {
	sw, err := b.findSwitch(b.cfg.TwoArmShake.Arm2ShakeSwitchName)
	if err != nil {
		return err
	}
	pd, err := fetchOptionalPose(ctx, sw, poseArm2ShakeGrab)
	if err != nil {
		return err
	}
	if pd == nil {
		return nil
	}
	if b.arm2Gripper == nil {
		return errors.New("shakeArm2ReturnCap: arm2_gripper_name not configured")
	}
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeGrab); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeGrab, err)
	}
	if err := b.arm2Gripper.Open(ctx, nil); err != nil {
		return fmt.Errorf("arm-2 release cap-shaker: %w", err)
	}
	return nil
}

// shakeArm1ToMount carries the held shaker to the shake-mount pose.
func (b *bartender) shakeArm1ToMount(ctx context.Context) error {
	sw, err := b.findSwitch(b.cfg.TwoArmShake.ShakeMountSwitchName)
	if err != nil {
		return err
	}
	pd, err := fetchPose(ctx, sw, poseShakeMount)
	if err != nil {
		return err
	}
	if _, err := b.carryHeldLevelToResolved(ctx, pd, "shake:arm1:mount"); err != nil {
		return fmt.Errorf("arm-1 carry to shake-mount: %w", err)
	}
	return nil
}

// shakeArm2CapOn moves arm-2 to over-mount (seated + lift), then linearly down to seated.
// Both goals are computed from arm-1's live EE composed with ShakerCapOffset — same convention
// as strainerArmCapShaker.
func (b *bartender) shakeArm2CapOn(ctx context.Context) error {
	seated, err := b.shakeSeatedPose(ctx)
	if err != nil {
		return fmt.Errorf("compute seated pose: %w", err)
	}
	lift := b.cfg.TwoArmShake.overMountLiftMM()
	overPd := b.arm2WorldPose(shakeLift(seated, lift))
	onPd := b.arm2WorldPose(seated)

	if _, err := b.strainerArmMoveToResolvedPose(ctx, overPd, "shake:arm2:over-mount", nil, nil); err != nil {
		return fmt.Errorf("arm-2 to over-mount: %w", err)
	}
	linearCs := &motionplan.Constraints{
		LinearConstraint: []motionplan.LinearConstraint{{
			LineToleranceMm:          onPd.linearLineToleranceMm(),
			OrientationToleranceDegs: onPd.linearOrientationToleranceDegs(),
		}},
	}
	linearCs = b.withAllowedCollisions(linearCs, b.shakeMatedAllowed())
	if _, err := b.strainerArmMoveToResolvedPose(ctx, onPd, "shake:arm2:on-mount:linear", linearCs, nil); err != nil {
		return fmt.Errorf("arm-2 linear to on-mount: %w", err)
	}
	return nil
}

// shakeArm2OffAndHome lifts arm-2 linearly off the shaker, then goes to arm2-shake home.
func (b *bartender) shakeArm2OffAndHome(ctx context.Context) error {
	seated, err := b.shakeSeatedPose(ctx)
	if err != nil {
		return fmt.Errorf("compute seated pose for lift: %w", err)
	}
	lift := b.cfg.TwoArmShake.overMountLiftMM()
	overPd := b.arm2WorldPose(shakeLift(seated, lift))

	linearCs := &motionplan.Constraints{
		LinearConstraint: []motionplan.LinearConstraint{{
			LineToleranceMm:          overPd.linearLineToleranceMm(),
			OrientationToleranceDegs: overPd.linearOrientationToleranceDegs(),
		}},
	}
	linearCs = b.withAllowedCollisions(linearCs, b.shakeMatedAllowed())
	if _, err := b.strainerArmMoveToResolvedPose(ctx, overPd, "shake:arm2:over-mount:linear", linearCs, nil); err != nil {
		return fmt.Errorf("arm-2 lift from shaker: %w", err)
	}
	sw, err := b.findSwitch(b.cfg.TwoArmShake.Arm2ShakeSwitchName)
	if err != nil {
		return err
	}
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeHome); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeHome, err)
	}
	return nil
}

// shakeStrokes runs N synced up/down cycles via multiarm.Move with a RelativePoseConstraint
// linking arm-2 to arm-1 at the live mated offset. Each stroke is pure vertical translation
// in world +Z, so the LinearConstraint on both arm frames is consistent with the link.
func (b *bartender) shakeStrokes(ctx context.Context, cycles int) error {
	if cycles <= 0 {
		return fmt.Errorf("shakeStrokes: cycles must be > 0, got %d", cycles)
	}
	fs, fsInputs, err := b.currentInputs(ctx)
	if err != nil {
		return fmt.Errorf("frame system for shake: %w", err)
	}
	linearInputs := fsInputs.ToLinearInputs()

	liveOffset, err := liveRelativePose(fs, linearInputs, b.cfg.ArmName, b.cfg.Arm2Name)
	if err != nil {
		return fmt.Errorf("measure live arm2-in-arm1 offset: %w", err)
	}
	cap := b.cfg.TwoArmShake.ShakerCapOffset
	link := motionplan.RelativePoseConstraint{
		FrameA:                   b.cfg.ArmName,
		FrameB:                   b.cfg.Arm2Name,
		Offset:                   liveOffset,
		PositionToleranceMM:      cap.positionToleranceMM(),
		OrientationToleranceDegs: cap.orientationToleranceDegs(),
	}
	if cerr := link.CheckAt(fs, linearInputs); cerr != nil {
		return fmt.Errorf("start-state link check (should be identity since we just measured it): %w", cerr)
	}

	arm1Down, err := worldPose(fs, linearInputs, b.cfg.ArmName)
	if err != nil {
		return err
	}
	arm2Down, err := worldPose(fs, linearInputs, b.cfg.Arm2Name)
	if err != nil {
		return err
	}
	amp := b.cfg.TwoArmShake.amplitudeMM()
	arm1Up := shakeLift(arm1Down, amp)
	arm2Up := shakeLift(arm2Down, amp)

	upGoal := referenceframe.FrameSystemPoses{
		b.cfg.ArmName:  referenceframe.NewPoseInFrame(referenceframe.World, arm1Up),
		b.cfg.Arm2Name: referenceframe.NewPoseInFrame(referenceframe.World, arm2Up),
	}
	downGoal := referenceframe.FrameSystemPoses{
		b.cfg.ArmName:  referenceframe.NewPoseInFrame(referenceframe.World, arm1Down),
		b.cfg.Arm2Name: referenceframe.NewPoseInFrame(referenceframe.World, arm2Down),
	}

	linearC := motionplan.LinearConstraint{LineToleranceMm: 5, OrientationToleranceDegs: 5}
	baseCs := &motionplan.Constraints{
		LinearConstraint:       []motionplan.LinearConstraint{linearC},
		RelativePoseConstraint: []motionplan.RelativePoseConstraint{link},
	}
	baseCs = b.withAllowedCollisions(baseCs, b.shakeMatedAllowed())
	if heldAllowed := b.armAndGripperVsHeldAllowed(); len(heldAllowed) > 0 {
		baseCs = b.withAllowedCollisions(baseCs, heldAllowed)
	}

	buildReq := func(goal referenceframe.FrameSystemPoses) *armplanning.PlanRequest {
		return &armplanning.PlanRequest{
			FrameSystem: fs,
			StartState:  armplanning.NewPlanState(nil, fsInputs),
			Goals:       []*armplanning.PlanState{armplanning.NewPlanState(goal, nil)},
			Constraints: baseCs,
		}
	}

	start := time.Now()
	reqs := []*armplanning.PlanRequest{buildReq(upGoal), buildReq(downGoal)}
	plans, _, err := armplanning.PlanMotionSequence(ctx, b.logger, reqs, &armplanning.SequenceOptions{BacktrackBranchFactor: 1})
	for i, req := range reqs {
		var p motionplan.Plan
		if i < len(plans) {
			p = plans[i]
		}
		label := "shake:stroke-up"
		if i == 1 {
			label = "shake:stroke-down"
		}
		b.savePlan(ctx, req, p, label)
	}
	if err != nil {
		return fmt.Errorf("plan shake strokes: %w", err)
	}
	b.logger.Infof("planned shake strokes (up+down) in %s", time.Since(start).Round(time.Millisecond))

	members := []multiarm.Member{
		{Arm: b.arm, Name: b.cfg.ArmName},
		{Arm: b.arm2, Name: b.cfg.Arm2Name},
	}
	mcfg := multiarm.Config{
		Links:            []motionplan.RelativePoseConstraint{link},
		MaxVelRadPerSec:  degsPerSecToRad(b.cfg.strokeVelDegsPerSec()),
		MaxAccRadPerSec2: degsPerSecToRad(b.cfg.strokeAccDegsPerSec2()),
	}

	for i := 0; i < cycles; i++ {
		if _, err := multiarm.Move(ctx, b.logger, fs, members, mcfg, plans[0].Trajectory()); err != nil {
			return fmt.Errorf("stroke %d/%d up: %w", i+1, cycles, err)
		}
		if _, err := multiarm.Move(ctx, b.logger, fs, members, mcfg, plans[1].Trajectory()); err != nil {
			return fmt.Errorf("stroke %d/%d down: %w", i+1, cycles, err)
		}
	}
	b.logger.Infof("shake complete: %d cycles", cycles)
	return nil
}

// shakeSeatedPose computes arm-2's world EE where the cap is seated on arm-1's shaker,
// from arm-1's LIVE EE (so it's always right regardless of which shake-mount pose is in use).
func (b *bartender) shakeSeatedPose(ctx context.Context) (spatialmath.Pose, error) {
	fs, fsInputs, err := b.currentInputs(ctx)
	if err != nil {
		return nil, err
	}
	arm1World, err := worldPose(fs, fsInputs.ToLinearInputs(), b.cfg.ArmName)
	if err != nil {
		return nil, err
	}
	cap := b.cfg.TwoArmShake.ShakerCapOffset
	off := spatialmath.NewPose(
		r3.Vector{X: cap.XMM, Y: cap.YMM, Z: cap.ZMM},
		&spatialmath.OrientationVectorDegrees{OX: cap.OX, OY: cap.OY, OZ: cap.OZ, Theta: cap.ThetaDeg},
	)
	return spatialmath.Compose(arm1World, off), nil
}

// shakeMatedAllowed allows the held brew-shaker and the arm-2-held cap to touch (they do,
// by design, through the entire mated phase).
func (b *bartender) shakeMatedAllowed() []AllowedCollision {
	return []AllowedCollision{{Frame1: heldObjectFrameName, Frame2: arm2HeldObjectFrameName}}
}

func shakeLift(p spatialmath.Pose, deltaZ float64) spatialmath.Pose {
	pt := p.Point()
	pt.Z += deltaZ
	return spatialmath.NewPose(pt, p.Orientation())
}

