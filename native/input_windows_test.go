package main

import (
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/profiles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func TestTerminalKeys(t *testing.T) {
	z := newStudio(t)
	srv, sess := z.launch()
	check := func(want string) {
		t.Helper()
		select {
		case got := <-srv.Inputs:
			if got != want {
				t.Fatalf("wire bytes %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %q", want)
		}
	}
	for _, binding := range []struct {
		key  int
		mod  cvt.KeyMod
		want string
	}{
		{win.VK_UP, 0, "\x1b[A"}, {win.VK_DOWN, 0, "\x1b[B"}, {win.VK_TAB, 0, "\t"},
		{win.VK_LEFT, 0, "\x1b[D"}, {win.VK_RIGHT, 0, "\x1b[C"},
		{win.VK_RETURN, 0, "\r"}, {win.VK_BACK, 0, "\x7f"}, {win.VK_ESCAPE, 0, "\x1b"},
		{'C', cvt.ModCtrl, "\x03"}, {'L', cvt.ModCtrl, "\x0c"}, {'W', cvt.ModCtrl, "\x17"},
	} {
		if !z.press(binding.key, z.hwnd, binding.mod) {
			t.Errorf("key %d not handled", binding.key)
		}
		check(binding.want)
	}
	z.feed(sess, []byte("\x1b[?1h"))
	z.press(win.VK_UP, z.hwnd, 0)
	check("\x1bOA")
	z.feed(sess, []byte("\x1b[?1l\x1b[?2004h"))
	z.clipboard.s = "中文内容 + ASCII"
	z.press('V', z.hwnd, cvt.ModCtrl)
	check("\x1b[200~中文内容 + ASCII\x1b[201~")
	z.feed(sess, []byte("\x1b]52;c;SGVsbG8=\a"))
	if z.clipboard.s != "中文内容 + ASCII" {
		t.Fatal("OSC 52 must not replace the clipboard")
	}
	z.press('L', z.hwnd, cvt.ModCtrl|cvt.ModShift)
	win.SendMessage(z.fieldsHandle("command"), win.WM_RBUTTONUP, 0, 0)
	if v := z.value("command"); v != "中文内容 + ASCII" {
		t.Errorf("paste into command bar: %q", v)
	}
	z.clipboard.s = "first\r\nsecond"
	win.SendMessage(z.fieldsHandle("command"), win.WM_RBUTTONUP, 0, 0)
	if v := z.value("command"); v != "中文内容 + ASCII" {
		t.Error("multiline command was pasted")
	}
	z.press('V', z.fieldsHandle("command"), cvt.ModCtrl)
	if v := z.value("command"); v != "中文内容 + ASCII" {
		t.Error("multiline Ctrl+V must be rejected in command field")
	}
	z.set("command", "pwd")
	z.sendCommand()
	check("pwd\r")
	z.set("command", "tab one")
	z.reconnectCopy(sess)
	second := z.active
	z.wait("second tab", func() bool { return second.online() && z.files.list.Path != "" })
	z.render()
	if z.value("command") != "" || len(second.history.lines) > 0 {
		t.Fatal("cross-tab command leak")
	}
	z.set("command", "tab two")
	z.cycleTab(true)
	z.wait("first tab", func() bool { return z.active == sess && !z.files.loading })
	z.render()
	if z.value("command") != "tab one" {
		t.Fatalf("lost tab draft: %q", z.value("command"))
	}
	z.press(win.VK_UP, z.fieldsHandle("command"), 0)
	if z.value("command") != "pwd" {
		t.Fatal("lost history on tab switch")
	}
	z.click("change-path", false)
	if !z.fields["path"].shown {
		t.Fatal("path input hidden")
	}
	z.set("path", "/var/log")
	z.key(win.VK_RETURN, z.fieldsHandle("path"))
	z.wait("path input", func() bool { return z.files.list.Path == "/var/log" })
	z.click("crumb/var", false)
	z.wait("path breadcrumb", func() bool { return z.files.list.Path == "/var" })
	z.click("back", false)
	z.wait("back navigation", func() bool { return z.files.list.Path == "/var/log" })
	z.click("next", false)
	z.wait("forward navigation", func() bool { return z.files.list.Path == "/var" })
}

// Verify that the command input pipe preserves code points across its
// 32 KiB boundary before legacy conversion. The server echoes raw bytes.
func TestLongChinesePaste(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	const path = "/opt/项目-计划.1/配置.yaml"
	z.feed(tab, []byte("\x1b[2J\x1b[H"+path))
	cw, ch := z.cellSize()
	z.pointer(win.WM_LBUTTONDBLCLK, z.loc.term.x+14+cw*6, z.loc.term.y+10+ch/2)
	if z.clipboard.s != path {
		t.Fatalf("double-click copied %q", z.clipboard.s)
	}
	for _, codec := range []string{"utf-8", "gb18030"} {
		if codec != tab.p.Encoding {
			srv.GB.Store(true)
			p := tab.p
			p.Encoding = codec
			p, err := z.book.Save(profiles.Draft{Profile: p, Remember: true})
			if err != nil {
				t.Fatal(err)
			}
			z.connect(p, "", tab)
			tab = z.active
			z.wait("switch encoding", func() bool {
				return tab.online() && strings.Contains(tab.term.String(), "终端已就绪")
			})
		}
		term := tab.term
		// Odd columns leave one blank cell when a wide glyph wraps.
		for _, cols := range []int{120, 121} {
			term.Resize(cols, 21)
			z.feed(tab, []byte("\x1b[2J\x1b[H"))
			// Resizing can move the greeting into scrollback. Only examine this paste.
			term.ClearScrollback()
			text := strings.Repeat("中文路径", 8000) + "-OK"
			z.clipboard.s = text
			z.press('V', z.hwnd, cvt.ModCtrl)
			z.wait(codec+" long paste", func() bool { return strings.Contains(term.String(), "-OK") })
			got := term.Text(uv.Pos(0, -term.ScrollbackLen()), uv.Pos(term.Width()-1, term.Height()-1))
			if got != text {
				t.Logf("start=%q end=%q spaces=%d breaks=%d contains=%t", got[:min(len(got), 80)], got[max(0, len(got)-80):], strings.Count(got, " "), strings.Count(got, "\n"), strings.Contains(got, text))
				t.Fatalf("%s paste changed: %d bytes instead of %d, replacement character present=%t", codec, len(got), len(text), strings.ContainsRune(got, '�'))
			}
			t.Logf("%s, %d columns, verified %d UTF-8 bytes", codec, cols, len(got))
		}
	}
}

// Input and drawing messages need to be dispatched before the stream of
// posted data messages has ended. No global keyboard injection is involved.
func TestWorkQueueFairness(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.drain()
	done, keys := 0, 0
	id := tab.id
	block := []byte(strings.Repeat("1234567890 终端\r\n", 128))
	for range 100 {
		z.post(func() { z.feed(tab, block); done++ })
	}
	// The queue is per thread. A character for another window, or one posted
	// to the thread itself, is not a keystroke for this terminal.
	if win.PostMessage(0, win.WM_CHAR, 'X', 0) == 0 {
		t.Fatal("thread message")
	}
	const text = "你好"
	// A helper window or IME can generate unrelated WM_CHAR messages even
	// on the hidden test HWND. Mark both synthetic keystrokes (repeat 1,
	// test scan code 0xfe). Never forward unrelated text into the fixture.
	const testInput = 0xfe0001
	for _, r := range text {
		if win.PostMessage(z.hwnd, win.WM_CHAR, uintptr(r), testInput) == 0 {
			t.Fatal("post input")
		}
	}
	var msg win.MSG
	for done < 100 {
		if z.nextMessage(&msg) <= 0 {
			t.Fatal("message loop")
		}
		if msg.Message == win.WM_CHAR && msg.HWnd == z.hwnd {
			if msg.LParam != testInput {
				continue
			}
			if keys >= 2 || msg.WParam != uintptr([]rune(text)[keys]) {
				t.Fatal("unexpected or reordered terminal input")
			}
			if done > 8 {
				t.Errorf("key starved behind %d blocks", done)
			}
			keys++
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	if keys != 2 || z.active.id != id || !tab.online() || tab.term.ScrollbackLen() != z.prefs.Scrollback {
		t.Fatalf("keys %d, online %v, scrollback %d", keys, tab.online(), tab.term.ScrollbackLen())
	}
	z.wait("echo under output pressure", func() bool { return strings.Contains(tab.term.String(), "你好") })
}
func TestSingleInstance(t *testing.T) {
	if win.FindWindow(wide(appClass), nil) != 0 {
		t.Skip("a user instance is already open")
	}
	z := newStudio(t)
	mutex, err := windows.CreateMutex(nil, false, wide(appMutex))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if err != nil {
		t.Skip("existing instance")
	}
	if err = runDesktop(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	var m win.MSG
	if !win.PeekMessage(&m, z.hwnd, wmShow, wmShow, win.PM_REMOVE) || m.Message != wmShow {
		t.Fatal("second launch did not request restoring first instance")
	}
}
