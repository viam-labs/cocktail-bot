package bartender

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/viam-labs/cocktail-bot/bartender/order"
	"go.viam.com/rdk/components/arm"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/robot/framesystem"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/rdk/testutils/inject"
	"go.viam.com/test"
)

func TestParseCleanShaker(t *testing.T) {
	cases := []struct {
		name     string
		raw      any
		want     cleanShakerRequest
		errMatch string
	}{
		{"ok", map[string]any{"station": "shaker-cleaner", "dwell_ms": 3000.0}, cleanShakerRequest{station: "shaker-cleaner", dwellMs: 3000}, ""},
		{"ok with drain", map[string]any{"station": "c", "dwell_ms": 100, "drain_ms": 500.0}, cleanShakerRequest{station: "c", dwellMs: 100, drainMs: 500}, ""},
		{"ok with power-on delay", map[string]any{"station": "c", "dwell_ms": 100, "power_on_delay_ms": 750.0}, cleanShakerRequest{station: "c", powerOnDelayMs: 750, dwellMs: 100}, ""},
		{"ok int", map[string]any{"station": "c", "dwell_ms": 100}, cleanShakerRequest{station: "c", dwellMs: 100}, ""},
		{"zero dwell", map[string]any{"station": "c", "dwell_ms": 0.0}, cleanShakerRequest{station: "c"}, ""},
		{"not object", "shaker-cleaner", cleanShakerRequest{}, "object"},
		{"missing station", map[string]any{"dwell_ms": 100}, cleanShakerRequest{}, "station"},
		{"missing dwell", map[string]any{"station": "c"}, cleanShakerRequest{}, "dwell_ms"},
		{"negative dwell", map[string]any{"station": "c", "dwell_ms": -1.0}, cleanShakerRequest{}, ">= 0"},
		{"string dwell", map[string]any{"station": "c", "dwell_ms": "100"}, cleanShakerRequest{}, "must be a number"},
		{"negative drain", map[string]any{"station": "c", "dwell_ms": 100, "drain_ms": -1.0}, cleanShakerRequest{}, "drain_ms"},
		{"string drain", map[string]any{"station": "c", "dwell_ms": 100, "drain_ms": "x"}, cleanShakerRequest{}, "drain_ms"},
		{"negative power-on delay", map[string]any{"station": "c", "dwell_ms": 100, "power_on_delay_ms": -1.0}, cleanShakerRequest{}, "power_on_delay_ms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseCleanShaker(tc.raw)
			if tc.errMatch != "" {
				test.That(t, err, test.ShouldNotBeNil)
				test.That(t, err.Error(), test.ShouldContainSubstring, tc.errMatch)
				return
			}
			test.That(t, err, test.ShouldBeNil)
			test.That(t, req, test.ShouldResemble, tc.want)
		})
	}
}

func TestConfigValidateShakerCleaning(t *testing.T) {
	base := func(sc *ShakerCleaning) *Config {
		return &Config{
			ArmName:           "arm",
			GripperName:       "gripper",
			PoseSwitcherNames: []string{"serving-glass-center", "shaker-cleaner"},
			ShakerCleaning:    sc,
		}
	}
	cases := []struct {
		name     string
		sc       *ShakerCleaning
		errMatch string
	}{
		{"unset", nil, ""},
		{"disabled without station", &ShakerCleaning{}, ""},
		{"enabled", &ShakerCleaning{Enabled: true, Station: "shaker-cleaner", DwellMs: 3000}, ""},
		{"enabled without station", &ShakerCleaning{Enabled: true}, "shaker_cleaning.station is required"},
		{"station not a switcher", &ShakerCleaning{Enabled: true, Station: "nope"}, "not in pose_switcher_names"},
		{"negative dwell", &ShakerCleaning{Enabled: true, Station: "shaker-cleaner", DwellMs: -1}, "dwell_ms must be >= 0"},
		{"negative drain", &ShakerCleaning{Enabled: true, Station: "shaker-cleaner", DrainMs: -1}, "drain_ms must be >= 0"},
		{"negative power-on delay", &ShakerCleaning{Enabled: true, Station: "shaker-cleaner", PowerOnDelayMs: -1}, "power_on_delay_ms must be >= 0"},
		{"bad held geometry while disabled", &ShakerCleaning{HeldShakerGeometry: &HeldObjectGeometry{Type: "box"}}, "shaker_cleaning.held_shaker_geometry.type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := base(tc.sc).Validate("svc")
			if tc.errMatch == "" {
				test.That(t, err, test.ShouldBeNil)
				return
			}
			test.That(t, err, test.ShouldNotBeNil)
			test.That(t, err.Error(), test.ShouldContainSubstring, tc.errMatch)
		})
	}
}

func TestCleanShakerRequiresEmptyGripper(t *testing.T) {
	b := &bartender{cfg: &Config{}, heldGeomFrame: referenceframe.NewZeroStaticFrame(heldObjectFrameName)}
	err := b.cleanShaker(context.Background(), cleanShakerRequest{station: "shaker-cleaner"})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "gripper must be empty")
}

func recordingPoseSwitch(name string, asked map[string][]any) *inject.Switch {
	sw := inject.NewSwitch(name)
	sw.DoFunc = func(_ context.Context, cmd map[string]any) (map[string]any, error) {
		asked[name] = append(asked[name], cmd["get_pose_by_name"])
		return nil, errors.New("stop before motion")
	}
	return sw
}

func TestCleanShakerStartsWithCleanerGrab(t *testing.T) {
	asked := map[string][]any{}
	b := stationTestBartender(t, "glass-center")
	b.cfg.ShakerCleaning = &ShakerCleaning{Station: "shaker-cleaner"}
	b.poseSwitches = []toggleswitch.Switch{recordingPoseSwitch("shaker-cleaner", asked)}

	err := b.cleanShaker(context.Background(), cleanShakerRequest{station: "shaker-cleaner"})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, asked["shaker-cleaner"], test.ShouldResemble, []any{poseCleanerGrabHover})
}

func TestPutShakerAway(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		cleaning             bool
		wantErr              string
		wantServe, wantClean []any
	}{
		{"cleans the served shaker before returning it home", true, "clean shaker", nil, []any{poseCleanerHover}},
		{"returns it home when cleaning is off", false, "return shaker home", []any{poseShakerHomeCarryHover}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := map[string][]any{}
			b := stationTestBartender(t, "glass-center")
			b.queue = order.NewQueue()
			b.cfg.ShakerCleaning = &ShakerCleaning{Enabled: tc.cleaning, Station: "shaker-cleaner"}
			b.poseSwitches = []toggleswitch.Switch{
				recordingPoseSwitch("serving-glass-center", asked),
				recordingPoseSwitch("shaker-cleaner", asked),
			}

			err := b.putShakerAway(context.Background(), &RecipeDefaults{ServeStation: "serving-glass-center"})
			test.That(t, err, test.ShouldNotBeNil)
			test.That(t, err.Error(), test.ShouldContainSubstring, tc.wantErr)
			test.That(t, asked["serving-glass-center"], test.ShouldResemble, tc.wantServe)
			test.That(t, asked["shaker-cleaner"], test.ShouldResemble, tc.wantClean)
		})
	}
}

func TestCleanerHeldShakerGeometryFallsBack(t *testing.T) {
	main := &HeldObjectGeometry{Type: "cylinder", RadiusMM: 38, LengthMM: 166}
	low := &HeldObjectGeometry{Type: "cylinder", RadiusMM: 38, LengthMM: 166, ZOffsetMM: 90}
	b := &bartender{cfg: &Config{HeldShakerGeometry: main}}
	test.That(t, b.cleanerHeldShakerGeometry(), test.ShouldEqual, main)

	b.cfg.ShakerCleaning = &ShakerCleaning{}
	test.That(t, b.cleanerHeldShakerGeometry(), test.ShouldEqual, main)

	b.cfg.ShakerCleaning.HeldShakerGeometry = low
	test.That(t, b.cleanerHeldShakerGeometry(), test.ShouldEqual, low)
}

func TestCleanerAllowedUsesConfiguredObstacle(t *testing.T) {
	b := &bartender{cfg: &Config{ArmName: "arm", GripperName: "gripper"}}
	test.That(t, b.cleanerAllowed(), test.ShouldBeNil)

	b.cfg.ShakerCleaning = &ShakerCleaning{Enabled: true, Station: "shaker-cleaner"}
	test.That(t, b.cleanerAllowed(), test.ShouldBeNil)

	b.cfg.ShakerCleaning.Obstacle = "cleaner-obstacle"
	allowed := b.cleanerAllowed()
	test.That(t, allowed, test.ShouldContain, AllowedCollision{Frame1: heldObjectFrameName, Frame2: "cleaner-obstacle"})
	test.That(t, allowed, test.ShouldContain, AllowedCollision{Frame1: "gripper:claws", Frame2: "cleaner-obstacle"})
}

func TestRinseTurnsCleanerOnOnlyAfterPowerOnDelay(t *testing.T) {
	sw := newRecordingSwitch(nil)
	b := newCleanerPowerBartender(t, "cleaner-power", sw, "")
	start := time.Now()
	var onAfter time.Duration
	record := sw.SetPositionFunc
	sw.SetPositionFunc = func(ctx context.Context, position uint32, extra map[string]any) error {
		if position == 1 {
			onAfter = time.Since(start)
		}
		return record(ctx, position, extra)
	}

	err := b.rinse(context.Background(), cleanShakerRequest{powerOnDelayMs: 50})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, sw.calls(), test.ShouldResemble, []uint32{1, 0})
	test.That(t, onAfter, test.ShouldBeGreaterThanOrEqualTo, 50*time.Millisecond)
}

func TestRinseCancelledDuringPowerOnDelayNeverTurnsCleanerOn(t *testing.T) {
	sw := newRecordingSwitch(nil)
	b := newCleanerPowerBartender(t, "cleaner-power", sw, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := b.rinse(ctx, cleanShakerRequest{powerOnDelayMs: 1000})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "power-on delay")
	test.That(t, sw.calls(), test.ShouldBeEmpty)
}

// cleanerFlipBartender holds a shaker upright on the xArm at the machine's serve-approach joints on
// 2026-12-18, with cleaner poses like the machine's and cleaner-mid-hover turned to midTheta. It
// records the joints of every move the arm makes.
func cleanerFlipBartender(t *testing.T, midTheta float64) (*bartender, *inject.Switch, *[][][]referenceframe.Input) {
	t.Helper()
	parts := xarm850FrameSystem(t)
	fsSvc := inject.NewFrameSystemService("fs")
	fsSvc.FrameSystemConfigFunc = func(context.Context) (*framesystem.Config, error) {
		return &framesystem.Config{Parts: parts}, nil
	}
	current := degsToInputs([]float64{-15.77, -65.21, -82.33, 254.19, -84.21, -197.29})
	var moves [][][]referenceframe.Input
	a := inject.NewArm("arm")
	a.CurrentInputsFunc = func(context.Context) ([]referenceframe.Input, error) { return current, nil }
	a.MoveThroughJointPositionsFunc = func(_ context.Context, positions [][]referenceframe.Input, _ *arm.MoveOptions, _ map[string]any) error {
		moves = append(moves, positions)
		current = positions[len(positions)-1]
		return nil
	}
	type at struct{ z, theta float64 }
	poses := map[string]at{
		poseCleanerHover:     {228.681, -177.135},
		poseCleanerMidHover:  {228.681, midTheta},
		poseCleanerFlipHover: {228.681, 2.8631},
		poseCleanerApproach:  {128.661, 2.8631},
		poseCleanerPress:     {93.661, 2.8631},
	}
	sw := inject.NewSwitch("shaker-cleaner")
	sw.DoFunc = func(_ context.Context, cmd map[string]any) (map[string]any, error) {
		p := poses[cmd["get_pose_by_name"].(string)]
		return map[string]any{
			"x": -278.114, "y": -268.797, "z": p.z, "o_x": 0.0, "o_y": -1.0, "o_z": 0.0, "theta": p.theta,
			"component_name": "arm", "reference_frame": "world",
		}, nil
	}
	b := &bartender{cfg: &Config{ArmName: "arm", GripperName: "gripper"}, fsSvc: fsSvc, arm: a, logger: logging.NewTestLogger(t)}
	test.That(t, b.attachHeld(context.Background(), &HeldObjectGeometry{Type: "cylinder", RadiusMM: 38, LengthMM: 166, ZOffsetMM: -35.93}), test.ShouldBeNil)
	return b, sw, &moves
}

// checkFlipStaysOnOneSide walks every move after the carry to cleaner-hover and checks the shaker's top
// only ever leans toward side along world X, and that the four turns of the flip happen in place.
func checkFlipStaysOnOneSide(t *testing.T, b *bartender, moves [][][]referenceframe.Input, side float64) {
	t.Helper()
	test.That(t, len(moves), test.ShouldEqual, 9)
	fs, inputs, err := b.currentInputs(context.Background())
	test.That(t, err, test.ShouldBeNil)
	worldPose := func(frame string, joints []referenceframe.Input) spatialmath.Pose {
		inputs[b.cfg.ArmName] = joints
		tf, err := fs.Transform(inputs.ToLinearInputs(), referenceframe.NewZeroPoseInFrame(frame), referenceframe.World)
		test.That(t, err, test.ShouldBeNil)
		return tf.(*referenceframe.PoseInFrame).Pose()
	}
	hover := worldPose(b.cfg.ArmName, moves[0][len(moves[0])-1]).Point()
	turns := map[int]bool{1: true, 2: true, 7: true, 8: true}
	mostLean := 0.0
	for i, move := range moves[1:] {
		for s := 1; s < len(move); s++ {
			for k := 0; k <= 10; k++ {
				joints := make([]referenceframe.Input, len(move[s]))
				for j := range joints {
					joints[j] = move[s-1][j] + (move[s][j]-move[s-1][j])*float64(k)/10
				}
				lean := worldPose(heldObjectFrameName, joints).Orientation().OrientationVectorRadians().Vector().X * side
				test.That(t, lean, test.ShouldBeGreaterThan, -0.15)
				mostLean = max(mostLean, lean)
				if turns[i+1] {
					test.That(t, worldPose(b.cfg.ArmName, joints).Point().Sub(hover).Norm(), test.ShouldBeLessThan, 2)
				}
			}
		}
	}
	test.That(t, mostLean, test.ShouldBeGreaterThan, 0.99)
}

func TestCleanerFlipTurnsTheSideCleanerMidHoverPoints(t *testing.T) {
	b, sw, moves := cleanerFlipBartender(t, -90)
	test.That(t, b.cleanHeldShaker(context.Background(), sw, cleanShakerRequest{}), test.ShouldBeNil)
	checkFlipStaysOnOneSide(t, b, *moves, -1)
}

// The machine's flip on 2026-12-18, when cleaner-mid-hover pointed the other way: from where the carry
// naturally arrives, the second turn would take the last joint past its limit, and the planner rolled
// the shaker 273° back the long way instead. Held to the direct turn, that fails to plan, and the
// sequence backtracks to arrive at cleaner-hover in a configuration the whole flip fits in.
func TestCleanerFlipBacktracksWhenAJointLimitBlocksTheTurn(t *testing.T) {
	b, sw, moves := cleanerFlipBartender(t, 90)
	test.That(t, b.cleanHeldShaker(context.Background(), sw, cleanShakerRequest{}), test.ShouldBeNil)
	checkFlipStaysOnOneSide(t, b, *moves, 1)
	carry := (*moves)[0]
	naturalArrival := degsToInputs([]float64{-147.263, -38.032, -30.174, 122.491, -94.24, -183.757})
	test.That(t, referenceframe.InputsLinfDistance(carry[len(carry)-1], naturalArrival), test.ShouldBeGreaterThan, 1)
}
