package cvt

import (
	"bytes"
	"strconv"
)

// PromptMark is a point in a shell session that the shell marks with OSC 133.
type PromptMark byte

const (
	// PromptStart is where a prompt starts.
	PromptStart PromptMark = 'A'
	// CommandStart is where the prompt ends and the command line starts.
	CommandStart PromptMark = 'B'
	// OutputStart is where the command runs and its output starts.
	OutputStart PromptMark = 'C'
	// CommandEnd is where the command finished.
	CommandEnd PromptMark = 'D'
)

// markBit returns the flag of a mark in a [wrapKind], which is above the bits
// of the wrap kind.
func markBit(mark PromptMark) wrapKind {
	return 1 << (2 + mark - PromptStart)
}

// handleSemanticPrompt handles OSC 133. The marks go on the row of the cursor.
// The other parameters are ignored, and so are the marks that are not known.
// It returns whether the sequence was handled.
func (e *Emulator) handleSemanticPrompt(data []byte) bool {
	parts := bytes.Split(data, []byte{';'})
	if len(parts) < 2 || len(parts[1]) != 1 {
		return false
	}
	mark := PromptMark(parts[1][0])
	if mark < PromptStart || mark > CommandEnd {
		return false
	}

	if y := e.scr.cur.Y; y < len(e.scr.wrapped) {
		e.scr.wrapped[y] |= markBit(mark)
	}
	if e.cb.SemanticPrompt != nil {
		exitCode := -1
		if mark == CommandEnd && len(parts) > 2 {
			if code, err := strconv.Atoi(string(parts[2])); err == nil {
				exitCode = code
			}
		}
		e.cb.SemanticPrompt(mark, exitCode)
	}
	return true
}

// Marks returns the rows where the shell sent the given mark, oldest first.
//
// A row in [0, [Emulator.Height]) is a screen row, as in [Emulator.CellAt]. A
// negative row is a line of the scrollback of the main screen, with -1 the
// newest one. The scrollback is only included while the main screen is
// active, and the alternate screen has marks of its own. When a resize
// rewraps a line, its marks move to its first row.
func (e *Emulator) Marks(mark PromptMark) []int {
	if mark < PromptStart || mark > CommandEnd {
		return nil
	}
	bit := markBit(mark)
	var rows []int
	if !e.IsAltScreen() {
		rows = e.scrs[0].scrollback.marked(rows, bit)
	}
	for y, k := range e.scr.wrapped {
		if k&bit != 0 {
			rows = append(rows, y)
		}
	}
	return rows
}
