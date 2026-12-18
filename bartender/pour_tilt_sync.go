package bartender

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/golang/geo/r3"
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

	shakerAt, err := worldPose(fs, linearInputs, heldObjectFrameName)
	if err != nil {
		return fmt.Errorf("synced pour tilt: %w", err)
	}
	strainerAt, err := worldPose(fs, linearInputs, arm2HeldObjectFrameName)
	if err != nil {
		return fmt.Errorf("synced pour tilt: %w", err)
	}
	strainerInShaker := spatialmath.PoseBetween(shakerAt, strainerAt)

	// Arm-1's held shaker is allowed over the station's glass obstacle through
	// the caller's overGlass. Arm-2's strainer is a separate carried frame, so
	// it needs its own allow against the same glass obstacle — otherwise the
	// strainer paddle clips the glass volume during the tilt and the planner
	// rejects every IK solution.
	strainerAllowed := b.strainerOnShakerAllowed()
	if b.stationObstacle != "" {
		strainerAllowed = append(strainerAllowed, AllowedCollision{Frame1: arm2HeldObjectFrameName, Frame2: b.stationObstacle})
	}
	// Without it the planner may swing the shaker anywhere between serve-* poses. It applies to every
	// goal frame, so both goals are the move's pivot: on the arms themselves it would force arm-2,
	// which swings around the shaker, onto a straight line too, and the link can't hold.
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
		shakerGoal, err := b.syncedTiltShakerGoal(fs, linearInputs, pd)
		if err != nil {
			return fmt.Errorf("build %s: %w", labels[i], err)
		}
		// The move turns about the point its taught poses turn about, which the linear constraint then
		// holds on its straight line.
		pivot := turnPivot(shakerAt, shakerGoal)
		pivotFrames, err := addPourPivotFrames(fs, i, pivot, strainerInShaker)
		if err != nil {
			return fmt.Errorf("build %s: %w", labels[i], err)
		}
		pivotGoal := referenceframe.NewPoseInFrame(referenceframe.World, spatialmath.Compose(shakerGoal, pivot))
		goal := referenceframe.FrameSystemPoses{pivotFrames[0]: pivotGoal, pivotFrames[1]: pivotGoal}
		req, err := b.buildSyncedTiltRequest(fs, fsInputs, pd, withLink(overGlass), goal)
		if err != nil {
			return fmt.Errorf("build %s: %w", labels[i], err)
		}
		reqs[i] = req
		opts[i] = moveOptionsFromCfg(pd.velDegsPerSec, pd.accDegsPerSec2)
		shakerAt = shakerGoal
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

// syncedTiltShakerGoal is buildHeldRequest's world goal for the held shaker at pd.
func (b *bartender) syncedTiltShakerGoal(fs *referenceframe.FrameSystem, inputs *referenceframe.LinearInputs, pd *poseData) (spatialmath.Pose, error) {
	if b.heldGeomFrame == nil {
		return nil, errors.New("arm-1 must be holding the shaker")
	}
	destTF, err := fs.Transform(inputs, referenceframe.NewPoseInFrame(pd.refFrame, pd.pose), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform goal to world: %w", err)
	}
	destComponent := pd.componentName
	if destComponent == "" {
		destComponent = b.cfg.ArmName
	}
	offTF, err := fs.Transform(inputs, referenceframe.NewPoseInFrame(heldObjectFrameName, spatialmath.NewZeroPose()), destComponent)
	if err != nil {
		return nil, fmt.Errorf("transform %q into %q: %w", heldObjectFrameName, destComponent, err)
	}
	return spatialmath.Compose(destTF.(*referenceframe.PoseInFrame).Pose(), offTF.(*referenceframe.PoseInFrame).Pose()), nil
}

// buildSyncedTiltRequest plans to goal under pd's and the held shaker's allowed collisions.
func (b *bartender) buildSyncedTiltRequest(
	fs *referenceframe.FrameSystem, fsInputs referenceframe.FrameSystemInputs, pd *poseData,
	constraints *motionplan.Constraints, goal referenceframe.FrameSystemPoses,
) (*armplanning.PlanRequest, error) {
	if poseAllowed := b.poseAllowedCollisions(pd); len(poseAllowed) > 0 {
		constraints = b.withAllowedCollisions(constraints, poseAllowed)
	}
	if heldAllowed := b.armAndGripperVsHeldAllowed(); len(heldAllowed) > 0 {
		constraints = b.withAllowedCollisions(constraints, heldAllowed)
	}
	return &armplanning.PlanRequest{
		FrameSystem: fs,
		StartState:  armplanning.NewPlanState(nil, fsInputs),
		Goals:       []*armplanning.PlanState{armplanning.NewPlanState(goal, nil)},
		Constraints: constraints,
	}, nil
}

// minPivotTurnRad: a move that turns less than this has no meaningful turn axis.
const minPivotTurnRad = math.Pi / 180

// turnPivot is the point a rigid move from `from` to `to` turns about, in from's frame: the point on
// the move's screw axis nearest from's origin. A move that barely turns gets from's origin.
func turnPivot(from, to spatialmath.Pose) spatialmath.Pose {
	move := spatialmath.PoseBetween(from, to)
	aa := spatialmath.QuatToR4AA(move.Orientation().Quaternion())
	axis := r3.Vector{X: aa.RX, Y: aa.RY, Z: aa.RZ}
	if math.Abs(aa.Theta) < minPivotTurnRad || axis.Norm() == 0 {
		return spatialmath.NewZeroPose()
	}
	axis = axis.Normalize()
	slide := move.Point()
	across := slide.Sub(axis.Mul(axis.Dot(slide)))
	onAxis := across.Add(axis.Cross(across).Mul(1 / math.Tan(aa.Theta/2))).Mul(0.5)
	return spatialmath.NewPoseFromPoint(onAxis.Sub(axis.Mul(axis.Dot(onAxis))))
}

// addPourPivotFrames adds move i's pivot on the held shaker and the same point on the arm-2 strainer,
// and returns their names in that order.
func addPourPivotFrames(fs *referenceframe.FrameSystem, i int, pivotInShaker, strainerInShaker spatialmath.Pose) ([2]string, error) {
	names := [2]string{fmt.Sprintf("shaker-pour-pivot-%d", i), fmt.Sprintf("strainer-pour-pivot-%d", i)}
	for j, f := range []struct {
		parent string
		pose   spatialmath.Pose
	}{
		{heldObjectFrameName, pivotInShaker},
		{arm2HeldObjectFrameName, spatialmath.Compose(spatialmath.PoseInverse(strainerInShaker), pivotInShaker)},
	} {
		frame, err := referenceframe.NewStaticFrame(names[j], f.pose)
		if err != nil {
			return names, err
		}
		if err := fs.AddFrame(frame, fs.Frame(f.parent)); err != nil {
			return names, err
		}
	}
	return names, nil
}

func worldPose(fs *referenceframe.FrameSystem, inputs *referenceframe.LinearInputs, name string) (spatialmath.Pose, error) {
	tf, err := fs.Transform(inputs, referenceframe.NewZeroPoseInFrame(name), referenceframe.World)
	if err != nil {
		return nil, fmt.Errorf("transform %q to world: %w", name, err)
	}
	return tf.(*referenceframe.PoseInFrame).Pose(), nil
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
