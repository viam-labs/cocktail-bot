package bartender

import (
	"testing"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/test"
)

// pourPivotFrameSystem has a held shaker at x=500 and the arm-2 strainer above it.
func pourPivotFrameSystem(t *testing.T, shakerGeom spatialmath.Geometry) *referenceframe.FrameSystem {
	t.Helper()
	fs := referenceframe.NewEmptyFrameSystem("pivots")
	shaker, err := referenceframe.NewStaticFrameWithGeometry(heldObjectFrameName, spatialmath.NewPoseFromPoint(r3.Vector{X: 500}), shakerGeom)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, fs.AddFrame(shaker, fs.World()), test.ShouldBeNil)
	box, err := spatialmath.NewBox(spatialmath.NewZeroPose(), r3.Vector{X: 30, Y: 100, Z: 200}, "strainer")
	test.That(t, err, test.ShouldBeNil)
	strainerPose := spatialmath.NewPose(r3.Vector{X: 500, Z: 150}, &spatialmath.OrientationVectorDegrees{OX: 1, Theta: 30})
	strainer, err := referenceframe.NewStaticFrameWithGeometry(arm2HeldObjectFrameName, strainerPose, box)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, fs.AddFrame(strainer, fs.World()), test.ShouldBeNil)
	return fs
}

func TestAddPourPivotsPutsBothAtTheMouthNearestTheStrainer(t *testing.T) {
	capsule, err := spatialmath.NewCapsule(spatialmath.NewZeroPose(), 38, 166, "shaker")
	test.That(t, err, test.ShouldBeNil)
	fs := pourPivotFrameSystem(t, capsule)
	inputs := referenceframe.NewZeroInputs(fs).ToLinearInputs()

	pivot, err := addPourPivots(fs, inputs)
	test.That(t, err, test.ShouldBeNil)
	test.That(t, spatialmath.R3VectorAlmostEqual(pivot.Point(), r3.Vector{Z: 83}, 1e-9), test.ShouldBeTrue)
	for _, name := range []string{shakerPourPivotFrameName, strainerPourPivotFrameName} {
		tf, err := fs.Transform(inputs, referenceframe.NewZeroPoseInFrame(name), referenceframe.World)
		test.That(t, err, test.ShouldBeNil)
		test.That(t, spatialmath.PoseAlmostEqual(tf.(*referenceframe.PoseInFrame).Pose(), spatialmath.NewPoseFromPoint(r3.Vector{X: 500, Z: 83})),
			test.ShouldBeTrue)
	}
}

func TestAddPourPivotsNeedsACapsuleShaker(t *testing.T) {
	box, err := spatialmath.NewBox(spatialmath.NewZeroPose(), r3.Vector{X: 80, Y: 80, Z: 166}, "shaker")
	test.That(t, err, test.ShouldBeNil)
	fs := pourPivotFrameSystem(t, box)
	_, err = addPourPivots(fs, referenceframe.NewZeroInputs(fs).ToLinearInputs())
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "capsule")
}
