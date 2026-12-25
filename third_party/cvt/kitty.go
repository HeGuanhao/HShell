package cvt

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// kittyStackSize is how many entries the kitty keyboard stack of a screen
// holds, the flags in effect included.
const kittyStackSize = 8

// kittyLockMods are the lock modifiers. They never change what a key sends in
// plain text.
const kittyLockMods = uv.ModCapsLock | uv.ModNumLock | uv.ModScrollLock

// kittyMods lists the modifiers by their bit in the kitty keyboard protocol.
var kittyMods = [...]KeyMod{
	ModShift, ModAlt, ModCtrl, uv.ModSuper, uv.ModHyper, ModMeta, uv.ModCapsLock, uv.ModNumLock,
}

// Numbers of the keys that kitty has in the private use area. Keys from
// [kittyKeys] follow each other from kittyKeysBase.
const (
	kittyLocksBase = 57358
	kittyFnBase    = 57376
	kittyKeysBase  = 57399
)

// kittyKeys lists the keys numbered from kittyKeysBase on, in order of number.
var kittyKeys = [...]rune{
	KeyKp0, KeyKp1, KeyKp2, KeyKp3, KeyKp4, KeyKp5, KeyKp6, KeyKp7, KeyKp8, KeyKp9,
	KeyKpDecimal, KeyKpDivide, KeyKpMultiply, KeyKpMinus, KeyKpPlus, KeyKpEnter, KeyKpEqual, KeyKpSep,
	KeyKpLeft, KeyKpRight, KeyKpUp, KeyKpDown, KeyKpPgUp, KeyKpPgDown, KeyKpHome, KeyKpEnd, KeyKpInsert, KeyKpDelete,
	KeyKpBegin,
	KeyMediaPlay, KeyMediaPause, KeyMediaPlayPause, KeyMediaReverse, KeyMediaStop, KeyMediaFastForward,
	KeyMediaRewind, KeyMediaNext, KeyMediaPrev, KeyMediaRecord, KeyLowerVol, KeyRaiseVol, KeyMute,
	KeyLeftShift, KeyLeftCtrl, KeyLeftAlt, KeyLeftSuper, KeyLeftHyper, KeyLeftMeta,
	KeyRightShift, KeyRightCtrl, KeyRightAlt, KeyRightSuper, KeyRightHyper, KeyRightMeta,
	KeyIsoLevel3Shift, KeyIsoLevel5Shift,
}

// registerKittyKeyboardHandlers registers the handlers of the kitty keyboard
// protocol.
func (e *Emulator) registerKittyKeyboardHandlers() {
	e.RegisterCsiHandler(ansi.Command('?', 0, 'u'), func(ansi.Params) bool {
		// Query Kitty Keyboard flags [ansi.RequestKittyKeyboard]
		_, _ = fmt.Fprintf(e.pw, "\x1b[?%du", e.scr.kittyFlags)
		return true
	})

	e.RegisterCsiHandler(ansi.Command('=', 0, 'u'), func(params ansi.Params) bool {
		// Set Kitty Keyboard flags [ansi.KittyKeyboard]
		flags, _, _ := params.Param(0, 0)
		mode, _, _ := params.Param(1, 1)
		flags &= ansi.KittyAllFlags
		switch mode {
		case 1:
			e.scr.kittyFlags = flags
		case 2:
			e.scr.kittyFlags |= flags
		case 3:
			e.scr.kittyFlags &^= flags
		default:
			return false
		}
		return true
	})

	e.RegisterCsiHandler(ansi.Command('>', 0, 'u'), func(params ansi.Params) bool {
		// Push Kitty Keyboard flags [ansi.PushKittyKeyboard]
		flags, _, _ := params.Param(0, 0)
		if len(e.scr.kittyStack) == kittyStackSize-1 {
			e.scr.kittyStack = slices.Delete(e.scr.kittyStack, 0, 1)
		}
		e.scr.kittyStack = append(e.scr.kittyStack, e.scr.kittyFlags)
		e.scr.kittyFlags = flags & ansi.KittyAllFlags
		return true
	})

	e.RegisterCsiHandler(ansi.Command('<', 0, 'u'), func(params ansi.Params) bool {
		// Pop Kitty Keyboard flags [ansi.PopKittyKeyboard]
		n, _, _ := params.Param(0, 1)
		n = max(n, 1)
		stack := e.scr.kittyStack
		if n > len(stack) {
			e.scr.kittyFlags, e.scr.kittyStack = 0, stack[:0]
			return true
		}
		e.scr.kittyFlags, e.scr.kittyStack = stack[len(stack)-n], stack[:len(stack)-n]
		return true
	})
}

// kittyKeySequence returns the sequence for a key event under the kitty
// keyboard protocol and reports whether it replaces the legacy encoding. A
// key event that the protocol leaves to the legacy encoding, like the text of
// a printable key, reports false.
func (e *Emulator) kittyKeySequence(k uv.KeyEvent) (string, bool) {
	flags := e.scr.kittyFlags
	all := flags&ansi.KittyReportAllKeysAsEscapeCodes != 0
	disambiguate := all || flags&ansi.KittyDisambiguateEscapeCodes != 0
	reportEvents := flags&ansi.KittyReportEventTypes != 0
	if !disambiguate && !reportEvents {
		return "", false
	}

	key := k.Key()
	event := 1 // Press.
	if _, ok := k.(uv.KeyReleaseEvent); ok {
		event = 3
	} else if key.IsRepeat {
		event = 2
	}
	if event == 3 && !reportEvents {
		return "", true
	}

	// The text of a key is what it types. Control codes are never text.
	text := key.Text
	if text == "" && key.Mod&^kittyLockMods == 0 && unicode.IsPrint(key.Code) {
		text = string(key.Code)
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		text = ""
	}

	if !all {
		c0 := (key.Code == KeyEnter || key.Code == KeyTab || key.Code == KeyBackspace) && key.Mod&^kittyLockMods == 0
		plain := c0 || text != "" && key.Mod&^(ModShift|kittyLockMods) == 0
		switch {
		case plain && event != 3:
			return "", false
		case plain && c0, // Enter, Tab and Backspace have no release.
			key.Code >= KeyCapsLock && key.Code <= KeyNumLock,
			key.Code >= KeyLeftShift && key.Code <= KeyIsoLevel5Shift:
			return "", true
		case !disambiguate && event == 1:
			return "", false
		}
	}

	const reportText = ansi.KittyReportAllKeysAsEscapeCodes | ansi.KittyReportAssociatedKeys
	if flags&reportText != reportText || event == 3 {
		text = ""
	}
	num, trailer := kittyKeyCode(key.Code)
	if num == 0 && text == "" {
		// Like kitty, text without a key, as from an input method, is typed
		// as is.
		return "", event == 3 || key.Text == ""
	}

	var alts string
	if flags&ansi.KittyReportAlternateKeys != 0 && key.Code <= unicode.MaxRune {
		var shifted, base string
		if key.Mod&ModShift != 0 && key.ShiftedCode != 0 {
			shifted = strconv.Itoa(int(key.ShiftedCode))
		}
		if key.BaseCode != 0 {
			base = ":" + strconv.Itoa(int(key.BaseCode))
		}
		if shifted != "" || base != "" {
			alts = ":" + shifted + base
		}
	}

	mods := 0
	for i, m := range kittyMods {
		if key.Mod&m != 0 {
			mods |= 1 << i
		}
	}
	withEvent := reportEvents && event != 1
	second := mods != 0 || withEvent

	var b strings.Builder
	b.WriteString("\x1b[")
	if num != 1 || alts != "" || second || text != "" {
		b.WriteString(strconv.Itoa(num))
	}
	b.WriteString(alts)
	if second || text != "" {
		b.WriteByte(';')
	}
	if second {
		b.WriteString(strconv.Itoa(mods + 1))
		if withEvent {
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(event))
		}
	}
	sep := byte(';')
	for _, r := range text {
		b.WriteByte(sep)
		b.WriteString(strconv.Itoa(int(r)))
		sep = ':'
	}
	b.WriteByte(trailer)
	return b.String(), true
}

// kittyKeyCode returns the number and the final byte that the kitty keyboard
// protocol encodes a key with. The number is zero for a key it has none for.
func kittyKeyCode(code rune) (int, byte) {
	switch code {
	case KeyUp:
		return 1, 'A'
	case KeyDown:
		return 1, 'B'
	case KeyRight:
		return 1, 'C'
	case KeyLeft:
		return 1, 'D'
	case KeyBegin:
		return 1, 'E'
	case KeyEnd:
		return 1, 'F'
	case KeyHome:
		return 1, 'H'
	case KeyF1:
		return 1, 'P'
	case KeyF2:
		return 1, 'Q'
	case KeyF4:
		return 1, 'S'
	case KeyInsert:
		return 2, '~'
	case KeyDelete:
		return 3, '~'
	case KeyPgUp:
		return 5, '~'
	case KeyPgDown:
		return 6, '~'
	case KeyF3:
		return 13, '~'
	case KeyF5:
		return 15, '~'
	case KeyF6:
		return 17, '~'
	case KeyF7:
		return 18, '~'
	case KeyF8:
		return 19, '~'
	case KeyF9:
		return 20, '~'
	case KeyF10:
		return 21, '~'
	case KeyF11:
		return 23, '~'
	case KeyF12:
		return 24, '~'
	case KeyKpComma:
		code = KeyKpSep
	}

	switch {
	case code >= KeyCapsLock && code <= KeyMenu:
		return kittyLocksBase + int(code-KeyCapsLock), 'u'
	case code >= KeyF13 && code <= KeyF35:
		return kittyFnBase + int(code-KeyF13), 'u'
	case code > unicode.MaxRune:
		if i := slices.Index(kittyKeys[:], code); i >= 0 {
			return kittyKeysBase + i, 'u'
		}
		return 0, 'u'
	}
	// The number is the unshifted key.
	return int(unicode.ToLower(code)), 'u'
}
