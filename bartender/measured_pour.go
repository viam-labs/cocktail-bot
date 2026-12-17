package bartender

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.viam.com/rdk/components/sensor"
)

var (
	errScaleUnavailable = errors.New("pour scale unavailable")
	errNoFlow           = errors.New("no liquid reached the scale: the bottle looks empty or its pourer is blocked")
	errPourShort        = errors.New("pour came up short")
)

// minFlowG is the smallest weight gain counted as liquid arriving rather than scale noise.
const minFlowG = 1.0

// dryTiltLimit is how many tilts in a row may deliver nothing before the pour gives up.
const dryTiltLimit = 2

type pourParams struct {
	stopEarlyG float64
	toleranceG float64
	stall      time.Duration
	settle     time.Duration
	maxTilt    time.Duration
	maxTilts   int
}

// pourRig is what a measured pour drives: the bottle's tilt and the scale under the vessel.
type pourRig struct {
	tilt    func(ctx context.Context) error
	upright func(ctx context.Context) error
	// weigh returns the vessel's weight in grams.
	weigh func(ctx context.Context) (float64, error)
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

type pourResult struct {
	pouredG float64
	tilts   int
}

// isPourVerdict reports whether err says the pour itself fell short, as opposed to the arm or the
// scale failing. The bottle is upright and the arm is free to carry on after a verdict.
func isPourVerdict(err error) bool {
	return errors.Is(err, errNoFlow) || errors.Is(err, errPourShort)
}

// runMeasuredPour tilts the bottle until targetG has arrived on the scale. A tilt ends at the
// target, or when the weight stops rising: a measured pourer has given its dose and needs
// righting to reset, or the bottle is empty. The result holds what was measured even on error;
// errScaleUnavailable leaves the bottle upright so the caller can finish by time.
func runMeasuredPour(ctx context.Context, rig pourRig, targetG float64, p pourParams) (pourResult, error) {
	var res pourResult
	scaleErr := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", errScaleUnavailable, err)
	}

	base, err := rig.weigh(ctx)
	if err != nil {
		return res, scaleErr(err)
	}
	dry := 0
	for {
		if res.tilts >= p.maxTilts {
			return res, fmt.Errorf("%w: %.1f g of %.1f g after %d tilts", errPourShort, res.pouredG, targetG, res.tilts)
		}
		before := res.pouredG
		if err := rig.tilt(ctx); err != nil {
			return res, err
		}
		res.tilts++

		start := rig.now()
		lastGainAt, peak := start, before
		var watchErr error
		for {
			w, err := rig.weigh(ctx)
			if err != nil {
				watchErr = scaleErr(err)
				break
			}
			res.pouredG = w - base
			if res.pouredG >= targetG-p.stopEarlyG {
				break
			}
			now := rig.now()
			if res.pouredG >= peak+minFlowG {
				peak, lastGainAt = res.pouredG, now
			}
			if now.Sub(lastGainAt) >= p.stall || now.Sub(start) >= p.maxTilt {
				break
			}
		}
		if err := rig.upright(ctx); err != nil {
			return res, err
		}
		if watchErr != nil {
			return res, watchErr
		}

		if err := rig.sleep(ctx, p.settle); err != nil {
			return res, err
		}
		w, err := rig.weigh(ctx)
		if err != nil {
			return res, scaleErr(err)
		}
		res.pouredG = w - base
		if targetG-res.pouredG <= p.toleranceG {
			return res, nil
		}
		if res.pouredG-before < minFlowG {
			dry++
			if dry >= dryTiltLimit {
				return res, fmt.Errorf("%w (%.1f g of %.1f g arrived)", errNoFlow, res.pouredG, targetG)
			}
		} else {
			dry = 0
		}
	}
}

// weighWith reads a scale sensor's calibrated weight, taken to be grams.
func weighWith(s sensor.Sensor) func(context.Context) (float64, error) {
	return func(ctx context.Context) (float64, error) {
		readings, err := s.Readings(ctx, nil)
		if err != nil {
			return 0, err
		}
		w, ok := readings["weight"].(float64)
		if !ok {
			return 0, fmt.Errorf(`scale %q returned no numeric "weight" (got %T); is it calibrated?`, s.Name().ShortName(), readings["weight"])
		}
		return w, nil
	}
}

func (b *bartender) shakerScale() sensor.Sensor {
	return b.scaleNamed(b.cfg.shakerScaleName())
}

func (b *bartender) glassScale(glass *Glass) sensor.Sensor {
	return b.scaleNamed(b.cfg.glassScaleName(glass))
}

func (b *bartender) scaleNamed(name string) sensor.Sensor {
	if s, ok := b.pourScales[name]; ok {
		return s
	}
	return nil
}
