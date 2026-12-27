package main

import (
	"bytes"
	"strings"
	"time"
	"unicode"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/transcript"
	uv "github.com/charmbracelet/ultraviolet"
)

type recording struct {
	tab    *sessionTab
	chunks chan []byte
	done   chan struct{}
	closed bool
}

func (r *recording) stop() {
	if r != nil && !r.closed {
		r.closed = true
		close(r.chunks)
	}
}

func (a *desktop) toggleRecording() {
	if r := a.recording; r != nil {
		r.stop()
		a.invalidate()
		return
	}
	t := a.active
	if !t.online() || !a.confirm("开始记录当前终端", "记录「"+t.p.Name+"」之后的服务器输出。服务端回显的命令和敏感信息可能出现在日志中，自动隐藏无法识别所有秘密。\n\n日志使用当前 Windows 账户加密，最多保留 48 个日志块。一次仅记录一个标签，断开后自动停止。确认开启？") {
		return
	}
	if a.active != t || !t.online() || a.recording != nil {
		return
	}
	r := &recording{tab: t, chunks: make(chan []byte, 32), done: make(chan struct{})}
	a.recording = r
	t.recording = r
	a.invalidate()
	go func() {
		err := transcript.Run(a.root, r.chunks)
		close(r.done)
		a.post(func() {
			r.stop()
			if a.recording == r {
				a.recording = nil
			}
			if t.recording == r {
				t.recording = nil
			}
			if err != nil {
				a.problem(diag.Transcript, "日志写入失败，已停止记录 · "+err.Error())
			}
			a.invalidate()
		})
	}()
}

func (a *desktop) appendOutput(t *sessionTab, b []byte) {
	if r := t.recording; r != nil && !r.closed {
		select {
		case r.chunks <- bytes.Clone(b):
		default:
			r.stop()
			a.problem(diag.Transcript, "日志写入跟不上终端输出，已停止记录。终端会话继续运行。")
		}
	}
}

func (a *desktop) finishRecording() {
	if r := a.recording; r != nil {
		r.stop()
		select {
		case <-r.done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *desktop) readLog() {
	if a.recording != nil {
		a.problem(diag.Transcript, "请先停止日志记录，等待写入完成")
		return
	}
	a.display(&popup{kind: "log", title: "最近的终端日志 · 仅本机可读", icon: "FileText", busy: true}, "terminal")
	d := a.modal
	go func() {
		text, err := transcript.Recent(a.root)
		a.post(func() {
			if a.modal != d {
				return
			}
			a.dismiss()
			if err != nil {
				a.warn(err)
				return
			}
			if text == "" {
				a.toast("本机暂无终端日志", false)
				return
			}
			a.display(&popup{kind: "log", title: "最近的终端日志 · 最近 5 个日志块", icon: "FileText", dir: text}, "notices")
		})
	}()
}

type keywords struct {
	text         string
	patterns     []terminalSearch
	marks        []byte
	w, h, offset int
	valid, held  bool
}

func (t *sessionTab) setKeywords(raw string) error {
	var k keywords
	var terms []string
	for _, token := range strings.FieldsFunc(raw, func(c rune) bool { return c == ',' || c == '，' }) {
		v := strings.TrimSpace(token)
		if v == "" {
			continue
		}
		if len([]rune(v)) > 64 || len(terms) >= 8 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return diag.New(diag.Input, "最多 8 个关键字，每个不超过 64 个字符")
		}
		var pattern terminalSearch
		pattern.set(v, false)
		k.patterns = append(k.patterns, pattern)
		terms = append(terms, v)
	}
	if len(terms) == 0 {
		t.keywords = nil
		return nil
	}
	k.text = strings.Join(terms, ", ")
	t.keywords = &k
	return nil
}

// Only dirty visible grids are scanned. Search highlights and selection
// take precedence, without altering the contents that get copied.
func (t *sessionTab) highlight(view cvt.PaintView, scratch uv.Line) []byte {
	k, e := t.keywords, t.term
	if k == nil || e == nil {
		return nil
	}
	w, h, off := e.Width(), e.Height(), e.ScrollOffset()
	if k.valid && k.held == view.Held() && k.w == w && k.h == h && k.offset == off {
		return k.marks
	}
	if cap(k.marks) < w*h {
		k.marks = make([]byte, w*h)
	} else {
		k.marks = k.marks[:w*h]
		clear(k.marks)
	}
	k.valid, k.held, k.w, k.h, k.offset = true, view.Held(), w, h, off
	var cursors [8]searchCursor
	for row := 0; row < h; row++ {
		y := row - off
		line, wrap := view.Row(y, scratch)
		for i := range k.patterns {
			cur, pattern := &cursors[i], &k.patterns[i]
			cur.line(pattern, w, y, line, wrap, func(_ searchHit) {
				for _, pos := range cur.positions[:len(pattern.needle)] {
					k.marks[(pos.Y+off)*w+pos.X] = byte(1 + i%3)
				}
			})
		}
	}
	return k.marks
}

func (a *desktop) keywordDialog() {
	t := a.active
	if t == nil {
		return
	}
	current := ""
	if t.keywords != nil {
		current = t.keywords.text
	}
	a.display(&popup{kind: "keywords", title: "当前标签 · 关键字高亮", icon: "Search", tab: t, old: current}, "filename")
}
