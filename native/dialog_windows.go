package main

import (
	_ "embed"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

//go:embed assets/THIRD_PARTY_NOTICES.txt
var notices string

type authQuestion struct {
	id string
	q  remote.Question
}

type popup struct {
	neverIdle                            bool
	checkedMetrics                       [metricCount]bool
	testID                               string
	treeDelete                           bool
	demoSize                             int
	parent                               *popup
	demo                                 *sessionTab
	question                             authQuestion
	action                               tabAction
	kind, title, icon                    string
	source                               profiles.Profile
	tab                                  *sessionTab
	auth, encoding, lookup               string
	remember, showSecret, verified, busy bool
	top                                  int
	prefs                                preferences
	groupNames                           []string
	groupFilter                          string
	onlyGroup                            bool
	groupTop                             int
	selectedProfiles                     map[string]bool
	challenge                            challenge
	old, dir                             string
	entry                                remote.Entry
	newFile                              bool
	doc                                  *remote.Document
	editText                             bool
	localCopy                            string
	perm                                 uint32
}

func blank() profiles.Profile {
	return profiles.Profile{Host: "", User: "root", Port: 22, Encoding: "utf-8", Auth: "password"}
}
func (a *desktop) display(d *popup, focus string) {
	a.dismissTabMenu()
	a.resetPointer()
	a.clearModalFields()
	a.modal = d
	a.focusNext = focus
	a.notice = ""
	a.invalidate()
}
func (a *desktop) dismiss() {
	if a.modal == nil {
		return
	}
	a.resetPointer()
	a.clearModalFields()
	a.modal = nil
	a.focusNext = "terminal"
	a.invalidate()
}
func (a *desktop) dismissOrBack() {
	if a.modal == nil {
		return
	}
	if a.modal.testID != "" {
		a.remote.Stop(a.modal.testID)
		a.finishTest()
		a.toast("已取消连接测试", false)
		return
	}
	if a.unsavedDocument() && !a.modal.busy && !a.confirm("放弃修改", "当前文件有尚未保存的修改，确定放弃并关闭吗？") {
		return
	}
	if a.modal.busy && (a.modal.kind == "delete-file" || a.modal.kind == "permissions" || a.modal.doc != nil || a.modal.kind == "name") {
		return
	}
	if a.modal.kind == "question" {
		a.respond(false)
		return
	}
	if a.modal.kind == "trust" {
		a.answer(false)
		return
	}
	if (a.modal.kind == "appearance" || a.modal.kind == "sounds" || a.modal.kind == "idle-timeout") && a.modal.parent != nil {
		a.display(a.modal.parent, "terminal")
		return
	}
	if a.modal.kind == "history" {
		a.about()
		return
	}
	if a.modal.kind == "notices" {
		a.shortcuts()
		return
	}
	if parent := a.modal.parent; parent != nil && parent.kind == "manager" {
		a.display(parent, "lookup")
		return
	}
	a.dismiss()
}
func (a *desktop) editor(p profiles.Profile, t *sessionTab) {
	name, icon, focus := "新建连接", "SquarePlus", "host"
	if p.ID != "" {
		name, icon = "编辑连接", "SquarePen"
	} else if p.Host != "" {
		focus = "secret"
	}
	d := &popup{kind: "edit", title: name, icon: icon, source: p, tab: t, auth: p.Auth, encoding: p.Encoding,
		remember: p.ID == "" || p.Remembered, groupNames: a.book.Groups(), parent: a.managerParent()}
	a.display(d, focus)
}
func (a *desktop) newConnection() { a.editor(blank(), nil) }
func (a *desktop) credential(p profiles.Profile, t *sessionTab) {
	title := "输入登录密码"
	if p.Auth == "key" {
		title = "输入私钥口令"
	}
	a.display(&popup{kind: "credential", title: title, icon: "KeyRound", source: p, tab: t}, "secret")
}
func (a *desktop) fileName(from string) {
	if !a.active.online() || a.files.list.Path == "" {
		return
	}
	title, icon := "重命名", "SquarePen"
	if from == "" {
		title, icon = "新建文件夹", "FolderPlus"
	}
	a.display(&popup{kind: "name", title: title, icon: icon, tab: a.active, old: from, dir: a.files.list.Path}, "filename")
}
func (a *desktop) shortcuts() {
	a.display(&popup{kind: "shortcuts", title: "快捷操作", icon: "Keyboard"}, "terminal")
}
func (a *desktop) settings() {
	a.display(&popup{kind: "settings", title: "偏好设置", icon: "Settings2", prefs: a.prefs}, "terminal")
}
func (a *desktop) manager() {
	a.profiles = a.book.List()
	a.display(&popup{kind: "manager", title: "连接管理", icon: "FolderOpen", groupNames: a.book.Groups(), selectedProfiles: make(map[string]bool)}, "lookup")
}
func (a *desktop) newTab() {
	// List includes successful connections whose recent-use timestamps
	// have not yet been flushed to disk, newest first.
	a.profiles = a.book.List()
	if len(a.profiles) == 0 {
		a.newConnection()
		return
	}
	a.display(&popup{kind: "open-tab", title: "在新标签中连接", icon: "SquareTerminal"}, "lookup")
}
func (a *desktop) profileMenu(p profiles.Profile) {
	items := []menuItem{menuAction("连接", func() { a.connect(p, "", nil) }), menuAction("编辑", func() { a.editor(p, nil) })}
	if d := a.modal; d != nil && d.kind == "manager" && len(d.groupNames) > 0 {
		items = append(items, submenu("移至分组", a.moveGroupItems(d, []string{p.ID})...))
	}
	a.menu(append(items, menuAction("删除记录", func() { a.deleteProfile(p) }))...)
}
func (a *desktop) deleteProfile(p profiles.Profile) {
	if !a.confirm("删除连接记录", "确认从本机删除「"+p.Name+"」和已保存的凭据吗？\n\n现有 SSH 会话会保留，服务器上的文件不受影响。") {
		return
	}
	if err := a.book.Delete(p.ID); err != nil {
		a.warn(err)
		return
	}
	a.profiles = a.book.List()
	if d := a.modal; d != nil && d.kind == "manager" {
		delete(d.selectedProfiles, p.ID)
	}
	if l, err := a.readLibrary(); err == nil {
		before := len(l.Paths)
		l.Paths = slices.DeleteFunc(l.Paths, func(b location) bool { return b.Profile == p.ID })
		if len(l.Paths) != before {
			if err = profiles.WriteConfig(a.libraryPath(), l); err != nil {
				a.warn(err)
				return
			}
		}
	}
	a.toast("已删除连接记录", false)
}
func (a *desktop) nextChallenge() {
	if a.modal != nil {
		return
	}
	if len(a.queues) == 0 {
		if len(a.questions) > 0 {
			q := a.questions[0]
			a.display(&popup{kind: "question", title: "SSH 交互式认证", icon: "KeyRound", question: q}, "secret")
			return
		}
		for _, t := range a.tabs {
			if p := t.prompt; p != nil {
				t.prompt = nil
				a.credential(*p, t)
				return
			}
		}
		return
	}
	q := a.queues[0]
	title, icon := "首次连接确认", "ShieldCheck"
	if q.check.Previous != "" {
		title, icon = "服务器指纹已变化", "TriangleAlert"
	}
	a.display(&popup{kind: "trust", title: title, icon: icon, challenge: q}, "terminal")
}
func (a *desktop) respond(ok bool) {
	d := a.modal
	if d == nil || d.kind != "question" {
		return
	}
	q := d.question
	if d.testID != "" {
		reply := a.value("test-response")
		a.testProgress()
		a.warn(a.remote.Respond(q.id, q.q.Token, reply, ok))
		return
	}
	value := ""
	if ok {
		value = a.value("secret")
	}
	a.discardChallenge(q.id)
	a.warn(a.remote.Respond(q.id, q.q.Token, value, ok))
}
func (a *desktop) discardChallenge(id string) {
	a.questions = slices.DeleteFunc(a.questions, func(v authQuestion) bool { return v.id == id })
	if d := a.modal; d != nil && d.kind == "question" && d.question.id == id {
		a.dismiss()
	}
	a.queues = slices.DeleteFunc(a.queues, func(v challenge) bool { return v.id == id })
	if d := a.modal; d != nil && d.kind == "trust" && d.challenge.id == id {
		a.dismiss()
	}
}
func (a *desktop) answer(ok bool) {
	d := a.modal
	if d == nil || d.kind != "trust" {
		return
	}
	if ok && d.challenge.check.Previous != "" && !d.verified {
		return
	}
	id := d.challenge.id
	if d.testID != "" {
		a.testProgress()
		a.warn(a.remote.Answer(id, ok))
		return
	}
	a.discardChallenge(id)
	a.warn(a.remote.Answer(id, ok))
}
func (a *desktop) submitDialog(launch bool) {
	d := a.modal
	if d == nil || d.busy {
		return
	}
	switch d.kind {
	case "group-edit":
		a.saveConnectionGroup(d)
	case "idle-timeout":
		a.saveIdle(d)
	case "monitor-items":
		a.applyMonitorItems(d)
	case "favorite", "workspace":
		a.warn(a.saveLibraryDialog(d))
	case "argument":
		a.warn(a.fillCommand(d.tab, d.dir, a.value("filename")))
	case "forward":
		a.warn(a.addForward(d.tab))
	case "errors":
		a.focus("notices")
	case "log":
		a.dismiss()
	case "keywords":
		if d.tab != a.active {
			a.dismiss()
			return
		}
		if err := d.tab.setKeywords(a.value("filename")); err != nil {
			a.warn(err)
			return
		}
		a.dismiss()
	case "question":
		a.respond(true)
	case "credential":
		secret := a.value("secret")
		if secret == "" {
			a.problem(diag.Secret, "请输入密码或口令")
			return
		}
		a.connect(d.source, secret, d.tab)
	case "edit":
		draft := a.connectionDraft(d)
		p, secret := draft.Profile, draft.Secret
		if p.Auth == "password" && launch && secret == "" && !(p.Remembered && d.remember) {
			a.problem(diag.Secret, "请先输入密码，或选择仅保存")
			a.focus("secret")
			return
		}
		saved, err := a.book.Save(draft)
		if err != nil {
			a.warn(err)
			return
		}
		a.profiles = a.book.List()
		if launch {
			a.connect(saved, secret, d.tab)
		} else if d.parent != nil && d.parent.kind == "manager" {
			parent := d.parent
			if parent.onlyGroup && saved.Group != parent.groupFilter {
				parent.showGroup(saved.Group, true)
			}
			if d.source.ID == "" || !profileMatches(saved, strings.ToLower(strings.TrimSpace(parent.lookup))) {
				parent.lookup, parent.top = "", 0
			}
			a.display(parent, "lookup")
			a.toast("连接记录已保存", false)
		} else {
			a.manager()
			a.toast("连接记录已保存", false)
		}
	case "sounds":
		if d.parent != nil {
			d.parent.prefs.Sound = d.prefs.Sound
			a.display(d.parent, "terminal")
		} else {
			a.dismiss()
			a.applySounds(d.prefs.Sound)
		}
	case "appearance":
		if d.parent != nil {
			d.parent.prefs.appearance = d.prefs.appearance
			a.display(d.parent, "terminal")
		} else {
			a.dismiss()
			a.applyAppearance(d.prefs.appearance)
		}
	case "settings":
		prev := a.prefs
		a.applySounds(d.prefs.Sound)
		a.prefs = d.prefs
		if prev.TransferLimit != a.prefs.TransferLimit {
			a.remote.SetTransferLimit(a.prefs.TransferLimit)
		}
		if prev.IdleMinutes != a.prefs.IdleMinutes {
			a.applyIdle(a.prefs.IdleMinutes)
		}
		for _, t := range a.tabs {
			if !a.prefs.CommandColors && !a.prefs.StatusColors {
				t.colors = colorGrid{}
			}
			if t.term != nil && prev.Scrollback != a.prefs.Scrollback {
				t.search.invalidate()
				t.invalidateColors()
				t.term.SetScrollbackSize(a.prefs.Scrollback)
			}
			if a.prefs.NoMonitor {
				t.stats = nil
				t.traffic = nil
				t.diskTraffic = nil
			}
		}
		a.dismiss()
		a.queueMonitorRefresh(20)
		a.prefsChanged()
	case "name":
		next := a.value("filename")
		if next == "" {
			a.problem(diag.Input, "请输入名称")
			return
		}
		if d.tab != a.active || !d.tab.online() {
			a.dismiss()
			a.problem(diag.Disconnected, "会话已断开")
			return
		}
		d.busy = true
		go func() {
			var err error
			if d.newFile {
				err = a.remote.CreateFile(d.tab.id, d.dir, next)
			} else if d.old == "" {
				err = a.remote.Mkdir(d.tab.id, d.dir, next)
			} else {
				err = a.remote.Rename(d.tab.id, d.dir, d.old, next)
			}
			a.post(func() {
				d.busy = false
				if err != nil {
					a.warn(err)
					return
				}
				if a.modal == d {
					a.dismiss()
				}
				if d.tab == a.active && a.files.list.Path == d.dir {
					a.files.selected = next
					a.reloadFiles()
				}
			})
		}()
	case "manager", "open-tab":
		if len(d.selectedProfiles) != 0 {
			return
		}
		matches := a.filteredProfiles()
		if len(matches) > 0 {
			a.connect(matches[min(len(matches)-1, d.top)], "", nil)
		}
	case "trust", "session", "delete-file", "document", "permissions": // Require an explicit click on the confirmation.
	default:
		a.dismissOrBack()
	}
}
func (a *desktop) filteredProfiles() []profiles.Profile {
	d := a.modal
	q := strings.ToLower(strings.TrimSpace(a.value("lookup")))
	if q == "" && !d.onlyGroup {
		return a.profiles
	}
	var rows []profiles.Profile
	for _, p := range a.profiles {
		if (!d.onlyGroup || p.Group == d.groupFilter) && profileMatches(p, q) {
			rows = append(rows, p)
		}
	}
	return rows
}
func profileMatches(p profiles.Profile, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(p.Name+" "+login(p)+" "+groupLabel(p.Group)), q)
}
func (a *desktop) drawDialog() {
	d, c := a.modal, &a.c
	width, height := 510, 488
	switch d.kind {
	case "favorite", "forward":
		width, height = 564, 330
	case "argument":
		width, height = 542, 265
	case "workspace", "keywords":
		width, height = 526, 236
	case "about":
		width, height = 638, min(516, a.h-18)
	case "manager":
		width, height = 1000, min(a.h-38, 546)
	case "group-edit":
		width, height = 632, min(a.h-38, 556)
	case "open-tab":
		width, height = 710, min(a.h-38, 185+53*min(6, len(a.profiles)))
	case "monitor-items":
		width, height = 476, 434
	case "edit":
		if d.auth == "key" {
			height = 546
		}
	case "session":
		width, height = 462, 225
	case "question":
		width, height = 548, 296
	case "testing":
		width, height = 444, 216
	case "credential":
		width, height = 416, 221
	case "document":
		width, height = min(a.w-42, 980), min(690, a.h-36)
	case "permissions":
		width, height = 546, 427
	case "properties":
		width, height = 588, 352
	case "delete-file":
		width, height = 558, 284
		if d.treeDelete {
			width, height = 614, 292
		}
	case "name":
		width, height = 424, 204
	case "sounds":
		width, height = 594, 500
	case "settings":
		width, height = 504, 472
	case "idle-timeout":
		width, height = 492, 298
	case "appearance":
		width, height = 790, 526
	case "trust":
		width, height = 520, 288
		if d.challenge.check.Previous != "" {
			height = 377
		}
	case "shortcuts":
		width, height = 790, 486
	case "notices", "history", "log", "errors":
		width, height = 774, min(610, a.h-28)
	}
	w, h := min(a.w-30, width), min(a.h-12, height)
	r := rect{(a.w - w) / 2, (a.h - h) / 2, w, h}
	a.loc.modal = r
	var shadow bitmap
	if shadow.create(c.dc, 1, 1) {
		*(*uint32)(shadow.data) = 0xff0c1d34
		win.AlphaBlend(c.dc, 0, 0, c.w, c.h, shadow.dc, 0, 0, 1, 1, win.BLENDFUNCTION{SourceConstantAlpha: 95})
		shadow.release()
	}
	c.box(r, white, 0xcbd7e5, 10)
	c.fill(rect{r.x + 1, r.y + 48, w - 2, 1}, border)
	if d.kind == "about" {
		c.logo(&c.smallLogo, r.x+21, r.y+16, 16)
	} else {
		tint := blue
		if d.kind == "delete-file" {
			tint = red
		}
		c.symbol(rect{r.x + 20, r.y + 15, 18, 18}, d.icon, tint)
	}
	c.text(rect{r.x + 48, r.y, w - 112, 49}, d.title, 15, bold, textColor, left)
	if !d.busy || (d.kind == "document" && d.doc == nil) {
		a.tool("dialog-close", rect{r.right() - 44, r.y + 10, 29, 29}, "X", "关闭", label, a.dismissOrBack)
	}
	body := rect{r.x + 22, r.y + 62, w - 44, r.h - 122}
	switch d.kind {
	case "errors":
		a.drawErrorGuide(r, body, d)
		return
	case "document":
		a.drawDocument(r, d)
		return
	case "idle-timeout":
		a.drawIdle(body, d)
	case "permissions":
		a.drawPermissions(body, d)
	case "properties":
		initial := ""
		if a.fields["notices"] == nil {
			initial = fileDetails(d)
		}
		a.field("notices", body.pad(0, 6), initial, "", textColor, white, mono, 14, false)
	case "about":
		a.drawAbout(r)
		return
	case "delete-file":
		question, warning := "确定删除根目录下的这个空目录吗？", "只删除空目录。含有文件或子目录时会停止。"
		if d.treeDelete {
			question = "永久删除目录及其全部内容？"
			warning = "包括隐藏文件和子目录。无法撤销，中断时可能只删除一部分。"
		}
		c.text(rect{body.x, body.y, body.w, 25}, question, 15, bold, textColor, left)
		c.text(rect{body.x, body.y + 28, body.w, 22}, warning, 13, normal, red, left)
		box := rect{body.x, body.y + 60, body.w, body.h - 66}
		c.box(box, white, border, 6)
		initial := ""
		if a.fields["notices"] == nil {
			initial = "服务器    " + login(d.tab.p) + "\r\n目录路径  " + path.Join(d.dir, d.entry.Name)
		}
		a.field("notices", box.pad(11, 9), initial, "", textColor, white, mono, 13, false)
	case "session":
		a.drawTabConfirmation(body)
	case "manager", "open-tab":
		a.drawManager(r)
		return
	case "group-edit":
		a.drawGroupEditor(body, d)
	case "monitor-items":
		a.drawMonitorItems(body, d)
	case "edit":
		a.drawEditor(body)
	case "testing":
		c.text(rect{body.x, body.y, body.w, 28}, login(d.source), 14, mono, blue, left)
		c.text(rect{body.x, body.y + 34, body.w, 23}, "正在验证 SSH 登录，完成后自动断开。", 13, normal, textColor, left)
		c.text(rect{body.x, body.y + 58, body.w, 22}, "不会打开终端、运行命令或保存连接。", 12, normal, label, left)
	case "forward", "favorite", "argument", "workspace":
		a.drawAction(d, body)
	case "question":
		q := d.question.q
		c.text(rect{body.x, body.y, body.w, 23}, q.User+"@"+q.Address, 14, mono, blue, left)
		info := q.Instruction
		if info == "" {
			info = "仅发送给以上服务器，本次回答不会保存。"
		}
		c.text(rect{body.x, body.y + 29, body.w, 22}, info, 12, normal, label, left)
		c.text(rect{body.x, body.y + 59, body.w, 23}, q.Prompt, 14, bold, textColor, left)
		key := "secret"
		if d.testID != "" {
			key = "test-response"
		}
		a.lineField(rect{body.x, body.y + 93, body.w, 54}, key, "本次回答", "", "输入后按 Enter 继续", true)
	case "credential":
		c.text(rect{body.x, body.y, body.w, 23}, login(d.source), 14, mono, blue, left)
		a.secretField(rect{body.x, body.y + 31, body.w, 57}, "仅用于本次连接")
	case "name":
		a.lineField(rect{body.x, body.y + 6, body.w, 58}, "filename", "名称", d.old, "请输入名称", false)
	case "sounds":
		a.drawSounds(body)
	case "appearance":
		a.drawAppearance(body)
	case "settings":
		a.drawSettings(body)
	case "trust":
		a.drawTrust(body)
	case "shortcuts":
		a.drawShortcuts(body)
	case "keywords":
		a.lineField(rect{body.x, body.y, body.w, 55}, "filename", "用逗号分隔，最多 8 项", d.old, "例如 error, warn, ready", false)
		c.text(rect{body.x, body.y + 69, body.w, 23}, "忽略大小写，仅扫描可见区域。清空后确定即可关闭。", 12, normal, label, left)
	case "log":
		if d.busy {
			c.text(body, "正在解密日志…", 13, normal, label, center)
		} else {
			a.field("notices", body.pad(0, 5), d.dir, "", textColor, white, mono, 13, false)
		}
	case "notices", "history":
		initial := ""
		if a.fields["notices"] == nil {
			if d.kind == "history" {
				initial = a.historyText()
			} else {
				initial = strings.ReplaceAll(notices, "\n", "\r\n")
			}
		}
		a.field("notices", body.pad(0, 5), initial, "", textColor, white, normal, 13, false)
	}
	foot := rect{r.x + 1, r.bottom() - 57, r.w - 2, 55}
	c.fill(foot, rail)
	c.fill(rect{foot.x, foot.y, foot.w, 1}, border)
	x, y := r.right()-22, foot.y+11
	if d.kind == "monitor-items" {
		a.link("monitor-all", rect{r.x + 16, y, 112, 33}, "恢复全部项目", "", blue, func() {
			for i := range d.checkedMetrics {
				d.checkedMetrics[i] = true
			}
			a.invalidate()
		})
		a.button("cancel", rect{x - 173, y, 78, 33}, "取消", "", false, a.dismiss)
		a.button("apply", rect{x - 84, y, 84, 33}, "应用", "", true, func() { a.applyMonitorItems(d) })
		return
	}
	if d.kind == "testing" {
		a.button("cancel", rect{x - 98, y, 98, 33}, "取消测试", "", false, a.dismissOrBack)
		return
	}
	if d.kind == "appearance" {
		a.appearanceFooter(x, y, r.x+22)
		return
	}
	if d.kind == "properties" {
		a.link("copy-properties", rect{r.x + 18, y, 136, 33}, "复制属性", "Copy", blue, func() { a.copy(fileDetails(d)) })
		a.button("close-properties", rect{x - 82, y, 82, 33}, "关闭", "", false, a.dismiss)
		return
	}
	if d.kind == "permissions" {
		var apply, cancel func()
		title := "应用权限"
		if !d.busy {
			cancel = a.dismiss
			if mode, ok := parsePermissions(a.value("mode")); ok && mode != d.entry.Perm {
				apply = func() { a.applyPermissions(d) }
			}
		} else {
			title = "应用中…"
		}
		a.button("cancel", rect{x - 203, y, 80, 33}, "取消", "", false, cancel)
		a.button("apply-permissions", rect{x - 110, y, 110, 33}, title, "", true, apply)
		return
	}
	if d.kind == "delete-file" {
		var cancel, confirm func()
		caption := "删除空目录"
		if d.treeDelete {
			caption = "永久删除"
		}
		if d.busy {
			caption = "正在删除…"
		} else {
			cancel = a.dismissOrBack
			if a.fields["notices"] != nil {
				confirm = func() { a.applyDeleteFile(d) }
			}
		}
		a.button("cancel", rect{x - 199, y, 78, 33}, "取消", "", false, cancel)
		a.button("confirm-delete", rect{x - 110, y, 110, 33}, caption, "Trash2", true, confirm)
		return
	}
	caption := "确定"
	switch d.kind {
	case "argument":
		caption = "填入"
	case "workspace", "favorite":
		caption = "保存"
	case "group-edit":
		caption = "创建"
		if d.old != "" {
			caption = "保存"
			a.link("group-delete", rect{r.x + 15, y, 116, 33}, "删除分组", "Trash2", red, func() { a.deleteConnectionGroup(d) })
		}
	case "forward":
		caption = "开启"
	case "question":
		caption = "继续"
	}
	size := 78
	if d.kind == "session" {
		caption = d.title
		size = 102
	}
	if d.kind == "sounds" {
		caption = "应用"
		if d.parent != nil {
			caption = "确定"
		}
		a.button("sound-defaults", rect{r.x + 20, y, 100, 33}, "恢复默认", "", false, func() { d.prefs.Sound = defaultSounds(); a.invalidate() })
	}
	if d.kind == "idle-timeout" {
		caption = "应用"
		if d.parent != nil {
			caption = "确定"
		}
		a.link("default-idle", rect{r.x + 15, y, 146, 33}, "恢复默认 30 分钟", "RotateCcw", blue, func() {
			d.neverIdle = false
			d.prefs.IdleMinutes = defaultIdleMinutes
			a.set("minutes", strconv.Itoa(defaultIdleMinutes))
			a.invalidate()
		})
	}
	if d.kind == "settings" {
		a.link("settings-sounds", rect{r.x + 134, y, 133, 33}, "声音与通知…", "Volume2", blue, a.soundDialog)
		caption = "应用"
		a.button("defaults", rect{r.x + 20, y, 100, 33}, "恢复默认", "", false, func() { d.prefs = defaultPrefs(); a.invalidate() })
	}
	if d.kind == "credential" {
		caption = "连接"
	}
	if d.kind == "edit" {
		caption = "保存并连接"
		size = 110
	}
	if d.kind == "shortcuts" {
		caption = "关闭"
	}
	if d.kind == "notices" || d.kind == "history" {
		caption = "返回"
	}
	if d.kind == "trust" {
		caption = "信任并连接"
		size = 122
		if d.challenge.check.Previous != "" {
			caption = "更新指纹并连接"
			size = 138
		}
		if d.testID != "" {
			caption, size = "仅本次信任并测试", 154
		}
	}
	if d.kind != "shortcuts" && d.kind != "notices" && d.kind != "history" {
		offset := x - size - 89
		if d.kind == "edit" {
			a.button("test-connection", rect{r.x + 109, y, 112, 33}, "测试连接", "PlugZap", false, a.testConnection)
			a.button("save", rect{x - size - 90, y, 80, 33}, "仅保存", "", false, func() { a.submitDialog(false) })
			offset = r.x + 21
		}
		a.button("cancel", rect{offset, y, 78, 33}, "取消", "", false, a.dismissOrBack)
	} else if d.kind == "shortcuts" {
		c.text(rect{r.x + 20, y, 413, 33}, "HShell v"+version+"     输入栏历史仅在本次会话中保留。", 12, normal, dim, left)
		a.link("notices", rect{x - 213, y, 115, 33}, "第三方许可", "FileText", blue, func() { a.display(&popup{kind: "notices", title: "第三方许可", icon: "FileText"}, "notices") })
	}
	ok := func() { a.submitDialog(true) }
	if d.kind == "session" {
		ok = func() { a.applyTabAction(d) }
	}
	if d.kind == "trust" {
		ok = func() { a.answer(true) }
		if d.challenge.check.Previous != "" && !d.verified {
			ok = nil
		}
	}
	if d.busy {
		ok = nil
	}
	a.button("apply", rect{x - size, y, size, 33}, caption, "", true, ok)
}

func (a *desktop) lineField(r rect, key, title, value, cue string, secret bool) {
	a.c.text(rect{r.x, r.y, r.w, 20}, title, 12, normal, label, left)
	box := rect{r.x, r.y + 21, r.w, 33}
	edge := border
	if a.fieldKey(win.GetFocus()) == key {
		edge = blue
	}
	a.c.box(box, white, edge, 5)
	f := box.pad(10, 6)
	if key == "secret" {
		f.w -= 28
	}
	a.field(key, f, value, cue, textColor, white, normal, 13, secret)
}
func (a *desktop) secretField(r rect, placeholder string) {
	d := a.modal
	label := "密码"
	if d.auth == "key" || d.kind == "credential" && d.source.Auth == "key" {
		label = "私钥口令"
	}
	a.lineField(r, "secret", label, "", placeholder, !d.showSecret)
	icon := "Eye"
	if d.showSecret {
		icon = "EyeOff"
	}
	a.tool("show-secret", rect{r.right() - 33, r.y + 24, 26, 26}, icon, "显示或隐藏", dim, func() {
		d.showSecret = !d.showSecret
		if f := a.fields["secret"]; f != nil {
			value := uintptr(0x25cf)
			if d.showSecret {
				value = 0
			}
			win.SendMessage(f.hwnd, win.EM_SETPASSWORDCHAR, value, 0)
			win.InvalidateRect(f.hwnd, nil, true)
		}
		a.invalidate()
	})
}
func (a *desktop) check(id string, r rect, s string, checked *bool) *zone {
	c := &a.c
	tint, edge := white, hint
	if *checked {
		tint = blue
		edge = blue
	}
	box := rect{r.x, r.y + (r.h-15)/2, 15, 15}
	c.box(box, tint, edge, 3)
	if *checked {
		c.symbol(box.pad(1, 1), "Check", white)
	}
	c.text(rect{r.x + 22, r.y, r.w - 22, r.h}, s, 12, normal, label, left)
	return a.area(id, r, s, func() { *checked = !*checked; a.invalidate() })
}

func (a *desktop) selectBox(r rect, id, title, value string, options []string, set func(int)) {
	c := &a.c
	c.text(rect{r.x, r.y, r.w, 20}, title, 12, normal, label, left)
	box := rect{r.x, r.y + 21, r.w, 33}
	edge := border
	if a.hot == id {
		edge = blue
	}
	c.box(box, white, edge, 5)
	c.text(rect{box.x + 11, box.y, box.w - 34, box.h}, value, 13, normal, textColor, left)
	c.symbol(rect{box.right() - 24, box.y + 10, 14, 14}, "ChevronDown", label)
	a.area(id, box, title, func() {
		var choices []menuItem
		for i, s := range options {
			choices = append(choices, menuAction(s, func() { set(i); a.invalidate() }))
		}
		a.menu(choices...)
	})
}
func (a *desktop) drawEditor(r rect) {
	d := a.modal
	p := d.source
	y, w, x := r.y, r.w, r.x
	step := min(66, (r.h-19)/6)
	if d.auth == "key" {
		step = min(65, (r.h-19)/7)
	}
	half := (w - 16) / 2
	row := func() rect { return rect{x, y, w, 54} }
	a.lineField(row(), "name", "连接名称", p.Name, "留空时使用 用户名@主机地址", false)
	y += step
	a.lineField(rect{x, y, w - 116, 54}, "host", "主机地址", p.Host, "IP 地址或域名", false)
	a.lineField(rect{x + w - 102, y, 102, 54}, "port", "端口", strconv.Itoa(p.Port), "22", false)
	y += step
	a.lineField(rect{x, y, half, 54}, "user", "用户名", p.User, "登录用户名", false)
	authTypes := []string{"password", "key", "interactive", "agent"}
	authLabels := []string{"密码", "SSH 私钥", "交互式认证 / MFA", "Windows OpenSSH Agent"}
	auth := authLabels[max(0, slices.Index(authTypes, d.auth))]
	a.selectBox(rect{x + half + 16, y, half, 54}, "auth", "认证方式", auth, authLabels, func(i int) {
		method := authTypes[i]
		if method != d.auth {
			d.auth = method
			a.set("secret", "")
			d.remember = false
		}
	})
	y += step
	if d.auth == "key" {
		a.lineField(rect{x, y, w - 92, 54}, "key", "私钥文件", p.KeyPath, "选择本地私钥文件", false)
		a.button("browse", rect{x + w - 82, y + 21, 82, 33}, "浏览", "FolderOpen", false, func() {
			if paths := a.chooseFiles("选择 SSH 私钥", "", false, false); len(paths) == 1 {
				a.set("key", paths[0])
			}
		})
		y += step
	}
	if d.auth == "agent" || d.auth == "interactive" {
		info := "连接时按服务器提示进行验证，回答不保存。"
		if d.auth == "agent" {
			info = "使用本机 OpenSSH Agent 中的密钥，不转发 Agent。"
		}
		a.c.box(row(), rail, border, 5)
		a.c.text(row().pad(12, 3), info, 12, normal, label, left)
		y += step + 26
	} else {
		ph := "输入登录密码"
		if d.auth == "key" {
			ph = "未加密的私钥可留空"
		}
		if p.Remembered && d.remember {
			ph = "已保存，留空可保留原值"
		}
		a.secretField(row(), ph)
		y += step
		title := "记住密码"
		if d.auth == "key" {
			title = "记住私钥口令"
		}
		a.check("remember", rect{x, y, 146, 22}, title, &d.remember)
		a.c.symbol(rect{x + w - 184, y + 4, 14, 14}, "LockKeyhole", dim)
		note := "使用当前 Windows 账户加密"
		if p.Remembered && !d.remember {
			note = "保存后将清除原有凭据"
		}
		a.c.text(rect{x + w - 165, y, 165, 22}, note, 12, normal, dim, right)
		y += 26
	}
	encoding := "UTF-8"
	if d.encoding == "gb18030" {
		encoding = "GB18030 / GBK"
	}
	a.selectBox(rect{x, y, half, 54}, "encoding", "终端编码", encoding, []string{"UTF-8", "GB18030 / GBK"}, func(i int) { d.encoding = []string{"utf-8", "gb18030"}[i] })
	a.drawGroupSelect(rect{x + half + 16, y, half, 54}, d)
	y += step
	a.lineField(rect{x, y, half, 54}, "dir", "SFTP 初始目录", p.StartDir, "默认为用户主目录", false)
	ids, names := []string{""}, []string{"直连"}
	for _, other := range a.profiles {
		if other.ID != p.ID {
			ids = append(ids, other.ID)
			names = append(names, strings.ReplaceAll(other.Name+" · "+other.Address(), "&", "&&"))
		}
	}
	value := "记录已删除"
	if idx := slices.Index(ids, p.JumpID); idx >= 0 {
		value = names[idx]
	}
	a.selectBox(rect{x + half + 16, y, half, 54}, "jump", "SSH 跳板机", value, names, func(i int) { d.source.JumpID = ids[i] })
}
func (a *desktop) drawTrust(r rect) {
	c, d := &a.c, a.modal
	v := d.challenge.check
	x, y, w := r.x, r.y, r.w
	c.text(rect{x, y, w, 28}, v.Address+"   ·   "+v.Algorithm, 14, mono, textColor, left)
	y += 32
	if v.Previous != "" {
		c.text(rect{x, y, w, 25}, "密钥已变化，可能存在风险。请先联系管理员核实。", 13, bold, red, left)
		y += 28
		c.text(rect{x, y, w, 22}, "原指纹", 12, normal, dim, left)
		y += 22
		c.text(rect{x, y, w, 28}, v.Previous, 13, mono, label, left)
		y += 37
	} else {
		note := "请通过可信渠道核对主机指纹，确认后将保存到本机。"
		if d.testID != "" {
			note = "请通过可信渠道核对指纹。本次测试不会保存指纹。"
		}
		c.text(rect{x, y, w, 25}, note, 12, normal, label, left)
		y += 34
	}
	c.text(rect{x, y, w, 23}, "当前指纹", 12, normal, dim, left)
	y += 25
	c.box(rect{x, y, w, 36}, pale, pale, 4)
	c.text(rect{x + 8, y, w - 46, 36}, v.Fingerprint, 13, mono, textColor, left)
	a.tool("copy-print", rect{x + w - 33, y + 5, 27, 27}, "Copy", "复制指纹", blue, func() { a.copy(v.Fingerprint) })
	y += 43
	if v.Previous != "" {
		a.check("verified", rect{x, y, w, 26}, "我已通过可信渠道核对新的服务器指纹", &d.verified)
	}
}
