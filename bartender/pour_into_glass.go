package bartender

import (
	"context"
	"errors"
	"fmt"

	toggleswitch "go.viam.com/rdk/components/switch"
)

const (
	posePourGlassApproach = "direct-pour-approach"
	posePourGlassTilt     = "direct-pour-tilt"
	posePourGlassRecover  = "direct-pour-recover"
)

// pourIntoGlass pours straight from the bottle. With a glass it uses that glass's direct-pour poses;
// without one, the first pose switcher that defines them.
func (b *bartender) pourIntoGlass(ctx context.Context, ingredient string, oz float64, glass *Glass) error {
	scale := b.glassScale(glass)
	rp, err := b.resolvePour(ingredient, oz, scale != nil)
	if err != nil {
		return err
	}
	bottleSw := rp.bottleSw

	poses := map[string]*poseData{}
	var glassSw toggleswitch.Switch
	glassSwName, glassAllow := b.glassServe(glass, "")
	if glassSwName != "" {
		if glassSw, err = b.findSwitch(glassSwName); err != nil {
			return fmt.Errorf("glass %q: %w", glass.ID, err)
		}
	}
	for _, name := range []string{posePourGlassApproach, posePourGlassTilt, posePourGlassRecover} {
		var pd *poseData
		if glassSw != nil {
			pd, err = fetchPose(ctx, glassSw, name)
		} else {
			pd, _, err = b.resolvePose(ctx, name)
		}
		if err != nil {
			return fmt.Errorf("direct pour into glass needs %q, %q and %q: %w",
				posePourGlassApproach, posePourGlassTilt, posePourGlassRecover, err)
		}
		poses[name] = pd
	}

	trip, err := b.pickupBottle(ctx, bottleSw)
	if err != nil {
		return err
	}
	if _, err := b.carryHeldLevelToResolved(ctx, poses[posePourGlassApproach], posePourGlassApproach+":carry", glassAllow...); err != nil {
		return fmt.Errorf("carry to %s: %w", posePourGlassApproach, err)
	}

	pourOpts := b.pourMoveOptions()
	overGlass := b.withAllowedCollisions(nil, glassAllow)
	moveTo := func(poseName string) func(context.Context) error {
		return func(ctx context.Context) error {
			if _, err := b.moveToResolvedPose(ctx, poses[poseName], poseName, overGlass, pourOpts); err != nil {
				return fmt.Errorf("%s: %w", poseName, err)
			}
			return nil
		}
	}
	_, pourErr := b.pourHeldBottle(ctx, scale, rp, ingredient, oz, moveTo(posePourGlassTilt), moveTo(posePourGlassApproach))
	if errors.Is(pourErr, errNoFlow) {
		pourErr = fmt.Errorf("%w, or no glass is on the scale", pourErr)
	}
	if pourErr != nil && !isPourVerdict(pourErr) {
		return pourErr
	}

	// A short pour leaves the arm fine, so the bottle goes back before the drink fails.
	if _, err := b.moveToResolvedPose(ctx, poses[posePourGlassRecover], posePourGlassRecover, overGlass, pourOpts); err != nil {
		return errors.Join(pourErr, fmt.Errorf("%s: %w", posePourGlassRecover, err))
	}

	if err := b.returnBottle(ctx, bottleSw, trip); err != nil {
		return errors.Join(pourErr, err)
	}
	return pourErr
}
