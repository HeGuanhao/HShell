package cvt

import (
	"fmt"
	"unicode/utf8"
)

// otherKeySeq returns the xterm modifyOtherKeys sequence for an ordinary key
// pressed with modifiers, e.g. "\x1b[27;5;97~" for Ctrl+A. It reports false
// when the key keeps its legacy encoding, as it always does while the kitty
// keyboard protocol is on. The rules follow xterm's input.c with
// metaSendsEscape set: at level 1, Alt and Meta keep sending an ESC prefix
// instead of changing the key's encoding.
func (e *Emulator) otherKeySeq(key KeyPressEvent) (string, bool) {
	mod := key.Mod & (ModShift | ModAlt | ModCtrl | ModMeta)
	if e.modifyOtherKeys == 0 || e.scr.kittyFlags != 0 || mod == 0 || key.Code >= KeyExtended {
		return "", false
	}

	// The sequence carries the character the key produced, so the shifted one
	// for Shift.
	c := key.Code
	if key.Text != "" {
		c, _ = utf8.DecodeRuneInString(key.Text)
	} else if mod&ModShift != 0 && key.ShiftedCode != 0 {
		c = key.ShiftedCode
	}

	level2 := e.modifyOtherKeys == 2
	state := mod
	if !level2 {
		if state&(ModAlt|ModMeta) != 0 && (c == KeyEnter || c == KeyTab) {
			state &^= ModCtrl
		}
		state &^= ModAlt | ModMeta
	}

	var ok bool
	switch c {
	case KeyEnter:
		ok = state != 0
	case KeyTab:
		// Shift+Tab is a back tab, which only level 2 changes, and only with
		// other modifiers.
		ok = state&^ModShift != 0 && (level2 || state&ModShift == 0)
	case KeyBackspace:
		// Ctrl+Backspace alone stays "\x08", the character the sequence
		// carries with Ctrl.
		ok = level2 && state != ModCtrl
		if mod&ModCtrl != 0 {
			c = '\b'
		}
	case KeyEscape, KeySpace:
		ok = level2
	default:
		switch {
		case c <= ' ':
			// Not an ordinary key.
		case level2:
			// Like xterm, Shift alone only matters for the characters from
			// '@' to DEL, which Ctrl turns into control characters.
			ok = c >= '@' && c <= '\x7f' || state&^ModShift != 0
		default:
			// Ctrl keeps the control character it makes with the key.
			_, ctrl := ctrlChar(c)
			ok = state&ModCtrl != 0 && !ctrl
		}
	}
	if !ok {
		return "", false
	}
	return fmt.Sprintf("\x1b[27;%d;%d~", 1+state, c), true
}
