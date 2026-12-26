package cvt

import (
	"image/color"
	"io"
	"sync/atomic"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/screen"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// Logger represents a logger interface.
type Logger interface {
	Printf(format string, v ...any)
}

// Emulator represents a virtual terminal emulator.
type Emulator struct {
	handlers

	// The terminal's indexed 256 colors, and the ones programs set with OSC 4,
	// which win until OSC 104 or a reset.
	colors, oscColors [256]color.Color

	// Both main and alt screens and a pointer to the currently active screen.
	scrs [2]Screen
	scr  *Screen

	// While synchronized output is on, the getters read syncScr, a copy of the
	// screen and its images taken when it was set, instead of the live
	// screen. syncStart is when that was, and is zero when it is off.
	syncScr   Screen
	syncStart time.Time

	// Character sets
	charsets [4]CharSet

	// log is the logger to use.
	logger Logger

	// terminal default colors.
	defaultFg, defaultBg, defaultCur color.Color
	fgColor, bgColor, curColor       color.Color
	// lightBg is whether the effective background was light when it was last
	// updated, to tell when it flips for [ansi.ModeLightDark].
	lightBg bool

	// Terminal modes.
	modes ansi.Modes
	// The xterm modifyOtherKeys level, from 0 to 2.
	modifyOtherKeys int
	// Modes checked for every character or line, kept in step with modes by
	// setMode so that checking them doesn't cost a map lookup.
	autoWrap, lineFeedNewLine, originMode, insertMode bool

	// rectExtent is the DECSACE setting: DECCARA and DECRARA change a
	// rectangle of cells, rather than a stream of them.
	rectExtent bool

	// The last written character.
	lastChar rune // either ansi.Rune or ansi.Grapheme
	// The bytes of a grapheme cluster still being composed. Bytes rather than
	// runes, so the segmenter can read the buffer without a conversion on
	// every character.
	grapheme []byte
	// clusters interns the non-ASCII grapheme clusters printed.
	clusters map[string]clusterInfo

	// The ANSI parser to use.
	parser                  *ansi.Parser
	largeSequence, textOnly bool
	cb                      Callbacks

	// The terminal's icon name and title.
	iconName, title string
	// titleStack holds the icon names and titles pushed by XTWINOPS.
	titleStack []titleEntry
	// The current reported working directory. This is not validated.
	cwd string

	// tabstop is the list of tab stops.
	tabstops *uv.TabStops

	// The size in pixels of a cell, as reported to the program.
	cellWidth, cellHeight int

	// upload is the chunked transfer of an image in progress.
	upload *upload

	// sixelRegisters is the number of color registers of a sixel image, or
	// zero for the default.
	sixelRegisters int
	// sixelData is the data of the sixel image being received, which is
	// collected apart from the parser, or nil outside of sixel images.
	sixelData []byte

	// I/O pipes.
	pr *io.PipeReader
	pw *io.PipeWriter

	// The GL and GR character set identifiers.
	gl, gr  int
	gsingle int // temporarily select GL or GR

	// Indicates if the terminal is closed. Atomic, since Read is not
	// serialized with Close by [SafeEmulator].
	closed atomic.Bool

	// atPhantom indicates if the cursor is out of bounds.
	// When true, and a character is written, the cursor is moved to the next line.
	atPhantom bool
	// mainPhantom is atPhantom of the main screen while the alternate one is
	// shown.
	mainPhantom bool

	// reference makes the emulator take no fast paths, for tests to compare
	// them with the plain implementations.
	reference bool
}

var _ Terminal = (*Emulator)(nil)

// NewEmulator creates a new virtual terminal emulator.
func NewEmulator(w, h int) *Emulator {
	t := new(Emulator)
	t.scrs[0] = *NewScreen(w, h)
	t.scrs[1] = *NewScreen(0, 0) // sized when first used: most programs never switch to it
	t.scrs[1].SetScrollback(nil)
	t.scr = &t.scrs[0]
	t.scrs[0].cb = &t.cb
	t.scrs[1].cb = &t.cb
	t.initParser()
	t.pr, t.pw = io.Pipe()
	t.resetModes()
	t.resetTabStops()
	t.cellWidth, t.cellHeight = 10, 20
	t.registerDefaultHandlers()

	// Default colors
	t.defaultFg = color.White
	t.defaultBg = color.Black
	t.defaultCur = color.White

	return t
}

func (t *Emulator) initParser() {
	t.largeSequence = false
	t.parser = ansi.NewParser()
	t.parser.SetParamsSize(parser.MaxParamsSize)
	// HShell: use NewParser's 64 KiB buffer until a string actually needs more.
	t.parser.SetHandler(ansi.Handler{
		Print:     t.handlePrint,
		Execute:   t.handleControl,
		HandleCsi: t.handleCsi,
		HandleEsc: t.handleEsc,
		HandleDcs: t.handleDcs,
		HandleOsc: t.handleOsc,
		HandleApc: t.handleApc,
		HandlePm:  t.handlePm,
		HandleSos: t.handleSos,
	})
}

// TextOnly disables the additional 64 MiB Sixel collector in clients that
// register their own handlers to ignore inline image data.
func (e *Emulator) TextOnly() { e.textOnly = true; e.sixelData = nil }

// Freeze drops input-only state after the owner closes the emulator. The
// main screen, foreground alternate screen and scrollback stay readable.
func (e *Emulator) Freeze() {
	if !e.closed.Load() {
		return
	}
	e.endSync()
	e.syncScr = Screen{}
	e.parser = nil
	e.clusters = nil
	e.grapheme = nil
	e.sixelData = nil
	e.titleStack = nil
	e.handlers = handlers{}
	e.cb = Callbacks{}
	if !e.IsAltScreen() {
		e.scrs[1] = Screen{}
	}
}

// SetLogger sets the terminal's logger.
func (e *Emulator) SetLogger(l Logger) {
	e.logger = l
}

// SetCellSize sets the size of a cell in pixels, which the emulator reports to
// the program. It defaults to 10x20. A change is reported like a resize when
// the program has turned on in-band resize reports.
func (e *Emulator) SetCellSize(width, height int) {
	if width == e.cellWidth && height == e.cellHeight {
		return
	}
	e.cellWidth, e.cellHeight = width, height
	if e.isModeSet(ansi.ModeInBandResize) {
		_, _ = io.WriteString(e.pw, e.inBandResize())
	}
}

// inBandResize returns the in-band resize report for the current size.
func (e *Emulator) inBandResize() string {
	w, h := e.Width(), e.Height()
	return ansi.InBandResize(h, w, h*e.cellHeight, w*e.cellWidth)
}

// SetCallbacks sets the terminal's callbacks.
func (e *Emulator) SetCallbacks(cb Callbacks) {
	e.cb = cb
	e.scrs[0].cb = &e.cb
	e.scrs[1].cb = &e.cb
}

// SyncTimeout is how long synchronized output holds back the live screen. A
// host that draws only after output should also draw SyncTimeout after the
// last output, since a program can leave the mode set.
const SyncTimeout = time.Second

// syncing reports whether synchronized output holds back the screen.
func (e *Emulator) syncing() bool {
	return !e.syncStart.IsZero() && time.Since(e.syncStart) < SyncTimeout
}

// view returns the screen the getters read: the copy taken when synchronized
// output was set, for up to [SyncTimeout], and the live screen otherwise. A
// view scrolled back shows the live screen below the scrollback, which is
// always live.
//
// It must not change the emulator, since [SafeEmulator] calls it with only a
// read lock held.
func (e *Emulator) view() *Screen {
	if e.syncing() && e.ScrollOffset() == 0 {
		return &e.syncScr
	}
	return e.scr
}

// beginSync starts synchronized output by copying the visible screen and
// cursor, reusing the copy's storage when the size is unchanged.
func (e *Emulator) beginSync() {
	s, snap := e.scr, &e.syncScr
	if snap.buf == nil || snap.Bounds() != s.Bounds() {
		snap.buf = uv.NewRenderBuffer(s.Width(), s.Height())
	}
	for y, line := range s.buf.Lines {
		copy(snap.buf.Lines[y], line)
	}
	// Keep display-only search and color spans on the same soft-wrapped
	// lines while applications update the live buffer.
	snap.wrapped = append(snap.wrapped[:0], s.wrapped...)
	snap.cur = s.cur
	// Scrolling moves the images, so they are copied too.
	snap.gfx.placements = make([]*placement, len(s.gfx.placements))
	for i, p := range s.gfx.placements {
		c := *p
		snap.gfx.placements[i] = &c
	}
	e.syncStart = time.Now()
}

// endSync ends synchronized output, letting go of the images it held.
func (e *Emulator) endSync() {
	e.syncStart = time.Time{}
	e.syncScr.gfx.placements = nil
}

// Touched returns the touched lines in the current screen buffer.
//
// It always reads the live screen, also during synchronized output.
func (e *Emulator) Touched() []*uv.LineData {
	return e.scr.Touched()
}

// String returns a string representation of the underlying screen buffer.
func (e *Emulator) String() string {
	s := e.view().buf.String()
	return uv.TrimSpace(s)
}

// Render renders a snapshot of the terminal screen as a string with styles and
// links encoded as ANSI escape codes.
//
// While synchronized output (DEC private mode 2026) is set, Render,
// [Emulator.String], [Emulator.CellAt], [Emulator.Draw], [Emulator.Images],
// [Emulator.CursorPosition], [Emulator.CursorHidden] and
// [Emulator.CursorStyle] show the screen as it was when the mode was set,
// while writes keep updating the live screen. The live screen shows again once
// the mode is reset, the emulator is resized or reset, or [SyncTimeout] has
// passed since the mode was set, and while the view is scrolled back, see
// [Emulator.ScrollOffset]. Switching to or from the alternate screen
// does not end it: the screen shown stays the one that was visible when the
// mode was set, so a frame that switches screens still appears all at once.
// The size, [Emulator.IsAltScreen], the scrollback and the default colors are
// always live.
func (e *Emulator) Render() string {
	return e.view().buf.Render()
}

var _ uv.Screen = (*Emulator)(nil)

// Bounds returns the bounds of the terminal.
func (e *Emulator) Bounds() uv.Rectangle {
	return e.scr.Bounds()
}

// CellAt returns the current focused screen cell at the given x, y position.
// It returns nil if the cell is out of bounds.
func (e *Emulator) CellAt(x, y int) *uv.Cell {
	return e.view().CellAt(x, y)
}

// SetCell sets the current focused screen cell at the given x, y position.
func (e *Emulator) SetCell(x, y int, c *uv.Cell) {
	e.scr.SetCell(x, y, c)
}

// WidthMethod returns the width method used by the terminal.
func (e *Emulator) WidthMethod() uv.WidthMethod {
	return ansi.GraphemeWidth
}

// Draw implements the [uv.Drawable] interface.
//
// It paints the entire visible screen, not just the lines that changed
// since the last write: most hosts (including Bubble Tea) rebuild the frame
// every render pass and diff it themselves, so an incremental paint here
// would make content vanish between writes.
//
// While the view is scrolled back, see [Emulator.ScrollOffset], it paints the
// view: lines of the scrollback on top, and rows of the screen below.
func (e *Emulator) Draw(scr uv.Screen, area uv.Rectangle) {
	v := e.view()
	bg := uv.EmptyCell
	bg.Style.Bg = e.BackgroundColor()
	screen.FillArea(scr, &bg, area)
	offset := e.ScrollOffset()
	// One cell is reused for every cell drawn, rather than allocating a copy
	// of each: screens copy the cells they are given.
	var c uv.Cell
	for y := 0; y < e.Height(); y++ {
		var line uv.Line
		if row := y - offset; row < 0 {
			line = e.Scrollback().Line(e.ScrollbackLen() + row)
		} else {
			line = v.buf.Lines[row]
		}
		for x := 0; x < e.Width(); {
			w := 1
			// A line of the scrollback can be shorter than the screen.
			c = uv.EmptyCell
			if x < len(line) {
				c = line[x]
			}
			if c.Width > 1 {
				w = c.Width
			}
			if c.Style.Bg == nil && e.bgColor != nil {
				c.Style.Bg = e.bgColor
			}
			if c.Style.Fg == nil && e.fgColor != nil {
				c.Style.Fg = e.fgColor
			}
			scr.SetCell(x+area.Min.X, y+area.Min.Y, &c)
			x += w
		}
	}
}

// Height returns the height of the terminal.
func (e *Emulator) Height() int {
	return e.scr.Height()
}

// Width returns the width of the terminal.
func (e *Emulator) Width() int {
	return e.scr.Width()
}

// CursorPosition returns the terminal's cursor position.
func (e *Emulator) CursorPosition() uv.Position {
	x, y := e.view().CursorPosition()
	return uv.Pos(x, y)
}

// CursorHidden reports whether the cursor is currently hidden. Full-screen
// TUIs hide the cursor constantly, and a host that renders the cursor on
// top of this emulator must respect that or it will show a phantom cursor.
func (e *Emulator) CursorHidden() bool {
	return e.view().cur.Hidden
}

// CursorStyle returns the current cursor style and whether it is blinking.
func (e *Emulator) CursorStyle() (style CursorStyle, blink bool) {
	cur := &e.view().cur
	return cur.Style, !cur.Steady
}

// Resize resizes the terminal. It ends synchronized output.
//
// The main screen rewraps its text to the new width, together with the
// scrollback: lines that wrapped at the right edge are joined and split again,
// like the other terminals do. The alternate screen does not, since programs
// that use it draw it again once they hear about the new size.
func (e *Emulator) Resize(width int, height int) {
	e.endSync()
	e.Scrollback().setOffset(0)
	old := e.scr.cur.Position
	if e.IsAltScreen() { // otherwise sized as it is switched to
		e.mainPhantom = e.scrs[0].reflow(width, height, e.mainPhantom)

		// Follow the cursor to after the character it is on, and back to it
		// if that is past the last column.
		if c := e.scr.CellAt(old.X, old.Y); e.atPhantom && c != nil {
			e.scr.cur.X += max(c.Width, 1)
		}
		e.atPhantom = e.atPhantom && e.scr.cur.X >= width
		e.scrs[1].Resize(width, height)
		for e.atPhantom && e.scr.cur.X > 0 && e.scr.CellAt(e.scr.cur.X, e.scr.cur.Y).Width == 0 {
			e.scr.cur.X--
		}
	} else {
		e.atPhantom = e.scrs[0].reflow(width, height, e.atPhantom)
	}
	e.resetTabStops()

	if pos := e.scr.cur.Position; pos != old && e.cb.CursorPosition != nil {
		e.cb.CursorPosition(old, pos)
	}

	if e.isModeSet(ansi.ModeInBandResize) {
		_, _ = io.WriteString(e.pw, e.inBandResize())
	}
}

// Read reads data from the terminal input buffer.
func (e *Emulator) Read(p []byte) (n int, err error) {
	if e.closed.Load() {
		return 0, io.EOF
	}

	return e.pr.Read(p) //nolint:wrapcheck
}

// Close closes the terminal.
func (e *Emulator) Close() error {
	if !e.closed.CompareAndSwap(false, true) {
		return nil
	}

	return e.pw.CloseWithError(io.EOF) //nolint:wrapcheck
}

// Write writes data to the terminal output buffer.
func (e *Emulator) Write(p []byte) (n int, err error) {
	if e.closed.Load() {
		return 0, io.ErrClosedPipe
	}

	for i := 0; i < len(p); {
		// Runs of printable ASCII outside of any sequence are by far the most
		// common input, and are printed without going through the parser one
		// byte at a time.
		if !e.reference && e.parser.State() == parser.GroundState {
			if b := p[i]; printableASCII(rune(b)) {
				j := i + 1
				for j < len(p) && printableASCII(rune(p[j])) {
					j++
				}
				e.printASCII(p[i:j])
				i = j
				continue
			} else if b >= 0xC2 && b <= 0xF4 {
				// So is a complete, valid UTF-8 character, which the parser
				// would collect a byte at a time and print the same way.
				// Partial and invalid ones are left to the parser.
				if r, n := utf8.DecodeRune(p[i:]); n > 1 {
					e.handlePrint(r)
					i += n
					continue
				}
			}
		}
		if !e.reference && e.sixelData != nil && e.parser.State() == parser.DcsStringState {
			// Sixel data is taken in runs of bytes that the parser would
			// only collect, but for the last one, which the parser gets so
			// that it knows what precedes the next byte.
			j := i
			for j < len(p) && p[j] < 0x80 && p[j] != ansi.CAN && p[j] != ansi.SUB && p[j] != ansi.ESC {
				j++
			}
			if j-i > 1 {
				e.sixelData = append(e.sixelData, p[i:min(j-1, i+sixelMaxData-len(e.sixelData))]...)
				i = j - 1
			}
		}
		action := e.parser.Advance(p[i])
		// HShell: the pinned parser preserves dataLen on SetDataSize. Grow
		// before the next Put, with the original 4 MiB limit. Release
		// unusually large buffers once a complete sequence has ended.
		switch action {
		case parser.PutAction:
			if data := e.parser.Data(); len(data) == cap(data) && cap(data) < 4<<20 {
				e.largeSequence = true
				e.parser.SetDataSize(2 * len(data))
				copy(e.parser.Data(), data)
			}
		case parser.StartAction:
			if cap(e.parser.Data()) > 64<<10 {
				e.parser.SetDataSize(64 << 10)
			}
		}
		if !e.textOnly && (action == parser.StartAction || e.sixelData != nil) {
			e.collectSixelData(action, p[i])
		}
		if e.largeSequence && e.parser.State() == parser.GroundState {
			e.initParser()
		}
		i++
	}
	// Flush the last cluster once the whole slice is written. Every sequence
	// handler flushes on its own way in, so a cluster only has to survive
	// until either the next printable character extends it or the write ends.
	if len(e.grapheme) > 0 {
		e.flushGrapheme()
	}
	return len(p), nil
}

// WriteString writes a string to the terminal output buffer.
func (e *Emulator) WriteString(s string) (n int, err error) {
	return e.Write([]byte(s))
}

// InputPipe returns the terminal's input pipe.
// This can be used to send input to the terminal.
func (e *Emulator) InputPipe() io.Writer {
	return e.pw
}

// Paste pastes text into the terminal.
// If bracketed paste mode is enabled, the text is bracketed with the
// appropriate escape sequences.
func (e *Emulator) Paste(text string) {
	e.sendInput(pasteSequence(text, e.isModeSet(ansi.ModeBracketedPaste)))
}

// pasteSequence returns the bytes pasting text sends to the program.
func pasteSequence(text string, bracketed bool) string {
	if bracketed {
		return ansi.BracketedPasteStart + text + ansi.BracketedPasteEnd
	}
	return text
}

// SendText sends arbitrary text to the terminal.
func (e *Emulator) SendText(text string) {
	e.sendInput(text)
}

// sendInput writes s to the input pipe. Empty writes are skipped, as they
// would block until the next read.
func (e *Emulator) sendInput(s string) {
	if s != "" {
		_, _ = io.WriteString(e.pw, s)
	}
}

// SendKeys sends multiple keys to the terminal.
func (e *Emulator) SendKeys(keys ...uv.KeyEvent) {
	for _, k := range keys {
		e.SendKey(k)
	}
}

// ForegroundColor returns the terminal's foreground color. This returns nil if
// the foreground color is not set which means the outer terminal color is
// used.
func (e *Emulator) ForegroundColor() color.Color {
	if e.fgColor == nil {
		return e.defaultFg
	}
	return e.fgColor
}

// SetForegroundColor sets the terminal's foreground color.
func (e *Emulator) SetForegroundColor(c color.Color) {
	if c == nil {
		c = e.defaultFg
	}
	e.fgColor = c
	if e.cb.ForegroundColor != nil {
		e.cb.ForegroundColor(c)
	}
}

// SetDefaultForegroundColor sets the terminal's default foreground color.
func (e *Emulator) SetDefaultForegroundColor(c color.Color) {
	if c == nil {
		c = color.White
	}
	e.defaultFg = c
}

// BackgroundColor returns the terminal's background color. This returns nil if
// the background color is not set which means the outer terminal color is
// used.
func (e *Emulator) BackgroundColor() color.Color {
	if e.bgColor == nil {
		return e.defaultBg
	}
	return e.bgColor
}

// SetBackgroundColor sets the terminal's background color.
func (e *Emulator) SetBackgroundColor(c color.Color) {
	if c == nil {
		c = e.defaultBg
	}
	e.bgColor = c
	if e.cb.BackgroundColor != nil {
		e.cb.BackgroundColor(c)
	}
	e.updateColorScheme()
}

// SetDefaultBackgroundColor sets the terminal's default background color.
func (e *Emulator) SetDefaultBackgroundColor(c color.Color) {
	if c == nil {
		c = color.Black
	}
	e.defaultBg = c
	e.updateColorScheme()
}

// isBackgroundDark returns whether the effective background color is dark.
func (e *Emulator) isBackgroundDark() bool {
	return color.GrayModel.Convert(e.BackgroundColor()).(color.Gray).Y < 128
}

// updateColorScheme sends a color scheme report if [ansi.ModeLightDark] is set
// and the effective background flipped between dark and light.
func (e *Emulator) updateColorScheme() {
	light := !e.isBackgroundDark()
	if light != e.lightBg && e.isModeSet(ansi.ModeLightDark) {
		_, _ = io.WriteString(e.pw, ansi.LightDarkReport(!light))
	}
	e.lightBg = light
}

// CursorColor returns the terminal's cursor color. This returns nil if the
// cursor color is not set which means the outer terminal color is used.
func (e *Emulator) CursorColor() color.Color {
	if e.curColor == nil {
		return e.defaultCur
	}
	return e.curColor
}

// SetCursorColor sets the terminal's cursor color.
func (e *Emulator) SetCursorColor(c color.Color) {
	if c == nil {
		c = e.defaultCur
	}
	e.curColor = c
	if e.cb.CursorColor != nil {
		e.cb.CursorColor(c)
	}
}

// SetDefaultCursorColor sets the terminal's default cursor color.
func (e *Emulator) SetDefaultCursorColor(c color.Color) {
	if c == nil {
		c = color.White
	}
	e.defaultCur = c
}

// IndexedColor returns a terminal's indexed color. An indexed color is a color
// between 0 and 255. A color the program set with OSC 4 wins over the one set
// with [Emulator.SetIndexedColor].
func (e *Emulator) IndexedColor(i int) color.Color {
	if i < 0 || i > 255 {
		return nil
	}

	if c := e.oscColors[i]; c != nil {
		return c
	}
	c := e.colors[i]
	if c == nil {
		// Return the default color.
		return ansi.IndexedColor(i)
	}

	return c
}

// SetIndexedColor sets a terminal's indexed color.
// The index must be between 0 and 255. Programs can override it with OSC 4
// until they reset it with OSC 104 or reset the terminal.
func (e *Emulator) SetIndexedColor(i int, c color.Color) {
	if i < 0 || i > 255 {
		return
	}

	e.colors[i] = c
}

// resetTabStops resets the terminal tab stops to the default set.
func (e *Emulator) resetTabStops() {
	// A tab stop can be set at the cursor of a screen without columns.
	e.tabstops = uv.DefaultTabStops(max(e.Width(), 1))
}

func (e *Emulator) logf(format string, v ...any) {
	if e.logger != nil {
		e.logger.Printf(format, v...)
	}
}

// Scrollback returns the scrollback buffer of the main screen, also while the
// alternate screen is active, since the alternate screen has none.
func (e *Emulator) Scrollback() *Scrollback {
	// Return main screen's scrollback only
	return e.scrs[0].Scrollback()
}

// ScrollbackLen returns the number of lines in the scrollback buffer.
func (e *Emulator) ScrollbackLen() int {
	sb := e.Scrollback()
	if sb == nil {
		return 0
	}
	return sb.Len()
}

// ScrollOffset returns how many lines the view is scrolled back into the
// scrollback: 0 shows the live screen, which it is always on the alternate
// screen.
//
// Rows are numbered the same way in every API that takes one: a Y in
// [0, [Emulator.Height]) is a screen row, as in [Emulator.CellAt], and a
// negative Y is a line of the main screen's scrollback, -1 being the newest.
// With an offset of n, the view shows the rows from -n to Height()-1-n.
//
// [Emulator.Draw] paints the view. [Emulator.CellAt], [Emulator.String],
// [Emulator.Render], [Emulator.Touched] and [Emulator.CursorPosition] stay on
// the live screen, and a host that draws the cursor on the view offsets it, or
// hides it, itself.
//
// The view stays on the same text as lines scroll into the scrollback, so the
// offset grows with them, up to [Emulator.ScrollbackLen]. It goes back to 0
// when the active screen changes, and on [Emulator.Resize] and a full reset.
func (e *Emulator) ScrollOffset() int {
	if sb := e.Scrollback(); sb != nil {
		return sb.offset
	}
	return 0
}

// SetScrollOffset scrolls the view n lines back into the scrollback, limited
// to [0, [Emulator.ScrollbackLen]]. It has no effect on the alternate screen.
// See [Emulator.ScrollOffset].
func (e *Emulator) SetScrollOffset(n int) {
	if !e.IsAltScreen() {
		e.Scrollback().setOffset(n)
	}
}

// ScrollbackCellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest line in scrollback).
// Returns nil if position is out of bounds.
func (e *Emulator) ScrollbackCellAt(x, y int) *uv.Cell {
	sb := e.Scrollback()
	if sb == nil {
		return nil
	}
	return sb.CellAt(x, y)
}

// SetScrollbackSize sets the maximum number of lines in the scrollback buffer.
func (e *Emulator) SetScrollbackSize(maxLines int) {
	e.scrs[0].SetScrollbackSize(maxLines)
}

// ClearScrollback clears the scrollback buffer.
func (e *Emulator) ClearScrollback() {
	sb := e.Scrollback()
	if sb != nil {
		sb.Clear()
	}
}

// IsAltScreen returns whether the terminal is in alternate screen mode.
func (e *Emulator) IsAltScreen() bool {
	return e.scr == &e.scrs[1]
}
