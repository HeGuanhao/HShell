package main

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
)

func (a *desktop) fileProperties(e remote.Entry) {
	if !a.active.online() {
		return
	}
	a.display(&popup{kind: "properties", title: "文件属性", icon: fileSymbol(e), entry: e, tab: a.active, dir: a.files.list.Path}, "notices")
}

func fileDetails(d *popup) string {
	e := d.entry
	lines := []string{"服务器    " + login(d.tab.p), "完整路径  " + path.Join(d.dir, e.Name), "类型      " + fileType(e)}
	if e.Kind != "dir" {
		lines = append(lines, fmt.Sprintf("大小      %s（%d 字节）", pretty(e.Size), e.Size))
	}
	lines = append(lines, "修改时间  "+when(e.Modified), fmt.Sprintf("权限      %s  (%03o)", e.Mode, e.Perm), "用户 / 组 "+e.Owner)
	return strings.Join(lines, "\r\n")
}

func (a *desktop) permissions(e remote.Entry) {
	if !a.active.online() || !e.SafeTarget(a.files.list.Path) || a.files.loading {
		return
	}
	a.display(&popup{kind: "permissions", title: "文件权限", icon: "LockKeyhole", entry: e, tab: a.active, dir: a.files.list.Path, perm: e.Perm}, "mode")
}

func parsePermissions(s string) (uint32, bool) {
	if len(s) != 3 {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 8, 9)
	return uint32(n), err == nil
}

func (a *desktop) drawPermissions(r rect, d *popup) {
	c := &a.c
	target := login(d.tab.p) + "   " + path.Join(d.dir, d.entry.Name)
	c.text(rect{r.x, r.y, r.w, 24}, target, 12, mono, label, left)
	a.area("permission-path", rect{r.x, r.y, r.w, 24}, target, nil)
	box := rect{r.x, r.y + 36, r.w, 151}
	c.box(box, rail, border, 6)
	for j, s := range []string{"读取 r", "写入 w", "执行 x"} {
		c.text(rect{r.x + 147 + j*106, box.y + 5, 93, 26}, s, 13, normal, label, center)
	}
	for i, name := range []string{"所有者", "用户组", "其他用户"} {
		y := box.y + 34 + i*36
		c.text(rect{box.x + 16, y, 110, 34}, name, 13, normal, textColor, left)
		for j := 0; j < 3; j++ {
			bit := uint32(1) << (8 - i*3 - j)
			b := rect{r.x + 147 + j*106, y, 93, 34}
			id := fmt.Sprintf("perm-%d-%d", i, j)
			edge, fill := hint, white
			if a.hot == id {
				edge = blue
			}
			if d.perm&bit != 0 {
				edge, fill = blue, blue
			}
			square := rect{b.x + 38, b.y + 9, 16, 16}
			c.box(square, fill, edge, 3)
			if d.perm&bit != 0 {
				c.symbol(square.pad(1, 1), "Check", white)
			}
			if !d.busy {
				a.area(id, b, name+" · "+[]string{"读取", "写入", "执行"}[j], func() {
					d.perm ^= bit
					a.set("mode", fmt.Sprintf("%03o", d.perm))
					a.invalidate()
				})
			}
		}
	}
	a.lineField(rect{r.x, r.y + 202, 120, 58}, "mode", "八进制权限", fmt.Sprintf("%03o", d.entry.Perm), "例如 644", false)
	c.text(rect{r.x + 142, r.y + 221, r.w - 142, 31}, fmt.Sprintf("原权限  %03o    %s", d.entry.Perm, d.entry.Mode), 13, mono, label, left)
	msg, tint := "仅修改选中项，不递归处理子目录和文件。", dim
	if _, ok := parsePermissions(a.value("mode")); !ok {
		msg, tint = "请输入三位八进制数字，每位范围为 0 至 7。", red
	}
	c.text(rect{r.x, r.y + 267, r.w, 24}, msg, 12, normal, tint, left)
}

func (a *desktop) applyPermissions(d *popup) {
	if d != a.modal || d.busy || d.kind != "permissions" {
		return
	}
	mode, ok := parsePermissions(a.value("mode"))
	if !ok || mode == d.entry.Perm {
		return
	}
	if !d.tab.online() || d.tab != a.active || d.dir != a.files.list.Path {
		a.problem(diag.Stale, "会话或目录已变化，请重新选择")
		return
	}
	d.busy = true
	a.invalidate()
	go func() {
		err := a.remote.Chmod(d.tab.id, d.dir, d.entry, mode)
		a.post(func() {
			if a.modal != d {
				return
			}
			d.busy = false
			if err != nil {
				a.warn(err)
				a.invalidate()
				return
			}
			a.dismiss()
			a.toast(fmt.Sprintf("权限已修改为 %03o · %s", mode, d.entry.Name), false)
			if a.active == d.tab && a.files.list.Path == d.dir {
				a.reloadFiles()
			}
		})
	}()
}
