package bartender

import (
	"testing"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/test"
)

// turnAbout turns from by degs about an axis along from's z through point p in from's frame, then slides
// slideMM along that axis.
func turnAbout(from spatialmath.Pose, p r3.Vector, degs, slideMM float64) spatialmath.Pose {
	turn := spatialmath.NewPoseFromOrientation(&spatialmath.R4AA{Theta: degs * 3.141592653589793 / 180, RZ: 1})
	move := spatialmath.Compose(spatialmath.NewPoseFromPoint(p.Add(r3.Vector{Z: slideMM})),
		spatialmath.Compose(turn, spatialmath.NewPoseFromPoint(p.Mul(-1))))
	return spatialmath.Compose(from, move)
}

func TestTurnPivotFindsThePointTheMoveTurnsAbout(t *testing.T) {
	from := spatialmath.NewPose(r3.Vector{X: 600, Y: -494, Z: 160}, &spatialmath.OrientationVectorDegrees{OX: 1, OZ: 1, Theta: 20})
	for _, degs := range []float64{-104, 49, 120} {
		to := turnAbout(from, r3.Vector{X: -47, Y: 2, Z: 30}, degs, 0.5)
		pivot := turnPivot(from, to)
		test.That(t, spatialmath.R3VectorAlmostEqual(pivot.Point(), r3.Vector{X: -47, Y: 2}, 1e-6), test.ShouldBeTrue)
		moved := spatialmath.Compose(to, pivot).Point().Distance(spatialmath.Compose(from, pivot).Point())
		test.That(t, moved, test.ShouldAlmostEqual, 0.5, 1e-6)
	}
}

func TestTurnPivotOfAStraightMoveIsTheOrigin(t *testing.T) {
	from := spatialmath.NewPoseFromPoint(r3.Vector{X: 600})
	to := spatialmath.NewPoseFromPoint(r3.Vector{X: 600, Z: 40})
	test.That(t, spatialmath.PoseAlmostEqual(turnPivot(from, to), spatialmath.NewZeroPose()), test.ShouldBeTrue)
}

func TestAddPourPivotFramesPutsBothAtOnePoint(t *testing.T) {
	fs := referenceframe.NewEmptyFrameSystem("pivots")
	shakerAt := spatialmath.NewPose(r3.Vector{X: 500}, &spatialmath.OrientationVectorDegrees{OY: 1, Theta: 15})
	strainerAt := spatialmath.NewPose(r3.Vector{X: 450, Z: 150}, &spatialmath.OrientationVectorDegrees{OX: 1, Theta: 30})
	for name, at := range map[string]spatialmath.Pose{heldObjectFrameName: shakerAt, arm2HeldObjectFrameName: strainerAt} {
		f, err := referenceframe.NewStaticFrame(name, at)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, fs.AddFrame(f, fs.World()), test.ShouldBeNil)
	}
	pivot := spatialmath.NewPoseFromPoint(r3.Vector{X: -47, Y: 2, Z: 30})

	names, err := addPourPivotFrames(fs, 1, pivot, spatialmath.PoseBetween(shakerAt, strainerAt))
	test.That(t, err, test.ShouldBeNil)
	inputs := referenceframe.NewZeroInputs(fs).ToLinearInputs()
	want := spatialmath.Compose(shakerAt, pivot)
	for _, name := range names {
		got, err := worldPose(fs, inputs, name)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, spatialmath.PoseAlmostEqual(got, want), test.ShouldBeTrue)
	}
}
