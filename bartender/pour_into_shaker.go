package bartender

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"go.viam.com/rdk/components/sensor"
	toggleswitch "go.viam.com/rdk/components/switch"
)

const defaultPourIntoShakerDwellMs = 500

type pourerDwell struct {
	oz float64
	ms int
}

func parsePourDwells(raw map[string]int) ([]pourerDwell, error) {
	out := make([]pourerDwell, 0, len(raw))
	for k, ms := range raw {
		oz, err := strconv.ParseFloat(k, 64)
		if err != nil || oz <= 0 {
			return nil, fmt.Errorf("key %q must be a pourer size in oz > 0", k)
		}
		if ms <= 0 {
			return nil, fmt.Errorf("%q: dwell must be > 0 ms, got %d", k, ms)
		}
		for _, d := range out {
			if math.Abs(d.oz-oz) < 1e-6 {
				return nil, fmt.Errorf("%q duplicates pourer size %v", k, oz)
			}
		}
		out = append(out, pourerDwell{oz: oz, ms: ms})
	}
	return out, nil
}

// pourDwell is the tilt dwell for a bottle with this pourer size.
func (b *bartender) pourDwell(pourerOz float64) time.Duration {
	dwells, _ := parsePourDwells(b.cfg.PourDwellMsByPourerOz)
	for _, d := range dwells {
		if math.Abs(d.oz-pourerOz) < 1e-6 {
			return time.Duration(d.ms) * time.Millisecond
		}
	}
	ms := b.cfg.PourIntoShakerDwellMs
	if ms <= 0 {
		ms = defaultPourIntoShakerDwellMs
	}
	return time.Duration(ms) * time.Millisecond
}

func (b *bartender) slotForIngredient(ingredient string) (string, error) {
	if b.dataStore == nil {
		return "", errDataStoreNotConfigured
	}
	for slot, ing := range b.dataStore.SlotAssignments() {
		if ing == ingredient {
			return slot, nil
		}
	}
	return "", fmt.Errorf("ingredient %q is not assigned to any slot", ingredient)
}

type resolvedPour struct {
	bottleSw toggleswitch.Switch
	// Zero when the ingredient has no pourer size, which only a measured pour allows.
	pourerOz float64
	// Tilts and dwell of a timed pour; unset for a measured one.
	pours int
	dwell time.Duration
}

// resolvePour finds the bottle for a pour. A timed pour (measured false) also needs oz to be a
// whole number of the bottle's pourer doses; a measured pour stops by weight, so any oz will do.
func (b *bartender) resolvePour(ingredient string, oz float64, measured bool) (resolvedPour, error) {
	slot, err := b.slotForIngredient(ingredient)
	if err != nil {
		return resolvedPour{}, err
	}
	bottleSw, err := b.findSwitch(slot)
	if err != nil {
		return resolvedPour{}, err
	}
	pourerOz, ok := b.dataStore.PourerOz()[ingredient]
	rp := resolvedPour{bottleSw: bottleSw, pourerOz: pourerOz, dwell: b.pourDwell(pourerOz)}
	if measured {
		if oz <= 0 {
			return resolvedPour{}, fmt.Errorf("oz must be > 0, got %v", oz)
		}
		return rp, nil
	}
	if !ok {
		return resolvedPour{}, fmt.Errorf("no pourer oz configured for ingredient %q", ingredient)
	}
	if rp.pours, err = pourCount(oz, pourerOz); err != nil {
		return resolvedPour{}, err
	}
	return rp, nil
}

type pourOutcome struct {
	// measured is set when the whole pour was stopped by weight.
	measured   bool
	measuredOz float64
	tilts      int
}

// timedPour tilts the bottle n times, dwelling at each tilt. It returns the tilts completed.
func timedPour(ctx context.Context, n int, dwell time.Duration, tilt, upright func(context.Context) error) (int, error) {
	for i := 0; i < n; i++ {
		if err := tilt(ctx); err != nil {
			return i, fmt.Errorf("pour %d/%d: %w", i+1, n, err)
		}
		if err := sleepCtx(ctx, dwell); err != nil {
			return i, fmt.Errorf("pour dwell: %w", err)
		}
		if err := upright(ctx); err != nil {
			return i, fmt.Errorf("pour %d/%d: %w", i+1, n, err)
		}
	}
	return n, nil
}

// pourHeldBottle pours oz from the bottle in the gripper, which tilt and upright move between its
// pouring and upright poses. With a scale under the vessel the pour stops by weight; without one,
// or if the scale stops answering partway, it is timed by the bottle's pourer size.
func (b *bartender) pourHeldBottle(ctx context.Context, scale sensor.Sensor, rp resolvedPour, ingredient string, oz float64,
	tilt, upright func(context.Context) error,
) (pourOutcome, error) {
	if scale == nil {
		b.logger.CInfof(ctx, "pouring %v oz %s: %d tilt(s), %v dwell each", oz, ingredient, rp.pours, rp.dwell)
		n, err := timedPour(ctx, rp.pours, rp.dwell, tilt, upright)
		return pourOutcome{tilts: n}, err
	}

	gramsPerOz := b.cfg.PourScale.gramsPerOz(ingredient)
	targetG := oz * gramsPerOz
	b.logger.CInfof(ctx, "pouring %v oz %s by weight: %.1f g on scale %q", oz, ingredient, targetG, scale.Name().ShortName())
	res, err := runMeasuredPour(ctx, pourRig{
		tilt:    tilt,
		upright: upright,
		weigh:   weighWith(scale),
		now:     time.Now,
		sleep:   sleepCtx,
	}, targetG, b.cfg.PourScale.params())
	out := pourOutcome{measured: err == nil, measuredOz: res.pouredG / gramsPerOz, tilts: res.tilts}
	if err == nil {
		b.logger.CInfof(ctx, "poured %.2f oz %s (%.1f g, %+.1f g vs target) in %d tilt(s)",
			out.measuredOz, ingredient, res.pouredG, res.pouredG-targetG, res.tilts)
		return out, nil
	}
	if !errors.Is(err, errScaleUnavailable) {
		return out, err
	}

	remainingOz := oz - out.measuredOz
	if rp.pourerOz <= 0 {
		return out, fmt.Errorf("%.2f oz of %v oz %s poured, and %q has no pourer size to time the rest by: %w",
			out.measuredOz, oz, ingredient, ingredient, err)
	}
	n := max(int(math.Round(remainingOz/rp.pourerOz)), 0)
	b.logger.CWarnf(ctx, "%v after %.2f oz of %v oz %s; timing the rest: %d tilt(s) of the %v oz pourer, %v dwell each",
		err, out.measuredOz, oz, ingredient, n, rp.pourerOz, rp.dwell)
	done, err := timedPour(ctx, n, rp.dwell, tilt, upright)
	out.tilts += done
	return out, err
}

func (b *bartender) pourIntoShaker(ctx context.Context, ingredient string, oz float64) (pourOutcome, error) {
	scale := b.shakerScale()
	rp, err := b.resolvePour(ingredient, oz, scale != nil)
	if err != nil {
		return pourOutcome{}, err
	}

	trip, err := b.pickupBottle(ctx, rp.bottleSw)
	if err != nil {
		return pourOutcome{}, err
	}
	if _, err := b.carryHeldToUniversal(ctx, posePourApproach); err != nil {
		return pourOutcome{}, fmt.Errorf("carry to pour-approach: %w", err)
	}

	pourOpts := b.pourMoveOptions()
	moveTo := func(poseName string) func(context.Context) error {
		return func(ctx context.Context) error {
			if _, err := b.moveArmToPoseWithOpts(ctx, poseName, pourOpts); err != nil {
				return fmt.Errorf("%s: %w", poseName, err)
			}
			return nil
		}
	}
	out, pourErr := b.pourHeldBottle(ctx, scale, rp, ingredient, oz, moveTo(posePourTilt), moveTo(posePourApproach))
	if pourErr != nil && !isPourVerdict(pourErr) {
		return out, pourErr
	}
	// A short pour leaves the arm fine, so the bottle goes back before the drink fails.
	if err := b.returnBottle(ctx, rp.bottleSw, trip); err != nil {
		return out, errors.Join(pourErr, err)
	}
	return out, pourErr
}

func pourCount(oz, pourerOz float64) (int, error) {
	if oz <= 0 {
		return 0, fmt.Errorf("oz must be > 0, got %v", oz)
	}
	if pourerOz <= 0 {
		return 0, fmt.Errorf("pourer_oz must be > 0, got %v", pourerOz)
	}
	pours := int(math.Round(oz / pourerOz))
	if math.Abs(float64(pours)*pourerOz-oz) > 1e-6 {
		return 0, fmt.Errorf("oz %v is not an exact multiple of pourer_oz %v for this bottle", oz, pourerOz)
	}
	if pours < 1 {
		return 0, fmt.Errorf("oz %v with pourer_oz %v resolves to zero pours", oz, pourerOz)
	}
	return pours, nil
}
