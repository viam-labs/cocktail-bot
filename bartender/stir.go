package bartender

import (
	"context"
	"fmt"
	"time"
)

const (
	poseStirStorageHover = "stir-storage-hover"
	poseStirStoragePlace = "stir-storage-place"
	poseStirHover        = "stir-hover"
	poseStirInsert       = "stir-insert"

	defaultStirStation = "stir"

	stirrerPickupKey = "stirrer"
)

// stir takes the stirrer from storage, stirs in the shaker at shaker-home, and puts the stirrer back.
// The held stirrer geometry is attached from gripper close to gripper open.
func (b *bartender) stir(ctx context.Context, stationSwitchName string, dwellMs int) error {
	sw, err := b.findSwitch(stationSwitchName)
	if err != nil {
		return err
	}
	station := sw.Name().ShortName()
	storageAllow := b.pickupAllowedCollisions(stirrerPickupKey)
	shakerAllow := b.pickupAllowedCollisions("shaker")

	hover, err := b.poseSwitchMove(ctx, sw, poseStirStorageHover, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-storage-hover: %w", err)
	}
	place, err := b.linearSwitchMove(ctx, sw, poseStirStoragePlace, storageAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-storage-place: %w", err)
	}
	pickupPlans, err := b.planPoseSequence(ctx, "stir:pickup:"+station, []seqMove{hover, place})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, pickupPlans[0], hover.opts, hover.label); err != nil {
		return fmt.Errorf("stir-storage-hover: %w", err)
	}
	if err := b.gripperOpen(ctx); err != nil {
		return fmt.Errorf("open gripper before stirrer grab: %w", err)
	}
	if err := b.executePlan(ctx, pickupPlans[1], place.opts, place.label); err != nil {
		return fmt.Errorf("linear-to stir-storage-place: %w", err)
	}
	if _, err := b.gripper.Grab(ctx, nil); err != nil {
		return fmt.Errorf("close gripper on stirrer: %w", err)
	}
	if err := b.attachHeld(ctx, b.cfg.HeldStirrerGeometry); err != nil {
		return fmt.Errorf("attach held stirrer: %w", err)
	}

	lift, err := b.linearCarrySwitchMove(ctx, sw, poseStirStorageHover, storageAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-storage-hover lift: %w", err)
	}
	carryIn, err := b.carryHeldSwitchMove(ctx, sw, poseStirHover, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-hover: %w", err)
	}
	insert, err := b.linearCarrySwitchMove(ctx, sw, poseStirInsert, shakerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-insert: %w", err)
	}
	insertPlans, err := b.planPoseSequence(ctx, "stir:insert:"+station, []seqMove{lift, carryIn, insert})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, insertPlans[0], lift.opts, lift.label); err != nil {
		return fmt.Errorf("linear-lift stirrer to stir-storage-hover: %w", err)
	}
	if err := b.executePlan(ctx, insertPlans[1], carryIn.opts, carryIn.label); err != nil {
		return fmt.Errorf("carry stirrer to stir-hover: %w", err)
	}
	if err := b.executePlan(ctx, insertPlans[2], insert.opts, insert.label); err != nil {
		return fmt.Errorf("linear-insert stirrer to stir-insert: %w", err)
	}

	dwell := time.Duration(dwellMs) * time.Millisecond
	if err := b.circleAroundPose(ctx, sw, poseStirInsert, dwell, shakerAllow...); err != nil {
		return fmt.Errorf("stir around stir-insert: %w", err)
	}

	retract, err := b.linearCarrySwitchMove(ctx, sw, poseStirHover, shakerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-hover retract: %w", err)
	}
	carryBack, err := b.carryHeldSwitchMove(ctx, sw, poseStirStorageHover, storageAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-storage-hover return: %w", err)
	}
	placeBack, err := b.linearCarrySwitchMove(ctx, sw, poseStirStoragePlace, storageAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch stir-storage-place return: %w", err)
	}
	returnPlans, err := b.planPoseSequence(ctx, "stir:return:"+station, []seqMove{retract, carryBack, placeBack})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, returnPlans[0], retract.opts, retract.label); err != nil {
		return fmt.Errorf("linear-retract stirrer to stir-hover: %w", err)
	}
	if err := b.executePlan(ctx, returnPlans[1], carryBack.opts, carryBack.label); err != nil {
		return fmt.Errorf("carry stirrer back to stir-storage-hover: %w", err)
	}
	if err := b.executePlan(ctx, returnPlans[2], placeBack.opts, placeBack.label); err != nil {
		return fmt.Errorf("linear-return stirrer to stir-storage-place: %w", err)
	}

	if err := b.gripperOpen(ctx); err != nil {
		return fmt.Errorf("release stirrer: %w", err)
	}
	if _, err := b.linearMoveToPose(ctx, sw, poseStirStorageHover, storageAllow...); err != nil {
		return fmt.Errorf("linear-retreat to stir-storage-hover: %w", err)
	}
	return nil
}
