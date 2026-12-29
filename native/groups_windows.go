package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/profiles"
)

// Old versions allowed free-form names, even ones that now label filters.
func groupLabel(name string) string {
	switch name {
	case "":
		return "未分组"
	case "未分组", "全部连接":
		return name + "（旧分组）"
	}
	return name
}

func groupMenuLabel(name string) string {
	return strings.ReplaceAll(groupLabel(name), "&", "&&")
}

func (a *desktop) managerParent() *popup {
	if d := a.modal; d != nil && d.kind == "manager" {
		d.lookup = a.value("lookup")
		return d
	}
	return nil
}

func (d *popup) showGroup(name string, filtered bool) {
	d.groupFilter, d.onlyGroup = name, filtered
	d.top = 0
	clear(d.selectedProfiles)
}

func (d *popup) selectedIDs() []string {
	return slices.Collect(maps.Keys(d.selectedProfiles))
}

func (a *desktop) drawGroupSelect(r rect, d *popup) {
	options := []string{"未分组"}
	for _, name := range d.groupNames {
		options = append(options, groupMenuLabel(name))
	}
	title := "分组（可选）"
	if len(d.groupNames) == 0 {
		title = "分组（可在连接管理中新建）"
	}
	a.selectBox(r, "group", title, groupLabel(d.source.Group), options, func(i int) {
		name := ""
		if i > 0 {
			name = d.groupNames[i-1]
		}
		a.set("group", name)
	})
}

func (a *desktop) bookSearch(r rect, d *popup) {
	a.c.box(r, white, border, 5)
	a.c.symbol(rect{r.x + 10, r.y + 9, 16, 16}, "Search", dim)
	a.field("lookup", rect{r.x + 35, r.y + 7, r.w - 44, 21}, d.lookup, "查找名称、主机、用户名或分组", textColor, white, normal, 13, false)
}

func (a *desktop) drawGroupRail(r rect, d *popup) {
	c := &a.c
	c.fill(r, rail)
	c.fill(rect{r.right() - 1, r.y, 1, r.h}, border)
	a.loc.groupList = r
	a.button("group-new", rect{r.x + 13, r.y + 14, r.w - 26, 34}, "新建分组", "FolderPlus", false, func() { a.editConnectionGroup("") })
	counts := make(map[string]int, len(d.groupNames))
	for _, p := range a.profiles {
		counts[p.Group]++
	}
	y := r.y + 61
	item := func(id, title, name, icon string, n int, filter bool) {
		cell := rect{r.x + 8, y, r.w - 16, 34}
		fg, tint, style := textColor, dim, normal
		if d.onlyGroup == filter && d.groupFilter == name {
			fg, tint, style = blue, blue, bold
			c.box(cell, lightPanels.selected, lightPanels.selected, 6)
		} else if a.hot == id {
			c.box(cell, lightPanels.toolHover, lightPanels.toolHover, 6)
		}
		c.symbol(rect{cell.x + 9, y + 9, 16, 16}, icon, tint)
		c.text(rect{cell.x + 33, y, cell.w - 73, 34}, title, 13, style, fg, left)
		c.text(rect{cell.right() - 39, y, 29, 34}, strconv.Itoa(n), 12, normal, tint, right)
		a.area(id, cell, title, func() {
			d.showGroup(name, filter)
			a.set("lookup", "")
			a.invalidate()
		})
		y += 38
	}
	item("groups-all", "全部连接", "", "Layers3", len(a.profiles), false)
	item("groups-unassigned", "未分组", "", "Server", counts[""], true)
	c.fill(rect{r.x + 14, y + 5, r.w - 28, 1}, border)
	c.text(rect{r.x + 17, y + 9, r.w - 32, 31}, "我的分组", 12, normal, dim, left)
	y += 43
	box := rect{r.x, y, r.w - 2, r.bottom() - y - 8}
	if len(d.groupNames) == 0 {
		c.text(rect{r.x + 17, y, r.w - 28, 28}, "还没有分组", 12, normal, dim, left)
		return
	}
	visible := max(1, box.h/38)
	d.groupTop = clamp(d.groupTop, 0, len(d.groupNames)-visible)
	for i := d.groupTop; i < min(len(d.groupNames), d.groupTop+visible); i++ {
		name := d.groupNames[i]
		icon := "Folder"
		if d.groupFilter == name {
			icon = "FolderOpen"
		}
		item("group-row-"+name, groupLabel(name), name, icon, counts[name], true)
	}
	a.scrollMark(box, len(d.groupNames), visible, d.groupTop, lightPanels.thumb)
}

func (a *desktop) editConnectionGroup(name string) {
	parent := a.managerParent()
	if parent == nil {
		return
	}
	d := &popup{kind: "group-edit", title: "新建分组", icon: "FolderPlus", parent: parent, old: name, selectedProfiles: make(map[string]bool)}
	if name == "" {
		maps.Copy(d.selectedProfiles, parent.selectedProfiles)
	} else {
		d.title, d.icon = "管理分组", "FolderOpen"
		for _, p := range a.profiles {
			if p.Group == name {
				d.selectedProfiles[p.ID] = true
			}
		}
	}
	a.display(d, "name")
}

func (a *desktop) showSavedGroup(name, msg string) {
	a.manager()
	d := a.modal
	d.showGroup(name, true)
	d.groupTop = max(0, slices.Index(d.groupNames, name)-2)
	a.toast(msg, false)
}

func (a *desktop) saveConnectionGroup(d *popup) {
	name := strings.TrimSpace(a.value("name"))
	if err := a.book.SaveGroup(d.old, name, d.selectedIDs()); err != nil {
		a.warn(err)
		a.focus("name")
		return
	}
	a.showSavedGroup(name, fmt.Sprintf("分组已保存，共 %d 条连接", len(d.selectedProfiles)))
}

func (a *desktop) deleteConnectionGroup(d *popup) {
	if d.old == "" || !a.confirm("删除分组", "确定删除分组「"+d.old+"」吗？\n\n组内连接会移至「未分组」，保留连接配置和已保存的凭据。") {
		return
	}
	if err := a.book.DeleteGroup(d.old); err != nil {
		a.warn(err)
		return
	}
	a.showSavedGroup("", "分组已删除，组内连接已保留")
}

func (a *desktop) moveGroupItems(d *popup, ids []string) []menuItem {
	var items []menuItem
	for _, name := range append([]string{""}, d.groupNames...) {
		items = append(items, menuAction(groupMenuLabel(name), func() {
			if a.modal != d {
				return
			}
			if err := a.book.MoveToGroup(ids, name); err != nil {
				a.warn(err)
				return
			}
			a.showSavedGroup(name, fmt.Sprintf("已移动 %d 条连接", len(ids)))
		}))
	}
	return append(items, menuItem{}, menuAction("新建分组…", func() {
		if a.modal != d {
			return
		}
		a.editConnectionGroup("")
		clear(a.modal.selectedProfiles)
		for _, id := range ids {
			a.modal.selectedProfiles[id] = true
		}
	}))
}

// Selections use saved IDs so sorting or searching cannot redirect a move.
func (a *desktop) profileCheck(r rect, d *popup, p profiles.Profile) {
	id := "select-profile-" + p.ID
	a.bookCheck(r, id, "选择 "+p.Name, d.selectedProfiles[p.ID], false, func() {
		if d.selectedProfiles[p.ID] {
			delete(d.selectedProfiles, p.ID)
		} else {
			d.selectedProfiles[p.ID] = true
		}
		a.invalidate()
	})
}

func (a *desktop) profileCheckAll(r rect, d *popup, rows []profiles.Profile) {
	chosen := 0
	for _, p := range rows {
		if d.selectedProfiles[p.ID] {
			chosen++
		}
	}
	all := chosen == len(rows) && chosen != 0
	a.bookCheck(r, "select-profiles", "全选或取消选择当前筛选结果", all, chosen > 0 && !all, func() {
		for _, p := range rows {
			if all {
				delete(d.selectedProfiles, p.ID)
			} else {
				d.selectedProfiles[p.ID] = true
			}
		}
		a.invalidate()
	})
}

func (a *desktop) bookCheck(r rect, id, tip string, checked, partial bool, click func()) {
	box := rect{r.x + 5, r.y + (r.h-15)/2, 15, 15}
	if checked || partial {
		a.c.box(box, blue, blue, 3)
		if partial {
			a.c.fill(rect{box.x + 3, box.y + 7, 9, 2}, white)
		} else {
			a.c.symbol(box.pad(1, 1), "Check", white)
		}
	} else {
		edge := hint
		if a.hot == id {
			edge = blue
		}
		a.c.box(box, white, edge, 3)
	}
	a.area(id, r, tip, click)
}

func (a *desktop) drawGroupEditor(r rect, d *popup) {
	c := &a.c
	a.lineField(rect{r.x, r.y, r.w, 54}, "name", "分组名称", d.old, "例如 开发环境", false)
	y := r.y + 67
	c.text(rect{r.x, y, r.w - 312, 32}, fmt.Sprintf("已有连接   ·   已选 %d 条", len(d.selectedProfiles)), 13, bold, textColor, left)
	a.bookSearch(rect{r.right() - 302, y, 302, 34}, d)
	y += 45
	box := rect{r.x, y, r.w, r.bottom() - y - 29}
	c.box(box, white, border, 5)
	c.fill(rect{box.x + 1, y + 1, box.w - 2, 31}, panel)
	rows := a.filteredProfiles()
	a.profileCheckAll(rect{box.x + 7, y, 25, 32}, d, rows)
	name, host, group := box.x+41, box.x+box.w/3, box.x+box.w*3/4
	c.text(rect{name, y, host - name - 4, 32}, "连接名称", 12, normal, dim, left)
	c.text(rect{host, y, group - host - 4, 32}, "登录地址", 12, normal, dim, left)
	c.text(rect{group, y, box.right() - group - 10, 32}, "当前分组", 12, normal, dim, left)
	y += 32
	list := rect{box.x + 1, y, box.w - 2, box.bottom() - y - 1}
	a.loc.book = list
	visible := max(1, list.h/38)
	d.top = clamp(d.top, 0, len(rows)-visible)
	for i := d.top; i < min(len(rows), d.top+visible); i++ {
		p := rows[i]
		row := rect{list.x, y, list.w, 38}
		if d.selectedProfiles[p.ID] {
			c.fill(row, pale)
		} else if a.hot == "select-profile-"+p.ID {
			c.fill(row, lightPanels.hover)
		}
		c.fill(rect{row.x, row.bottom() - 1, row.w, 1}, faint)
		a.profileCheck(rect{box.x + 7, y, box.w - 12, 38}, d, p)
		c.text(rect{name, y, host - name - 9, 38}, p.Name, 13, normal, textColor, left)
		c.text(rect{host, y, group - host - 8, 38}, login(p), 12, mono, label, left)
		c.text(rect{group, y, box.right() - group - 12, 38}, groupLabel(p.Group), 12, normal, dim, left)
		y += 38
	}
	if len(rows) == 0 {
		msg := "没有匹配的连接"
		if len(a.profiles) == 0 {
			msg = "暂时没有连接，可以先创建空组"
		}
		c.text(list, msg, 13, normal, dim, center)
	}
	a.scrollMark(list, len(rows), visible, d.top, lightPanels.thumb)
	msg := "每条连接只属于一个组。勾选后移入本组，也可以直接创建空组。"
	if d.old != "" {
		msg = "勾选后移入本组。取消勾选本组的连接后，它会回到「未分组」。"
	}
	c.text(rect{r.x, box.bottom() + 3, r.w, 26}, msg, 12, normal, dim, left)
}
