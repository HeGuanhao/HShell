package main

import (
	"archive/zip"
	"bytes"
	"embed"
	"io"
	"runtime"
	"unsafe"

	"github.com/lxn/win"
)

// Indices are persisted. The first entry continues to use the system fonts.
var fontChoices = [...]struct{ name, medium, archive string }{
	{"Consolas", "", ""},
	{"JetBrains Mono", "JetBrains Mono Medium", "JetBrainsMono"},
	{"Source Code Pro", "Source Code Pro Medium", "SourceCodePro"},
	{"IBM Plex Mono", "IBM Plex Mono Medm", "IBMPlexMono"},
}

//go:embed assets/fonts/*.zip
var fontAssets embed.FS

var (
	addMemoryFont    = gdi.NewProc("AddFontMemResourceEx")
	removeMemoryFont = gdi.NewProc("RemoveFontMemResourceEx")
)

type privateFamily struct {
	resources [3]uintptr
	tried     bool
}

func (f *privateFamily) release() {
	for _, h := range f.resources {
		if h != 0 {
			removeMemoryFont.Call(h)
		}
	}
	*f = privateFamily{}
}

// Register the unmodified faces only inside this process. GDI takes its own
// copy. No user/system installation, temporary file or network is involved.
func (f *privateFamily) load(name string) bool {
	if f.tried {
		return f.resources[0] != 0
	}
	ok := false
	defer func() {
		if !ok {
			f.release()
		}
		f.tried = true
	}()
	raw, err := fontAssets.Open("assets/fonts/" + name + ".zip")
	if err != nil {
		return false
	}
	defer raw.Close()
	stat, err := raw.Stat()
	reader, canSeek := raw.(io.ReaderAt)
	if err != nil || !canSeek {
		return false
	}
	archive, err := zip.NewReader(reader, stat.Size())
	if err != nil {
		return false
	}
	const maxSize = 512 << 10
	var buf bytes.Buffer
	for i, suffix := range [...]string{"-Regular.ttf", "-Medium.ttf", "-Bold.ttf"} {
		file, err := archive.Open(name + suffix)
		if err != nil {
			return false
		}
		info, err := file.Stat()
		if err != nil || info.Size() <= 0 || info.Size() > maxSize {
			file.Close()
			return false
		}
		buf.Reset()
		buf.Grow(int(info.Size()) + bytes.MinRead)
		n, err := buf.ReadFrom(io.LimitReader(file, maxSize+1))
		file.Close()
		if err != nil || n != info.Size() {
			return false
		}
		data := buf.Bytes()
		var count uint32
		h, _, _ := addMemoryFont.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&count)))
		runtime.KeepAlive(data)
		f.resources[i] = h
		if h == 0 || count == 0 {
			return false
		}
	}
	ok = true
	return true
}

type fontSpec struct{ face, weight, cjkWeight, size, dpi int }
type gridFont struct {
	handle win.HFONT
	height int32
}
type gridFonts struct {
	spec     fontSpec
	fallback bool
	// Five style bits for terminal text, plus one smaller command-bar font.
	slots [33]gridFont
}

func (f *gridFonts) close() {
	for _, v := range f.slots {
		if v.handle != 0 {
			win.DeleteObject(win.HGDIOBJ(v.handle))
		}
	}
	*f = gridFonts{}
}

func (c *canvas) prepareGrid(f *gridFonts, spec fontSpec) {
	if f.spec == spec {
		return
	}
	f.close()
	f.spec = spec
	if spec.face > 0 {
		f.fallback = !c.families[spec.face].load(fontChoices[spec.face].archive)
	}
}

// Called once per full paint. Keep only the active and preview families, even
// when the user browses all faces. Don't delete a font still held by an EDIT.
func (a *desktop) prepareFonts() {
	c := &a.c
	var live, sample fontSpec
	if a.active != nil {
		live = a.prefs.fontSpec(c.dpi)
	}
	if a.modal != nil && a.modal.kind == "appearance" {
		sample = a.modal.prefs.fontSpec(c.dpi)
	}
	if c.live.spec != live {
		a.detachCommandFont()
		c.prepareGrid(&c.live, live)
	}
	c.prepareGrid(&c.sample, sample)
	for i := 1; i < len(c.families); i++ {
		if i != live.face && i != sample.face && c.families[i].tried {
			c.families[i].release()
		}
	}
}

func (a *desktop) detachCommandFont() {
	if f := a.fields["command"]; f != nil && f.font != 0 {
		win.SendMessage(f.hwnd, win.WM_SETFONT, 0, 0)
		f.font = 0
	}
}

func (c *canvas) releaseGrid() {
	c.live.close()
	c.sample.close()
	for i := range c.families {
		c.families[i].release()
	}
	c.historyRow = nil
}

const commandFont = 32

func (f *gridFonts) get(c *canvas, style int) gridFont {
	slot := &f.slots[style]
	if slot.handle != 0 {
		return *slot
	}
	spec := f.spec
	if style == commandFont {
		style = mono
		spec.size = 14
		if spec.face != 0 || spec.weight != 0 {
			spec.size = clamp(f.spec.size-1, 12, 18)
		}
	}
	if style&mono == 0 && spec.cjkWeight != 0 {
		// An explicit regular Chinese face doesn't cancel remote ANSI bold.
		if spec.cjkWeight == 2 {
			style |= bold
		}
	} else if spec.weight == 2 {
		style |= bold
	}
	face := "Microsoft YaHei UI"
	if style&mono != 0 {
		choice := fontChoices[spec.face]
		face = choice.name
		if f.fallback {
			face = fontChoices[0].name
		} else if spec.weight == 1 && style&bold == 0 && choice.medium != "" {
			face = choice.medium
		}
	}
	slot.handle = c.makeFont(face, spec.size, style)
	if slot.handle != 0 {
		old := win.SelectObject(c.dc, win.HGDIOBJ(slot.handle))
		var tm win.TEXTMETRIC
		win.GetTextMetrics(c.dc, &tm)
		win.SelectObject(c.dc, old)
		slot.height = tm.TmHeight
	}
	return *slot
}
