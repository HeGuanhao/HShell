package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

func TestConnectionGroupManager(t *testing.T) {
	z := newStudio(t)
	z.manager()
	z.render()
	z.click("group-new", false)
	z.set("name", "运维 & 测试")
	z.click("apply", false)
	if len(z.profiles) != 0 || z.modal.groupFilter != "运维 & 测试" {
		t.Fatal("cannot create empty group", z.notice)
	}
	z.click("new-row", false)
	if z.fieldsHandle("group") != 0 || z.connectionDraft(z.modal).Profile.Group != "" || !slices.Equal(z.modal.groupNames, []string{"运维 & 测试"}) {
		t.Fatal("new profile should have an optional, selection-only group")
	}
	z.snap("profile-group-select")
	z.set("name", "测试服务器")
	z.set("host", "qa.example.invalid")
	z.click("save", false)
	if z.modal.kind != "manager" || len(z.profiles) != 1 || z.profiles[0].Group != "" || len(z.filteredProfiles()) != 1 {
		t.Fatal("optional group was not empty")
	}
	unassigned := z.profiles[0]
	for i, name := range []string{"开发环境 · API", "开发环境 · 数据库", "生产环境 · Web", "测试环境 · Web"} {
		p := blank()
		p.Name, p.Host = name, fmt.Sprintf("node-%02d.example.invalid", i+1)
		if _, err := z.book.Save(profiles.Draft{Profile: p}); err != nil {
			t.Fatal(err)
		}
	}
	z.manager()
	z.render()
	z.set("lookup", "开发环境")
	z.click("select-profiles", false)
	if len(z.modal.selectedProfiles) != 2 {
		t.Fatal("select all ignored the filter")
	}
	z.press(win.VK_RETURN, z.fieldsHandle("lookup"), 0)
	if z.modal.kind != "manager" || len(z.tabs) != 0 {
		t.Fatal("enter connected while selecting")
	}
	z.click("group-new", false)
	z.set("name", "运维 & 测试")
	z.click("apply", false)
	if z.modal.kind != "group-edit" || !z.badNotice || len(z.modal.selectedProfiles) != 2 {
		t.Fatal("duplicate group lost selection")
	}
	z.click("cancel", false)
	if z.value("lookup") != "开发环境" || len(z.modal.selectedProfiles) != 2 {
		t.Fatal("cancel lost the previous selection or search")
	}
	z.click("group-new", false)
	z.set("name", "开发环境")
	z.snap("group-new")
	z.click("apply", false)
	if !z.modal.onlyGroup || z.modal.groupFilter != "开发环境" || len(z.filteredProfiles()) != 2 {
		t.Fatal("could not group search results", z.notice)
	}
	z.notice = ""
	z.snap("group-filtered")
	z.click("group-edit", false)
	z.set("name", "研发一组")
	z.set("lookup", "qa.example")
	z.click("select-profile-"+unassigned.ID, false)
	z.click("apply", false)
	if z.modal.groupFilter != "研发一组" || len(z.filteredProfiles()) != 3 {
		t.Fatal("rename or filtered membership lost", z.notice)
	}
	z.click("group-edit", false)
	z.click("select-profile-"+unassigned.ID, false)
	z.click("apply", false)
	z.click("groups-unassigned", false)
	if !slices.Contains(z.filteredProfiles(), unassigned) || len(z.filteredProfiles()) != 3 {
		t.Fatal("uncheck did not restore ungrouped")
	}
	z.click("groups-all", false)
	z.set("lookup", "Web")
	z.click("select-profiles", false)
	z.set("lookup", "")
	z.notice = ""
	z.snap("group-list")
	items := z.moveGroupItems(z.modal, z.modal.selectedIDs())
	if items[2].title != "运维 && 测试" {
		t.Fatal("menu labels for names with &", items[2].title)
	}
	items[2].do()
	z.render()
	if len(z.filteredProfiles()) != 2 || z.modal.groupFilter != "运维 & 测试" {
		t.Fatal("multi-profile move failed")
	}
	id := z.filteredProfiles()[0].ID
	z.click("profile-"+id+"-edit", false)
	if z.connectionDraft(z.modal).Profile.Group != "运维 & 测试" {
		t.Fatal("editing cleared a group")
	}
	z.set("group", "")
	z.click("save", false)
	if !z.modal.onlyGroup || z.modal.groupFilter != "" || len(z.filteredProfiles()) != 2 {
		t.Fatal("clear in editor", z.notice)
	}
	z.click("group-row-研发一组", false)
	z.click("select-profiles", false)
	z.moveGroupItems(z.modal, z.modal.selectedIDs())[0].do()
	z.render()
	if len(z.filteredProfiles()) != 4 || len(z.book.Groups()) != 2 {
		t.Fatal("move to unassigned removed group")
	}
}

func TestConnectionGroupsScrollAndScale(t *testing.T) {
	z := newStudio(t)
	for n := range 18 {
		name := fmt.Sprintf("环境 %02d", n)
		if err := z.book.SaveGroup("", name, nil); err != nil {
			t.Fatal(err)
		}
		p := blank()
		p.Host, p.Group = fmt.Sprintf("db-%02d.example.invalid", n), name
		if _, err := z.book.Save(profiles.Draft{Profile: p}); err != nil {
			t.Fatal(err)
		}
	}
	z.dimensions(840, 540, 144)
	z.manager()
	z.render()
	z.wheel(z.loc.groupList.x+4, z.loc.groupList.y+24, -1200)
	z.render()
	if z.modal.groupTop < 1 || z.modal.top != 0 {
		t.Fatal("left and right scrolling not independent")
	}
	z.click("group-row-环境 17", false)
	z.snap("group-narrow")
	if len(z.filteredProfiles()) != 1 {
		t.Fatal("wrong group selected")
	}
	z.click("group-edit", false)
	z.wheel(z.loc.book.x+15, z.loc.book.y+22, -1200)
	z.render()
	if z.modal.top < 1 {
		t.Fatal("members did not scroll")
	}
	z.snap("group-edit")
	z.click("cancel", false)
	if z.modal.groupFilter != "环境 17" || z.modal.groupTop < 1 {
		t.Fatal("cancel lost active group")
	}
	z.click("groups-all", false)
	z.wheel(z.loc.book.x+15, z.loc.book.y+22, -1200)
	z.render()
	if z.modal.top < 1 {
		t.Fatal("list scroll lost")
	}
	z.click("select-profiles", false)
	if len(z.modal.selectedProfiles) != 18 {
		t.Fatal("missing rows beyond the viewport")
	}
	z.click("clear-profiles", false)
	if len(z.modal.selectedProfiles) != 0 {
		t.Fatal("clear selections")
	}
}
