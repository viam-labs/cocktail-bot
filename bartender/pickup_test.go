package bartender

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang/geo/r3"
	"github.com/viam-labs/cocktail-bot/bartender/filesaver"
	"go.viam.com/rdk/components/arm"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/robot/framesystem"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/rdk/testutils/inject"
	"go.viam.com/test"
)

func TestSleepCtxCompletes(t *testing.T) {
	err := sleepCtx(context.Background(), 5*time.Millisecond)
	test.That(t, err, test.ShouldBeNil)
}

func TestSleepCtxCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := sleepCtx(ctx, time.Hour)
	test.That(t, err, test.ShouldNotBeNil)
}

func TestParsePickupPourReturn(t *testing.T) {
	cases := []struct {
		name     string
		raw      any
		bottle   string
		pourMs   int
		wantErr  bool
		errMatch string
	}{
		{"ok", map[string]any{"bottle": "bottle-gin", "pour_ms": 2000.0}, "bottle-gin", 2000, false, ""},
		{"ok int", map[string]any{"bottle": "b", "pour_ms": 100}, "b", 100, false, ""},
		{"not object", "bottle-gin", "", 0, true, "object"},
		{"missing bottle", map[string]any{"pour_ms": 100}, "", 0, true, "bottle"},
		{"missing pour_ms", map[string]any{"bottle": "b"}, "", 0, true, "pour_ms"},
		{"negative pour_ms", map[string]any{"bottle": "b", "pour_ms": -1.0}, "", 0, true, ">= 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bottle, pourMs, err := parsePickupPourReturn(tc.raw)
			if tc.wantErr {
				test.That(t, err, test.ShouldNotBeNil)
				test.That(t, err.Error(), test.ShouldContainSubstring, tc.errMatch)
				return
			}
			test.That(t, err, test.ShouldBeNil)
			test.That(t, bottle, test.ShouldEqual, tc.bottle)
			test.That(t, pourMs, test.ShouldEqual, tc.pourMs)
		})
	}
}

// returnTestBartender holds a bottle for slot "back", whose hover names "front" as its
// blocker. Every "back" pose is the arm's current joints, so putting the bottle back is trivial.
func returnTestBartender(t *testing.T, asked map[string][]any) (*bartender, toggleswitch.Switch) {
	t.Helper()
	b, _, _ := serveTestBartender(t, nil)
	b.cfg.ParkingSwitchName = "parking"
	g := inject.NewGripper("gripper")
	g.OpenFunc = func(context.Context, map[string]any) error { return nil }
	b.gripper = g
	back := inject.NewSwitch("back")
	back.DoFunc = func(_ context.Context, cmd map[string]any) (map[string]any, error) {
		resp := map[string]any{
			"joint_positions_degs": []any{0.0, -90.0, 90.0, -90.0, -90.0, 0.0},
			"component_name":       "arm",
			"reference_frame":      "world",
		}
		if cmd["get_pose_by_name"] == poseHover {
			resp["blocked_by"] = "front"
		}
		return resp, nil
	}
	b.poseSwitches = []toggleswitch.Switch{back, recordingPoseSwitch("front", asked), recordingPoseSwitch("parking", asked)}
	return b, back
}

func TestReturnBottleRestoresOnlyAParkedBlocker(t *testing.T) {
	t.Run("blocker was never parked", func(t *testing.T) {
		asked := map[string][]any{}
		b, back := returnTestBartender(t, asked)
		test.That(t, b.returnBottle(context.Background(), back, bottleTrip{}), test.ShouldBeNil)
		test.That(t, asked, test.ShouldBeEmpty)
	})

	t.Run("blocker was parked", func(t *testing.T) {
		asked := map[string][]any{}
		b, back := returnTestBartender(t, asked)
		err := b.returnBottle(context.Background(), back, bottleTrip{parkedBlocker: "front"})
		test.That(t, err, test.ShouldNotBeNil)
		test.That(t, err.Error(), test.ShouldContainSubstring, "retrieve blocker from parking")
		test.That(t, asked["parking"], test.ShouldResemble, []any{poseHover})
	})
}

// transferTestBartender is a UR5e with an empty gripper and bottle spots "from" and "to" laid out like the bottle
// rows: hover beside grab, lift over grab, carry-hover over hover. to sits toOffset from where the arm starts.
// gripper records each open and close, and held records what the gripper holds as each move starts.
func transferTestBartender(t *testing.T, toOffset r3.Vector) (b *bartender, from, to *inject.Switch, gripper *[]string, held *[]referenceframe.Frame) {
	t.Helper()
	parts := heldServeFrameSystem(t)
	fsSvc := inject.NewFrameSystemService("fs")
	fsSvc.FrameSystemConfigFunc = func(context.Context) (*framesystem.Config, error) {
		return &framesystem.Config{Parts: parts}, nil
	}
	current := degsToInputs([]float64{0, -90, 90, -90, -90, 0})
	fs, err := referenceframe.NewFrameSystem("test", parts, nil)
	test.That(t, err, test.ShouldBeNil)
	inputs := referenceframe.NewZeroInputs(fs)
	inputs["arm"] = current
	tf, err := fs.Transform(inputs.ToLinearInputs(), referenceframe.NewPoseInFrame("arm", spatialmath.NewZeroPose()), referenceframe.World)
	test.That(t, err, test.ShouldBeNil)
	here := tf.(*referenceframe.PoseInFrame).Pose()
	spot := func(name string, base r3.Vector) *inject.Switch {
		at := func(d r3.Vector) spatialmath.Pose {
			return spatialmath.NewPose(here.Point().Add(base).Add(d), here.Orientation())
		}
		poses := map[string]spatialmath.Pose{
			poseHover: at(r3.Vector{X: 50}), poseGrab: at(r3.Vector{}),
			poseLift: at(r3.Vector{Z: 20}), poseCarryHover: at(r3.Vector{X: 50, Z: 20}),
		}
		sw := inject.NewSwitch(name)
		sw.DoFunc = func(_ context.Context, cmd map[string]any) (map[string]any, error) {
			return poseResponse(poses[cmd["get_pose_by_name"].(string)]), nil
		}
		return sw
	}
	from, to = spot("from", r3.Vector{Y: -100}), spot("to", toOffset)

	var gripperCalls []string
	g := inject.NewGripper("gripper")
	g.OpenFunc = func(context.Context, map[string]any) error {
		gripperCalls = append(gripperCalls, "open")
		return nil
	}
	g.GrabFunc = func(context.Context, map[string]any) (bool, error) {
		gripperCalls = append(gripperCalls, "close")
		return true, nil
	}
	var heldAtMove []referenceframe.Frame
	a := inject.NewArm("arm")
	a.CurrentInputsFunc = func(context.Context) ([]referenceframe.Input, error) { return current, nil }
	a.MoveThroughJointPositionsFunc = func(_ context.Context, positions [][]referenceframe.Input, _ *arm.MoveOptions, _ map[string]any) error {
		heldAtMove = append(heldAtMove, b.heldGeomFrame)
		current = positions[len(positions)-1]
		return nil
	}
	b = &bartender{
		cfg: &Config{
			ArmName:            "arm",
			GripperName:        "gripper",
			HeldBottleGeometry: &HeldObjectGeometry{Type: "cylinder", RadiusMM: 10, LengthMM: 30},
		},
		fsSvc:        fsSvc,
		arm:          a,
		gripper:      g,
		logger:       logging.NewTestLogger(t),
		poseSwitches: []toggleswitch.Switch{from, to},
	}
	return b, from, to, &gripperCalls, &heldAtMove
}

// The moves after the grab are planned before the arm has the bottle, so they carry the bottle attachHeld will
// build once the claws close, and the empty-handed moves either side of it carry none.
func TestTransferBottlePlansWithTheBottleItWillHold(t *testing.T) {
	b, from, to, gripper, held := transferTestBartender(t, r3.Vector{Y: 100})
	dir := t.TempDir()
	b.filesaver = filesaver.New(dir, b.logger)
	ctx := ctxWithOrderID(context.Background(), "test")
	grab, err := fetchPose(ctx, from, poseGrab)
	test.That(t, err, test.ShouldBeNil)
	predicted, err := b.heldFrameAfter(ctx, grab, b.cfg.HeldBottleGeometry)
	test.That(t, err, test.ShouldBeNil)

	test.That(t, b.transferBottle(ctx, from, nil, to, nil), test.ShouldBeNil)
	test.That(t, b.filesaver.Close(), test.ShouldBeNil)

	plannedHolding := map[string]bool{}
	saved, err := filepath.Glob(filepath.Join(dir, "tag=test", "*_move.json"))
	test.That(t, err, test.ShouldBeNil)
	for _, path := range saved {
		f, err := os.Open(path)
		test.That(t, err, test.ShouldBeNil)
		var req struct {
			FrameSystem *referenceframe.FrameSystem `json:"frame_system"`
		}
		err = json.NewDecoder(f).Decode(&req)
		test.That(t, f.Close(), test.ShouldBeNil)
		test.That(t, err, test.ShouldBeNil)
		holding := false
		if heldFrame := req.FrameSystem.Frame(heldObjectFrameName); heldFrame != nil {
			geoms, err := heldFrame.Geometries(nil)
			test.That(t, err, test.ShouldBeNil)
			holding = len(geoms.Geometries()) > 0
		}
		stampAndLabel := strings.SplitN(strings.TrimSuffix(filepath.Base(path), "_move.json"), "_", 3)
		plannedHolding[stampAndLabel[2]] = holding
	}
	test.That(t, plannedHolding, test.ShouldResemble, map[string]bool{
		"from:hover":                    false,
		"from:grab:linear":              false,
		"from:lift:linear-carry":        true,
		"from:carry-hover:linear-carry": true,
		"to:carry-hover:carry":          true,
		"to:lift:linear-carry":          true,
		"to:grab:linear-carry":          true,
		"to:hover:linear":               false,
	})

	test.That(t, *gripper, test.ShouldResemble, []string{"open", "close", "open"})
	test.That(t, *held, test.ShouldHaveLength, 8)
	for i, f := range *held {
		holding := i >= 2 && i < 7
		test.That(t, f != nil, test.ShouldEqual, holding)
		if !holding {
			continue
		}
		got, err := f.Transform(nil)
		test.That(t, err, test.ShouldBeNil)
		want, err := predicted.Transform(nil)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, spatialmath.PoseAlmostEqualEps(got, want, 1e-3), test.ShouldBeTrue)
	}
	test.That(t, b.heldGeomFrame, test.ShouldBeNil)
}

// Before, the arm picked the bottle up and only then looked up where it was going.
func TestTransferBottleDoesNotMoveUntilItKnowsTheSetDown(t *testing.T) {
	b, from, to, gripper, held := transferTestBartender(t, r3.Vector{Y: 100})
	to.DoFunc = func(context.Context, map[string]any) (map[string]any, error) {
		return nil, errors.New("no such pose")
	}

	err := b.transferBottle(context.Background(), from, nil, to, nil)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "fetch carry-hover to")
	test.That(t, *held, test.ShouldBeEmpty)
	test.That(t, *gripper, test.ShouldBeEmpty)
}
