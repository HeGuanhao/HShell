// Package transcript records explicitly enabled server output. There is no
// access to SSH input, credential prompts or the terminal's scrollback.
package transcript

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	pages     = 48
	pageBytes = 48 << 10
	maxLine   = 8 << 10
)

type page struct {
	Seq  int64
	Data []byte
}

func pagePath(root string, i int) string {
	return filepath.Join(root, "logs", fmt.Sprintf("terminal-%02d.json", i))
}
func readPage(root string, i int) (page, error) {
	var p page
	file := pagePath(root, i)
	st, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if !st.Mode().IsRegular() || st.Size() > 128<<10 {
		return page{}, diag.New(diag.Transcript, "终端日志块异常")
	}
	legacy, err := profiles.ReadConfig(file, &p)
	if err != nil || legacy || p.Seq <= 0 || p.Seq%pages != int64(i) || len(p.Data) > pageBytes {
		return page{}, diag.New(diag.Transcript, "终端日志无效或无法由当前 Windows 账户解密")
	}
	return p, nil
}

// Recent returns a bounded read-only view of complete records.
func Recent(root string) (string, error) {
	var blocks []page
	for i := range pages {
		p, err := readPage(root, i)
		if err != nil {
			return "", err
		}
		if p.Seq > 0 {
			blocks = append(blocks, p)
		}
	}
	slices.SortFunc(blocks, func(a, b page) int {
		if a.Seq < b.Seq {
			return -1
		}
		return 1
	})
	var buf bytes.Buffer
	for i := max(0, len(blocks)-5); i < len(blocks); i++ {
		buf.Write(blocks[i].Data)
	}
	for _, p := range blocks {
		clear(p.Data)
	}
	return buf.String(), nil
}

type writer struct {
	root                     string
	page                     page
	dirty                    bool
	line                     []byte
	long, private, concealed bool
	pen                      uv.Style
	err                      error
}

func (w *writer) flush() error {
	if w.err != nil {
		return w.err
	}
	if !w.dirty {
		return nil
	}
	if err := profiles.WriteConfig(pagePath(w.root, int(w.page.Seq%pages)), w.page); err != nil {
		return err
	}
	w.dirty = false
	return nil
}

func (w *writer) append(line string) {
	if w.err != nil {
		return
	}
	if len(w.page.Data)+len(line)+2 > pageBytes {
		if err := w.flush(); err != nil {
			w.err = err
			return
		}
		w.page.Seq++
		clear(w.page.Data)
		w.page.Data = w.page.Data[:0]
	}
	w.page.Data = append(w.page.Data, line...)
	w.page.Data = append(w.page.Data, '\r', '\n')
	w.dirty = true
}

var sensitive = []string{"password", "passwd", "passphrase", "secret", "authorization", "bearer ", "cookie", "token", "api_key", "api-key", "apikey", "private key", "密码", "口令", "验证码", "密钥", "凭证"}

func (w *writer) newline() {
	text := string(w.line)
	lower := strings.ToLower(text)
	if strings.Contains(lower, "-----begin") && strings.Contains(lower, "private key") {
		w.private = true
	}
	hide := w.long || w.private || w.concealed
	for _, key := range sensitive {
		if strings.Contains(lower, key) {
			hide = true
			break
		}
	}
	if strings.Contains(lower, "-----end") && strings.Contains(lower, "private key") {
		w.private = false
	}
	if hide {
		text = "[已隐藏敏感或超长行]"
	}
	w.append(text)
	clear(w.line)
	w.line = w.line[:0]
	w.long, w.concealed = false, false
}

func (w *writer) parser() *ansi.Parser {
	p := ansi.NewParser()
	p.SetHandler(ansi.Handler{
		Print: func(r rune) {
			if w.pen.Attrs&uv.AttrConceal != 0 {
				w.concealed = true
				return
			}
			if len(w.line) >= maxLine {
				w.long = true
				return
			}
			if !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
				w.line = append(w.line, string(r)...)
			}
		},
		Execute: func(c byte) {
			switch c {
			case '\n':
				w.newline()
			case '\t':
				if len(w.line) < maxLine {
					w.line = append(w.line, '\t')
				} else {
					w.long = true
				}
			}
		},
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if cmd == ansi.Cmd(ansi.Command(0, 0, 'm')) {
				uv.ReadStyle(params, &w.pen)
			}
		},
	})
	return p
}

// Run belongs to one short-lived writer goroutine. Batch DPAPI writes and
// atomically replace only the current page. Never persist partial lines.
func Run(root string, input <-chan []byte) (err error) {
	defer func() {
		if recover() != nil {
			err = diag.New(diag.Transcript, "终端日志解析失败，已停止记录")
		}
	}()
	w := &writer{root: root}
	var last int64
	for i := range pages {
		p, err := readPage(root, i)
		if err != nil {
			return err
		}
		last = max(last, p.Seq)
		clear(p.Data)
	}
	w.page = page{Seq: last + 1, Data: make([]byte, 0, pageBytes)}
	defer func() { clear(w.page.Data); clear(w.line) }()
	w.append("── " + time.Now().Format("2006-01-02 15:04:05") + "  开始记录 ──")
	parser := w.parser()
	tick := time.NewTicker(8 * time.Second)
	defer tick.Stop()
	for {
		select {
		case data, ok := <-input:
			if !ok {
				if len(w.line) > 0 || w.concealed || w.long {
					w.append("[已略过未完成的行]")
				}
				w.append("── 停止记录 ──")
				return w.flush()
			}
			for _, b := range data {
				parser.Advance(b)
			}
			if w.err != nil {
				return w.err
			}
		case <-tick.C:
			if err := w.flush(); err != nil {
				return err
			}
		}
	}
}
