package bartender

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/motionplan/multiarm"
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
	offset := b.cfg.ShakerStrainerOffset
	if offset == nil {
		return errors.New("synced pour tilt: shaker_strainer_offset is required")
	}

	link := motionplan.RelativePoseConstraint{
		FrameA: b.cfg.ArmName,
		FrameB: b.cfg.Arm2Name,
		Offset: spatialmath.NewPose(
			r3.Vector{X: offset.XMM, Y: offset.YMM, Z: offset.ZMM},
			&spatialmath.OrientationVectorDegrees{OX: offset.OX, OY: offset.OY, OZ: offset.OZ, Theta: offset.ThetaDeg},
		),
		PositionToleranceMM:      offset.positionToleranceMM(),
		OrientationToleranceDegs: offset.orientationToleranceDegs(),
	}
	withLink := func(c *motionplan.Constraints) *motionplan.Constraints {
		out := b.withAllowedCollisions(c, b.strainerOnShakerAllowed())
		if out == nil {
			out = &motionplan.Constraints{}
		}
		out.RelativePoseConstraint = append(out.RelativePoseConstraint, link)
		return out
	}

	// One sequence covers tilt-up and untilt so the planner can backtrack across them if a bad
	// IK branch on the tilt would block the untilt. Dwell happens between separate Move calls.
	moves := make([]seqMove, 0, 3)
	if preTilt != nil {
		moves = append(moves, seqMove{
			label:       overGlassLabel + ":" + poseServePreTilt,
			pd:          preTilt,
			constraints: withLink(overGlass),
			opts:        moveOptionsFromCfg(preTilt.velDegsPerSec, preTilt.accDegsPerSec2),
		})
	}
	moves = append(moves,
		seqMove{
			label:       overGlassLabel + ":" + poseServeTilt,
			pd:          tilt,
			constraints: withLink(overGlass),
			opts:        moveOptionsFromCfg(tilt.velDegsPerSec, tilt.accDegsPerSec2),
		},
		seqMove{
			label:       overGlassLabel + ":" + poseServeApproach + ":untilt",
			pd:          approach,
			constraints: withLink(overGlass),
			opts:        moveOptionsFromCfg(approach.velDegsPerSec, approach.accDegsPerSec2),
		},
	)

	plans, err := b.planPoseSequence(ctx, overGlassLabel+":synced-tilt", moves)
	if err != nil {
		return fmt.Errorf("plan synced tilt: %w", err)
	}

	fs, _, err := b.currentInputs(ctx)
	if err != nil {
		return fmt.Errorf("frame system for synced tilt: %w", err)
	}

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

func degsPerSecToRad(degs float64) float64 {
	return degs * math.Pi / 180
}
