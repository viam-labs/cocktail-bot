package bartender

import (
	"context"
	"fmt"
	"time"

	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/referenceframe"
)

const (
	poseHome         = "home"
	poseHover        = "hover"
	poseCarryHover   = "carry-hover"
	poseLift         = "lift"
	poseGrab         = "grab"
	posePourApproach = "pour-approach"
	posePourTilt     = "pour-tilt"
)

func (b *bartender) pickupPourReturn(ctx context.Context, bottleSwitchName string, pourMs int) error {
	bottleSw, err := b.findSwitch(bottleSwitchName)
	if err != nil {
		return err
	}
	trip, err := b.pickupBottle(ctx, bottleSw)
	if err != nil {
		return err
	}

	if _, err := b.carryHeldToUniversal(ctx, posePourApproach); err != nil {
		return fmt.Errorf("carry to pour-approach: %w", err)
	}
	pourOpts := b.pourMoveOptions()
	if _, err := b.moveArmToPoseWithOpts(ctx, posePourTilt, pourOpts); err != nil {
		return fmt.Errorf("pour-tilt: %w", err)
	}
	if err := sleepCtx(ctx, time.Duration(pourMs)*time.Millisecond); err != nil {
		return fmt.Errorf("pour dwell: %w", err)
	}
	if _, err := b.moveArmToPoseWithOpts(ctx, posePourApproach, pourOpts); err != nil {
		return fmt.Errorf("pour-upright: %w", err)
	}

	return b.returnBottle(ctx, bottleSw, trip)
}

// bottleTrip is what pickupBottle changed to reach a bottle, for returnBottle to undo.
type bottleTrip struct {
	// Blocker moved to parking, or "" when nothing was in the way.
	parkedBlocker string
	openedFridge  bool
}

// Ends holding the bottle at its carry-hover pose.
func (b *bartender) pickupBottle(ctx context.Context, bottleSw toggleswitch.Switch) (bottleTrip, error) {
	if b.cfg.isFridgeSlot(bottleSw.Name().ShortName()) {
		return b.pickupFridgeBottle(ctx, bottleSw)
	}
	parkedBlocker, extraAllowed, err := b.prepareBlockerFor(ctx, bottleSw)
	if err != nil {
		return bottleTrip{}, err
	}
	if err := b.pickupBottleAt(ctx, bottleSw, extraAllowed); err != nil {
		return bottleTrip{}, err
	}
	return bottleTrip{parkedBlocker: parkedBlocker}, nil
}

// pickupFridgeBottle opens the fridge unless it already stands open, then picks the bottle up
// like any other. The fridge has one row, so there is never a blocker to park.
func (b *bartender) pickupFridgeBottle(ctx context.Context, bottleSw toggleswitch.Switch) (bottleTrip, error) {
	name := bottleSw.Name().ShortName()
	blocker, err := b.blockerForTarget(ctx, bottleSw)
	if err != nil {
		return bottleTrip{}, err
	}
	if blocker != "" {
		return bottleTrip{}, fmt.Errorf("fridge slot %q is blocked_by %q, but the fridge has one row and nothing to park", name, blocker)
	}
	var trip bottleTrip
	if b.fridgeDoorOpenDegs() == 0 {
		if err := b.openFridgeDoor(ctx); err != nil {
			return bottleTrip{}, fmt.Errorf("open fridge for %s: %w", name, err)
		}
		trip.openedFridge = true
	}
	if err := b.pickupBottleAt(ctx, bottleSw, nil); err != nil {
		return bottleTrip{}, err
	}
	return trip, nil
}

// bottleSpotAllowed is what moves to and from a bottle spot may touch: the spot's own bottle and the
// bottles protector.
func (b *bartender) bottleSpotAllowed(name string, extra []AllowedCollision) []AllowedCollision {
	allowed := append(b.pickupAllowedCollisions(name), b.bottlesProtectorAllowed()...)
	return append(allowed, extra...)
}

// pickupBottleAt picks up the bottle at sw and leaves it held at sw's carry-hover.
func (b *bartender) pickupBottleAt(ctx context.Context, bottleSw toggleswitch.Switch, extra []AllowedCollision) error {
	steps, err := b.pickupSteps(ctx, bottleSw, extra)
	if err != nil {
		return err
	}
	return b.runBottleSteps(ctx, "pickup:"+bottleSw.Name().ShortName(), steps)
}

// transferBottle picks up the bottle at from and sets it down at to, planned as one sequence: how
// the arm takes hold of the bottle decides whether it can still set it down, so the planner
// backtracks over the whole trip.
func (b *bartender) transferBottle(ctx context.Context, fromSw toggleswitch.Switch, fromExtra []AllowedCollision, toSw toggleswitch.Switch, toExtra []AllowedCollision) error {
	pickup, err := b.pickupSteps(ctx, fromSw, fromExtra)
	if err != nil {
		return err
	}
	setDown, err := b.setDownSteps(ctx, toSw, toExtra, pickup[len(pickup)-1].move.holding)
	if err != nil {
		return err
	}
	label := "transfer:" + fromSw.Name().ShortName() + ":" + toSw.Name().ShortName()
	return b.runBottleSteps(ctx, label, append(pickup, setDown...))
}

// bottleStep is one move of a bottle's trip and what the gripper does once the arm gets there.
type bottleStep struct {
	move  seqMove
	what  string
	after func(context.Context) error
}

// pickupSteps open the gripper over the bottle at sw, close it around the bottle and lift it to
// sw's carry-hover.
func (b *bartender) pickupSteps(ctx context.Context, sw toggleswitch.Switch, extra []AllowedCollision) ([]bottleStep, error) {
	name := sw.Name().ShortName()
	allowed := b.bottleSpotAllowed(name, extra)
	hover, err := b.poseSwitchMove(ctx, sw, poseHover, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch hover %s: %w", name, err)
	}
	grab, err := b.linearSwitchMove(ctx, sw, poseGrab, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch grab %s: %w", name, err)
	}
	lift, err := b.linearCarrySwitchMove(ctx, sw, poseLift, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch lift %s: %w", name, err)
	}
	carryHover, err := b.linearCarrySwitchMove(ctx, sw, poseCarryHover, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch carry-hover %s: %w", name, err)
	}
	held, err := b.heldFrameAfter(ctx, grab.pd, b.cfg.HeldBottleGeometry)
	if err != nil {
		return nil, fmt.Errorf("held bottle at %s grab: %w", name, err)
	}
	lift.holding, carryHover.holding = held, held
	open := func(ctx context.Context) error {
		if err := b.gripperOpen(ctx); err != nil {
			return fmt.Errorf("open gripper: %w", err)
		}
		return nil
	}
	closeOnBottle := func(ctx context.Context) error {
		if _, err := b.gripper.Grab(ctx, nil); err != nil {
			return fmt.Errorf("close gripper on %s: %w", name, err)
		}
		if err := b.attachHeld(ctx, b.cfg.HeldBottleGeometry); err != nil {
			return fmt.Errorf("attach held bottle: %w", err)
		}
		return nil
	}
	return []bottleStep{
		{move: hover, what: "hover " + name, after: open},
		{move: grab, what: "linear-grab " + name, after: closeOnBottle},
		{move: lift, what: "linear-lift " + name},
		{move: carryHover, what: "carry-hover " + name},
	}, nil
}

// setDownSteps carry a bottle held as held to sw's carry-hover, lower it into sw, let go and back
// the empty gripper out to sw's hover.
func (b *bartender) setDownSteps(ctx context.Context, sw toggleswitch.Switch, extra []AllowedCollision, held referenceframe.Frame) ([]bottleStep, error) {
	name := sw.Name().ShortName()
	allowed := b.bottleSpotAllowed(name, extra)
	carryHover, err := b.carryHeldLevelSwitchMove(ctx, sw, poseCarryHover, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch carry-hover %s: %w", name, err)
	}
	lift, err := b.linearCarrySwitchMove(ctx, sw, poseLift, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch lift %s: %w", name, err)
	}
	grab, err := b.linearCarrySwitchMove(ctx, sw, poseGrab, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch grab %s: %w", name, err)
	}
	retreat, err := b.linearSwitchMove(ctx, sw, poseHover, allowed, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch hover %s: %w", name, err)
	}
	carryHover.holding, lift.holding, grab.holding, retreat.holding = held, held, held, nil
	release := func(ctx context.Context) error {
		if err := b.gripperOpen(ctx); err != nil {
			return fmt.Errorf("release gripper: %w", err)
		}
		return nil
	}
	return []bottleStep{
		{move: carryHover, what: "carry back to " + name + " carry-hover"},
		{move: lift, what: "linear-over " + name},
		{move: grab, what: "linear-return " + name, after: release},
		{move: retreat, what: "linear-retreat " + name},
	}, nil
}

// runBottleSteps plans steps as one sequence, so the planner backtracks across all of them, then
// runs them.
func (b *bartender) runBottleSteps(ctx context.Context, label string, steps []bottleStep) error {
	moves := make([]seqMove, len(steps))
	for i, s := range steps {
		moves[i] = s.move
	}
	plans, err := b.planPoseSequence(ctx, label, moves)
	if err != nil {
		return err
	}
	for i, s := range steps {
		if err := b.executePlan(ctx, plans[i], s.move.opts, s.move.label); err != nil {
			return fmt.Errorf("%s: %w", s.what, err)
		}
		if s.after == nil {
			continue
		}
		if err := s.after(ctx); err != nil {
			return err
		}
	}
	return nil
}

// shakerGrip names the poses one way of gripping the shaker at shaker-home uses.
type shakerGrip struct {
	hover, approach, lift, carryHover string
}

func (b *bartender) shakerHomeGrip() shakerGrip {
	return shakerGrip{
		hover:      poseShakerHomeHover,
		approach:   poseShakerHomeApproach,
		lift:       poseShakerHomeLift,
		carryHover: poseShakerHomeCarryHover,
	}
}

// grabShakerAtHome picks up the shaker from shaker-home using the
// shaker-home-* poses on sw and leaves it held at shaker-home-carry-hover.
func (b *bartender) grabShakerAtHome(ctx context.Context, sw toggleswitch.Switch) error {
	return b.grabShakerAtHomeUsing(ctx, sw, b.shakerHomeGrip(), b.cfg.HeldShakerGeometry)
}

func (b *bartender) grabShakerAtHomeUsing(ctx context.Context, sw toggleswitch.Switch, grip shakerGrip, held *HeldObjectGeometry) error {
	shakerAllow := b.pickupAllowedCollisions("shaker")

	// Sequence hover+approach+lift so hover's IK branch has to leave both
	// linear-descend moves reachable.
	hover, err := b.poseSwitchMove(ctx, sw, grip.hover, nil, nil)
	if err != nil {
		return fmt.Errorf("fetch shaker hover: %w", err)
	}
	approach, err := b.linearSwitchMove(ctx, sw, grip.approach, shakerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch shaker approach: %w", err)
	}
	lift, err := b.linearSwitchMove(ctx, sw, grip.lift, shakerAllow, nil)
	if err != nil {
		return fmt.Errorf("fetch shaker lift: %w", err)
	}
	plans, err := b.planPoseSequence(ctx, "shaker-pickup:"+sw.Name().ShortName(), []seqMove{hover, approach, lift})
	if err != nil {
		return err
	}
	if err := b.executePlan(ctx, plans[0], hover.opts, hover.label); err != nil {
		return fmt.Errorf("shaker-hover: %w", err)
	}
	if err := b.gripperOpen(ctx); err != nil {
		return fmt.Errorf("open gripper before shaker grab: %w", err)
	}
	if err := b.executePlan(ctx, plans[1], approach.opts, approach.label); err != nil {
		return fmt.Errorf("linear-to shaker grab: %w", err)
	}
	if err := b.executePlan(ctx, plans[2], lift.opts, lift.label); err != nil {
		return fmt.Errorf("linear-lift shaker before closing: %w", err)
	}
	if _, err := b.gripper.Grab(ctx, nil); err != nil {
		return fmt.Errorf("close gripper on shaker: %w", err)
	}
	if err := b.attachHeld(ctx, held); err != nil {
		return fmt.Errorf("attach held shaker: %w", err)
	}
	if _, err := b.carryHeldLevel(ctx, sw, grip.carryHover, shakerAllow...); err != nil {
		return fmt.Errorf("carry to shaker carry-hover: %w", err)
	}
	return nil
}

// returnShakerHome is the inverse of grabShakerAtHome: it sets the held shaker
// down at shaker-home using the shaker-home-* poses on sw and backs the empty
// gripper out to shaker-home-hover.
func (b *bartender) returnShakerHome(ctx context.Context, sw toggleswitch.Switch) error {
	return b.returnShakerHomeUsing(ctx, sw, b.shakerHomeGrip())
}

func (b *bartender) returnShakerHomeUsing(ctx context.Context, sw toggleswitch.Switch, grip shakerGrip) error {
	shakerAllow := b.pickupAllowedCollisions("shaker")

	if _, err := b.carryHeldLevel(ctx, sw, grip.carryHover, shakerAllow...); err != nil {
		return fmt.Errorf("carry back to shaker carry-hover: %w", err)
	}
	if _, err := b.linearCarryToPose(ctx, sw, grip.lift, shakerAllow...); err != nil {
		return fmt.Errorf("linear-descend to shaker lift: %w", err)
	}
	if err := b.gripperOpen(ctx); err != nil {
		return fmt.Errorf("release shaker grip at lift: %w", err)
	}
	if _, err := b.linearMoveToPose(ctx, sw, grip.approach, shakerAllow...); err != nil {
		return fmt.Errorf("linear-descend further to shaker grab: %w", err)
	}
	if _, err := b.linearMoveToPose(ctx, sw, grip.hover, shakerAllow...); err != nil {
		return fmt.Errorf("linear-retreat from shaker: %w", err)
	}
	return nil
}

// Parks the arm at the carry-hover for the given shaker source with the shaker
// gripped and the HeldObjectGeometry attached, so an operator can open the
// simulation and visually confirm the capsule position relative to the gripper.
// Does not release.
func (b *bartender) pickupShaker(ctx context.Context, sw toggleswitch.Switch, source string) error {
	shakerAllow := b.pickupAllowedCollisions(source)
	switch source {
	case "shaker-home":
		if _, err := b.moveArmToPoseOnSwitch(ctx, sw, poseShakerHomeHover); err != nil {
			return fmt.Errorf("shaker-home-hover: %w", err)
		}
		if err := b.gripperOpen(ctx); err != nil {
			return fmt.Errorf("open gripper before shaker grab: %w", err)
		}
		if _, err := b.linearMoveToPose(ctx, sw, poseShakerHomeApproach, shakerAllow...); err != nil {
			return fmt.Errorf("linear-to shaker-home-approach: %w", err)
		}
		if _, err := b.linearMoveToPose(ctx, sw, poseShakerHomeLift, shakerAllow...); err != nil {
			return fmt.Errorf("linear-lift shaker before closing: %w", err)
		}
		if _, err := b.gripper.Grab(ctx, nil); err != nil {
			return fmt.Errorf("close gripper on shaker-home: %w", err)
		}
		if err := b.attachHeld(ctx, b.cfg.HeldShakerGeometry); err != nil {
			return fmt.Errorf("attach held shaker from shaker-home: %w", err)
		}
		if _, err := b.carryHeldLevel(ctx, sw, poseShakerHomeCarryHover, shakerAllow...); err != nil {
			return fmt.Errorf("carry to shaker-home-carry-hover: %w", err)
		}
	default:
		return fmt.Errorf("pickupShaker: unknown source %q (want shaker-home)", source)
	}
	return nil
}

// Starts from anywhere with the bottle held upright; ends empty-handed at home.
// Undoes only what trip did: a blocker whose slot was empty was never parked,
// and a fridge that already stood open stays open.
func (b *bartender) returnBottle(ctx context.Context, bottleSw toggleswitch.Switch, trip bottleTrip) error {
	blockerName, err := b.blockerForTarget(ctx, bottleSw)
	if err != nil {
		return err
	}
	if err := b.returnBottleAt(ctx, bottleSw, b.extraAllowedForBlocker(blockerName)); err != nil {
		return err
	}
	if err := b.restoreBlocker(ctx, trip.parkedBlocker); err != nil {
		return err
	}
	if trip.openedFridge {
		if err := b.closeFridgeDoor(ctx); err != nil {
			return fmt.Errorf("close fridge after returning %s: %w", bottleSw.Name().ShortName(), err)
		}
	}
	return nil
}

// returnBottleAt sets the held bottle down at sw and backs the empty gripper out to sw's hover.
func (b *bartender) returnBottleAt(ctx context.Context, bottleSw toggleswitch.Switch, extra []AllowedCollision) error {
	steps, err := b.setDownSteps(ctx, bottleSw, extra, b.heldGeomFrame)
	if err != nil {
		return err
	}
	return b.runBottleSteps(ctx, "return:"+bottleSw.Name().ShortName(), steps)
}

// blockerForTarget returns the slot name declared via blocked_by on the
// target's hover pose, or empty when the target has no blocker.
func (b *bartender) blockerForTarget(ctx context.Context, bottleSw toggleswitch.Switch) (string, error) {
	pd, err := fetchPose(ctx, bottleSw, poseHover)
	if err != nil {
		return "", fmt.Errorf("fetch hover for blocker lookup: %w", err)
	}
	return pd.blockedBy, nil
}

func (b *bartender) slotOccupied(slotName string) bool {
	if b.dataStore == nil {
		return false
	}
	_, ok := b.dataStore.SlotAssignments()[slotName]
	return ok
}

func (b *bartender) shuffleBlockerToParking(ctx context.Context, blockerName string) error {
	if err := b.checkParkingClear(); err != nil {
		return err
	}
	if b.cfg.ParkingSwitchName == "" {
		return fmt.Errorf("blocker %q is in the way but parking_switch_name is unset", blockerName)
	}
	if b.slotOccupied(b.cfg.ParkingSwitchName) {
		return fmt.Errorf("parking slot %q has an assigned bottle; clear it first", b.cfg.ParkingSwitchName)
	}
	blockerSw, err := b.findSwitch(blockerName)
	if err != nil {
		return fmt.Errorf("find blocker switch %q: %w", blockerName, err)
	}
	parkingSw, err := b.findSwitch(b.cfg.ParkingSwitchName)
	if err != nil {
		return fmt.Errorf("find parking switch %q: %w", b.cfg.ParkingSwitchName, err)
	}
	if err := b.transferBottle(ctx, blockerSw, nil, parkingSw, nil); err != nil {
		return fmt.Errorf("park blocker %s at %s: %w", blockerName, b.cfg.ParkingSwitchName, err)
	}
	parkingGrab, err := fetchPose(ctx, parkingSw, poseGrab)
	if err != nil {
		return fmt.Errorf("fetch parking grab pose: %w", err)
	}
	gripPoint, err := b.gripPointAtPose(ctx, parkingGrab)
	if err != nil {
		return fmt.Errorf("locate parked bottle: %w", err)
	}
	if err := b.attachParked(gripPoint); err != nil {
		return fmt.Errorf("attach parked-bottle geometry: %w", err)
	}
	return nil
}

func (b *bartender) shuffleBlockerFromParking(ctx context.Context, parkingSw toggleswitch.Switch, blockerName string) error {
	blockerSw, err := b.findSwitch(blockerName)
	if err != nil {
		return fmt.Errorf("find blocker switch %q: %w", blockerName, err)
	}
	b.detachParked()
	if err := b.transferBottle(ctx, parkingSw, nil, blockerSw, nil); err != nil {
		return fmt.Errorf("return blocker from parking to %s: %w", blockerName, err)
	}
	return nil
}

func (b *bartender) carryHeldToUniversal(ctx context.Context, poseName string) (time.Duration, error) {
	_, sw, err := b.resolvePose(ctx, poseName)
	if err != nil {
		return 0, err
	}
	return b.carryHeldLevel(ctx, sw, poseName)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
