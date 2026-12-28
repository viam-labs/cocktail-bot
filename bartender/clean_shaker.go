package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	toggleswitch "go.viam.com/rdk/components/switch"
)

const (
	poseCleanerGrabHover      = "cleaner-grab-hover"
	poseCleanerGrabApproach   = "cleaner-grab-approach"
	poseCleanerGrabLift       = "cleaner-grab-lift"
	poseCleanerGrabCarryHover = "cleaner-grab-carry-hover"
	poseCleanerHover          = "cleaner-hover"
	poseCleanerMidHover       = "cleaner-mid-hover"
	poseCleanerFlipHover      = "cleaner-flip-hover"
	poseCleanerApproach       = "cleaner-approach"
	poseCleanerPress          = "cleaner-press"
)

type cleanShakerRequest struct {
	station        string
	powerOnDelayMs int
	dwellMs        int
	drainMs        int
}

// cleanShaker picks the shaker up from shaker-home with the cleaner-grab-*
// poses, cleans it, and sets it back down at shaker-home with the same grip.
func (b *bartender) cleanShaker(ctx context.Context, req cleanShakerRequest) error {
	if b.heldGeomFrame != nil {
		return errors.New("clean_shaker: gripper must be empty with the shaker at shaker-home")
	}
	sw, err := b.findSwitch(req.station)
	if err != nil {
		return err
	}
	grip := b.cleanerGrip()
	if err := b.grabShakerAtHomeUsing(ctx, sw, grip, b.cleanerHeldShakerGeometry()); err != nil {
		return err
	}
	if err := b.cleanHeldShaker(ctx, sw, req); err != nil {
		return err
	}
	return b.returnShakerHomeUsing(ctx, sw, grip)
}

// cleanHeldShaker carries the held shaker to the cleaner, rinses it upside down
// on the cleaner, which sprays while the shaker is pressed onto it, and ends
// holding it upright at cleaner-hover. The grip must be low enough to flip it.
func (b *bartender) cleanHeldShaker(ctx context.Context, sw toggleswitch.Switch, req cleanShakerRequest) error {
	station := sw.Name().ShortName()
	cleanerAllow := b.cleanerAllowed()

	// The flip turns the shaker in place through cleaner-mid-hover, which sets the side its mouth passes
	// over. Each turn is a linear move, so it can only go the direct way: if a joint limit blocks that, it
	// fails to plan rather than rolling the long way round, mouth over the table, and the sequence
	// backtracks to arrive at cleaner-hover in a configuration the whole flip fits in.
	toHover, err := b.carryHeldLevelSwitchMove(ctx, sw, poseCleanerHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-hover: %w", err)
	}
	toMidDown, err := b.linearSwitchMove(ctx, sw, poseCleanerMidHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-mid-hover (down): %w", err)
	}
	toFlip, err := b.linearSwitchMove(ctx, sw, poseCleanerFlipHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-flip-hover: %w", err)
	}
	toApproach, err := b.linearCarrySwitchMove(ctx, sw, poseCleanerApproach, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-approach (down): %w", err)
	}
	toPress, err := b.linearCarrySwitchMove(ctx, sw, poseCleanerPress, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-press: %w", err)
	}
	preRinse, err := b.planPoseSequence(ctx, "clean:to-press:"+station, []seqMove{toHover, toMidDown, toFlip, toApproach, toPress})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, preRinse[0], toHover.opts, toHover.label); err != nil {
		return fmt.Errorf("carry to cleaner-hover: %w", err)
	}
	if err := b.executePlan(ctx, preRinse[1], toMidDown.opts, toMidDown.label); err != nil {
		return fmt.Errorf("mid-hover before flipping shaker upside down: %w", err)
	}
	if err := b.executePlan(ctx, preRinse[2], toFlip.opts, toFlip.label); err != nil {
		return fmt.Errorf("flip shaker upside down at cleaner-hover: %w", err)
	}
	if err := b.executePlan(ctx, preRinse[3], toApproach.opts, toApproach.label); err != nil {
		return fmt.Errorf("linear-lower to cleaner-approach: %w", err)
	}
	if err := b.executePlan(ctx, preRinse[4], toPress.opts, toPress.label); err != nil {
		return fmt.Errorf("linear-press onto cleaner: %w", err)
	}

	if err := b.rinse(ctx, req); err != nil {
		return err
	}

	fromPress, err := b.linearCarrySwitchMove(ctx, sw, poseCleanerApproach, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-approach (up): %w", err)
	}
	fromApproach, err := b.linearCarrySwitchMove(ctx, sw, poseCleanerFlipHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-flip-hover (up): %w", err)
	}
	toMidUp, err := b.linearSwitchMove(ctx, sw, poseCleanerMidHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-mid-hover (up): %w", err)
	}
	toHoverBack, err := b.linearSwitchMove(ctx, sw, poseCleanerHover, cleanerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch cleaner-hover (upright): %w", err)
	}
	postRinse, err := b.planPoseSequence(ctx, "clean:to-hover:"+station, []seqMove{fromPress, fromApproach, toMidUp, toHoverBack})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, postRinse[0], fromPress.opts, fromPress.label); err != nil {
		return fmt.Errorf("linear-release from cleaner: %w", err)
	}
	if err := b.executePlan(ctx, postRinse[1], fromApproach.opts, fromApproach.label); err != nil {
		return fmt.Errorf("linear-retreat to cleaner-flip-hover: %w", err)
	}
	if err := b.executePlan(ctx, postRinse[2], toMidUp.opts, toMidUp.label); err != nil {
		return fmt.Errorf("mid-hover before flipping shaker upright: %w", err)
	}
	if err := b.executePlan(ctx, postRinse[3], toHoverBack.opts, toHoverBack.label); err != nil {
		return fmt.Errorf("flip shaker upright at cleaner-hover: %w", err)
	}
	return nil
}

func (b *bartender) rinse(ctx context.Context, req cleanShakerRequest) error {
	if err := sleepCtx(ctx, time.Duration(req.powerOnDelayMs)*time.Millisecond); err != nil {
		return fmt.Errorf("power-on delay: %w", err)
	}
	stopCleaner, err := b.startCleaner(ctx)
	if err != nil {
		return err
	}
	if err := sleepCtx(ctx, time.Duration(req.dwellMs)*time.Millisecond); err != nil {
		_ = stopCleaner()
		return fmt.Errorf("rinse dwell: %w", err)
	}
	if err := stopCleaner(); err != nil {
		return err
	}
	if err := sleepCtx(ctx, time.Duration(req.drainMs)*time.Millisecond); err != nil {
		return fmt.Errorf("drain dwell: %w", err)
	}
	return nil
}

func (b *bartender) cleanerGrip() shakerGrip {
	return shakerGrip{
		hover:      poseCleanerGrabHover,
		approach:   poseCleanerGrabApproach,
		lift:       poseCleanerGrabLift,
		carryHover: poseCleanerGrabCarryHover,
	}
}

func (b *bartender) cleanerHeldShakerGeometry() *HeldObjectGeometry {
	if sc := b.cfg.ShakerCleaning; sc != nil && sc.HeldShakerGeometry != nil {
		return sc.HeldShakerGeometry
	}
	return b.cfg.HeldShakerGeometry
}
