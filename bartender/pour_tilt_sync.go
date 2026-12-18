package bartender

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"go.viam.com/rdk/components/arm"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/motionplan/multiarm"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
)

// syncedPourTilt runs the pour tilt as a two-arm synchronized motion. Arm-1 follows the
// serve-approach → preTilt (optional) → serve-tilt → serve-approach path over the glass, and
// arm-2 holds the strainer rigidly on the shaker through the RelativePoseConstraint. Both
// arms are driven by multiarm.Move with a shared start time and a runtime link watchdog.
//
// On entry arm-1 is at approach holding the shaker and arm-2 is at pour-strainer-on-shaker.
// On exit arm-1 is back at approach and arm-2 is still seated; the caller lifts it off.
func (b *bartender) syncedPourTilt(ctx context.Context, approach, preTilt, tilt *poseData, pourMs int, overGlass *motionplan.Constraints, overGlassLabel string) error {
	if b.arm2 == nil {
		return errors.New("synced pour tilt: arm2 is not configured")
	}
	if b.cfg.ShakerStrainerOffset == nil {
		return errors.New("synced pour tilt: shaker_strainer_offset is required")
	}

	fs, fsInputs, err := b.currentInputs(ctx)
	if err != nil {
		return fmt.Errorf("frame system for synced tilt: %w", err)
	}
	linearInputs := fsInputs.ToLinearInputs()

	// Compute the actual arm-2-in-arm-1 offset from the live joint positions. The
	// strainer is physically on the shaker at entry (the docstring guarantees this
	// via strainerArmCapShaker), so this is the real constraint we want to hold
	// through the tilt. The config's shaker_strainer_offset is only a sanity
	// tolerance now — the measurement conditions it was captured under (arm-1 at
	// some one-off carry-hover) don't match arm-1's actual approach pose for the
	// glass being poured into.
	liveOffset, err := liveRelativePose(fs, linearInputs, b.cfg.ArmName, b.cfg.Arm2Name)
	if err != nil {
		return fmt.Errorf("measure live arm2-in-arm1 offset: %w", err)
	}
	link := motionplan.RelativePoseConstraint{
		FrameA:                   b.cfg.ArmName,
		FrameB:                   b.cfg.Arm2Name,
		Offset:                   liveOffset,
		PositionToleranceMM:      b.cfg.ShakerStrainerOffset.positionToleranceMM(),
		OrientationToleranceDegs: b.cfg.ShakerStrainerOffset.orientationToleranceDegs(),
	}
	// Sanity check the start state and surface the real error ourselves.
	// PlanMotionSequence hides the start-state-check error behind a generic
	// "Failed to solve the first plan" message, so catching it here first saves
	// a debug cycle.
	if cerr := link.CheckAt(fs, linearInputs); cerr != nil {
		return fmt.Errorf("start-state link check (should be identity since we just measured it): %w", cerr)
	}

	// Arm-1's held shaker is allowed over the station's glass obstacle through
	// the caller's overGlass. Arm-2's strainer is a separate carried frame, so
	// it needs its own allow against the same glass obstacle — otherwise the
	// strainer paddle clips the glass volume during the tilt and the planner
	// rejects every IK solution.
	strainerAllowed := b.strainerOnShakerAllowed()
	if b.stationObstacle != "" {
		strainerAllowed = append(strainerAllowed, AllowedCollision{Frame1: arm2HeldObjectFrameName, Frame2: b.stationObstacle})
	}
	// Force arm-1's EE to follow a straight line in world between each pair of consecutive
	// serve-* poses. Without it the planner is free to arc through any x/y/z while rotating,
	// which was producing visible y-axis wander during the tilt even though serve-approach,
	// serve-pre-tilt and serve-tilt all share the same y. Tolerance is intentionally loose:
	// the planner just needs to prefer the straight path, not fail if it has to bow 5mm.
	linearConstraint := motionplan.LinearConstraint{
		LineToleranceMm:          5,
		OrientationToleranceDegs: 5,
	}
	withLink := func(c *motionplan.Constraints) *motionplan.Constraints {
		out := b.withAllowedCollisions(c, strainerAllowed)
		if out == nil {
			out = &motionplan.Constraints{}
		}
		out.LinearConstraint = append(out.LinearConstraint, linearConstraint)
		out.RelativePoseConstraint = append(out.RelativePoseConstraint, link)
		return out
	}

	stages := make([]*poseData, 0, 3)
	labels := make([]string, 0, 3)
	if preTilt != nil {
		stages = append(stages, preTilt)
		labels = append(labels, overGlassLabel+":"+poseServePreTilt)
	}
	stages = append(stages, tilt, approach)
	labels = append(labels, overGlassLabel+":"+poseServeTilt, overGlassLabel+":"+poseServeApproach+":untilt")

	reqs := make([]*armplanning.PlanRequest, len(stages))
	opts := make([]*arm.MoveOptions, len(stages))
	for i, pd := range stages {
		req, err := b.buildSyncedTiltRequest(fs, fsInputs, pd, withLink(overGlass), link)
		if err != nil {
			return fmt.Errorf("build %s: %w", labels[i], err)
		}
		reqs[i] = req
		opts[i] = moveOptionsFromCfg(pd.velDegsPerSec, pd.accDegsPerSec2)
	}

	start := time.Now()
	// 1 turns backtracking off: these moves fail at their goals (reach, collisions), which no earlier ending fixes.
	plans, _, err := armplanning.PlanMotionSequence(ctx, b.logger, reqs, &armplanning.SequenceOptions{BacktrackBranchFactor: 1})
	for i, req := range reqs {
		var p motionplan.Plan
		if i < len(plans) {
			p = plans[i]
		}
		b.savePlan(ctx, req, p, labels[i])
	}
	if err != nil {
		return fmt.Errorf("plan synced tilt: %w", err)
	}
	b.logger.Infof("planned synced tilt (%d moves) in %s", len(plans), time.Since(start).Round(time.Millisecond))

	members := []multiarm.Member{
		{Arm: b.arm, Name: b.cfg.ArmName},
		{Arm: b.arm2, Name: b.cfg.Arm2Name},
	}
	cfg := multiarm.Config{
		Links:            []motionplan.RelativePoseConstraint{link},
		MaxVelRadPerSec:  degsPerSecToRad(b.cfg.ServeVelDegsPerSec),
		MaxAccRadPerSec2: degsPerSecToRad(b.cfg.ServeAccDegsPerSec2),
	}

	// Split by the pour dwell: everything up to the tilt first, then the untilt after.
	tiltUp := make([]motionplan.Trajectory, 0, len(plans)-1)
	for _, p := range plans[:len(plans)-1] {
		tiltUp = append(tiltUp, p.Trajectory())
	}
	untilt := plans[len(plans)-1].Trajectory()

	if _, err := multiarm.Move(ctx, b.logger, fs, members, cfg, tiltUp...); err != nil {
		return fmt.Errorf("multiarm tilt: %w", err)
	}
	if err := sleepCtx(ctx, time.Duration(pourMs)*time.Millisecond); err != nil {
		return fmt.Errorf("synced pour dwell: %w", err)
	}
	if _, err := multiarm.Move(ctx, b.logger, fs, members, cfg, untilt); err != nil {
		return fmt.Errorf("multiarm untilt: %w", err)
	}
	return nil
}

// buildSyncedTiltRequest mirrors buildHeldRequest's held-object goal for arm-1 and
// adds arm-2's world-frame goal computed from arm-1's goal composed with the link
// offset. RelativePoseConstraint needs goals for both linked frames or
// PlanMotionSequence rejects the start state and returns a generic error.
func (b *bartender) buildSyncedTiltRequest(fs *referenceframe.FrameSystem, fsInputs referenceframe.FrameSystemInputs, pd *poseData, constraints *motionplan.Constraints, link motionplan.RelativePoseConstraint) (*armplanning.PlanRequest, error) {
	if b.heldGeomFrame == nil {
		return nil, errors.New("buildSyncedTiltRequest: arm-1 must be holding the shaker")
	}
	if poseAllowed := b.poseAllowedCollisions(pd); len(poseAllowed) > 0 {
		constraints = b.withAllowedCollisions(constraints, poseAllowed)
	}
	if heldAllowed := b.armAndGripperVsHeldAllowed(); len(heldAllowed) > 0 {
		constraints = b.withAllowedCollisions(constraints, heldAllowed)
	}
	linearInputs := fsInputs.ToLinearInputs()
	destTF, err := fs.Transform(linearInputs, referenceframe.NewPoseInFrame(pd.refFrame, pd.pose), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform goal to world: %w", err)
	}
	arm1WorldGoal := destTF.(*referenceframe.PoseInFrame).Pose()

	destComponent := pd.componentName
	if destComponent == "" {
		destComponent = b.cfg.ArmName
	}
	offTF, err := fs.Transform(linearInputs, referenceframe.NewPoseInFrame(heldObjectFrameName, spatialmath.NewZeroPose()), destComponent)
	if err != nil {
		return nil, fmt.Errorf("transform %q into %q: %w", heldObjectFrameName, destComponent, err)
	}
	heldGoalPose := spatialmath.Compose(arm1WorldGoal, offTF.(*referenceframe.PoseInFrame).Pose())
	arm2WorldGoal := spatialmath.Compose(arm1WorldGoal, link.Offset)

	goal := armplanning.NewPlanState(
		referenceframe.FrameSystemPoses{
			heldObjectFrameName: referenceframe.NewPoseInFrame(referenceframe.World, heldGoalPose),
			b.cfg.Arm2Name:      referenceframe.NewPoseInFrame(referenceframe.World, arm2WorldGoal),
		},
		nil,
	)
	return &armplanning.PlanRequest{
		FrameSystem: fs,
		StartState:  armplanning.NewPlanState(nil, fsInputs),
		Goals:       []*armplanning.PlanState{goal},
		Constraints: constraints,
	}, nil
}

// liveRelativePose returns the current world-frame pose of arm2Name expressed in arm1Name's frame.
func liveRelativePose(fs *referenceframe.FrameSystem, linearInputs *referenceframe.LinearInputs, arm1Name, arm2Name string) (spatialmath.Pose, error) {
	a1, err := fs.Transform(linearInputs, referenceframe.NewZeroPoseInFrame(arm1Name), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform %q to world: %w", arm1Name, err)
	}
	a2, err := fs.Transform(linearInputs, referenceframe.NewZeroPoseInFrame(arm2Name), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform %q to world: %w", arm2Name, err)
	}
	return spatialmath.PoseBetween(a1.(*referenceframe.PoseInFrame).Pose(), a2.(*referenceframe.PoseInFrame).Pose()), nil
}

func degsPerSecToRad(degs float64) float64 {
	return degs * math.Pi / 180
}
