package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/update"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Posted mouse messages can run before the next WM_PAINT. A dialog
// transition must retire the old hit targets immediately.
func TestDialogClickBeforeRepaint(t *testing.T) {
	z := newStudio(t)
	button := func(id string) rect {
		t.Helper()
		for _, area := range z.areas {
			if area.id == id {
				return area.rect
			}
		}
		t.Fatal("missing button", id)
		return rect{}
	}
	click := func(r rect) {
		x, y := r.x+r.w/2, r.y+r.h/2
		z.pointer(win.WM_LBUTTONDOWN, x, y)
		z.pointer(win.WM_LBUTTONUP, x, y)
	}
	newButton := button("new")
	z.monitorItems()
	dialog := z.modal
	click(newButton)
	if z.modal != dialog {
		t.Fatal("background click replaced the dialog before repaint")
	}
	z.render()
	metric := button("metric-0")
	z.dismiss()
	before := dialog.checkedMetrics
	click(metric)
	if before != dialog.checkedMetrics {
		t.Fatal("click delivered to a dismissed dialog")
	}
}

// A single Windows wakeup can represent many callbacks. Deliver all of
// them, including the last one, even if no further network work arrives.
func TestCoalescedWakeups(t *testing.T) {
	z := newStudio(t)
	z.drain()
	delivered := 0
	const count = 100
	for range count {
		z.post(func() { delivered++ })
	}
	// Simulate a nested Windows loop consuming the only wakeup.
	windows.WaitForSingleObject(z.wake, 0)
	const deadline = 872
	win.SetTimer(z.hwnd, deadline, 2000, 0)
	defer win.KillTimer(z.hwnd, deadline)
	msg := &z.message
	for delivered < count {
		if z.nextMessage() <= 0 || msg.Message == win.WM_TIMER && msg.WParam == deadline {
			t.Fatalf("stranded %d callbacks", count-delivered)
		}
		win.TranslateMessage(msg)
		win.DispatchMessage(msg)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(35 * time.Millisecond)
		z.post(func() { delivered++ })
		close(done)
	}()
	for delivered == count {
		if z.nextMessage() <= 0 || msg.Message == win.WM_TIMER && msg.WParam == deadline {
			t.Fatal("event did not wake idle UI")
		}
		win.TranslateMessage(msg)
		win.DispatchMessage(msg)
	}
	<-done
	if delivered != count+1 {
		t.Fatal("wrong wake count", delivered)
	}
}

func TestSelectionEdgeScroll(t *testing.T) {
	z := newStudio(t)
	_, s := z.launch()
	z.feed(s, []byte(strings.Repeat("row-001\r\n", 45)))
	z.render()
	x, y := z.loc.term.x+15, z.loc.term.y+18
	z.pointer(win.WM_LBUTTONDOWN, x, y)
	z.pointer(win.WM_MOUSEMOVE, x, y-60)
	if !z.scrollArmed {
		t.Fatal("selection did not start scrolling")
	}
	win.SendMessage(z.hwnd, win.WM_TIMER, selectionTimer, 0)
	if s.term.ScrollOffset() == 0 {
		t.Fatal("no scrollback selected")
	}
	z.pointer(win.WM_LBUTTONUP, x, y-60)
	if z.scrollArmed || z.drag != "" {
		t.Fatal("selection timer remained active")
	}
	if !strings.Contains(z.clipboard.s, "row-001") {
		t.Fatalf("clipboard: %q", z.clipboard.s)
	}
}

func TestClipboardGestures(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	z.command(cmdNumbers)
	z.render()
	const line = "/opt/服务-3.1/log.txt  192.0.2.57  参数"
	z.feed(tab, []byte("\x1b[2J\x1b[H"+line+"\r\nABC 123\r\nDEF 456"))
	cw, ch := z.cellSize()
	pointer := func(msg uint32, col, row int) {
		z.pointer(msg, z.loc.term.x+14+z.gutter()+col*cw+cw/2, z.loc.term.y+10+row*ch+ch/2)
	}
	wire := func(want string) {
		t.Helper()
		select {
		case got := <-srv.Inputs:
			if got != want {
				t.Fatalf("sent %q instead of %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing input")
		}
	}
	drag := func(x1, y1, x2, y2 int) {
		pointer(win.WM_LBUTTONDOWN, x1, y1)
		pointer(win.WM_MOUSEMOVE, x2, y2)
		pointer(win.WM_LBUTTONUP, x2, y2)
	}
	z.pointer(win.WM_LBUTTONDOWN, z.loc.term.x+8, z.loc.term.y+10+ch/2)
	z.pointer(win.WM_LBUTTONUP, z.loc.term.x+8, z.loc.term.y+10+ch/2)
	if z.clipboard.s != line {
		t.Fatal("line number click must copy text only", z.clipboard.s)
	}
	z.command(cmdSelectionToCommand)
	if z.value("command") != line {
		t.Fatal("selection was not transferred to the edit field")
	}
	z.set("command", "")
	drag(2, 1, 0, 1)
	if tab.text() != "ABC" || z.clipboard.s != "ABC" {
		t.Fatalf("reverse drag: %q", tab.text())
	}
	z.clipboard.s = "clipboard changed after selection"
	z.feed(tab, []byte("\x1b[2;1Hnew"))
	pointer(win.WM_RBUTTONUP, 9, 3)
	wire("ABC")
	if tab.selection {
		t.Fatal("stale highlight after paste")
	}
	pointer(win.WM_RBUTTONUP, 9, 3)
	wire(z.clipboard.s)
	pointer(win.WM_LBUTTONDBLCLK, 6, 0)
	pointer(win.WM_LBUTTONUP, 6, 0)
	if z.clipboard.s != "/opt/服务-3.1/log.txt" {
		t.Fatal(z.clipboard.s)
	}
	pointer(win.WM_LBUTTONDOWN, 6, 0)
	pointer(win.WM_LBUTTONUP, 6, 0)
	if z.clipboard.s != line {
		t.Fatalf("triple click got %q", z.clipboard.s)
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	if tab.selection {
		t.Fatal("Esc did not clear selection")
	}
	pointer(win.WM_LBUTTONDBLCLK, 0, 1)
	pointer(win.WM_MOUSEMOVE, 5, 1)
	pointer(win.WM_LBUTTONUP, 5, 1)
	if z.clipboard.s != "new 123" {
		t.Fatalf("word drag got %q", z.clipboard.s)
	}
	z.beginSelection(uv.Pos(4, 1), false, false, true)
	pointer(win.WM_MOUSEMOVE, 6, 2)
	pointer(win.WM_LBUTTONUP, 6, 2)
	if z.clipboard.s != "123\r\n456" {
		t.Fatalf("block selection got %q", z.clipboard.s)
	}
	z.command(cmdCopyOnSelect)
	z.clipboard.s = "external clipboard"
	drag(0, 2, 2, 2)
	if z.clipboard.s != "external clipboard" || tab.text() != "DEF" {
		t.Fatal("manual copy preference")
	}
	z.press('V', z.hwnd, cvt.ModCtrl)
	wire("external clipboard")
	drag(0, 2, 2, 2)
	pointer(win.WM_RBUTTONUP, 8, 3)
	wire("DEF")
	select {
	case v := <-srv.Inputs:
		t.Fatalf("unexpected extra command %q", v)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestLiveTerminalSearch(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.feed(tab, []byte("\x1b[2J\x1b[Hhistoric-ID\r\n"+strings.Repeat("line\r\n", 32)+"\x1b[2J\x1b[H中文 BeTa beta BETA\r\nservice-node-14\r\n中文信息\r\n"))
	tab.term.SetScrollOffset(0)
	z.command(cmdFind)
	z.render()
	z.set("query", "beta")
	z.render()
	s := &tab.search
	if s.visible != 3 || tab.selection || tab.term.ScrollOffset() != 0 {
		t.Fatalf("wanted 3 live highlights, got %d", s.visible)
	}
	for _, x := range []int{5, 10, 15} {
		if s.marks[x] != 1 {
			t.Fatal("bad CJK width mapping", x)
		}
	}
	z.find(1)
	z.render()
	if s.total != 3 || s.index != 1 || s.marks[5] != 2 || s.marks[10] != 1 {
		t.Fatalf("total=%d index=%d chosen=%v cells=%v", s.total, s.index, s.current, s.marks[:23])
	}
	z.feed(tab, []byte("more output"))
	z.press(win.VK_F3, z.fieldsHandle("query"), 0)
	if s.index != 2 {
		t.Fatal("next result")
	}
	z.press(win.VK_F3, z.fieldsHandle("query"), cvt.ModShift)
	if s.index != 1 {
		t.Fatal("previous result")
	}
	z.set("query", "中文")
	z.render()
	if s.visible != 2 || s.marks[0] != 1 || s.marks[2] != 1 {
		t.Fatal("wide text was skipped")
	}
	z.set("query", "svnd14")
	z.render()
	if s.visible != 0 {
		t.Fatal("exact search treated as fuzzy")
	}
	for _, area := range z.areas {
		if area.id == "fuzzy" {
			t.Fatal("obsolete search mode is still interactive")
		}
	}
	z.feed(tab, []byte("\r\ninput output IO io"))
	z.set("query", "io")
	z.render()
	if s.visible != 2 {
		t.Fatal("io should match only adjacent letters, regardless of case", s.visible)
	}
	z.find(1)
	z.render()
	if s.total != 2 || s.current.to.X != s.current.from.X+1 {
		t.Fatal("full history and viewport matching disagree", s.total, s.current)
	}
	z.set("query", "historic-id")
	z.render()
	if s.visible != 0 || tab.term.ScrollOffset() != 0 {
		t.Fatal("typing moved the viewport")
	}
	z.find(1)
	z.render()
	if tab.term.ScrollOffset() == 0 || !s.chosen || s.visible != 1 {
		t.Fatal("history navigation failed")
	}
	z.command(cmdBottom)
	if tab.term.ScrollOffset() != 0 {
		t.Fatal("return to bottom")
	}
	z.set("query", "zzzz")
	z.feed(tab, []byte("zzzz"))
	z.render()
	if s.visible != 1 {
		t.Fatal("output did not update highlights")
	}
	z.set("query", "")
	z.render()
	if len(s.marks) != 0 || s.chosen {
		t.Fatal("stale highlight")
	}
	z.toggleFind(false)
	if tab.finding || s.marks != nil {
		t.Fatal("search buffer retained on close")
	}
}

func TestSearchAcrossSoftWrap(t *testing.T) {
	tab := newSession(blank(), 10, 5, 100)
	defer tab.close()
	tab.term.Write([]byte("12345678abCD\r\nab\r\ncd"))
	tab.search.set("ABcd")
	m := tab.visibleMatches(tab.term.PaintView(), nil)
	if len(m) != 50 || m[8] != 1 || m[9] != 1 || m[10] != 1 || m[11] != 1 || tab.search.visible != 1 {
		t.Fatalf("soft wraps vs hard breaks: %v", m)
	}
}

func TestNativeApplicationMenu(t *testing.T) {
	z := newStudio(t)
	if z.menuHandle == 0 || win.GetMenuItemCount(z.menuHandle) != int32(len(groups)+1) {
		t.Fatal("menu missing")
	}
	seen := map[int]bool{}
	for i, g := range groups {
		sub := win.GetSubMenu(z.menuHandle, int32(i))
		if sub == 0 || win.GetMenuItemCount(sub) != int32(len(g.items)) {
			t.Fatalf("menu %s", g.title)
		}
		win.SendMessage(z.hwnd, win.WM_INITMENUPOPUP, uintptr(sub), uintptr(i))
		for j, v := range g.items {
			if v.id == 0 {
				continue
			}
			if options := submenuOptions(v.id); len(options) > 0 {
				child := win.GetSubMenu(sub, int32(j))
				if child == 0 || win.GetMenuItemCount(child) != int32(len(options)) {
					t.Fatal("missing choices", v.title)
				}
				checked := 0
				for k, opt := range options {
					if seen[opt.id] || int(win.GetMenuItemID(child, int32(k))) != opt.id {
						t.Fatal("option id", opt.title)
					}
					if z.checked(opt.id) {
						checked++
					}
					seen[opt.id] = true
				}
				if checked != 1 {
					t.Fatal("invalid menu selection", v.title)
				}
				continue
			}
			if seen[v.id] || int(win.GetMenuItemID(sub, int32(j))) != v.id {
				t.Fatal("command id", v.title)
			}
			seen[v.id] = true
		}
	}
	for _, id := range []int{cmdCopy, cmdPaste, cmdDisconnect, cmdReconnectAll, cmdRefresh, cmdClone, cmdFind, cmdDownload} {
		if z.canRun(id) {
			t.Fatal("command enabled without session", id)
		}
		z.command(id)
	}
	win.SendMessage(z.hwnd, win.WM_COMMAND, cmdAbout, 0)
	if !z.showingAbout() || z.updates.cancel != nil || z.updates.checked {
		t.Fatal("opening About must not access the network")
	}
	win.SendMessage(z.hwnd, win.WM_COMMAND, cmdNew, 0)
	if !z.showingAbout() {
		t.Fatal("menu bypassed modal")
	}
	z.dismiss()
	win.SendMessage(z.hwnd, win.WM_SYSCOMMAND, sysAbout, 0)
	if !z.showingAbout() {
		t.Fatal("title icon action")
	}
	z.dismiss()
	_, tab := z.launch()
	cols := tab.term.Width()
	win.SendMessage(z.hwnd, win.WM_COMMAND, cmdNumbers, 0)
	if tab.term.Width() >= cols || !z.checked(cmdNumbers) {
		t.Fatal("numbers did not reserve their own columns")
	}
	z.command(cmdCopyPath)
	if z.clipboard.s != z.files.list.Path {
		t.Fatal("copy remote path")
	}
	z.command(cmdNumbers)
	if tab.term.Width() != cols {
		t.Fatal("terminal width was not restored")
	}
	z.command(cmdDisconnect)
	if z.modal == nil || z.modal.kind != "session" || !tab.online() {
		t.Fatal("disconnect needs confirmation")
	}
}

type pendingDouble struct{ closed, installed, relaunch bool }

const testUpdateVersion = "1.6.3"

func (p *pendingDouble) Close() { p.closed = true }
func (p *pendingDouble) Install(relaunch bool) error {
	p.installed, p.relaunch = true, relaunch
	return nil
}
func (p *pendingDouble) Version() string { return testUpdateVersion }

func TestStartupVersion(t *testing.T) {
	z := newStudio(t)
	changes, err := update.ReleaseNotes(version)
	if err != nil {
		t.Fatal(err)
	}
	for len(changes) < 10 {
		changes = append(changes, "新增｜测试日志分页")
	}
	sample := &update.Manifest{Version: testUpdateVersion, Changes: changes, Size: 7696384}
	z.updates.lookup = func(ctx context.Context, ver string) (*update.Manifest, error) {
		if ver != version || ctx.Err() != nil {
			return nil, update.ErrNetwork
		}
		return sample, nil
	}
	z.checkAtStartup()
	z.wait("signed startup summary", func() bool { return z.updates.checked })
	z.updates.lookup = func(context.Context, string) (*update.Manifest, error) { panic("second probe") }
	z.checkAtStartup()
	if z.updates.availableVersion() != sample.Version || z.updates.pending != nil || z.updates.cancel != nil || z.modal != nil || !strings.Contains(z.notice, sample.Summary()) {
		t.Fatal("startup must only announce verified changes", z.notice)
	}
	z.snap("full-update-alert-demo")
	z.click("update-notice", false)
	if !z.showingAbout() {
		t.Fatal("notification did not open About")
	}
	z.snap("full-update-notes-demo")
	z.click("notes-next", false)
	if z.modal.top != 1 {
		t.Fatal("notes did not paginate")
	}
	z.click("notes-previous", false)
	z.click("release-history", false)
	h := z.value("notices")
	if !strings.Contains(h, "v1.0.0") || !strings.Contains(h, version) || !strings.Contains(h, "v"+sample.Version) || !strings.Contains(h, "托盘") {
		t.Fatal("incomplete version history")
	}
	z.click("dialog-close", false)
	if !z.showingAbout() {
		t.Fatal("return to About")
	}
	z.dismiss()
	z.click("new-version", false)
	if !z.showingAbout() {
		t.Fatal("persistent page link")
	}
	z.dimensions(860, 530, 144)
	z.snap("update-compact-demo")
	z.dismiss()
}
func TestStartupOffline(t *testing.T) {
	z := newStudio(t)
	z.updates.lookup = func(context.Context, string) (*update.Manifest, error) {
		return nil, fmt.Errorf("system details")
	}
	z.checkAtStartup()
	z.wait("offline check", func() bool { return z.updates.checked })
	if z.updates.failed != updateMessage(update.ErrNetwork) || z.modal != nil || z.notice != "" || z.updates.pending != nil || z.updates.release != nil {
		t.Fatal("offline startup must remain unobtrusive")
	}
	z.about()
	z.click("release-history", false)
	if !strings.Contains(z.value("notices"), "v"+version) {
		t.Fatal("current version offline notes unavailable")
	}
}

func TestInstallRequiresConsent(t *testing.T) {
	z := newStudio(t)
	p := &pendingDouble{}
	z.updates.release = &update.Manifest{Version: p.Version(), Changes: []string{"概览｜优化连接体验", "修复｜改进会话恢复", "优化｜改善高分屏显示"}}
	z.finishDownload(p, nil)
	if z.closing || z.updates.installNow || p.installed || !z.showingAbout() {
		t.Fatal("an idle client must ask before installing")
	}
	z.render()
	z.submitDialog(true) // An accidental Enter while typing never consents.
	if z.updates.installNow || z.closing {
		t.Fatal("Enter triggered installation")
	}
	z.click("about-logo", false)
	z.click("close-about", false)
	z.offerInstall()
	if z.modal != nil || z.updates.installNow || z.updates.pending != p {
		t.Fatal("later did not retain the update quietly")
	}
	z.click("about", false)
	z.render()
	var approve func()
	for _, area := range z.areas {
		if area.id == "install-update" {
			approve = area.click
		}
	}
	if approve == nil {
		t.Fatal("no explicit install button")
	}
	approve()
	if !z.closing || !z.updates.installNow || p.installed {
		t.Fatal("approval must close the client before installation")
	}
	var quit win.MSG
	win.PeekMessage(&quit, 0, win.WM_QUIT, win.WM_QUIT, win.PM_REMOVE)
	z.hwnd = 0
	p.Close()
	z.updates.pending = nil
}
func TestInstallWaitsForVisibleWindow(t *testing.T) {
	z := newStudio(t)
	z.hidden = true
	z.settings()
	active := z.modal
	p := &pendingDouble{}
	z.updates.release = &update.Manifest{Version: p.Version()}
	z.finishDownload(p, nil)
	if z.closing || z.updates.installNow || !z.updates.askInstall || z.modal != active {
		t.Fatal("hidden window or dialog interrupted")
	}
	z.hidden = false
	z.offerInstall()
	if z.modal != active {
		t.Fatal("overwrote open dialog")
	}
	z.dismiss()
	z.offerInstall()
	if !z.showingAbout() || z.updates.askInstall || z.closing || z.updates.installNow {
		t.Fatal("missing prompt on restore")
	}
	p.Close()
	z.updates.pending = nil
}

func TestManualCheckRequiresDownloadConsent(t *testing.T) {
	z := newStudio(t)
	var checks, downloads atomic.Int32
	p := &pendingDouble{}
	z.updates.lookup = func(ctx context.Context, current string) (*update.Manifest, error) {
		n := checks.Add(1)
		if current != version {
			return nil, update.ErrIntegrity
		}
		return &update.Manifest{Version: p.Version(), Changes: []string{"概览｜可在文件列表查看新版功能", "新增｜补充文件操作菜单"}, Size: 7696384, Signature: fmt.Sprint(n)}, nil
	}
	z.updates.download = func(ctx context.Context, m update.Manifest, progress update.Progress) (upgrade, error) {
		downloads.Add(1)
		if m.Signature != "3" {
			return nil, update.ErrIntegrity
		}
		return p, nil
	}
	waitForResult := func() {
		t.Helper()
		z.wait("metadata only", func() bool { return z.updates.checked })
		z.render()
		if !z.showingAbout() || z.updates.availableVersion() != p.Version() || downloads.Load() != 0 || z.updates.pending != nil || z.updates.total != 0 || z.updates.installNow || z.closing {
			t.Fatal("checking must not download, install or restart")
		}
	}
	z.command(cmdUpdate)
	waitForResult()
	first := z.updates.release
	z.click("close-about", false)
	z.startDownload(first)
	if z.modal != nil || z.updates.cancel != nil {
		t.Fatal("declined update was authorized")
	}
	z.command(cmdUpdate)
	waitForResult()
	z.press(win.VK_RETURN, z.hwnd, 0)
	if z.updates.cancel != nil || z.updates.pending != nil {
		t.Fatal("Enter authorized a download")
	}
	z.dismiss()
	z.about()
	z.click("recheck-update", false)
	waitForResult()
	z.startDownload(first)
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	if z.modal != nil || z.updates.cancel != nil || downloads.Load() != 0 || checks.Load() != 3 {
		t.Fatal("stale confirmation or Escape started an update")
	}
	z.about()
	z.snap("full-confirm-update")
	z.click("download-update", false)
	z.wait("approved download", func() bool { return z.updates.cancel == nil })
	if downloads.Load() != 1 || checks.Load() != 3 || z.updates.pending != p || p.installed || z.updates.installNow || z.closing {
		t.Fatal("must stage approved release once, then ask separately before restart")
	}
	z.click("close-about", false)
	p.Close()
	z.updates.pending = nil
}

func TestCloseDuringUpdateCheck(t *testing.T) {
	z := newStudio(t)
	result := make(chan struct{})
	z.updates.lookup = func(ctx context.Context, current string) (*update.Manifest, error) {
		select {
		case <-result:
			return &update.Manifest{Version: testUpdateVersion, Size: 1024, Changes: releaseEntries[0].Changes}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	z.updates.download = func(context.Context, update.Manifest, update.Progress) (upgrade, error) {
		panic("closed dialog downloaded an update")
	}
	z.about()
	z.click("check-update", false)
	z.click("dialog-close", false)
	close(result)
	z.wait("closed lookup", func() bool { return z.updates.checked })
	if z.modal != nil || z.updates.cancel != nil || z.updates.pending != nil || z.updates.availableVersion() == "" {
		t.Fatal("checking reopened a closed dialog or downloaded")
	}
}

func TestAboutUpdates(t *testing.T) {
	z := newStudio(t)
	z.about()
	if !z.showingAbout() {
		t.Fatal("About did not open")
	}
	z.updates.lookup = func(context.Context, string) (*update.Manifest, error) {
		return nil, fmt.Errorf("untrusted URL: %w", update.ErrIntegrity)
	}
	z.click("check-update", false)
	z.wait("reject unsigned update", func() bool { return z.updates.checked })
	if z.updates.failed != updateMessage(update.ErrIntegrity) {
		t.Fatal("untrusted diagnostic text")
	}
	z.updates.lookup = func(context.Context, string) (*update.Manifest, error) { return nil, update.ErrManual }
	z.click("recheck-update", false)
	z.wait("manual installation notice", func() bool { return z.updates.checked })
	z.render()
	link := false
	for _, area := range z.areas {
		if area.id == "download-update" || area.id == "install-update" {
			t.Fatal("manual notice exposed an installation action")
		}
		link = link || area.id == "open-releases"
	}
	if !link || z.updates.failed != updateMessage(update.ErrManual) || z.updates.release != nil {
		t.Fatal("manual installation guidance missing")
	}
	z.updates.lookup = func(context.Context, string) (*update.Manifest, error) { return nil, nil }
	z.click("recheck-update", false)
	z.wait("latest", func() bool { return z.updates.checked })
	if z.updates.failed != "" || z.closing {
		t.Fatal("no updates")
	}
	z.dismiss()
	_, s := z.launch()
	z.about()
	if !strings.Contains(z.installImpact(), "1 个 SSH 会话") {
		t.Fatal("missing SSH impact warning")
	}
	p := &pendingDouble{}
	started := make(chan struct{})
	proceed := make(chan struct{})
	z.updates.release = &update.Manifest{Version: p.Version(), Changes: releaseEntries[0].Changes, Size: 100}
	var downloads atomic.Int32
	z.updates.download = func(ctx context.Context, approved update.Manifest, report update.Progress) (upgrade, error) {
		downloads.Add(1)
		report(25, 100)
		close(started)
		select {
		case <-proceed:
			return p, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	z.click("download-update", false)
	<-started
	z.wait("progress", func() bool { return z.updates.received == 25 })
	z.startDownload(z.updates.release)
	z.checkUpdate()
	z.render()
	close(proceed)
	z.wait("verified package", func() bool { return z.updates.pending != nil })
	z.render()
	if downloads.Load() != 1 || !s.online() || z.closing || p.closed || p.installed || z.updates.installNow {
		t.Fatal("update disturbed a session")
	}
	z.snap("full-restart-demo")
	z.click("close-about", false)
	if z.modal != nil || z.updates.installNow || z.closing || !s.online() {
		t.Fatal("later disconnected the session")
	}
	z.about()
	if z.updates.pending != p {
		t.Fatal("verified update lost")
	}
	z.click("update-on-exit", false)
	if !s.online() || !z.updates.installOnExit || z.closing || p.installed || p.closed {
		t.Fatal("scheduling an update must not disturb an active connection")
	}
	p.Close()
	z.updates.pending = nil
}

func TestManualInstallAfterDownloadCheck(t *testing.T) {
	z := newStudio(t)
	z.updates.release = &update.Manifest{Version: testUpdateVersion, Size: 100, Changes: releaseEntries[0].Changes}
	z.updates.total = 100
	z.about()
	z.finishDownload(nil, update.ErrManual)
	z.render()
	if z.updates.pending != nil || z.updates.checkIssue != diag.UpdateManual {
		t.Fatal("missing registration should allow manual upgrade only")
	}
	found := false
	for _, area := range z.areas {
		if area.id == "install-update" || area.id == "update-on-exit" || area.id == "download-update" {
			t.Fatal("unexpected in-app action", area.id)
		}
		found = found || area.id == "open-releases"
	}
	if !found {
		t.Fatal("missing manual upgrade link")
	}
}

func TestScheduleAndCancelUpdate(t *testing.T) {
	z := newStudio(t)
	p := &pendingDouble{}
	z.updates.release = &update.Manifest{Version: p.Version(), Changes: releaseEntries[0].Changes}
	z.finishDownload(p, nil)
	z.click("update-on-exit", false)
	if !z.updates.installOnExit || z.updates.installNow || z.closing || p.installed || p.closed ||
		z.modal != nil || !strings.Contains(z.versionLabel(), "退出时更新") {
		t.Fatal("deferred update interrupted the session or lost its indicator")
	}
	z.about()
	z.click("close-about", false)
	if !z.updates.installOnExit || z.closing || p.installed {
		t.Fatal("closing About changed the update decision")
	}
	z.about()
	z.click("update-on-exit", false)
	if z.updates.installOnExit || z.updates.pending != p || z.closing || p.installed {
		t.Fatal("cancel did not return to the staged state")
	}
	if err := z.updates.finishOnExit(true, nil); err != nil || p.installed || !p.closed {
		t.Fatal("cancelled upgrade was launched", err)
	}
}

func TestMSIOnlyOnExplicitInstall(t *testing.T) {
	for _, tc := range []struct{ now, onExit, closing, fail, want bool }{
		{false, false, true, false, false},
		{true, false, false, false, false},
		{true, false, true, true, false},
		{true, false, true, false, true},
		{false, true, false, false, false},
		{false, true, true, true, false},
		{false, true, true, false, true},
		{true, true, true, false, true},
	} {
		p := &pendingDouble{}
		u := updateUI{pending: p, installNow: tc.now, installOnExit: tc.onExit}
		var err error
		if tc.fail {
			err = update.ErrDisk
		}
		if got := u.finishOnExit(tc.closing, err); got != err || p.installed != tc.want || p.relaunch != (tc.want && tc.now) || !p.closed {
			t.Fatalf("unexpected MSI handoff %+v: %+v %v", tc, p, got)
		}
	}
}
