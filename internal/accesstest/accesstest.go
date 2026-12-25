// Package accesstest checks what a view tells assistive technology against
// the parts of WCAG 2.2 level AA a machine can check.
package accesstest

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

var controls = []ui.AccessRole{
	ui.RoleButton, ui.RoleToggleButton, ui.RoleLink, ui.RoleCheckBox, ui.RoleSwitch, ui.RoleRadio, ui.RoleRadioGroup,
	ui.RoleSlider, ui.RoleStepper, ui.RoleProgress, ui.RoleMeter, ui.RoleTextField, ui.RoleDisclosure, ui.RolePopUpButton,
	ui.RoleComboBox, ui.RoleMenuButton, ui.RoleSplitter, ui.RoleImage, ui.RoleDialog, ui.RoleAlertDialog, ui.RoleRegion,
	ui.RoleNavigation, ui.RoleHeading, ui.RoleTab, ui.RoleTreeItem, ui.RoleListItem, ui.RoleMenuItem,
}

var targets = []ui.AccessRole{
	ui.RoleButton, ui.RoleToggleButton, ui.RoleCheckBox, ui.RoleSwitch, ui.RoleRadio, ui.RolePopUpButton, ui.RoleComboBox,
	ui.RoleMenuButton, ui.RoleTab, ui.RoleTreeItem, ui.RoleListItem, ui.RoleMenuItem,
}

// minTarget is the side of the smallest target of WCAG 2.5.8.
const minTarget = 24

// Check fails t for each control of the window without a name (4.1.2), each
// element that takes the focus without saying what it is (4.1.2), and each
// target too small to press (2.5.8). small names the targets with another
// way to do the same, which 2.5.8 excepts.
func Check(t testing.TB, tester *ui.Tester, small ...string) {
	t.Helper()
	all := tester.AccessAll()
	if len(all) == 0 {
		t.Error("no elements")
	}
	for _, a := range all {
		if a.Name == "" && slices.Contains(controls, a.Role) {
			t.Errorf("%v at %v has no name", a.Role, a.UnclippedBounds)
		}
		if a.Focusable && (a.Role == ui.RoleGroup || a.Role == ui.RoleText) {
			t.Errorf("%q takes the focus as a %v", a.Name, a.Role)
		}
		box := a.UnclippedBounds
		if slices.Contains(targets, a.Role) && !a.Offscreen && !slices.Contains(small, a.Name) &&
			box.W > 0 && box.H > 0 && (box.W < minTarget || box.H < minTarget) {
			t.Errorf("%v %q is only %.1f by %.1f", a.Role, a.Name, box.W, box.H)
		}
	}
}
