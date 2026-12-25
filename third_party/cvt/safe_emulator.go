package cvt

import (
	"image/color"
	"regexp"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// SafeEmulator is a wrapper around an Emulator that adds concurrency safety.
type SafeEmulator struct {
	*Emulator
	mu sync.RWMutex
}

var _ Terminal = (*SafeEmulator)(nil)

// NewSafeEmulator creates a new SafeEmulator instance.
func NewSafeEmulator(w, h int) *SafeEmulator {
	return &SafeEmulator{
		Emulator: NewEmulator(w, h),
	}
}

// Write writes data to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Write(data []byte) (int, error) {
	se.mu.Lock()
	defer se.mu.Unlock()
	return se.Emulator.Write(data)
}

// Read reads data from the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Read(p []byte) (int, error) {
	return se.Emulator.Read(p)
}

// Resize resizes the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Resize(w, h int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.Resize(w, h)
}

// Render renders the emulator's current state in a concurrency-safe manner.
func (se *SafeEmulator) Render() string {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Render()
}

// SetCell sets a cell in the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SetCell(x, y int, cell *uv.Cell) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetCell(x, y, cell)
}

// CellAt returns a copy of the cell at the given position, or nil if it is
// out of bounds. It is a copy since the emulator keeps changing the cell
// once the lock is released.
func (se *SafeEmulator) CellAt(x, y int) *uv.Cell {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return cloneCell(se.Emulator.CellAt(x, y))
}

// Text returns the text between two positions in a concurrency-safe manner.
// See [Emulator.Text].
func (se *SafeEmulator) Text(start, end uv.Position) string {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Text(start, end)
}

// Search returns the matches of re in a concurrency-safe manner.
// See [Emulator.Search].
func (se *SafeEmulator) Search(re *regexp.Regexp) []Match {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Search(re)
}

// cloneCell copies c, which may be nil.
func cloneCell(c *uv.Cell) *uv.Cell {
	if c == nil {
		return nil
	}
	return c.Clone()
}

// SendKey sends a key event to the emulator in a concurrency-safe manner.
//
// The lock is only held to encode the key: writing to the input pipe blocks
// until the program side reads it, and holding the lock meanwhile would stop
// the program's output from being processed.
func (se *SafeEmulator) SendKey(key uv.KeyEvent) {
	se.mu.RLock()
	seq := se.keySequence(key)
	se.mu.RUnlock()
	se.sendInput(seq)
}

// SendMouse sends a mouse event to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SendMouse(mouse uv.MouseEvent) {
	se.mu.RLock()
	seq := se.mouseSequence(mouse)
	se.mu.RUnlock()
	se.sendInput(seq)
}

// SendText sends text input to the emulator in a concurrency-safe manner.
func (se *SafeEmulator) SendText(text string) {
	se.Emulator.SendText(text)
}

// Paste pastes text into the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Paste(text string) {
	se.mu.RLock()
	bracketed := se.isModeSet(ansi.ModeBracketedPaste)
	se.mu.RUnlock()
	se.sendInput(pasteSequence(text, bracketed))
}

// SetForegroundColor sets the foreground color in a concurrency-safe manner.
func (se *SafeEmulator) SetForegroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetForegroundColor(color)
}

// SetBackgroundColor sets the background color in a concurrency-safe manner.
func (se *SafeEmulator) SetBackgroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetBackgroundColor(color)
}

// SetCursorColor sets the cursor color in a concurrency-safe manner.
func (se *SafeEmulator) SetCursorColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetCursorColor(color)
}

// SetDefaultForegroundColor sets the default foreground color in a
// concurrency-safe manner.
func (se *SafeEmulator) SetDefaultForegroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetDefaultForegroundColor(color)
}

// SetDefaultBackgroundColor sets the default background color in a
// concurrency-safe manner.
func (se *SafeEmulator) SetDefaultBackgroundColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetDefaultBackgroundColor(color)
}

// SetDefaultCursorColor sets the default cursor color in a concurrency-safe
// manner.
func (se *SafeEmulator) SetDefaultCursorColor(color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetDefaultCursorColor(color)
}

// SetIndexedColor sets an indexed color in a concurrency-safe manner.
func (se *SafeEmulator) SetIndexedColor(index int, color color.Color) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetIndexedColor(index, color)
}

// IndexedColor retrieves an indexed color in a concurrency-safe manner.
func (se *SafeEmulator) IndexedColor(index int) color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.IndexedColor(index)
}

// Touched returns the touched lines in a concurrency-safe manner.
func (se *SafeEmulator) Touched() []*uv.LineData {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Touched()
}

// Height returns the height of the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Height() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Height()
}

// Width returns the width of the emulator in a concurrency-safe manner.
func (se *SafeEmulator) Width() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Width()
}

// ForegroundColor returns the foreground color in a concurrency-safe manner.
func (se *SafeEmulator) ForegroundColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ForegroundColor()
}

// BackgroundColor returns the background color in a concurrency-safe manner.
func (se *SafeEmulator) BackgroundColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.BackgroundColor()
}

// CursorColor returns the cursor color in a concurrency-safe manner.
func (se *SafeEmulator) CursorColor() color.Color {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorColor()
}

// CursorPosition returns the cursor position in a concurrency-safe manner.
func (se *SafeEmulator) CursorPosition() uv.Position {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorPosition()
}

// CursorHidden returns whether the cursor is hidden in a concurrency-safe
// manner.
func (se *SafeEmulator) CursorHidden() bool {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorHidden()
}

// CursorStyle returns the cursor style and blink state in a concurrency-safe
// manner.
func (se *SafeEmulator) CursorStyle() (style CursorStyle, blink bool) {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.CursorStyle()
}

// Draw draws the emulator's content onto a given surface in a concurrency-safe manner.
func (se *SafeEmulator) Draw(s uv.Screen, a uv.Rectangle) {
	se.mu.RLock()
	defer se.mu.RUnlock()
	se.Emulator.Draw(s, a)
}

// Scrollback returns the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) Scrollback() *Scrollback {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Scrollback()
}

// ScrollbackLen returns the number of lines in the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) ScrollbackLen() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ScrollbackLen()
}

// ScrollbackCellAt returns a copy of a cell from the scrollback buffer in a
// concurrency-safe manner.
func (se *SafeEmulator) ScrollbackCellAt(x, y int) *uv.Cell {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return cloneCell(se.Emulator.ScrollbackCellAt(x, y))
}

// SetCellSize sets the cell size in pixels in a concurrency-safe manner.
func (se *SafeEmulator) SetCellSize(width, height int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetCellSize(width, height)
}

// Images returns the images on the active screen in a concurrency-safe manner.
func (se *SafeEmulator) Images() []ImagePlacement {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Images()
}

// ScrollOffset returns how many lines the view is scrolled back in a
// concurrency-safe manner. See [Emulator.ScrollOffset].
func (se *SafeEmulator) ScrollOffset() int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.ScrollOffset()
}

// SetScrollOffset scrolls the view back into the scrollback in a
// concurrency-safe manner. See [Emulator.SetScrollOffset].
func (se *SafeEmulator) SetScrollOffset(n int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetScrollOffset(n)
}

// SetScrollbackSize sets the scrollback buffer size in a concurrency-safe manner.
func (se *SafeEmulator) SetScrollbackSize(maxLines int) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.SetScrollbackSize(maxLines)
}

// SetScrollbackSink sets the scrollback sink in a concurrency-safe manner. See
// [Scrollback.SetSink]. fn runs while the emulator is locked, so it must not
// call back into the emulator.
func (se *SafeEmulator) SetScrollbackSink(fn func(uv.Line)) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.Scrollback().SetSink(fn)
}

// Marks returns the rows of the given mark in a concurrency-safe manner. See
// [Emulator.Marks].
func (se *SafeEmulator) Marks(mark PromptMark) []int {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.Marks(mark)
}

// ClearScrollback clears the scrollback buffer in a concurrency-safe manner.
func (se *SafeEmulator) ClearScrollback() {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.Emulator.ClearScrollback()
}

// IsAltScreen returns whether in alternate screen mode in a concurrency-safe manner.
func (se *SafeEmulator) IsAltScreen() bool {
	se.mu.RLock()
	defer se.mu.RUnlock()
	return se.Emulator.IsAltScreen()
}
