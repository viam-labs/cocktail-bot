package bartender

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.viam.com/rdk/components/sensor"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/testutils/inject"
	"go.viam.com/test"
)

// simPour is a bottle over a scale: each reading taken while the bottle is tilted lets flowG more
// through, until the bottle or, for a measured pourer, the dose runs out.
type simPour struct {
	flowG   float64
	bottleG float64
	// Dose a measured pourer gives per tilt; 0 is a free-flow pourer.
	doseG float64
	// 1-based reading that fails; 0 never fails.
	failAtRead int
	// 1-based reading during which the context is cancelled; 0 never.
	cancelAtRead int
	cancel       context.CancelFunc

	clock    time.Time
	weightG  float64
	doseLeft float64
	tilted   bool
	reads    int
	tilts    int
	uprights int
}

func (s *simPour) rig() pourRig {
	return pourRig{
		tilt: func(context.Context) error {
			s.tilted, s.doseLeft = true, s.doseG
			s.tilts++
			return nil
		},
		upright: func(context.Context) error {
			s.tilted = false
			s.uprights++
			return nil
		},
		weigh: func(ctx context.Context) (float64, error) {
			s.reads++
			if s.reads == s.cancelAtRead {
				s.cancel()
				return 0, ctx.Err()
			}
			if s.reads == s.failAtRead {
				return 0, errors.New("i2c: no ack")
			}
			s.clock = s.clock.Add(100 * time.Millisecond)
			if s.tilted {
				flow := min(s.flowG, s.bottleG)
				if s.doseG > 0 {
					flow = min(flow, s.doseLeft)
					s.doseLeft -= flow
				}
				s.bottleG -= flow
				s.weightG += flow
			}
			return s.weightG, nil
		},
		now: func() time.Time { return s.clock },
		sleep: func(_ context.Context, d time.Duration) error {
			s.clock = s.clock.Add(d)
			return nil
		},
	}
}

func TestRunMeasuredPour(t *testing.T) {
	params := pourParams{
		toleranceG: 2,
		stall:      500 * time.Millisecond,
		settle:     200 * time.Millisecond,
		maxTilt:    5 * time.Second,
		maxTilts:   8,
	}
	cases := []struct {
		name       string
		sim        simPour
		stopEarlyG float64
		maxTilts   int
		wantErr    error
		wantG      float64
		wantTilts  int
	}{
		{name: "free-flow stops early of the target", sim: simPour{flowG: 5, bottleG: 500, weightG: 300}, stopEarlyG: 2, wantG: 40, wantTilts: 1},
		{name: "measured pourer re-tilts per dose", sim: simPour{flowG: 7, bottleG: 500, doseG: 14}, wantG: 42, wantTilts: 3},
		{name: "settled shortfall gets a top-up tilt", sim: simPour{flowG: 4, bottleG: 500}, stopEarlyG: 6, wantG: 40, wantTilts: 2},
		{name: "empty bottle", sim: simPour{flowG: 5}, wantErr: errNoFlow, wantG: 0, wantTilts: 2},
		{name: "bottle runs dry partway", sim: simPour{flowG: 5, bottleG: 20}, wantErr: errNoFlow, wantG: 20, wantTilts: 3},
		{name: "max tilts exhausted", sim: simPour{flowG: 5, bottleG: 500, doseG: 5}, maxTilts: 3, wantErr: errPourShort, wantG: 15, wantTilts: 3},
		{name: "scale down before the tilt", sim: simPour{flowG: 5, bottleG: 500, failAtRead: 1}, wantErr: errScaleUnavailable, wantG: 0, wantTilts: 0},
		{name: "scale fails mid-tilt", sim: simPour{flowG: 5, bottleG: 500, failAtRead: 4}, wantErr: errScaleUnavailable, wantG: 10, wantTilts: 1},
		{name: "scale fails on the settled reading", sim: simPour{flowG: 7, bottleG: 500, doseG: 14, failAtRead: 9}, wantErr: errScaleUnavailable, wantG: 14, wantTilts: 1},
		{name: "cancelled mid-tilt", sim: simPour{flowG: 5, bottleG: 500, cancelAtRead: 3}, wantErr: context.Canceled, wantG: 5, wantTilts: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sim := tc.sim
			sim.cancel = cancel
			p := params
			p.stopEarlyG = tc.stopEarlyG
			if tc.maxTilts > 0 {
				p.maxTilts = tc.maxTilts
			}

			res, err := runMeasuredPour(ctx, sim.rig(), 42, p)
			if tc.wantErr == nil {
				test.That(t, err, test.ShouldBeNil)
			} else {
				test.That(t, errors.Is(err, tc.wantErr), test.ShouldBeTrue)
				test.That(t, errors.Is(err, errScaleUnavailable), test.ShouldEqual, tc.wantErr == errScaleUnavailable)
			}
			test.That(t, res.pouredG, test.ShouldAlmostEqual, tc.wantG)
			test.That(t, res.tilts, test.ShouldEqual, tc.wantTilts)
			test.That(t, sim.tilts, test.ShouldEqual, tc.wantTilts)
			test.That(t, sim.uprights, test.ShouldEqual, sim.tilts)
			test.That(t, sim.tilted, test.ShouldBeFalse)
		})
	}
}

func TestRunMeasuredPourEndsATrickleAtMaxTilt(t *testing.T) {
	sim := simPour{flowG: 1.5, bottleG: 500}
	p := pourParams{toleranceG: 2, stall: 500 * time.Millisecond, maxTilt: time.Second, maxTilts: 1}
	res, err := runMeasuredPour(context.Background(), sim.rig(), 420, p)
	test.That(t, errors.Is(err, errPourShort), test.ShouldBeTrue)
	test.That(t, res.pouredG, test.ShouldAlmostEqual, 15)
}

// scaleUnder is a scale sensor under sim's vessel.
func scaleUnder(sim *simPour, readings func(weightG float64) map[string]any) *inject.Sensor {
	weigh := sim.rig().weigh
	s := inject.NewSensor("scale")
	s.ReadingsFunc = func(ctx context.Context, _ map[string]any) (map[string]any, error) {
		w, err := weigh(ctx)
		if err != nil {
			return nil, err
		}
		return readings(w), nil
	}
	return s
}

func calibrated(w float64) map[string]any {
	return map[string]any{"raw": w * 400, "calibrated": true, "weight": w}
}

func pourTestBartender(t *testing.T) *bartender {
	t.Helper()
	return &bartender{
		logger: logging.NewTestLogger(t),
		cfg:    &Config{PourScale: &PourScale{StallMs: 1, SettleMs: 1}},
	}
}

func TestPourHeldBottle(t *testing.T) {
	ctx := context.Background()

	t.Run("no scale pours by time", func(t *testing.T) {
		b, sim := pourTestBartender(t), &simPour{}
		rig := sim.rig()
		out, err := b.pourHeldBottle(ctx, nil, resolvedPour{pourerOz: 0.5, pours: 3, dwell: time.Millisecond}, "vodka", 1.5, rig.tilt, rig.upright)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, out, test.ShouldResemble, pourOutcome{tilts: 3})
		test.That(t, sim.uprights, test.ShouldEqual, 3)
	})

	t.Run("scale stops the pour by weight", func(t *testing.T) {
		b, sim := pourTestBartender(t), &simPour{flowG: 7, bottleG: 500, weightG: 250}
		b.cfg.PourScale.GramsPerOzByIngredient = map[string]float64{"syrup": 35}
		rig := sim.rig()
		out, err := b.pourHeldBottle(ctx, scaleUnder(sim, calibrated), resolvedPour{}, "syrup", 1, rig.tilt, rig.upright)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, out.measured, test.ShouldBeTrue)
		test.That(t, out.measuredOz, test.ShouldAlmostEqual, 1)
		test.That(t, out.tilts, test.ShouldEqual, 1)
	})

	t.Run("scale failing mid-pour times the rest", func(t *testing.T) {
		// Baseline, two readings of the first 14 g dose, then the scale drops out.
		b, sim := pourTestBartender(t), &simPour{flowG: 7, bottleG: 500, doseG: 14, failAtRead: 4}
		rig := sim.rig()
		out, err := b.pourHeldBottle(ctx, scaleUnder(sim, calibrated), resolvedPour{pourerOz: 0.5, dwell: time.Millisecond}, "vodka", 1.5, rig.tilt, rig.upright)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, out.measured, test.ShouldBeFalse)
		test.That(t, out.measuredOz, test.ShouldAlmostEqual, 0.5)
		test.That(t, out.tilts, test.ShouldEqual, 3)
		test.That(t, sim.uprights, test.ShouldEqual, 3)
	})

	t.Run("uncalibrated scale pours by time", func(t *testing.T) {
		b, sim := pourTestBartender(t), &simPour{flowG: 7, bottleG: 500}
		rig := sim.rig()
		uncalibrated := func(w float64) map[string]any { return map[string]any{"raw": w * 400, "calibrated": false} }
		out, err := b.pourHeldBottle(ctx, scaleUnder(sim, uncalibrated), resolvedPour{pourerOz: 1, dwell: time.Millisecond}, "vodka", 2, rig.tilt, rig.upright)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, out.measured, test.ShouldBeFalse)
		test.That(t, out.tilts, test.ShouldEqual, 2)
	})

	t.Run("scale failing with no pourer size fails the pour", func(t *testing.T) {
		b, sim := pourTestBartender(t), &simPour{flowG: 7, bottleG: 500, failAtRead: 1}
		rig := sim.rig()
		_, err := b.pourHeldBottle(ctx, scaleUnder(sim, calibrated), resolvedPour{}, "vodka", 1.5, rig.tilt, rig.upright)
		test.That(t, errors.Is(err, errScaleUnavailable), test.ShouldBeTrue)
		test.That(t, err.Error(), test.ShouldContainSubstring, "no pourer size")
		test.That(t, sim.tilts, test.ShouldEqual, 0)
	})

	t.Run("empty bottle is a pour verdict", func(t *testing.T) {
		b, sim := pourTestBartender(t), &simPour{flowG: 7}
		rig := sim.rig()
		_, err := b.pourHeldBottle(ctx, scaleUnder(sim, calibrated), resolvedPour{pourerOz: 1, dwell: time.Millisecond}, "vodka", 1, rig.tilt, rig.upright)
		test.That(t, errors.Is(err, errNoFlow), test.ShouldBeTrue)
		test.That(t, isPourVerdict(err), test.ShouldBeTrue)
		test.That(t, sim.tilts, test.ShouldEqual, dryTiltLimit)
	})
}

func scaleTestBartender(t *testing.T) *bartender {
	t.Helper()
	ds, err := newDataStore(t.TempDir())
	test.That(t, err, test.ShouldBeNil)
	test.That(t, ds.UpdateSlotAssignment("vodka", "vodka"), test.ShouldBeNil)
	test.That(t, ds.UpdatePourerOz("vodka", 1), test.ShouldBeNil)
	test.That(t, ds.UpdateSlotAssignment("bitters", "bitters"), test.ShouldBeNil)
	return &bartender{
		logger:       logging.NewTestLogger(t),
		dataStore:    ds,
		poseSwitches: []toggleswitch.Switch{inject.NewSwitch("vodka"), inject.NewSwitch("bitters")},
		cfg: &Config{
			PourScale: &PourScale{ShakerSensorName: "shaker-scale", GlassSensorName: "glass-scale"},
			Glasses: []Glass{
				{ID: "rocks", Name: "Rocks", CapacityOz: 10, PoseSwitcher: "serve-rocks"},
				{ID: "coupe", Name: "Coupe", CapacityOz: 6, PoseSwitcher: "serve-coupe", Scale: "coupe-scale"},
			},
		},
	}
}

func TestResolvePourChecksPourerOnlyForTimedPours(t *testing.T) {
	b := scaleTestBartender(t)

	_, err := b.resolvePour("vodka", 0.75, false)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "exact multiple")
	_, err = b.resolvePour("bitters", 1, false)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "no pourer oz")

	rp, err := b.resolvePour("vodka", 0.75, true)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, rp.pourerOz, test.ShouldEqual, 1)
	rp, err = b.resolvePour("bitters", 0.1, true)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, rp.pourerOz, test.ShouldEqual, 0)

	_, err = b.resolvePour("vodka", 0, true)
	test.That(t, err, test.ShouldNotBeNil)
	_, err = b.resolvePour("gin", 1, true)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "not assigned")

	rp, err = b.resolvePour("vodka", 2, false)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, rp.pours, test.ShouldEqual, 2)
}

func TestScaleLookup(t *testing.T) {
	b := scaleTestBartender(t)
	glassScale, coupeScale := inject.NewSensor("glass-scale"), inject.NewSensor("coupe-scale")
	b.pourScales = map[string]sensor.Sensor{"glass-scale": glassScale, "coupe-scale": coupeScale}
	rocks, coupe := &b.cfg.Glasses[0], &b.cfg.Glasses[1]

	test.That(t, b.shakerScale(), test.ShouldBeNil)
	test.That(t, b.glassScale(nil), test.ShouldEqual, glassScale)
	test.That(t, b.glassScale(rocks), test.ShouldEqual, glassScale)
	test.That(t, b.glassScale(coupe), test.ShouldEqual, coupeScale)

	delete(b.pourScales, "coupe-scale")
	test.That(t, b.glassScale(coupe), test.ShouldBeNil)

	b.cfg.PourScale = nil
	test.That(t, b.shakerScale(), test.ShouldBeNil)
	test.That(t, b.glassScale(rocks), test.ShouldBeNil)
	test.That(t, b.cfg.glassScaleName(coupe), test.ShouldEqual, "coupe-scale")
}

func TestValidateStepsAllowsAnyAmountOnlyWhereAScaleMeasuresIt(t *testing.T) {
	b := scaleTestBartender(t)
	b.pourScales = map[string]sensor.Sensor{"shaker-scale": inject.NewSensor("shaker-scale")}
	pour := RecipeStep{Kind: "pour", Ingredient: "vodka", Oz: 0.75}
	shaken := drinkPlan{steps: []RecipeStep{{Kind: "ice"}, pour, {Kind: "mix"}}}
	direct := drinkPlan{steps: []RecipeStep{pour}, glass: &b.cfg.Glasses[1]}

	test.That(t, b.validateSteps(shaken), test.ShouldBeNil)
	err := b.validateSteps(direct)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "exact multiple")

	b.pourScales = map[string]sensor.Sensor{"coupe-scale": inject.NewSensor("coupe-scale")}
	test.That(t, b.validateSteps(direct), test.ShouldBeNil)
	err = b.validateSteps(shaken)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "exact multiple")
}

func TestConfigValidatePourScale(t *testing.T) {
	base := func() *Config {
		return &Config{ArmName: "arm", GripperName: "gripper", PoseSwitcherNames: []string{"bottle", "serve"}}
	}

	cfg := base()
	cfg.PourScale = &PourScale{ShakerSensorName: "shaker-scale", GlassSensorName: "glass-scale"}
	cfg.Glasses = []Glass{
		{ID: "rocks", Name: "Rocks", CapacityOz: 10, PoseSwitcher: "serve"},
		{ID: "coupe", Name: "Coupe", CapacityOz: 6, PoseSwitcher: "serve", Scale: "coupe-scale"},
		{ID: "wine", Name: "Wine", CapacityOz: 12, PoseSwitcher: "serve", Scale: "glass-scale"},
	}
	deps, optional, err := cfg.Validate("svc")
	test.That(t, err, test.ShouldBeNil)
	for _, name := range []string{"coupe-scale", "glass-scale", "shaker-scale"} {
		test.That(t, optional, test.ShouldContain, sensor.Named(name).String())
		test.That(t, deps, test.ShouldNotContain, sensor.Named(name).String())
	}
	test.That(t, len(optional), test.ShouldEqual, 3)

	cfg = base()
	_, optional, err = cfg.Validate("svc")
	test.That(t, err, test.ShouldBeNil)
	test.That(t, optional, test.ShouldBeEmpty)

	bad := map[string]*PourScale{
		"grams_per_oz":               {GramsPerOz: -1},
		"grams_per_oz_by_ingredient": {GramsPerOzByIngredient: map[string]float64{"syrup": 0}},
		"stop_early_g":               {StopEarlyG: -1},
		"tolerance_g":                {ToleranceG: -1},
		"max_tilts":                  {MaxTilts: -1},
	}
	for field, ps := range bad {
		cfg = base()
		cfg.PourScale = ps
		_, _, err = cfg.Validate("svc")
		test.That(t, err, test.ShouldNotBeNil)
		test.That(t, err.Error(), test.ShouldContainSubstring, "svc.pour_scale")
		test.That(t, err.Error(), test.ShouldContainSubstring, field)
	}
}

func TestPourScaleDefaults(t *testing.T) {
	var none *PourScale
	test.That(t, none.gramsPerOz("vodka"), test.ShouldEqual, defaultGramsPerOz)
	test.That(t, none.params(), test.ShouldResemble, pourParams{
		toleranceG: 2, stall: 1500 * time.Millisecond, settle: 500 * time.Millisecond, maxTilt: 15 * time.Second, maxTilts: 8,
	})

	ps := &PourScale{
		GramsPerOz: 29, GramsPerOzByIngredient: map[string]float64{"syrup": 37},
		StopEarlyG: 4, ToleranceG: 1, StallMs: 800, SettleMs: 300, MaxTiltMs: 9000, MaxTilts: 4,
	}
	test.That(t, ps.gramsPerOz("vodka"), test.ShouldEqual, 29)
	test.That(t, ps.gramsPerOz("syrup"), test.ShouldEqual, 37)
	test.That(t, ps.params(), test.ShouldResemble, pourParams{
		stopEarlyG: 4, toleranceG: 1, stall: 800 * time.Millisecond, settle: 300 * time.Millisecond, maxTilt: 9 * time.Second, maxTilts: 4,
	})
}
