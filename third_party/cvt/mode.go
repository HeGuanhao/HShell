package cvt

import "github.com/charmbracelet/x/ansi"

// modeAlternateScroll makes the mouse wheel send cursor keys on the alternate
// screen when no mouse tracking mode is enabled.
const modeAlternateScroll = ansi.DECMode(1007) // ?1007

// resetModes resets all modes to their default values.
func (e *Emulator) resetModes() {
	e.modes = ansi.Modes{
		// Recognized modes and their default values.
		ansi.ModeInsertReplace:       ansi.ModeReset, // 4
		ansi.ModeCursorKeys:          ansi.ModeReset, // ?1
		ansi.ModeOrigin:              ansi.ModeReset, // ?6
		ansi.ModeAutoWrap:            ansi.ModeSet,   // ?7
		ansi.ModeMouseX10:            ansi.ModeReset, // ?9
		ansi.ModeLineFeedNewLine:     ansi.ModeReset, // ?20
		ansi.ModeTextCursorEnable:    ansi.ModeSet,   // ?25
		ansi.ModeNumericKeypad:       ansi.ModeReset, // ?66
		ansi.ModeLeftRightMargin:     ansi.ModeReset, // ?69
		sixelDisplayMode:             ansi.ModeReset, // ?80
		ansi.ModeMouseNormal:         ansi.ModeReset, // ?1000
		ansi.ModeMouseHighlight:      ansi.ModeReset, // ?1001
		ansi.ModeMouseButtonEvent:    ansi.ModeReset, // ?1002
		ansi.ModeMouseAnyEvent:       ansi.ModeReset, // ?1003
		ansi.ModeFocusEvent:          ansi.ModeReset, // ?1004
		ansi.ModeMouseExtSgr:         ansi.ModeReset, // ?1006
		ansi.ModeMouseExtSgrPixel:    ansi.ModeReset, // ?1016
		modeAlternateScroll:          ansi.ModeReset, // ?1007
		ansi.ModeAltScreen:           ansi.ModeReset, // ?1047
		ansi.ModeSaveCursor:          ansi.ModeReset, // ?1048
		ansi.ModeAltScreenSaveCursor: ansi.ModeReset, // ?1049
		ansi.ModeBracketedPaste:      ansi.ModeReset, // ?2004
		// Grapheme clustering cannot be turned off, and every sixel image has
		// its own color registers.
		ansi.ModeUnicodeCore:        ansi.ModePermanentlySet, // ?2027
		ansi.DECMode(1070):          ansi.ModePermanentlySet, // ?1070
		ansi.ModeLightDark:          ansi.ModeReset,          // ?2031
		ansi.ModeSynchronizedOutput: ansi.ModeReset,          // ?2026
	}

	// Set mode effects.
	for mode, setting := range e.modes {
		e.setMode(mode, setting)
	}
}
