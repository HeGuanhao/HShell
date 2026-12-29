package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

func TestNewTabConnections(t *testing.T) {
	z := newStudio(t)
	checkEditor := func() {
		t.Helper()
		if z.modal == nil || z.modal.kind != "edit" || z.modal.source != blank() || z.modal.tab != nil || z.value("host") != "" {
			t.Fatal("expected a blank connection without a replacement target")
		}
	}
	z.click("plus", false)
	checkEditor()
	z.click("cancel", false)

	_, first := z.launch()
	z.set("command", "unfinished draft")
	other := blank()
	other.Name, other.Host, other.Group = first.p.Name, "other.invalid", "备用分组"
	if err := z.book.SaveGroup("", other.Group, nil); err != nil {
		t.Fatal(err)
	}
	other, err := z.book.Save(profiles.Draft{Profile: other})
	if err != nil {
		t.Fatal(err)
	}
	z.click("plus", false)
	if z.modal == nil || z.modal.kind != "open-tab" || z.fieldsHandle("lookup") == 0 {
		t.Fatal("missing saved connections picker")
	}
	z.click("new-row", false)
	checkEditor()
	z.click("cancel", false)
	if z.active != first || z.value("command") != "unfinished draft" {
		t.Fatal("new address changed the current session")
	}

	z.click("plus", false)
	z.set("lookup", other.Group)
	z.render()
	z.press(win.VK_RETURN, z.fieldsHandle("lookup"), 0)
	if z.modal == nil || z.modal.kind != "credential" || z.modal.source.ID != other.ID || z.modal.tab != nil || len(z.tabs) != 1 {
		t.Fatal("unremembered connection did not use the normal password prompt")
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	z.click("plus", false)
	z.click("profile-"+first.p.ID, false)
	second := z.active
	if second == nil || second == first || second.p.ID != first.p.ID || len(z.tabs) != 2 || z.modal != nil {
		t.Fatal("single click did not open the saved profile in a new tab")
	}
	z.wait("second session", func() bool { return second.online() && z.files.list.Path != "" })
	z.click("tab"+first.id, false)
	if !first.online() || !second.online() || z.value("command") != "unfinished draft" {
		t.Fatal("opening another session lost the original tab or draft")
	}
	z.press('N', z.hwnd, cvt.ModCtrl|cvt.ModShift)
	checkEditor()
}

func TestNewTabRecentOrder(t *testing.T) {
	z := newStudio(t)
	server, first := z.launch()
	save := func(name string) profiles.Profile {
		t.Helper()
		p := first.p
		p.ID, p.Name = "", name
		saved, err := z.book.Save(profiles.Draft{Profile: p, Remember: true, Secret: server.Password})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	unused := save("A · 尚未使用")
	next := save("生产环境 · Linux")
	checkRows := func(want ...string) {
		t.Helper()
		z.render()
		var got []string
		for _, area := range z.areas {
			if id, ok := strings.CutPrefix(area.id, "profile-"); ok {
				got = append(got, id)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("visible profiles %v, want %v", got, want)
		}
	}
	z.click("plus", false)
	checkRows(first.p.ID, unused.ID, next.ID)
	z.click("profile-"+next.ID, false)
	z.wait("newest connection", func() bool { return z.active.online() && z.active.p.ID == next.ID })
	z.click("plus", false)
	checkRows(next.ID, first.p.ID, unused.ID)
	z.snap("new-tab")
	z.set("lookup", "linux")
	checkRows(next.ID, first.p.ID)
	z.set("lookup", "no such profile")
	checkRows()
	z.press(win.VK_RETURN, z.fieldsHandle("lookup"), 0)
	if z.modal == nil || z.modal.kind != "open-tab" || len(z.tabs) != 2 {
		t.Fatal("empty search opened a different connection")
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	z.click("plus", false)
	checkRows(next.ID, first.p.ID, unused.ID)
}

func TestNewTabScrollAndSearch(t *testing.T) {
	z := newStudio(t)
	for i := range 10 {
		p := blank()
		p.Host = fmt.Sprintf("host-%02d.invalid", i)
		if _, err := z.book.Save(profiles.Draft{Profile: p}); err != nil {
			t.Fatal(err)
		}
	}
	z.dimensions(860, 530, 192)
	z.click("plus", false)
	z.wheel(z.loc.book.x+20, z.loc.book.y+15, -1200)
	z.render()
	if z.modal == nil || z.modal.top == 0 {
		t.Fatal("the list did not scroll")
	}
	last := z.profiles[len(z.profiles)-1]
	for _, area := range z.areas {
		if area.rect.cut(z.loc.modal) != area.rect {
			t.Fatalf("picker control %q outside the dialog", area.id)
		}
	}
	z.click("profile-"+last.ID, false)
	if z.modal == nil || z.modal.kind != "credential" || z.modal.source.ID != last.ID {
		t.Fatal("last profile is not reachable")
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	z.click("plus", false)
	z.wheel(z.loc.book.x+20, z.loc.book.y+15, -120)
	z.set("lookup", "host-00")
	z.render()
	z.press(win.VK_RETURN, z.fieldsHandle("lookup"), 0)
	if z.modal == nil || z.modal.kind != "credential" || z.modal.source.ID != z.profiles[0].ID {
		t.Fatal("filter did not reset the scrolled list")
	}
}
