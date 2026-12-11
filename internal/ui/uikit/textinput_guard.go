package uikit

import "github.com/egoist/mygo/ui"

func appShortcutKey(k ui.KeyEvent) bool {
	if k.Mods&ui.Cmd == 0 || k.Mods&^(ui.Cmd|ui.Shift) != 0 {
		return false
	}
	switch k.Key {
	case ui.KeyB, ui.KeyO, ui.KeyF, ui.KeyPeriod, ui.KeyS, ui.KeyEqual, ui.KeyMinus, ui.Key0:
		return true
	}
	return false
}

// ProtectTextInput keeps application command shortcuts from firing while a
// text input has the focus. Editing keys are left to the input itself.
func ProtectTextInput(field *ui.TextInputElement) *ui.TextInputElement {
	field.OnKey(appShortcutKey)
	return field
}
