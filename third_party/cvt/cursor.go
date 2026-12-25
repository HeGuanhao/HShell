package cvt

import uv "github.com/charmbracelet/ultraviolet"

// CursorStyle represents a cursor style.
type CursorStyle int

// Cursor styles.
const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

// Cursor represents a cursor in a terminal.
type Cursor struct {
	Pen  uv.Style
	Link uv.Link

	uv.Position

	Style  CursorStyle
	Steady bool // Not blinking
	Hidden bool
}

// savedCursor is the state that [ansi.DECSC] saves and [ansi.DECRC] restores.
type savedCursor struct {
	pen  uv.Style
	link uv.Link

	uv.Position

	charsets   [4]CharSet
	gl, gr     int
	originMode bool
	atPhantom  bool
}

// noSavedCursor is what restoring gives when nothing was saved: the cursor
// home, and the pen, character sets and origin mode reset.
var noSavedCursor = savedCursor{gr: 1}
