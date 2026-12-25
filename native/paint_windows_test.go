package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

func TestOutputOnlyPaint(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	dc := win.GetDC(z.hwnd)
	defer win.ReleaseDC(z.hwnd, dc)
	all := win.RECT{}
	// Set the back buffer to the actual client size, as WM_PAINT would.
	z.paint(dc, all)
	z.resizeTerminal()
	z.paint(dc, all)
	raw := func() []byte {
		gdi.NewProc("GdiFlush").Call()
		return unsafe.Slice((*byte)(z.c.data), int(z.c.w)*int(z.c.h)*4)
	}
	for _, content := range []string{
		"\x1b[2J\x1b[H更新终端画面",
		strings.Repeat("\r\n服务日志 \x1b[1;32mOK\x1b[0m 2026-12-25", 50),
		"\x1b[?1049h\x1b[2J\x1b[Halternate screen",
		"\x1b[?1049l",
	} {
		z.feed(tab, []byte(content))
		if !z.canPaintOutput() {
			t.Fatal("expected output-only repaint")
		}
		z.paint(dc, z.outputRect())
		partial := bytes.Clone(raw())
		z.paint(dc, all)
		if !bytes.Equal(partial, raw()) {
			t.Fatal("incremental redraw differs from a complete frame")
		}
	}
	z.settings()
	if z.canPaintOutput() {
		t.Fatal("must repaint overlay")
	}
	z.dismiss()
	z.paint(dc, all)
	const count = 50
	for _, mode := range []bool{false, true} {
		box := all
		if mode {
			box = z.outputRect()
		}
		before := time.Now()
		for range count {
			z.paint(dc, box)
		}
		gdi.NewProc("GdiFlush").Call()
		t.Logf("output-only=%v, %d frames at %dx%d: %s", mode, count, z.c.w, z.c.h, time.Since(before).Round(time.Millisecond))
	}
}
