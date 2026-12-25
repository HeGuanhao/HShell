package main

import (
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

func (z *studio) showActions(tab *sessionTab) {
	z.t.Helper()
	z.render()
	for _, area := range z.areas {
		if area.tab != tab {
			continue
		}
		x, y := area.x+area.w/2, area.y+area.h/2
		z.pointer(win.WM_MOUSEMOVE, x, y)
		if z.tabMenu.target != nil {
			z.t.Fatal("actions opened before hover notification")
		}
		point := uintptr(z.c.px(x)) | (uintptr(z.c.px(y)) << 16)
		win.SendMessage(z.hwnd, win.WM_MOUSEHOVER, 0, point)
		z.render()
		if z.tabMenu.target != tab {
			z.t.Fatal("hover did not target this tab")
		}
		z.pointer(win.WM_MOUSEMOVE, x, area.bottom()+1)
		if z.tabMenu.target != tab {
			z.t.Fatal("gap between tab and menu")
		}
		return
	}
	z.t.Fatal("no tab to hover")
}

func (z *studio) chooseAction(tab *sessionTab, which tabAction) {
	z.t.Helper()
	z.showActions(tab)
	r := z.tabMenu.items[which].rect
	x, y := r.x+r.w/2, r.y+r.h/2
	z.pointer(win.WM_MOUSEMOVE, x, y)
	z.pointer(win.WM_LBUTTONDOWN, x, y)
	z.pointer(win.WM_LBUTTONUP, x, y)
	z.render()
	if z.tabMenu.target != nil {
		z.t.Fatal("menu stayed open after action")
	}
}

func TestTabHover(t *testing.T) {
	z := newStudio(t)
	_, t1 := z.launch()
	z.notice = ""
	for _, dpi := range []int{96, 120, 144, 168} {
		z.dimensions(870, 568, dpi)
		z.showActions(t1)
		m := &z.tabMenu
		r := m.frame.rect
		if r.x < z.loc.term.x || r.right() > z.w || r.y != m.anchor.bottom() {
			t.Fatalf("bad geometry at %d", dpi)
		}
		for i, cmd := range tabCommands {
			item := m.items[i]
			if z.hit(item.x+1, item.y+1).id != cmd.id || !r.in(item.right()-1, item.bottom()-1) {
				t.Errorf("bad %s bounds", cmd.id)
			}
		}
		z.clipboard.s = "do-not-paste"
		z.pointer(win.WM_RBUTTONUP, r.x+1, r.y+2)
		if !z.press(win.VK_ESCAPE, z.hwnd, 0) || m.target != nil {
			t.Fatal("Escape leaked to remote")
		}
		z.showActions(t1)
		z.pointer(win.WM_MOUSEMOVE, r.x+2, r.bottom()+2)
		if m.target != nil {
			t.Fatal("did not hide")
		}
		z.showActions(t1)
		win.SendMessage(z.hwnd, win.WM_MOUSELEAVE, 0, 0)
		if m.target != nil {
			t.Fatal("did not leave client")
		}
	}
	z.dimensions(1364, 821, 96)
	z.showActions(t1)
	z.visibility(false)
	if z.tabMenu.target != nil {
		t.Fatal("tray preserved menu")
	}
	z.visibility(true)
	z.dimensions(1364, 821, 96)
	z.chooseAction(t1, disconnectTab)
	z.submitDialog(true)
	if z.modal == nil || !t1.online() {
		t.Fatal("implicit disconnect")
	}
	z.click("cancel", false)
	if z.modal != nil || !t1.online() {
		t.Fatal("cancel did not keep connection")
	}
	z.chooseAction(t1, disconnectTab)
	z.click("apply", false)
	z.wait("disconnected", func() bool { return t1.state == "closed" })
	if len(z.tabs) != 1 || z.active != t1 || !strings.Contains(t1.term.String(), "终端已就绪") || strings.Contains(t1.term.String(), "do-not-paste") {
		t.Fatal("disconnect did not preserve original tab and transcript")
	}
	z.chooseAction(t1, disconnectTab)
	if z.modal != nil {
		t.Fatal("disconnect on closed session")
	}
	z.chooseAction(t1, reconnectTab)
	z.wait("restarted", func() bool { return z.active != t1 && z.active.online() && z.files.list.Path != "" })
	if len(z.tabs) != 1 || z.active.p.ID != t1.p.ID {
		t.Fatal("created an extra tab")
	}
}

func TestTabReconnectAll(t *testing.T) {
	z := newStudio(t)
	_, one := z.launch()
	z.reconnectCopy(one)
	two := z.active
	z.wait("two", func() bool { return two.online() && z.files.list.Path != "" })
	z.render()
	z.set("command", "未发送草稿")
	z.chooseAction(one, reconnectTab)
	if z.modal == nil || z.modal.tab != one || z.active != two {
		t.Fatal("wrong tab prompt")
	}
	z.click("apply", false)
	z.wait("background", func() bool { return z.tabs[0] != one && z.tabs[0].online() && z.remote.Count() == 2 })
	if z.active != two || z.value("command") != "未发送草稿" {
		t.Fatal("background stole focus or draft")
	}
	one = z.tabs[0]
	z.chooseAction(one, disconnectTab)
	z.click("apply", false)
	z.wait("offline", func() bool { return one.state == "closed" })
	extra := one.p
	extra.ID = ""
	extra.Host = "unused.invalid"
	if _, err := z.book.Save(profiles.Draft{Profile: extra}); err != nil {
		t.Fatal(err)
	}
	z.profiles = z.book.List()
	z.chooseAction(one, reconnectAll)
	z.click("cancel", false)
	if z.active != two || one.online() == true || z.tabs[0] != one {
		t.Fatal("batch cancel changed a tab")
	}
	z.chooseAction(one, reconnectAll)
	z.click("apply", false)
	z.wait("all", func() bool {
		return z.tabs[0].online() && z.tabs[1].online() && z.remote.Count() == 2 && z.files.list.Path != ""
	})
	if len(z.tabs) != 2 || z.active != z.tabs[1] || z.tabs[0] == one || z.tabs[1] == two || z.value("command") != "" {
		t.Fatal("batch changed order, focus or created new tabs")
	}
	z.activate(nil)
	one, two = z.tabs[0], z.tabs[1]
	z.chooseAction(one, reconnectAll)
	z.click("apply", false)
	z.wait("home all", func() bool { return z.tabs[0].online() && z.tabs[1].online() && z.remote.Count() == 2 })
	if z.active != nil || z.tabs[0] == one || z.tabs[1] == two {
		t.Fatal("batch stole home")
	}
	if err := z.book.Delete(z.tabs[0].p.ID); err != nil {
		t.Fatal(err)
	}
	z.profiles = z.book.List()
	one, two = z.tabs[0], z.tabs[1]
	z.chooseAction(one, reconnectAll)
	z.click("apply", false)
	if !one.online() || !two.online() || z.tabs[0] != one || z.tabs[1] != two {
		t.Fatal("sessions with deleted profiles were closed")
	}
}

func TestBatchCredentials(t *testing.T) {
	z := newStudio(t)
	s, one := z.launch()
	z.reconnectCopy(one)
	two := z.active
	z.wait("two", func() bool { return two.online() && z.files.list.Path != "" })
	if _, e := z.book.Save(profiles.Draft{Profile: one.p, Remember: false}); e != nil {
		t.Fatal(e)
	}
	z.profiles = z.book.List()
	z.chooseAction(one, reconnectAll)
	z.click("apply", false)
	if d := z.modal; d == nil || d.kind != "credential" || d.tab != one || !one.online() || !two.online() {
		t.Fatal("credential prompt ordering")
	}
	z.set("secret", s.Password)
	z.click("apply", false)
	if d := z.modal; d == nil || d.kind != "credential" || d.tab != two || z.value("secret") != "" {
		t.Fatal("credential reused")
	}
	z.click("cancel", false)
	z.wait("first", func() bool { return z.tabs[0] != one && z.tabs[0].online() && z.remote.Count() == 2 })
	if !two.online() || z.active != two || z.modal != nil {
		t.Fatal("cancelled prompt should leave original session active")
	}
}
