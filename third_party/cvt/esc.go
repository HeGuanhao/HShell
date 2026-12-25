package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// handleEsc handles an escape sequence.
func (e *Emulator) handleEsc(cmd ansi.Cmd) {
	e.flushGrapheme() // Flush any pending grapheme before handling ESC sequences.
	if !e.handlers.handleEsc(int(cmd)) {
		var str string
		if inter := cmd.Intermediate(); inter != 0 {
			str += string(inter) + " "
		}
		if final := cmd.Final(); final != 0 {
			str += string(final)
		}
		e.logf("unhandled sequence: ESC %q", str)
	}
}

// fullReset performs a full terminal reset as in [ansi.RIS].
func (e *Emulator) fullReset() {
	e.scrs[0].Reset()
	e.scrs[1].Reset()
	e.upload = nil
	e.sixelRegisters = 0
	e.resetTabStops()
	e.titleStack = nil

	// XXX: Do we reset all modes here? Investigate.
	e.resetModes()

	e.resetCharsets()
	e.modifyOtherKeys = 0
	clear(e.oscColors[:])
	e.atPhantom = false
	e.rectExtent = false
	e.grapheme = e.grapheme[:0]
	e.lastChar = 0
}

// resetCharsets resets G0-G3 and GL/GR to their defaults and clears any single
// shift.
func (e *Emulator) resetCharsets() {
	e.gl, e.gr = 0, 1
	e.gsingle = 0
	e.charsets = [4]CharSet{}
}

// softReset performs a soft terminal reset as in DECSTR. Like xterm, it also
// resets the palette and modifyOtherKeys, and leaves the screen, the cursor
// position, the tab stops and the other modes alone.
func (e *Emulator) softReset() {
	e.setMode(ansi.ModeTextCursorEnable, ansi.ModeSet)
	e.scr.setCursorStyle(CursorBlock, true)
	e.setMode(ansi.ModeInsertReplace, ansi.ModeReset)
	e.setMode(ansi.ModeOrigin, ansi.ModeReset)
	e.setMode(ansi.ModeAutoWrap, ansi.ModeSet)
	e.setMode(ansi.ModeCursorKeys, ansi.ModeReset)
	e.setMode(ansi.ModeNumericKeypad, ansi.ModeReset)
	e.setMode(ansi.ModeLeftRightMargin, ansi.ModeReset)
	e.scr.resetMargins()
	e.resetCharsets()
	e.modifyOtherKeys = 0
	clear(e.oscColors[:])
	e.scr.cur.Pen = uv.Style{}
	e.scr.saved = noSavedCursor
}

// alignmentTest performs a screen alignment test as in DECALN.
func (e *Emulator) alignmentTest() {
	e.scr.resetMargins()
	e.scr.cutSixels(e.scr.Bounds())
	e.scr.Fill(&uv.Cell{Content: "E", Width: 1})
	e.setCursor(0, 0)
}
