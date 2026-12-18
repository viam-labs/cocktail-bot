package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/motionplan/multiarm"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
)

const (
	poseShakeMount           = "mount"
	poseArm2ShakeHome        = "home"
	poseArm2ShakeHover       = "hover"
	poseArm2ShakeApproach    = "approach"
	poseArm2ShakeGrab        = "grab"
	poseArm2ShakeCarryHover  = "carry-hover"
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
	if b.arm2HeldGeomFrame == nil && !b.cfg.TwoArmShake.UsePickupSequence {
		return errors.New("two_arm_shake: arm-2 must have its cap-shaker attached (reconfigure with two_arm_shake.arm2_held_cap_geometry)")
	}

	cycles := b.cfg.TwoArmShake.cycles()
	if cyclesOverride > 0 {
		cycles = cyclesOverride
	}

	if err := b.shakeArm1GrabShaker(ctx); err != nil {
		return err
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
	if err := b.shakeArm2ReturnCap(ctx); err != nil {
		return err
	}
	return b.shakeArm1ReturnShaker(ctx)
}

// shakeArm1GrabShaker runs the arm-1 shaker pickup from the configured shaker_source. No-op if
// arm-1 already holds the shaker (lets operators keep the previous two-step flow — grab_shaker
// then two_arm_shake — working during the transition).
func (b *bartender) shakeArm1GrabShaker(ctx context.Context) error {
	if b.heldGeomFrame != nil {
		return nil
	}
	station := b.shakerSourceStation()
	if station == "" {
		return errors.New("two_arm_shake: arm-1 not holding and recipe_defaults.shaker_source is unset; cannot auto-pickup")
	}
	sw, err := b.findSwitch(station)
	if err != nil {
		return fmt.Errorf("two_arm_shake: shaker source switch %q: %w", station, err)
	}
	if err := b.grabShakerAtHome(ctx, sw); err != nil {
		return fmt.Errorf("two_arm_shake: arm-1 pickup from %s: %w", station, err)
	}
	return nil
}

// shakeArm1ReturnShaker is the reverse of shakeArm1GrabShaker. No-op if arm-1 isn't currently
// holding (operator may have already taken it manually).
func (b *bartender) shakeArm1ReturnShaker(ctx context.Context) error {
	if b.heldGeomFrame == nil {
		return nil
	}
	station := b.shakerSourceStation()
	if station == "" {
		return nil
	}
	sw, err := b.findSwitch(station)
	if err != nil {
		return fmt.Errorf("two_arm_shake: shaker source switch %q: %w", station, err)
	}
	if err := b.returnShakerHome(ctx, sw); err != nil {
		return fmt.Errorf("two_arm_shake: arm-1 return to %s: %w", station, err)
	}
	return nil
}

func (b *bartender) shakerSourceStation() string {
	if b.cfg.RecipeDefaults == nil {
		return ""
	}
	return b.cfg.RecipeDefaults.ShakerSource
}

// shakeArm2PickupCap is the "arm-2 picks up its cap-shaker" step. No-op if the arm2-shake
// switcher has no "grab" pose — lets this live alongside existing dry-run flows that assume
// arm-2 starts with the cap already in-hand.
//
// When use_pickup_sequence is true, mirrors grabShakerAtHomeUsing for arm-2: the hover,
// approach and grab poses are planned together via planPoseSequence so hover's IK branch has
// to leave the two linear descents reachable; gripper opens between hover and approach;
// cap geometry attaches after close; then a level carry to carry-hover.
//
// When use_pickup_sequence is false (default), falls back to the simple one-shot: plan to
// grab, close gripper. The virtual attach stays reconfigure-time in that mode.
func (b *bartender) shakeArm2PickupCap(ctx context.Context) error {
	sw, err := b.findSwitch(b.cfg.TwoArmShake.Arm2ShakeSwitchName)
	if err != nil {
		return err
	}
	grab, err := fetchOptionalPose(ctx, sw, poseArm2ShakeGrab)
	if err != nil {
		return err
	}
	if grab == nil {
		return nil
	}
	if b.arm2Gripper == nil {
		return errors.New("shakeArm2PickupCap: arm2_gripper_name not configured")
	}
	if b.cfg.TwoArmShake.UsePickupSequence {
		return b.shakeArm2PickupCapStaged(ctx, sw)
	}
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeGrab); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeGrab, err)
	}
	if _, err := b.arm2Gripper.Grab(ctx, nil); err != nil {
		return fmt.Errorf("arm-2 grab cap-shaker: %w", err)
	}
	return nil
}

// shakeArm2PickupCapStaged is the full arm-1-style pickup for arm-2. Uses planPoseSequence so
// all three staged poses (hover, approach, grab) share a reachable IK branch; opens the
// gripper between hover and approach; attaches cap geometry after close; and uses a
// level-carry seqMove for the final carry-hover move with the cap now in hand.
func (b *bartender) shakeArm2PickupCapStaged(ctx context.Context, sw toggleswitch.Switch) error {
	// Operator always physically swaps the strainer for the shaker before running the shake,
	// so start from a clean slate: drop whatever (strainer) was virtually attached at init.
	b.detachArm2HeldStrainer()
	hover, err := b.poseSwitchMove(ctx, sw, poseArm2ShakeHover, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch arm-2 %s: %w", poseArm2ShakeHover, err)
	}
	approach, err := b.linearSwitchMove(ctx, sw, poseArm2ShakeApproach, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch arm-2 %s: %w", poseArm2ShakeApproach, err)
	}
	grab, err := b.linearSwitchMove(ctx, sw, poseArm2ShakeGrab, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch arm-2 %s: %w", poseArm2ShakeGrab, err)
	}
	plans, err := b.planPoseSequence(ctx, "arm2-shake:pickup", []seqMove{hover, approach, grab})
	if err != nil {
		return err
	}
	if err := b.executePlanOnArm(ctx, plans[0], b.arm2, b.cfg.Arm2Name, hover.opts, hover.label); err != nil {
		return fmt.Errorf("arm-2 hover: %w", err)
	}
	if err := b.arm2Gripper.Open(ctx, nil); err != nil {
		return fmt.Errorf("open arm-2 gripper before grab: %w", err)
	}
	if err := b.executePlanOnArm(ctx, plans[1], b.arm2, b.cfg.Arm2Name, approach.opts, approach.label); err != nil {
		return fmt.Errorf("arm-2 linear to approach: %w", err)
	}
	if err := b.executePlanOnArm(ctx, plans[2], b.arm2, b.cfg.Arm2Name, grab.opts, grab.label); err != nil {
		return fmt.Errorf("arm-2 linear to grab: %w", err)
	}
	if _, err := b.arm2Gripper.Grab(ctx, nil); err != nil {
		return fmt.Errorf("close arm-2 gripper on cap: %w", err)
	}
	if err := b.attachArm2HeldCap(ctx); err != nil {
		return fmt.Errorf("attach arm-2 cap geometry: %w", err)
	}
	carry, err := b.linearSwitchMove(ctx, sw, poseArm2ShakeCarryHover, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch arm-2 %s: %w", poseArm2ShakeCarryHover, err)
	}
	carryPlans, err := b.planPoseSequence(ctx, "arm2-shake:pickup:carry", []seqMove{carry})
	if err != nil {
		return err
	}
	if err := b.executePlanOnArm(ctx, carryPlans[0], b.arm2, b.cfg.Arm2Name, carry.opts, carry.label); err != nil {
		return fmt.Errorf("arm-2 linear to carry-hover: %w", err)
	}
	return nil
}

// shakeArm2ReturnCap is the reverse of pickup: back to the grab pose, open the gripper.
// Also no-op if the grab pose isn't configured. When use_pickup_sequence is true, mirrors
// returnShakerHomeUsing for arm-2 (carry-hover → grab → open+detach → approach → hover).
func (b *bartender) shakeArm2ReturnCap(ctx context.Context) error {
	sw, err := b.findSwitch(b.cfg.TwoArmShake.Arm2ShakeSwitchName)
	if err != nil {
		return err
	}
	grab, err := fetchOptionalPose(ctx, sw, poseArm2ShakeGrab)
	if err != nil {
		return err
	}
	if grab == nil {
		return nil
	}
	if b.arm2Gripper == nil {
		return errors.New("shakeArm2ReturnCap: arm2_gripper_name not configured")
	}
	if b.cfg.TwoArmShake.UsePickupSequence {
		return b.shakeArm2ReturnCapStaged(ctx, sw)
	}
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeGrab); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeGrab, err)
	}
	if err := b.arm2Gripper.Open(ctx, nil); err != nil {
		return fmt.Errorf("arm-2 release cap-shaker: %w", err)
	}
	return nil
}

func (b *bartender) shakeArm2ReturnCapStaged(ctx context.Context, sw toggleswitch.Switch) error {
	if _, err := b.strainerArmToPose(ctx, sw, poseArm2ShakeCarryHover); err != nil {
		return fmt.Errorf("arm-2 to %s: %w", poseArm2ShakeCarryHover, err)
	}
	if _, err := b.strainerArmLinearToPose(ctx, sw, poseArm2ShakeGrab); err != nil {
		return fmt.Errorf("arm-2 linear to %s: %w", poseArm2ShakeGrab, err)
	}
	if err := b.arm2Gripper.Open(ctx, nil); err != nil {
		return fmt.Errorf("release arm-2 cap: %w", err)
	}
	b.detachArm2HeldCap()
	if _, err := b.strainerArmLinearToPose(ctx, sw, poseArm2ShakeApproach); err != nil {
		return fmt.Errorf("arm-2 linear to %s: %w", poseArm2ShakeApproach, err)
	}
	if _, err := b.strainerArmLinearToPose(ctx, sw, poseArm2ShakeHover); err != nil {
		return fmt.Errorf("arm-2 linear to %s: %w", poseArm2ShakeHover, err)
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
	onPd := b.arm2WorldPoseAt(seated, b.cfg.descentVelDegsPerSec(), b.cfg.descentAccDegsPerSec2())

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
	xShift := b.cfg.TwoArmShake.StrokeXShiftMM
	yShift := b.cfg.TwoArmShake.StrokeYShiftMM
	arm1Up := shakeStrokeTop(arm1Down, amp, xShift, yShift)
	arm2Up := shakeStrokeTop(arm2Down, amp, xShift, yShift)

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

	members := []multiarm.Member{
		{Arm: b.arm, Name: b.cfg.ArmName},
		{Arm: b.arm2, Name: b.cfg.Arm2Name},
	}
	mcfg := multiarm.Config{
		Links:            []motionplan.RelativePoseConstraint{link},
		MaxVelRadPerSec:  degsPerSecToRad(b.cfg.strokeVelDegsPerSec()),
		MaxAccRadPerSec2: degsPerSecToRad(b.cfg.strokeAccDegsPerSec2()),
	}

	// Each stroke is re-planned from the arm's live joint state, so settling error from the
	// previous stroke doesn't trip multiarm.Move's start-state check — essential for higher
	// stroke speeds where the arm overshoots/undershoots the planned stroke endpoint by more
	// than the 0.01 rad tolerance.
	runStroke := func(label string, goal referenceframe.FrameSystemPoses) error {
		// Wait for the arm to physically settle before snapshotting joints — multiarm.Move
		// returns at trajectory-time's end but the arm's servo loop may still be catching up,
		// so inputsNow captured too early won't match arm position by the time planning
		// finishes and multiarm.Move checks the trajectory-start tolerance.
		if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
			return fmt.Errorf("settle before %s: %w", label, err)
		}
		_, inputsNow, err := b.currentInputs(ctx)
		if err != nil {
			return fmt.Errorf("plan %s: current inputs: %w", label, err)
		}
		req := &armplanning.PlanRequest{
			FrameSystem: fs,
			StartState:  armplanning.NewPlanState(nil, inputsNow),
			Goals:       []*armplanning.PlanState{armplanning.NewPlanState(goal, nil)},
			Constraints: baseCs,
		}
		plans, _, perr := armplanning.PlanMotionSequence(ctx, b.logger, []*armplanning.PlanRequest{req}, &armplanning.SequenceOptions{BacktrackBranchFactor: 1})
		var plan motionplan.Plan
		if len(plans) > 0 {
			plan = plans[0]
		}
		b.savePlan(ctx, req, plan, label)
		if perr != nil {
			return fmt.Errorf("plan %s: %w", label, perr)
		}
		if _, err := multiarm.Move(ctx, b.logger, fs, members, mcfg, plan.Trajectory()); err != nil {
			return fmt.Errorf("execute %s: %w", label, err)
		}
		return nil
	}

	for i := 0; i < cycles; i++ {
		if err := runStroke(fmt.Sprintf("shake:stroke-%d-up", i+1), upGoal); err != nil {
			return err
		}
		if err := runStroke(fmt.Sprintf("shake:stroke-%d-down", i+1), downGoal); err != nil {
			return err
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

// shakeMatedAllowed covers the collisions that are intentional through the mated phase: the
// two held shakers touch (by design), and because arm-2 holds a full shaker (not just a cap),
// arm-2's claws wrap right next to arm-1's shaker — symmetric the other direction too.
func (b *bartender) shakeMatedAllowed() []AllowedCollision {
	return []AllowedCollision{
		{Frame1: heldObjectFrameName, Frame2: arm2HeldObjectFrameName},
		{Frame1: "claws-middle-2", Frame2: heldObjectFrameName},
		{Frame1: b.cfg.Arm2GripperName + ":claws", Frame2: heldObjectFrameName},
		{Frame1: b.cfg.Arm2GripperName + ":case-gripper", Frame2: heldObjectFrameName},
		{Frame1: "claws-middle", Frame2: arm2HeldObjectFrameName},
		{Frame1: b.cfg.GripperName + ":claws", Frame2: arm2HeldObjectFrameName},
		{Frame1: b.cfg.GripperName + ":case-gripper", Frame2: arm2HeldObjectFrameName},
	}
}

func shakeLift(p spatialmath.Pose, deltaZ float64) spatialmath.Pose {
	pt := p.Point()
	pt.Z += deltaZ
	return spatialmath.NewPose(pt, p.Orientation())
}

// shakeStrokeTop offsets p by +deltaZ, -xShift, -yShift in world, keeping orientation fixed.
// Used as the up-stroke goal so non-zero shifts turn each stroke into a diagonal, closer to
// how a real bartender's shake arcs — both arms shift together so their relative pose (the
// mated link) stays satisfied.
func shakeStrokeTop(p spatialmath.Pose, deltaZ, xShift, yShift float64) spatialmath.Pose {
	pt := p.Point()
	pt.X -= xShift
	pt.Y -= yShift
	pt.Z += deltaZ
	return spatialmath.NewPose(pt, p.Orientation())
}

