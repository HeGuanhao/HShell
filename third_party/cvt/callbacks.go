package cvt

import (
	"image/color"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Callbacks represents a set of callbacks for a terminal.
type Callbacks struct {
	// Bell callback. When set, this function is called when a bell character is
	// received.
	Bell func()

	// Title callback. When set, this function is called when the terminal title
	// changes.
	Title func(string)

	// IconName callback. When set, this function is called when the terminal
	// icon name changes.
	IconName func(string)

	// AltScreen callback. When set, this function is called when the alternate
	// screen is activated or deactivated.
	AltScreen func(bool)

	// CursorPosition callback. When set, this function is called when the cursor
	// position changes.
	CursorPosition func(old, new uv.Position) //nolint:predeclared,revive

	// CursorVisibility callback. When set, this function is called when the
	// cursor visibility changes.
	CursorVisibility func(visible bool)

	// CursorStyle callback. When set, this function is called when the cursor
	// style changes.
	CursorStyle func(style CursorStyle, blink bool)

	// CursorColor callback. When set, this function is called when the cursor
	// color changes. Nil indicates the default terminal color.
	CursorColor func(color color.Color)

	// BackgroundColor callback. When set, this function is called when the
	// background color changes. Nil indicates the default terminal color.
	BackgroundColor func(color color.Color)

	// ForegroundColor callback. When set, this function is called when the
	// foreground color changes. Nil indicates the default terminal color.
	ForegroundColor func(color color.Color)

	// WorkingDirectory callback. When set, this function is called when the
	// current working directory changes.
	WorkingDirectory func(string)

	// WriteClipboard callback. When set, this function is called when the
	// program sets or clears a selection with OSC 52. The selection is the
	// first valid selection character of the OSC 52 target list (c, p, q, s,
	// or 0-7), or 'c' when the list is empty or has none. Empty data clears
	// the selection. Invalid base64 data is ignored. Programs are told the
	// terminal supports OSC 52 only when this is set.
	WriteClipboard func(selection byte, data []byte)

	// ReadClipboard callback. When set, this function is called when the
	// program queries a selection with OSC 52, using the same selection
	// character as WriteClipboard. If it returns true, its data is sent back
	// to the program. Clipboard reads are a security risk, so queries are
	// ignored unless this callback is set.
	ReadClipboard func(selection byte) ([]byte, bool)

	// Notify callback. When set, this function is called when the terminal
	// receives a desktop notification request, either through OSC 9 (empty
	// title) or OSC 777 ; notify. The title and body come unchecked from the
	// program, so a host should sanitize them before showing them.
	Notify func(title, body string)

	// Progress callback. When set, this function is called when the terminal
	// receives a progress report through OSC 9 ; 4 (ConEmu, Windows Terminal).
	// The state is 0 to remove the progress, 1 for normal, 2 for error, 3 for
	// indeterminate, or 4 for warning. The progress is a percentage clamped to
	// 0-100, or -1 when it is left out, which for a warning means keeping the
	// last one.
	Progress func(state, progress int)

	// SemanticPrompt callback. When set, this function is called for each
	// shell integration mark that the shell sends with OSC 133. exitCode is
	// the status the shell sends with [CommandEnd], and -1 when there is none
	// and for the other marks.
	SemanticPrompt func(mark PromptMark, exitCode int)

	// EnableMode callback. When set, this function is called when a mode is
	// enabled.
	EnableMode func(mode ansi.Mode)

	// DisableMode callback. When set, this function is called when a mode is
	// disabled.
	DisableMode func(mode ansi.Mode)
}
