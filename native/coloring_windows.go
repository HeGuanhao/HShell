package main

import (
	"bytes"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

// Only paint roles are cached. Text, escape sequences and the characters sent
// to the remote shell never pass through a rewriting/formatting layer.
type paintRole byte

const (
	plainText paintRole = iota
	executable
	option
	literal
	variable
	operator
	good
	warning
	failure
	information
	comment
	roleCount
)

// The first slot denotes unstyled text. The remaining values follow paintRole.
var (
	oceanRoles    = [roleCount]ink{0, 0x80d5ff, 0xffcf80, 0x9fe3a6, 0xd8afff, 0xfaabc5, 0x6fe3b2, 0xffcc70, 0xff9096, 0x93bfff, 0xa5b9c9}
	graphiteRoles = [roleCount]ink{0, 0x89bfff, 0xf4c887, 0xb7dea7, 0xd2b9ff, 0xf6a8c9, 0x8fe1c6, 0xf7cc7c, 0xff9599, 0x91cbff, 0xa2b5c9}
	dayRoles      = [roleCount]ink{0, 0x095ab4, 0x954600, 0x236729, 0x793aac, 0x9b2756, 0x006443, 0x8b4f00, 0xb22135, 0x135aa0, 0x516579}
	pineRoles     = [roleCount]ink{0, 0x7edfe7, 0xf8cb87, 0xc6e798, 0xc4bcff, 0xffa8aa, 0x8fe3b3, 0xffcc83, 0xff9985, 0x91ceff, 0xa0bbaf}
	twilightRoles = [roleCount]ink{0, 0xb3b4ff, 0xffd49c, 0x98e3c4, 0xeeafff, 0xffadc4, 0x83dfc2, 0xffcc83, 0xff949f, 0x98d8ff, 0xbfb1df}
	blackRoles    = [roleCount]ink{0, 0x71e2ff, 0xffd87a, 0xaff492, 0xe2bcff, 0xffaedf, 0x73f4ac, 0xffdf74, 0xff8185, 0xa2bfff, 0xb4c2d6}
	paperRoles    = [roleCount]ink{0, 0x005995, 0x8f4600, 0x3c651d, 0x7d3880, 0xa42946, 0x186439, 0x8a4b00, 0xb22028, 0x315d8d, 0x6d6152}
	mintRoles     = [roleCount]ink{0, 0x005677, 0x864311, 0x285f31, 0x653596, 0x97304c, 0x006141, 0x884a00, 0xa62d38, 0x2e568f, 0x4b665e}
	riceRoles     = [roleCount]ink{0, 0x154e80, 0x803903, 0x365a16, 0x68346d, 0x8f2440, 0x125737, 0x81430b, 0x9a1e23, 0x2a4e74, 0x61563f}
)

type colorGrid struct {
	marks                         []paintRole
	w, h, off                     int
	commands, status, held, valid bool
}

func (t *sessionTab) invalidateColors() {
	if t.keywords != nil {
		t.keywords.valid = false
	}
	t.colors.valid = false
}

// Bounded by the grid (600 x 250). No work on inactive tabs or full-screen
// programs. Cache coordinates, not output, so a palette change is cheap.
func (t *sessionTab) colorMarks(style appearance, view cvt.PaintView, scratch uv.Line) []paintRole {
	e, k := t.term, &t.colors
	if (!style.CommandColors && !style.StatusColors) || e == nil || e.IsAltScreen() {
		return nil
	}
	w, h, off := e.Width(), e.Height(), e.ScrollOffset()
	if w > 600 || h > 250 {
		return nil
	}
	if k.valid && k.held == view.Held() && k.w == w && k.h == h && k.off == off && k.commands == style.CommandColors && k.status == style.StatusColors {
		return k.marks
	}
	if cap(k.marks) < w*h {
		k.marks = make([]paintRole, w*h)
	} else {
		k.marks = k.marks[:w*h]
		clear(k.marks)
	}
	k.w, k.h, k.off = w, h, off
	k.commands, k.status, k.held = style.CommandColors, style.StatusColors, view.Held()
	// Map a byte to a terminal column, including wide glyph continuations.
	// Don't retain a second copy of history. Bound very long wrapped lines.
	var line [8192]byte
	start, n := 0, 0
	for row := 0; row < h; row++ {
		y := row - off
		cells, wrap := view.Row(y, scratch)
		for col := 0; col < w; col++ {
			ch := byte(' ')
			if col < len(cells) {
				cell := &cells[col]
				if cell.Style.Attrs&uv.AttrConceal != 0 {
					ch = ' '
				} else if cell.Width == 0 || len(cell.Content) > 1 {
					ch = 0x80
				} else if len(cell.Content) == 1 {
					ch = cell.Content[0]
				}
			}
			line[n] = ch
			n++
		}
		if wrap && row+1 < h && n+w <= len(line) {
			continue
		}
		text := bytes.TrimRight(line[:n], " ")
		paintWords(text, k.marks[start:start+len(text)], style.CommandColors, style.StatusColors)
		start += n
		n = 0
	}
	k.valid = true
	return k.marks
}

// Recognise conventional prompts only. This deliberately isn't a shell
// parser: it cannot validate a command or tell if a file exists remotely.
func commandStart(s []byte) int {
	start := 0
	for start < len(s) && s[start] == ' ' {
		start++
	}
	if start == len(s) {
		return -1
	}
	for i := start; i < min(len(s)-1, start+160); i++ {
		if s[i+1] != ' ' {
			continue
		}
		switch s[i] {
		case '$', '#', '%':
			prompt := s[start:i]
			// A log entry can contain an account and a monetary amount.
			// Accept bracketed prompts with spaces, but not arbitrary prose.
			if len(prompt) == 0 || prompt[0] == '[' && prompt[len(prompt)-1] == ']' {
				return i + 2
			}
			if prompt[0] == '(' {
				if end := bytes.Index(prompt, []byte(") ")); end > 0 {
					prompt = prompt[end+2:]
				}
			}
			if bytes.IndexByte(prompt, ' ') < 0 && bytes.IndexAny(prompt, "@/\\~:") >= 0 {
				return i + 2
			}
		case '>':
			if bytes.HasPrefix(s[start:i], []byte("PS ")) || i-start >= 3 && s[start+1] == ':' && s[start+2] == '\\' {
				return i + 2
			}
		}
	}
	return -1
}

func paintWords(s []byte, out []paintRole, commands, status bool) {
	if at := commandStart(s); at >= 0 {
		if commands {
			paintCommand(s[at:], out[at:])
		}
		return
	}
	if !status {
		return
	}
	for i := 0; i < len(s); {
		if !wordByte(s[i]) {
			i++
			continue
		}
		start := i
		for i < len(s) && wordByte(s[i]) {
			i++
		}
		if i-start > 16 || i-start < 2 {
			continue
		}
		var key [16]byte
		for j, v := range s[start:i] {
			if v >= 'a' && v <= 'z' {
				v -= 'a' - 'A'
			}
			key[j] = v
		}
		var role paintRole
		switch string(key[:i-start]) {
		case "OK", "READY", "SUCCESS", "SUCCEEDED", "RUNNING", "PASSED", "HEALTHY", "CONNECTED":
			role = good
		case "WARN", "WARNING", "PENDING", "RETRY", "RETRYING", "TIMEOUT", "DEGRADED":
			role = warning
		case "ERR", "ERROR", "FATAL", "PANIC", "FAIL", "FAILED", "FAILURE", "DENIED", "CRITICAL", "UNHEALTHY", "DISCONNECTED", "CRASHLOOPBACKOFF":
			role = failure
		case "INFO", "DEBUG", "NOTICE", "TRACE":
			role = information
		default:
			continue
		}
		paintRange(out[start:i], role)
	}
}

func wordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
func paintRange(out []paintRole, r paintRole) {
	for j := range out {
		out[j] = r
	}
}
func shellOp(b byte) bool {
	switch b {
	case '|', '&', ';', '(', ')', '<', '>':
		return true
	}
	return false
}
func paintCommand(s []byte, out []paintRole) {
	next := true
	for i := 0; i < len(s); {
		start := i
		ch := s[i]
		switch {
		case ch == ' ':
			i++
			continue
		case ch == '#':
			paintRange(out[i:], comment)
			return
		case shellOp(ch):
			out[i] = operator
			next = ch != '>' && ch != '<' && ch != ')'
			i++
			continue
		}
		// Consume a whole word including embedded quotes and escaped spaces.
		// Mark individual quoted segments and expansions after the base token.
		for i < len(s) && s[i] != ' ' && !shellOp(s[i]) {
			switch s[i] {
			case '\\':
				i = min(i+2, len(s))
			case '\'', '"':
				q, from := s[i], i
				i++
				for i < len(s) {
					if s[i] == q {
						i++
						break
					}
					if q == '"' && s[i] == '\\' {
						i++
					}
					i = min(i+1, len(s))
				}
				paintRange(out[from:i], literal)
			case '$':
				from := i
				i++
				if i < len(s) && s[i] == '{' {
					i++
					for i < len(s) && s[i] != '}' {
						i++
					}
					if i < len(s) {
						i++
					}
				} else {
					for i < len(s) && wordByte(s[i]) {
						i++
					}
				}
				paintRange(out[from:i], variable)
			default:
				i++
			}
		}
		token := s[start:i]
		var base paintRole
		switch {
		case ch == '-' && len(token) > 1:
			base = option
		case next && bytes.IndexByte(token, '=') > 0:
			base = variable
		case next:
			base = executable
			switch string(token) {
			case "sudo", "env", "command", "exec", "nohup":
			default:
				next = false
			}
		}
		if base != plainText {
			for j := start; j < i; j++ {
				if out[j] == plainText {
					out[j] = base
				}
			}
		}
	}
}
