package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func (a *desktop) openDocument(e remote.Entry, codec string, edit bool, editor string) {
	t, dir := a.active, a.files.list.Path
	if !t.online() || a.files.loading || !e.RegularFile(dir) || a.modal != nil {
		return
	}
	d := &popup{kind: "document", title: "文件预览", icon: "FileText", entry: e, dir: dir, tab: t, busy: true}
	a.display(d, "terminal")
	go func() {
		doc, err := a.remote.ReadDocument(t.id, dir, e, codec)
		a.post(func() {
			if a.modal != d {
				return
			}
			if err != nil {
				a.dismiss()
				a.warn(err)
				return
			}
			d.busy = false
			d.doc = &doc
			if edit && doc.ReadOnly == "" {
				a.enableEditor(d)
			}
			a.invalidate()
			if editor != "" && d.editText {
				a.externalEditor(d, editor)
			}
		})
	}()
}

func (a *desktop) enableEditor(d *popup) {
	if d == nil || d != a.modal || d.doc == nil || d.doc.ReadOnly != "" || d.busy {
		return
	}
	d.title, d.icon, d.editText = "编辑远程文件", "SquarePen", true
	if hwnd := a.fieldsHandle("document"); hwnd != 0 {
		win.SendMessage(hwnd, win.EM_SETREADONLY, 0, 0)
	}
	a.focusNext = "document"
	a.invalidate()
}

func (a *desktop) unsavedDocument() bool {
	d := a.modal
	if d == nil || d.doc == nil || !d.editText || a.fieldsHandle("document") == 0 {
		return false
	}
	return strings.ReplaceAll(a.value("document"), "\r\n", "\n") != d.doc.Text
}

func (a *desktop) saveDocument(d *popup) {
	if d != a.modal || d.busy || d.doc == nil || !d.editText || d.doc.ReadOnly != "" || a.fieldsHandle("document") == 0 {
		return
	}
	if d.tab != a.active || !d.tab.online() || d.dir != a.files.list.Path {
		a.problem(diag.Stale, "会话或目录已变化，请另存到本地")
		return
	}
	if !a.unsavedDocument() {
		a.toast("文件内容没有变化", false)
		return
	}
	text := a.value("document")
	d.busy = true
	win.SendMessage(a.fieldsHandle("document"), win.EM_SETREADONLY, 1, 0)
	a.invalidate()
	go func() {
		started := time.Now()
		err := a.remote.SaveDocument(d.tab.id, d.dir, *d.doc, text)
		elapsed := time.Since(started)
		a.post(func() {
			if a.modal != d {
				return
			}
			d.busy = false
			if err != nil {
				win.SendMessage(a.fieldsHandle("document"), win.EM_SETREADONLY, 0, 0)
				a.warn(err)
				a.invalidate()
				return
			}
			a.dismiss()
			a.completedWait(elapsed, err)
			a.toast("已保存到服务器 · "+d.entry.Name, false)
			if a.active == d.tab && a.files.list.Path == d.dir {
				a.reloadFiles()
			}
		})
	}()
}

func (a *desktop) drawDocument(r rect, d *popup) {
	c := &a.c
	body := r.pad(22, 0)
	target := login(d.tab.p) + "    " + path.Join(d.dir, d.entry.Name)
	row := rect{body.x, r.y + 54, body.w, 27}
	c.text(row, target, 12, mono, label, left)
	a.area("document-path", row, target, func() { a.copy(path.Join(d.dir, d.entry.Name)) })
	if d.doc == nil {
		c.text(r.pad(18, 60), "正在读取文件…", 14, normal, dim, center)
		return
	}
	doc := d.doc
	initial := ""
	first := a.fields["document"] == nil
	if first {
		initial = strings.ReplaceAll(doc.Text, "\n", "\r\n")
	}
	box := rect{body.x, r.y + 88, body.w, r.h - 189}
	c.box(box, white, border, 5)
	a.field("document", box.pad(10, 9), initial, "", textColor, white, mono, 14, false)
	hwnd := a.fieldsHandle("document")
	if first && hwnd != 0 {
		if !d.editText {
			win.SendMessage(hwnd, win.EM_SETREADONLY, 1, 0)
		}
		win.SendMessage(hwnd, win.EM_SETSEL, 0, 0)
	}
	mode, tint := "只读预览", dim
	if d.editText {
		mode, tint = "Ctrl+S 保存到服务器", blue
	}
	if doc.ReadOnly != "" {
		mode, tint = doc.ReadOnly, amber
	}
	if hwnd == 0 {
		mode, tint = "无法创建编辑框，请关闭重试", red
	}
	c.text(rect{body.x, box.bottom() + 3, body.w, 29}, doc.Format()+"      "+pretty(d.entry.Size)+"      "+mode, 12, normal, tint, left)
	y := r.bottom() - 46
	c.fill(rect{r.x + 1, y - 12, r.w - 2, 56}, rail)
	c.fill(rect{r.x + 1, y - 12, r.w - 2, 1}, border)
	if d.busy {
		c.text(rect{body.x, y, body.w, 33}, "正在保存，请稍候…", 13, normal, blue, right)
		return
	}
	if d.editText && hwnd != 0 {
		a.link("save-copy", rect{body.x, y, 145, 33}, "另存到本地…", "Download", label, func() { a.saveLocalCopy(d) })
		if d.localCopy != "" {
			a.link("load-copy", rect{body.x + 150, y, 168, 33}, "重新载入本地副本", "RefreshCw", blue, func() { a.warn(a.reloadLocalCopy(d)) })
		}
	}
	x := body.right()
	if doc.ReadOnly == "" && hwnd != 0 {
		title, icon, fn := "编辑文件", "SquarePen", func() { a.enableEditor(d) }
		if d.editText {
			title, icon, fn = "保存到服务器", "Upload", func() { a.saveDocument(d) }
		}
		a.button("document-action", rect{x - 145, y, 145, 33}, title, icon, true, fn)
		x -= 157
	}
	a.button("document-close", rect{x - 83, y, 83, 33}, "关闭", "", false, a.dismissOrBack)
}

// A user-chosen local copy is always text. It is never executed. Only a
// trusted local editor selected explicitly for this action is started.
func (a *desktop) externalEditor(d *popup, choice string) {
	var program string
	switch choice {
	case "notepad":
		sys, err := windows.GetSystemDirectory()
		if err != nil {
			a.warn(err)
			return
		}
		program = filepath.Join(sys, "notepad.exe")
	case "choose":
		pick := a.chooseFiles("选择可信的本地文本编辑器（.exe）", "", false, false)
		if len(pick) != 1 {
			return
		}
		program = pick[0]
		if !filepath.IsAbs(program) || len(filepath.VolumeName(program)) != 2 || !strings.EqualFold(filepath.Ext(program), ".exe") {
			a.problem(diag.External, "请选择本机已安装的文本编辑器 EXE")
			return
		}
	default:
		return
	}
	if a.modal != d || a.closing {
		return
	}
	dest := a.chooseFiles("将 UTF-8 文本副本保存为新 .txt 文件，再用本地编辑器打开", suggestedName(d.entry.Name)+".txt", true, false)
	if a.modal != d || a.closing || len(dest) != 1 {
		return
	}
	file := dest[0]
	if !strings.EqualFold(filepath.Ext(file), ".txt") || !filepath.IsAbs(file) || len(filepath.VolumeName(file)) != 2 {
		a.problem(diag.FilePath, "请选择本机新建的 .txt 文件")
		return
	}
	if err := writeNewCopy(file, []byte(strings.ReplaceAll(d.doc.Text, "\n", "\r\n"))); err != nil {
		a.warn(err)
		return
	}
	cmd := exec.Command(program, file)
	if err := cmd.Start(); err != nil {
		a.warn(err)
		return
	}
	_ = cmd.Process.Release()
	d.localCopy = file
	a.toast("外部保存后请重新载入副本，核对后再保存到服务器", false)
	a.invalidate()
}

func writeNewCopy(file string, b []byte) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return diag.New(diag.Exists, "本地文件已存在，请选择新名称")
	}
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file)
	}
	return err
}
func (a *desktop) saveLocalCopy(d *popup) {
	text := a.value("document")
	dest := a.chooseFiles("另存文本副本（UTF-8，请选择新文件名）", suggestedName(d.entry.Name)+".txt", true, false)
	if len(dest) != 1 {
		return
	}
	if err := writeNewCopy(dest[0], []byte(text)); err != nil {
		a.warn(err)
		return
	}
	a.toast("已另存到本地 · "+dest[0], false)
}
func (a *desktop) reloadLocalCopy(d *popup) error {
	if a.modal != d || d.localCopy == "" || d.busy {
		return nil
	}
	if a.unsavedDocument() && !a.confirm("重新载入本地副本", "要放弃编辑框中尚未保存的改动吗？") {
		return nil
	}
	info, err := os.Lstat(d.localCopy)
	if err != nil || !info.Mode().IsRegular() {
		return diag.New(diag.Document, "本地副本不可用")
	}
	f, err := os.Open(d.localCopy)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2*remote.MaxTextSize+4))
	if err != nil {
		return err
	}
	if len(b) > 2*remote.MaxTextSize+3 || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return diag.New(diag.TextEncoding, "请将本地副本保存为不超过 256 KiB 的 UTF-8 文本")
	}
	s := strings.TrimPrefix(string(b), "\ufeff")
	if _, err := d.doc.Encode(s); err != nil {
		return err
	}
	a.set("document", strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n"))
	a.toast("副本已载入，确认后再保存到服务器", false)
	return nil
}
