package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/update"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const developer = "HeGuanhao"
const developerLine = "开发者  " + developer + "   ·   Windows x64"

type upgrade interface {
	Version() string
	Install(relaunch bool) error
	Close()
}

type updateUI struct {
	lookup              func(context.Context, string) (*update.Manifest, error)
	download            func(context.Context, update.Manifest, update.Progress) (upgrade, error)
	release             *update.Manifest
	askInstall          bool
	cancel              context.CancelFunc
	pending             upgrade
	checked, installNow bool
	installOnExit       bool
	failed              string
	checkIssue          diag.Code
	received, total     int64
}

// The last verified release remains readable throughout a download and until
// shutdown. Local history is embedded, so even an offline user can read it.
var releaseEntries = update.History()

func (a *desktop) releaseHistory() {
	a.display(&popup{kind: "history", title: "HShell 版本日志", icon: "Clock3"}, "notices")
}

func (a *desktop) historyText() string {
	var b strings.Builder
	appendEntry := func(ver, caption string, lines []string) {
		b.WriteString("v" + ver + "    " + caption + "\r\n")
		for _, line := range lines {
			b.WriteString("  " + strings.Replace(line, "｜", "    ", 1) + "\r\n")
		}
		b.WriteString("\r\n")
	}
	if m := a.updates.release; m != nil {
		appendEntry(m.Version, "新版", m.Changes)
	}
	for _, entry := range releaseEntries {
		caption := ""
		if entry.Version == version {
			caption = "当前版本"
		}
		appendEntry(entry.Version, caption, entry.Changes)
	}
	return b.String()
}

func (a *desktop) drawReleaseNotes(r rect) {
	c, d := &a.c, a.modal
	if len(releaseEntries) == 0 || r.h < 52 {
		return
	}
	ver, changes := version, releaseEntries[0].Changes
	if m := a.updates.release; m != nil {
		ver, changes = m.Version, m.Changes
	}
	if len(changes) < 2 {
		return
	}
	changes = changes[1:]
	const row = 22
	limit := max(1, (r.h-31)/row)
	pages := (len(changes) + limit - 1) / limit
	d.top = clamp(d.top, 0, pages-1)
	c.text(rect{r.x, r.y, r.w - 126, 26}, "v"+ver+" 更新内容", 14, bold, textColor, left)
	if pages > 1 {
		var prev, next func()
		if d.top > 0 {
			prev = func() { d.top--; a.invalidate() }
		}
		if d.top+1 < pages {
			next = func() { d.top++; a.invalidate() }
		}
		a.tool("notes-previous", rect{r.right() - 110, r.y, 26, 26}, "ArrowLeft", "上一页", blue, prev)
		c.text(rect{r.right() - 84, r.y, 58, 26}, fmt.Sprintf("%d / %d", d.top+1, pages), 12, normal, label, center)
		a.tool("notes-next", rect{r.right() - 26, r.y, 26, 26}, "ArrowRight", "下一页", blue, next)
	}
	first := d.top * limit
	for i, change := range changes[first:min(first+limit, len(changes))] {
		kind, body, _ := strings.Cut(change, "｜")
		fg, bg := blue, pale
		switch kind {
		case "修复":
			fg, bg = green, 0xe7f7f1
		case "安全", "升级":
			fg, bg = 0x995100, 0xfff2dc
		case "优化":
			fg, bg = 0x6247af, 0xf0ecfc
		}
		y := r.y + 31 + row*i
		badge := rect{r.x, y + 2, 39, 18}
		c.box(badge, bg, bg, 4)
		c.text(badge, kind, 12, bold, fg, center)
		c.text(rect{r.x + 49, y, r.w - 49, row}, body, 13, normal, label, left)
		if c.measure(body, 13, normal) > r.w-51 {
			a.area(fmt.Sprintf("notes-row-%d", i), rect{r.x + 46, y, r.w - 46, row}, body, a.releaseHistory)
		}
	}
}

func (a *desktop) about() {
	a.rememberUpdateError(a.updates.failed)
	a.display(&popup{kind: "about", title: "关于 HShell", icon: "SquareTerminal"}, "terminal")
}
func (a *desktop) showingAbout() bool { return a.modal != nil && a.modal.kind == "about" }

// Automatic and manual checks share this metadata-only path. Only the
// separate download action can create a pending installer.
func (a *desktop) checkAtStartup() {
	if !a.updates.checked {
		a.checkUpdate()
	}
}

func (a *desktop) checkUpdate() {
	u := &a.updates
	if u.cancel != nil || u.pending != nil || a.closing || a.exiting {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.checked, u.failed, u.release = false, "", nil
	u.checkIssue = ""
	u.received, u.total = 0, 0
	a.refreshVersionLabel()
	a.invalidate()
	go func() {
		defer cancel()
		newer, err := u.lookup(ctx, version)
		a.post(func() {
			u.cancel = nil
			u.checked = true
			if err != nil {
				u.failed = updateMessage(err)
				u.checkIssue = diag.Of(err, diag.UpdateNetwork)
				if u.checkIssue == diag.UpdateManual && !a.hidden && a.modal == nil && a.notice == "" {
					a.toast("新版需要手动覆盖安装，请打开“帮助 → 关于 HShell”查看说明。", false)
					win.SetTimer(a.hwnd, toastTimer, 8500, 0)
				}
				if a.showingAbout() {
					a.rememberUpdateError(u.failed)
				}
			} else if newer != nil {
				u.release = newer
				if !a.hidden && a.modal == nil && a.notice == "" {
					a.toast(u.notification(), false)
					win.SetTimer(a.hwnd, toastTimer, 8500, 0)
				}
			}
			if a.showingAbout() {
				a.down = ""
				a.modal.top = 0
			}
			a.refreshVersionLabel()
			a.invalidate()
		})
	}()
}

func (u *updateUI) availableVersion() string {
	if u.release == nil || u.pending != nil || u.cancel != nil || u.failed != "" {
		return ""
	}
	return u.release.Version
}

func (u *updateUI) notification() string {
	if u.availableVersion() == "" {
		return ""
	}
	return "发现新版 v" + u.release.Version + "    " + u.release.Summary() + "    查看详情  ›"
}

func updateMessage(err error) string {
	for _, reason := range []error{update.ErrDisk, update.ErrIntegrity, update.ErrBusy, update.ErrManual} {
		if errors.Is(err, reason) {
			return diag.Of(reason, diag.UpdateNetwork).Text(reason.Error())
		}
	}
	return diag.UpdateNetwork.Text(update.ErrNetwork.Error())
}

func (a *desktop) openReleasePage() {
	const url = "https://github.com/" + update.Project + "/releases/latest"
	a.warn(windows.ShellExecute(windows.Handle(a.hwnd), wide("open"), wide(url), nil, nil, windows.SW_SHOWNORMAL))
}

func (a *desktop) downloadUpgrade(ctx context.Context, approved update.Manifest, progress update.Progress) (upgrade, error) {
	p, err := update.Download(ctx, a.root, version, approved, progress)
	if p == nil {
		return nil, err
	}
	return p, err
}

// The button captures the displayed manifest. A stale click from a previous
// check, a hidden dialog or a second click cannot authorize another download.
func (a *desktop) startDownload(approved *update.Manifest) {
	u := &a.updates
	if approved == nil || approved != u.release || u.availableVersion() == "" || !a.showingAbout() || a.hidden || a.closing || a.exiting {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.received, u.total = 0, approved.Size
	a.down = ""
	a.refreshVersionLabel()
	a.invalidate()
	go func() {
		defer cancel()
		started := time.Now()
		p, err := u.download(ctx, *approved, func(n, total int64) {
			a.post(func() {
				u.received, u.total = n, total
				if a.showingAbout() {
					a.invalidate()
				}
			})
		})
		elapsed := time.Since(started)
		// Exactly one owner for the delete-on-close staging handle, even if
		// shutdown races the queue delivery. The UI never waits for the worker.
		delivered := make(chan struct{})
		a.post(func() {
			close(delivered)
			a.finishDownload(p, err)
			if u.pending != nil && u.failed == "" {
				a.completedWait(elapsed, err)
			}
		})
		select {
		case <-delivered:
		case <-a.done:
			select {
			case <-delivered:
			default:
				if p != nil {
					p.Close()
				}
			}
		}
	}()
}

func (a *desktop) finishDownload(p upgrade, err error) {
	u := &a.updates
	u.cancel = nil
	if err == nil && (p == nil || u.release == nil || p.Version() != u.release.Version) {
		err = update.ErrIntegrity
	}
	if err != nil {
		if p != nil {
			p.Close()
		}
		u.failed = updateMessage(err)
		u.checkIssue = diag.Of(err, diag.UpdateNetwork)
		a.rememberUpdateError(u.failed)
		if !a.showingAbout() {
			a.toast(u.failed, true)
		}
	} else {
		u.pending = p
		u.askInstall = true
		a.offerInstall()
	}
	a.refreshVersionLabel()
	a.invalidate()
}

// Never install as a side effect of a successful download. When a window
// is hidden or another dialog is active, offer the choice when it returns.
func (a *desktop) offerInstall() {
	u := &a.updates
	if !u.askInstall || u.pending == nil || a.closing || a.exiting || a.hidden || a.nativeLoops.Load() > 0 || (a.modal != nil && !a.showingAbout()) {
		return
	}
	u.askInstall = false
	a.down = ""
	if !a.showingAbout() {
		a.about()
	}
	a.invalidate()
}

func (a *desktop) installImpact() string {
	n, files := a.remote.Count(), a.pendingCount()
	switch {
	case n > 0 && files > 0:
		return fmt.Sprintf("立即重启会断开 %d 个 SSH 会话并停止 %d 项传输，请先保存工作。", n, files)
	case n > 0:
		return fmt.Sprintf("立即重启会断开 %d 个 SSH 会话，请先保存工作。", n)
	case files > 0:
		return fmt.Sprintf("立即重启会中断 %d 项文件传输，请先确认进度。", files)
	case len(a.tabs) > 0 || a.value("quick") != "":
		return "立即重启会关闭当前标签，未发送的输入不会保留。请先保存工作。"
	default:
		return "选择“更新并重启”会关闭 HShell，更新完成后自动重新打开。"
	}
}

func (a *desktop) toggleExitUpdate() {
	u := &a.updates
	if u.pending == nil || !a.showingAbout() || a.exiting || a.closing || a.hidden {
		return
	}
	u.installOnExit = !u.installOnExit
	a.refreshVersionLabel()
	a.dismiss()
	if u.installOnExit {
		a.toast("退出 HShell 后将自动更新到 v"+u.pending.Version()+"。可在“关于 HShell”中取消。", false)
	} else {
		a.toast("已取消退出时更新，本次使用期间仍可在“关于 HShell”中更新。", false)
	}
}

// Only the explicit install button in the verified-update prompt can set
// installNow. Closing the window or pressing Enter/Escape never does so.
func (a *desktop) installUpdate() {
	if a.updates.pending == nil || !a.showingAbout() || a.exiting || a.closing || a.hidden {
		return
	}
	a.updates.installNow = true
	a.quit()
	if !a.closing {
		a.updates.installNow = false
	}
}

func (a *desktop) drawAbout(r rect) {
	c, u := &a.c, &a.updates
	x, y := r.x+24, r.y+66
	c.logo(&c.aboutLogo, x, y+6, 56)
	c.text(rect{x + 73, y + 1, 107, 35}, "HShell", 24, bold, textColor, left)
	c.box(rect{x + 170, y + 7, 76, 24}, pale, pale, 5)
	c.text(rect{x + 170, y + 7, 76, 24}, "v"+version, 13, bold, blue, center)
	c.text(rect{x + 74, y + 37, 240, 24}, developerLine, 13, normal, label, left)
	a.drawProcess(rect{x + 325, y, r.w - 48 - 325, 66})
	box := rect{x, y + 83, r.w - 48, 99}
	c.box(box, rail, border, 7)
	title, subtitle, detail := "版本更新", "启动时和手动检查时只获取版本信息与更新说明。", "发现新版后，由你决定是否下载。下载完成后会单独询问是否安装。"
	icon, tint := "ShieldCheck", blue
	caption, button, fn := "检查更新", "RefreshCw", a.checkUpdate
	actionID, later := "check-update", "关闭"
	switch {
	case u.pending != nil:
		title = "v" + u.pending.Version() + " 更新包已验证"
		subtitle = "选择“退出时更新”可继续工作，退出后静默升级。选择“稍后”则不自动安装。"
		detail = a.installImpact()
		icon, tint = "CheckCircle2", green
		caption, button, fn = "退出时更新", "Clock3", a.toggleExitUpdate
		actionID, later = "update-on-exit", "稍后"
		if u.installOnExit {
			title = "将在退出时更新到 v" + u.pending.Version()
			subtitle = "当前会话不受影响。正常退出后将静默升级，不会自动重新打开 HShell。"
			caption, button, fn, actionID = "关闭", "", a.dismiss, "close-about"
		}
	case u.cancel != nil:
		caption, fn = "检查中…", nil
		title, subtitle, detail = "正在检查新版本…", "正在获取版本和更新说明。", "检查不会下载或安装更新。"
		icon = "RefreshCw"
		if u.total > 0 {
			caption = "下载中…"
			title = "正在下载 v" + u.release.Version
			subtitle = fmt.Sprintf("%.1f / %.1f MiB    %d%%", float64(u.received)/(1<<20), float64(u.total)/(1<<20), u.received*100/u.total)
			detail = ""
			track := rect{box.x + 42, box.y + 71, box.w - 64, 6}
			c.box(track, faint, faint, 3)
			if n := int(u.received * int64(track.w) / u.total); n > 0 {
				track.w = n
				c.box(track, blue, blue, 3)
			}
		}
	case u.failed != "":
		icon, tint = "TriangleAlert", red
		title, subtitle, detail = "更新未完成", u.failed, "可在“帮助 → 错误码查询”查看排查方法。"
		if u.total > 0 {
			title = "下载更新失败"
		}
		caption = "重新检查"
		if u.checkIssue == diag.UpdateManual || u.checkIssue == diag.UpdateIntegrity {
			caption, button, fn, actionID = "官方发布页", "ExternalLink", a.openReleasePage, "open-releases"
			if u.checkIssue == diag.UpdateManual {
				title, tint = "需要手动升级一次", blue
				detail = "先保存工作并从托盘退出，再用同一 Windows 账户安装到原目录，保留连接和设置。"
			} else {
				title = "无法验证更新，已停止下载"
				detail = "请核对官方发布页的版本要求。若需手动覆盖安装，请勿先卸载。不要运行未通过验证的文件。"
			}
		}
	case u.availableVersion() != "":
		approved := u.release
		title = fmt.Sprintf("是否下载 HShell v%s 更新？（%.2f MiB）", approved.Version, float64(approved.Size)/(1<<20))
		subtitle = approved.Summary()
		detail = "选择“暂不更新”不会下载或安装。下载完成后会单独询问是否安装。"
		icon, caption, button = "ArrowDownToLine", "下载更新", "Download"
		actionID, later = "download-update", "暂不更新"
		fn = func() { a.startDownload(approved) }
	case u.checked:
		title, subtitle, detail = "当前已是最新版本", "HShell v"+version+"   ·   Windows x64", "更新清单已通过签名验证。"
		icon, tint = "CheckCircle2", green
	}
	c.symbol(rect{box.x + 15, box.y + 15, 18, 18}, icon, tint)
	c.text(rect{box.x + 42, box.y + 10, box.w - 50, 26}, title, 14, bold, textColor, left)
	c.text(rect{box.x + 42, box.y + 37, box.w - 51, 24}, subtitle, 13, normal, label, left)
	c.text(rect{box.x + 42, box.y + 61, box.w - 51, 23}, detail, 12, normal, label, left)
	notesY := box.bottom() + 12
	a.drawReleaseNotes(rect{x, notesY, r.w - 48, r.bottom() - 68 - notesY})
	by := r.bottom() - 50
	c.fill(rect{r.x + 1, by - 12, r.w - 2, 1}, border)
	a.link("release-history", rect{x - 5, by, 133, 33}, "全部版本日志", "Clock3", blue, a.releaseHistory)
	if u.pending != nil {
		byX := r.right() - 287
		a.button("install-update", rect{byX, by, 126, 33}, "更新并重启", "RefreshCw", false, a.installUpdate)
		if u.installOnExit {
			a.button("update-on-exit", rect{byX - 139, by, 129, 33}, "取消退出时更新", "", false, a.toggleExitUpdate)
		} else {
			a.button("close-about", rect{byX - 92, by, 82, 33}, later, "", false, a.dismiss)
		}
	} else {
		if actionID == "download-update" || actionID == "open-releases" {
			a.link("recheck-update", rect{r.right() - 355, by, 103, 33}, "重新检查", "RefreshCw", label, a.checkUpdate)
		}
		a.button("close-about", rect{r.right() - 243, by, 82, 33}, later, "", false, a.dismiss)
	}
	a.button(actionID, rect{r.right() - 151, by, 127, 33}, caption, button, true, fn)
}
