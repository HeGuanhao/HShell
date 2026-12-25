package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
)

// handleControl handles a control character.
func (e *Emulator) handleControl(r byte) {
	e.flushGrapheme() // Flush any pending grapheme before handling control codes.
	if !e.handleCc(r) {
		e.logf("unhandled sequence: ControlCode %q", r)
	}
}

// linefeed is the same as [index], except that it respects [ansi.LNM] mode.
func (e *Emulator) linefeed() {
	e.index()
	if e.lineFeedNewLine {
		e.carriageReturn()
	}
}

// index moves the cursor down one line, scrolling up if necessary. This
// always resets the phantom state i.e. pending wrap state.
func (e *Emulator) index() {
	x, y := e.scr.CursorPosition()
	scroll := e.scr.ScrollRegion()
	// XXX: Handle scrollback whenever we add it.
	if y == scroll.Max.Y-1 && x >= scroll.Min.X && x < scroll.Max.X {
		e.scr.ScrollUp(1)
	} else if y < scroll.Max.Y-1 || !uv.Pos(x, y).In(scroll) {
		e.scr.moveCursor(0, 1)
	}
	e.atPhantom = false
}

// nextLine moves the cursor to the first column of the next line, scrolling up
// if necessary.
func (e *Emulator) nextLine() {
	e.index()
	e.carriageReturn()
}

// horizontalTabSet sets a horizontal tab stop at the current cursor position.
func (e *Emulator) horizontalTabSet() {
	x, _ := e.scr.CursorPosition()
	e.tabstops.Set(x)
}

// reverseIndex moves the cursor up one line, or scrolling down. This does not
// reset the phantom state i.e. pending wrap state.
func (e *Emulator) reverseIndex() {
	x, y := e.scr.CursorPosition()
	scroll := e.scr.ScrollRegion()
	if y == scroll.Min.Y && x >= scroll.Min.X && x < scroll.Max.X {
		e.scr.ScrollDown(1)
	} else {
		e.scr.moveCursor(0, -1)
	}
}

// backIndex moves the cursor back one column. At the left margin, it scrolls
// the scroll region right one column instead. This performs the same function
// as DECBI.
func (e *Emulator) backIndex() {
	x, _ := e.scr.CursorPosition()
	if scroll := e.scr.ScrollRegion(); x == scroll.Min.X {
		e.scr.shiftColumns(x, 1, false)
	} else {
		e.moveCursor(-1, 0)
	}
}

// forwardIndex moves the cursor forward one column. At the right margin, it
// scrolls the scroll region left one column instead. This performs the same
// function as DECFI.
func (e *Emulator) forwardIndex() {
	x, _ := e.scr.CursorPosition()
	if scroll := e.scr.ScrollRegion(); x == scroll.Max.X-1 {
		e.scr.shiftColumns(scroll.Min.X, 1, true)
	} else {
		e.moveCursor(1, 0)
	}
}

// backspace moves the cursor back one cell, if possible.
func (e *Emulator) backspace() {
	// This acts like [ansi.CUB]
	e.moveCursor(-1, 0)
}
