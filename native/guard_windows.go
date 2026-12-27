package main

import (
	"strings"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/guard"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
)

// Read the logical input line, including wrapped cells and text to the
// right of a cursor moved for editing. This also covers history recalled
// by the remote shell, never trusting a local reconstruction as its state.
func (t *sessionTab) visibleCommand() string {
	if t.term == nil || t.term.IsAltScreen() {
		return ""
	}
	view := t.term.PaintView()
	y := t.term.CursorPosition().Y
	start := y
	for start > y-32 {
		if _, wrap := view.Row(start-1, nil); !wrap {
			break
		}
		start--
	}
	var s strings.Builder
	for row := start; row <= y+32; row++ {
		cells, wrap := view.Row(row, nil)
		for i := 0; i < len(cells); {
			cell := cells[i]
			i += max(1, cell.Width)
			if cell.Content == "" || cell.Style.Attrs&uv.AttrConceal != 0 {
				s.WriteByte(' ')
			} else {
				s.WriteString(cell.Content)
			}
			if s.Len() > 64<<10 {
				return s.String()
			}
		}
		if !wrap {
			break
		}
	}
	line := s.String()
	if i := commandStart([]byte(line)); i >= 0 {
		line = line[i:]
	} else {
		line = strings.TrimLeft(line, " \t")
		for _, prefix := range []string{"❯ ", "➜ ", "λ ", "$ ", "# "} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				line = rest
				break
			}
		}
	}
	return strings.TrimRight(line, " ")
}

func (a *desktop) allowCommand(t *sessionTab, suffix, action string, controls bool) bool {
	if !t.online() || a.active != t || t.term == nil || a.closing {
		return false
	}
	e := t.term
	before := t.visibleCommand()
	reason := guard.Check(suffix)
	if reason == "" && !e.IsAltScreen() {
		reason = guard.Check(before + suffix)
		if reason == "" {
			reason = t.pending.Check(suffix)
		}
	}
	if reason == "" && !controls {
		return true
	}
	title, explanation := "确认"+action, "内容包含换行或控制符，可能直接执行。"
	if reason != "" {
		title = "危险命令确认"
		explanation = string(reason)
	}
	host := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, login(t.p))
	msg := explanation + "\n\n目标会话　" + host + "\n\n确定继续" + action + "吗？"
	if suffix == "" {
		msg += "\n选择“否”将保留当前行，可按 Ctrl+C 取消。"
	}
	yes := false
	if a.confirmRisk != nil {
		yes = a.confirmRisk(title, msg)
	} else {
		defer a.nativeLoop()()
		yes = win.MessageBox(a.hwnd, wide(msg), wide(title+" · HShell"), win.MB_YESNO|win.MB_ICONWARNING|win.MB_DEFBUTTON2|win.MB_SETFOREGROUND) == win.IDYES
	}
	// The native modal loop may deliver a disconnect or a new prompt.
	if !yes || a.closing || a.active != t || !t.online() || t.term != e {
		return false
	}
	if before != t.visibleCommand() {
		a.problem(diag.Terminal, "确认期间终端内容已变化，已取消发送，请核对后重试")
		return false
	}
	return true
}
