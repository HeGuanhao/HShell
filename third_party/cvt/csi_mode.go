package cvt

import (
	"io"

	"github.com/charmbracelet/x/ansi"
)

func (e *Emulator) handleMode(params ansi.Params, set, isAnsi bool) {
	for _, p := range params {
		param := p.Param(-1)
		if param == -1 {
			// Missing parameter, ignore
			continue
		}

		var mode ansi.Mode = ansi.DECMode(param)
		if isAnsi {
			mode = ansi.ANSIMode(param)
		}

		setting := e.modes[mode]
		if setting == ansi.ModePermanentlyReset || setting == ansi.ModePermanentlySet {
			// Permanently set modes are ignored.
			continue
		}

		setting = ansi.ModeReset
		if set {
			setting = ansi.ModeSet
		}

		e.setMode(mode, setting)
	}
}

// setAltScreenMode sets the alternate screen mode.
func (e *Emulator) setAltScreenMode(on bool) {
	if (on && e.scr == &e.scrs[1]) || (!on && e.scr == &e.scrs[0]) {
		// Already in alternate screen mode, or normal screen, do nothing.
		return
	}
	style, steady := e.scr.cur.Style, e.scr.cur.Steady
	e.Scrollback().setOffset(0)
	if on {
		if w, h := e.scrs[0].Width(), e.scrs[0].Height(); e.scrs[1].Width() != w || e.scrs[1].Height() != h {
			e.scrs[1].Resize(w, h)
		}
		e.mainPhantom = e.atPhantom
		e.scr = &e.scrs[1]
		e.scrs[1].cur = e.scrs[0].cur
		e.scr.Clear()
		e.setCursor(0, 0)
	} else {
		e.scr = &e.scrs[0]
		e.atPhantom = e.mainPhantom
	}
	if e.cb.AltScreen != nil {
		e.cb.AltScreen(on)
	}
	if e.cb.CursorVisibility != nil {
		e.cb.CursorVisibility(!e.scr.cur.Hidden)
	}
	if e.cb.CursorStyle != nil && (e.scr.cur.Style != style || e.scr.cur.Steady != steady) {
		e.cb.CursorStyle(e.scr.cur.Style, !e.scr.cur.Steady)
	}
}

// saveCursor saves the cursor state of the screen as in [ansi.DECSC].
func (e *Emulator) saveCursor() {
	e.scr.SaveCursor()
	s := &e.scr.saved
	s.charsets, s.gl, s.gr = e.charsets, e.gl, e.gr
	s.originMode, s.atPhantom = e.originMode, e.atPhantom
}

// restoreCursor restores the cursor state the screen saved as in
// [ansi.DECRC].
func (e *Emulator) restoreCursor() {
	saved := &e.scr.saved
	e.charsets, e.gl, e.gr = saved.charsets, saved.gl, saved.gr
	if e.originMode != saved.originMode {
		setting := ansi.ModeReset
		if saved.originMode {
			setting = ansi.ModeSet
		}
		e.setMode(ansi.ModeOrigin, setting)
	}
	e.scr.RestoreCursor()
	e.atPhantom = saved.atPhantom
}

// setMode sets the mode to the given value.
func (e *Emulator) setMode(mode ansi.Mode, setting ansi.ModeSetting) {
	e.logf("setting mode %T(%v) to %v", mode, mode, setting)
	e.modes[mode] = setting
	e.autoWrap = e.isModeSet(ansi.ModeAutoWrap)
	e.lineFeedNewLine = e.isModeSet(ansi.ModeLineFeedNewLine)
	e.originMode = e.isModeSet(ansi.ModeOrigin)
	e.insertMode = e.isModeSet(ansi.ModeInsertReplace)
	switch mode {
	case ansi.ModeTextCursorEnable:
		e.scr.setCursorHidden(!setting.IsSet())
	case ansi.ModeLeftRightMargin:
		if !setting.IsSet() {
			// The left and right margins only apply while the mode is set.
			for i := range e.scrs {
				e.scrs[i].setHorizontalMargins(0, e.scrs[i].Width())
			}
		}
	case ansi.ModeAltScreen:
		e.setAltScreenMode(setting.IsSet())
	case ansi.ModeSaveCursor:
		if setting.IsSet() {
			e.saveCursor()
		} else {
			e.restoreCursor()
		}
	case ansi.ModeAltScreenSaveCursor: // Alternate Screen Save Cursor (1047 & 1048)
		// Save primary screen cursor position
		// Switch to alternate screen
		// Doesn't support scrollback
		if setting.IsSet() {
			e.saveCursor()
		}
		e.setAltScreenMode(setting.IsSet())
		if !setting.IsSet() {
			e.restoreCursor()
		}
	case ansi.ModeSynchronizedOutput:
		if !setting.IsSet() {
			e.endSync()
		} else if !e.syncing() {
			// Setting it again keeps the frame that is held back.
			e.beginSync()
		}
	case ansi.ModeInBandResize:
		if setting.IsSet() {
			_, _ = io.WriteString(e.pw, e.inBandResize())
		}
	case ansi.ModeMouseExtSgr, ansi.ModeMouseExtSgrPixel:
		// Like xterm, the coordinate encodings are mutually exclusive.
		other := ansi.Mode(ansi.ModeMouseExtSgr)
		if mode == other {
			other = ansi.ModeMouseExtSgrPixel
		}
		if setting.IsSet() && e.isModeSet(other) {
			e.setMode(other, ansi.ModeReset)
		}
	}
	if setting.IsSet() {
		if e.cb.EnableMode != nil {
			e.cb.EnableMode(mode)
		}
	} else if setting.IsReset() {
		if e.cb.DisableMode != nil {
			e.cb.DisableMode(mode)
		}
	}
}

// isModeSet returns true if the mode is set.
func (e *Emulator) isModeSet(mode ansi.Mode) bool {
	m, ok := e.modes[mode]
	return ok && m.IsSet()
}
