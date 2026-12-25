package cvt

import (
	"regexp"
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// Match is text that [Emulator.Search] found, from Start to End, both cells
// included, so [Emulator.Text] returns it for the same positions, along with
// the rest of a grapheme that it matches only part of.
type Match struct {
	Start, End uv.Position
}

// Search returns the matches of re in the text of the screen and the
// scrollback, oldest first. The rows are those of [Emulator.Text], and on the
// alternate screen only its rows are searched. Empty matches are skipped. It
// returns nil if nothing matches.
//
// It searches one line at a time, a line being the rows that soft wraps join,
// in the same text as [Emulator.Text] returns, without the blank cells at its
// end. A match does not span a hard line break, and ^ and $ match at the start
// and end of a line. Start is the first cell of the first character of a
// match, and End the last cell of its last character, so a wide character is
// covered whole.
func (e *Emulator) Search(re *regexp.Regexp) []Match {
	lo, hi := 0, e.Height()-1
	if !e.IsAltScreen() {
		lo = -e.ScrollbackLen()
	}

	var (
		matches []Match
		b       []byte // The text of the line.
		ends    []int  // The end in b of the text of each cell of the line.
		starts  []int  // The index in ends of the first cell of each row.
		top     int    // The Y of the first row of the line.
	)
	// pos returns the position of the cell at index i in ends. A cell
	// without text, like the placeholder of a wide character, ends where the
	// one before it does, so a byte offset finds the first cell that ends
	// after it.
	pos := func(i int) uv.Position {
		row, _ := slices.BinarySearch(starts, i+1)
		return uv.Pos(i-starts[row-1], top+row-1)
	}
	for y := lo; y <= hi; y++ {
		line, kind := e.row(y)
		if kind == noWrap {
			line = line[:textLen(line, len(line))]
		}
		if len(starts) == 0 {
			top = y
		}
		starts = append(starts, len(ends))
		for i := range line {
			b = appendText(b, line[i:i+1])
			ends = append(ends, len(b))
		}
		if kind != noWrap && y < hi {
			continue
		}
		for _, loc := range re.FindAllIndex(b, -1) {
			if loc[0] == loc[1] {
				continue
			}
			first, _ := slices.BinarySearch(ends, loc[0]+1)
			last, _ := slices.BinarySearch(ends, loc[1])
			for last+1 < len(ends) && ends[last+1] == ends[last] {
				last++
			}
			matches = append(matches, Match{pos(first), pos(last)})
		}
		b, ends, starts = b[:0], ends[:0], starts[:0]
	}
	return matches
}
