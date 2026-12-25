package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// MouseButton represents the button that was pressed during a mouse message.
type MouseButton = uv.MouseButton

// Mouse event buttons
//
// This is based on X11 mouse button codes.
//
//	1 = left button
//	2 = middle button (pressing the scroll wheel)
//	3 = right button
//	4 = turn scroll wheel up
//	5 = turn scroll wheel down
//	6 = push scroll wheel left
//	7 = push scroll wheel right
//	8 = 4th button (aka browser backward button)
//	9 = 5th button (aka browser forward button)
//	10
//	11
//
// Other buttons are not supported.
const (
	MouseNone       = uv.MouseNone
	MouseLeft       = uv.MouseLeft
	MouseMiddle     = uv.MouseMiddle
	MouseRight      = uv.MouseRight
	MouseWheelUp    = uv.MouseWheelUp
	MouseWheelDown  = uv.MouseWheelDown
	MouseWheelLeft  = uv.MouseWheelLeft
	MouseWheelRight = uv.MouseWheelRight
	MouseBackward   = uv.MouseBackward
	MouseForward    = uv.MouseForward
	MouseButton10   = uv.MouseButton10
	MouseButton11   = uv.MouseButton11
)

// Mouse represents a mouse event.
type Mouse = uv.MouseEvent

// MouseClick represents a mouse click event.
type MouseClick = uv.MouseClickEvent

// MouseRelease represents a mouse release event.
type MouseRelease = uv.MouseReleaseEvent

// MouseWheel represents a mouse wheel event.
type MouseWheel = uv.MouseWheelEvent

// MouseMotion represents a mouse motion event.
type MouseMotion = uv.MouseMotionEvent

// SendMouse sends a mouse event to the terminal. This can be any kind of mouse
// events such as [MouseClick], [MouseRelease], [MouseWheel], or [MouseMotion].
func (e *Emulator) SendMouse(m Mouse) {
	e.sendInput(e.mouseSequence(m))
}

// mouseSequence returns the bytes a mouse event sends to the program, or
// nothing when the program hasn't enabled mouse reporting. With alternate
// scroll enabled, the wheel sends cursor keys instead.
func (e *Emulator) mouseSequence(m Mouse) string {
	// XXX: Support [Utf8ExtMouseMode] and [UrxvtExtMouseMode].
	var (
		enc  ansi.Mode
		mode ansi.Mode
	)

	for _, m := range []ansi.DECMode{
		ansi.ModeMouseX10,         // Button press
		ansi.ModeMouseNormal,      // Button press/release
		ansi.ModeMouseHighlight,   // Button press/release/hilight
		ansi.ModeMouseButtonEvent, // Button press/release/cell motion
		ansi.ModeMouseAnyEvent,    // Button press/release/all motion
	} {
		if e.isModeSet(m) {
			mode = m
		}
	}

	if mode == nil {
		_, isWheel := m.(MouseWheel)
		if !isWheel || !e.IsAltScreen() || !e.isModeSet(modeAlternateScroll) {
			return ""
		}
		var k rune
		switch m.Mouse().Button {
		case MouseWheelUp:
			k = KeyUp
		case MouseWheelDown:
			k = KeyDown
		default:
			return ""
		}
		// Like in kitty, a step of the wheel presses the key and releases it,
		// which only the kitty keyboard protocol may report.
		return e.keySequence(KeyPressEvent{Code: k}) + e.keySequence(uv.KeyReleaseEvent{Code: k})
	}

	for _, mm := range []ansi.DECMode{
		// ansi.Utf8ExtMouseMode,
		ansi.ModeMouseExtSgr,
		// ansi.UrxvtExtMouseMode,
		ansi.ModeMouseExtSgrPixel,
	} {
		if e.isModeSet(mm) {
			enc = mm
		}
	}

	mouse := m.Mouse()
	_, isMotion := m.(MouseMotion)
	_, isRelease := m.(MouseRelease)
	isWheel := mouse.Button >= MouseWheelUp && mouse.Button <= MouseWheelRight

	switch {
	case mode == ansi.ModeMouseX10 && (isMotion || isRelease || mouse.Button < MouseLeft || mouse.Button > MouseRight):
		// X10 reports presses of the first three buttons only.
		return ""
	case isRelease && isWheel:
		return ""
	case isMotion && mode != ansi.ModeMouseAnyEvent &&
		(mode != ansi.ModeMouseButtonEvent || mouse.Button == MouseNone):
		return ""
	}

	button := mouse.Button
	if isRelease && enc == nil {
		// The default encoding can't tell which button was released.
		button = MouseNone
	}

	withMods := mode != ansi.ModeMouseX10
	b := ansi.EncodeMouseButton(button, isMotion,
		withMods && mouse.Mod.Contains(ModShift),
		withMods && mouse.Mod.Contains(ModAlt),
		withMods && mouse.Mod.Contains(ModCtrl))
	if b == 0xff { // Invalid button.
		return ""
	}

	switch enc {
	// XXX: Support [ansi.HighlightMouseMode].
	// XXX: Support [ansi.Utf8ExtMouseMode] and [ansi.UrxvtExtMouseMode].
	case nil: // X10 mouse encoding
		// [ansi.MouseX10] converts bytes above 127 to multi-byte runes, so
		// build the sequence here. Coordinates are clamped to the 223 cells
		// a byte can hold after the 32 offset and the 1-based origin.
		x := byte(min(max(mouse.X, 0), 222))
		y := byte(min(max(mouse.Y, 0), 222))
		return "\x1b[M" + string([]byte{b + 32, x + 33, y + 33})
	case ansi.ModeMouseExtSgr: // SGR mouse encoding
		return ansi.MouseSgr(b, mouse.X, mouse.Y, isRelease)
	case ansi.ModeMouseExtSgrPixel: // SGR-Pixel mouse encoding
		return ansi.MouseSgr(b, mouse.X*e.cellWidth, mouse.Y*e.cellHeight, isRelease)
	}
	return ""
}
