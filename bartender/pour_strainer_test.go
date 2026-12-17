package bartender

import (
	"testing"

	"go.viam.com/test"
)

func TestConfigValidatePourStrainer(t *testing.T) {
	base := func(mut func(*Config)) *Config {
		c := &Config{
			ArmName:           "arm",
			GripperName:       "gripper",
			PoseSwitcherNames: []string{"pour-strainer", "serving-glass-center"},
			Arm2Name:          "arm-2",
		}
		if mut != nil {
			mut(c)
		}
		return c
	}
	validOffset := &StrainerOffset{XMM: 0, YMM: 0, ZMM: 60, OX: 0, OY: 0, OZ: -1, ThetaDeg: 0}

	cases := []struct {
		name     string
		mut      func(*Config)
		errMatch string
	}{
		{"feature off: all absent", nil, ""},
		{"feature on: all set", func(c *Config) {
			c.PourStrainerSwitchName = "pour-strainer"
			c.ShakerStrainerOffset = validOffset
		}, ""},
		{"switch without offset", func(c *Config) {
			c.PourStrainerSwitchName = "pour-strainer"
		}, "must be set together"},
		{"offset without switch", func(c *Config) {
			c.ShakerStrainerOffset = validOffset
		}, "must be set together"},
		{"feature on without arm2", func(c *Config) {
			c.Arm2Name = ""
			c.PourStrainerSwitchName = "pour-strainer"
			c.ShakerStrainerOffset = validOffset
		}, "requires arm2_name"},
		{"switch not a configured switcher", func(c *Config) {
			c.PourStrainerSwitchName = "nope"
			c.ShakerStrainerOffset = validOffset
		}, "not in pose_switcher_names"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := base(tc.mut).Validate("svc")
			if tc.errMatch == "" {
				test.That(t, err, test.ShouldBeNil)
				return
			}
			test.That(t, err, test.ShouldNotBeNil)
			test.That(t, err.Error(), test.ShouldContainSubstring, tc.errMatch)
		})
	}
}

func TestPourStrainerEnabled(t *testing.T) {
	cases := []struct {
		name string
		cfg  *Config
		want bool
	}{
		{"all set", &Config{
			Arm2Name:               "arm-2",
			PourStrainerSwitchName: "pour-strainer",
			ShakerStrainerOffset:   &StrainerOffset{},
		}, true},
		{"nothing set", &Config{}, false},
		{"missing arm2", &Config{
			PourStrainerSwitchName: "pour-strainer",
			ShakerStrainerOffset:   &StrainerOffset{},
		}, false},
		{"missing switch", &Config{
			Arm2Name:             "arm-2",
			ShakerStrainerOffset: &StrainerOffset{},
		}, false},
		{"missing offset", &Config{
			Arm2Name:               "arm-2",
			PourStrainerSwitchName: "pour-strainer",
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			test.That(t, tc.cfg.pourStrainerEnabled(), test.ShouldEqual, tc.want)
		})
	}
}

func TestConfigValidateArm2HeldStrainer(t *testing.T) {
	validGeom := &HeldObjectGeometry{Type: "cylinder", RadiusMM: 20, LengthMM: 80, ZOffsetMM: 10}
	base := func(mut func(*Config)) *Config {
		c := &Config{
			ArmName:           "arm",
			GripperName:       "gripper",
			PoseSwitcherNames: []string{"serving-glass-center"},
			Arm2Name:          "arm-2",
			Arm2GripperName:   "gripper-2",
		}
		if mut != nil {
			mut(c)
		}
		return c
	}
	cases := []struct {
		name     string
		mut      func(*Config)
		errMatch string
	}{
		{"geometry unset: ok", nil, ""},
		{"geometry set with both deps: ok", func(c *Config) { c.Arm2HeldStrainerGeometry = validGeom }, ""},
		{"geometry set without arm2_name", func(c *Config) {
			c.Arm2Name = ""
			c.Arm2HeldStrainerGeometry = validGeom
		}, "requires arm2_name"},
		{"geometry set without arm2_gripper_name", func(c *Config) {
			c.Arm2GripperName = ""
			c.Arm2HeldStrainerGeometry = validGeom
		}, "requires arm2_gripper_name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := base(tc.mut).Validate("svc")
			if tc.errMatch == "" {
				test.That(t, err, test.ShouldBeNil)
				return
			}
			test.That(t, err, test.ShouldNotBeNil)
			test.That(t, err.Error(), test.ShouldContainSubstring, tc.errMatch)
		})
	}
}

func TestStrainerOffsetTolerances(t *testing.T) {
	zero := &StrainerOffset{}
	test.That(t, zero.positionToleranceMM(), test.ShouldEqual, defaultStrainerPositionToleranceMM)
	test.That(t, zero.orientationToleranceDegs(), test.ShouldEqual, defaultStrainerOrientationToleranceDegs)

	set := &StrainerOffset{PositionToleranceMM: 7, OrientationToleranceDegs: 4}
	test.That(t, set.positionToleranceMM(), test.ShouldEqual, 7.0)
	test.That(t, set.orientationToleranceDegs(), test.ShouldEqual, 4.0)
}
