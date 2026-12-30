package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
)

// Render and interact with our own invisible test window. No desktop capture,
// system clipboard access, real credentials or user profile data is involved.
type testClipboard struct{ s string }

func (m *testClipboard) put(_ win.HWND, s string) error { m.s = s; return nil }
func (m *testClipboard) get(_ win.HWND) (string, error) { return m.s, nil }

type studio struct {
	*desktop
	t         *testing.T
	clipboard *testClipboard
}

// Initialize the local Winsock listener before the first hidden GUI is
// created and destroyed. Some Windows socket providers otherwise block on
// their first bind when a previous test owned the desktop message queue.
var prepareLoopback = sync.OnceValue(func() error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	return ln.Close()
})

func newStudio(t *testing.T) *studio {
	t.Helper()
	if os.Getenv("HSHELL_UI_TEST") != "1" {
		t.Skip("set HSHELL_UI_TEST=1 on a Windows desktop")
	}
	if err := prepareLoopback(); err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	a, err := newDesktop(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.create(); err != nil {
		t.Fatal(err)
	}
	mem := &testClipboard{}
	old := clip
	clip = mem
	t.Cleanup(func() {
		a.ready = false
		win.DestroyWindow(a.hwnd)
		a.shutdown()
		clip = old
	})
	z := &studio{a, t, mem}
	z.dimensions(1364, 821, 96)
	return z
}
func (z *studio) dimensions(w, h, dpi int) {
	z.t.Helper()
	dc := win.GetDC(z.hwnd)
	if dc == 0 {
		z.t.Fatal("missing device context")
	}
	defer win.ReleaseDC(z.hwnd, dc)
	if !z.c.size(dc, int32(w*dpi/96), int32(h*dpi/96), dpi) {
		z.t.Fatal("no back buffer")
	}
	z.w, z.h = w, h
	z.render()
	z.resizeTerminal()
	z.render()
}
func (z *studio) snap(name string) {
	z.t.Helper()
	z.render()
	z.snapWindow(name, z.hwnd, &z.c)
}

func (z *studio) snapWindow(name string, hwnd win.HWND, c *canvas) {
	z.t.Helper()
	dir := os.Getenv("HSHELL_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		z.t.Fatal(err)
	}
	dc := c.dc
	origin := gdi.NewProc("SetViewportOrgEx")
	for _, f := range z.fields {
		if win.GetParent(f.hwnd) != hwnd || !f.shown || !f.visible {
			continue
		}
		saved := win.SaveDC(dc)
		win.IntersectClipRect(dc, f.area.Left, f.area.Top, f.area.Right, f.area.Bottom)
		origin.Call(uintptr(dc), uintptr(f.area.Left), uintptr(f.area.Top), 0)
		win.SendMessage(f.hwnd, 0x317, uintptr(dc), 4|8) // WM_PRINT, PRF_CLIENT|PRF_ERASEBKGND
		win.RestoreDC(dc, saved)
	}
	client := &c.bitmap
	if strings.HasPrefix(name, "full-") {
		var window, area win.RECT
		win.GetWindowRect(hwnd, &window)
		win.GetClientRect(hwnd, &area)
		dw, dh := window.Right-window.Left-area.Right, window.Bottom-window.Top-area.Bottom
		win.SetWindowPos(hwnd, 0, 0, 0, c.w+dw, c.h+dh, win.SWP_NOMOVE|win.SWP_NOZORDER|win.SWP_NOACTIVATE)
		var origin win.POINT
		win.ClientToScreen(hwnd, &origin)
		win.GetWindowRect(hwnd, &window)
		var frame bitmap
		if !frame.create(c.dc, window.Right-window.Left, window.Bottom-window.Top) {
			z.t.Fatal("create window frame")
		}
		defer frame.release()
		// WM_PRINT with PRF_NONCLIENT targets this test HWND only and
		// includes the native System menu, title and menu bar.
		win.SendMessage(hwnd, 0x0317, uintptr(frame.dc), 0x2)
		win.BitBlt(frame.dc, origin.X-window.Left, origin.Y-window.Top, c.w, c.h, c.dc, 0, 0, win.SRCCOPY)
		client = &frame
	}
	gdi.NewProc("GdiFlush").Call()
	w, h := int(client.w), int(client.h)
	pixels := unsafe.Slice((*uint32)(client.data), w*h)
	frame := image.NewRGBA(image.Rect(0, 0, w, h))
	for i, v := range pixels {
		at := i * 4
		frame.Pix[at] = byte(v >> 16)
		frame.Pix[at+1] = byte(v >> 8)
		frame.Pix[at+2] = byte(v)
		frame.Pix[at+3] = 255
	}
	f, e := os.Create(filepath.Join(dir, name+".png"))
	if e != nil {
		z.t.Fatal(e)
	}
	defer f.Close()
	if e = png.Encode(f, frame); e != nil {
		z.t.Fatal(e)
	}
}
func (z *studio) click(id string, twice bool) {
	z.t.Helper()
	z.render()
	for _, area := range z.areas {
		if area.id != id {
			continue
		}
		x, y := area.x+area.w/2, area.y+area.h/2
		if twice {
			z.pointer(win.WM_LBUTTONDBLCLK, x, y)
		} else {
			z.pointer(win.WM_LBUTTONDOWN, x, y)
		}
		z.pointer(win.WM_LBUTTONUP, x, y)
		z.render()
		return
	}
	z.t.Fatalf("missing area %q, %s", id, z.notice)
}
func (z *studio) wait(label string, cond func() bool) {
	z.t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for !cond() {
		select {
		case fn := <-z.work:
			fn()
		case <-deadline.C:
			var reason string
			if z.active != nil {
				reason = z.active.state + " " + z.active.msg
			}
			z.t.Fatalf("timeout: %s (%s %s %s)", label, reason, z.files.error, z.notice)
		}
	}
}

func (z *studio) sample() { z.queueSample(0) }

func (z *studio) launch() (*testssh.Server, *sessionTab) {
	z.t.Helper()
	s, err := testssh.Start(nil)
	if err != nil {
		z.t.Fatal(err)
	}
	z.t.Cleanup(s.Close)
	z.snap("home")
	if err := z.book.SaveGroup("", "本机测试", nil); err != nil {
		z.t.Fatal(err)
	}
	z.click("new", false)
	z.set("name", "开发服务器")
	z.set("host", "127.0.0.1")
	z.set("user", "demo")
	z.set("port", strconv.Itoa(s.Port))
	z.set("group", "本机测试")
	z.snap("editor")
	z.set("secret", s.Password)
	z.click("save", false)
	if len(z.profiles) != 1 || !z.profiles[0].Remembered {
		z.t.Fatal("profile not saved", z.notice)
	}
	id := z.profiles[0].ID
	z.click("profile-"+id+"-edit", false)
	z.set("name", "开发环境 · Linux")
	z.click("save", false)
	if z.profiles[0].Name != "开发环境 · Linux" {
		z.t.Fatal("edit failed")
	}
	z.notice = ""
	z.snap("manager")
	z.click("profile-"+id, true)
	z.wait("host check", func() bool { return z.modal != nil })
	if z.modal.kind != "trust" || z.modal.challenge.check.Fingerprint != s.Fingerprint {
		z.t.Fatal("incorrect fingerprint")
	}
	z.submitDialog(true)
	if z.modal == nil {
		z.t.Fatal("must not silently trust host key on Enter")
	}
	z.click("apply", false)
	sess := z.active
	z.wait("terminal and SFTP", func() bool {
		return sess.online() && strings.Contains(sess.term.String(), "终端已就绪") && z.files.list.Path != ""
	})
	z.render()
	return s, sess
}
func TestFileDeletion(t *testing.T) {
	z := newStudio(t)
	srv, sess := z.launch()
	z.click("entry-readme.txt", false)
	z.press(win.VK_DELETE, z.fieldsHandle("filter"), 0)
	z.press(win.VK_DELETE, z.fieldsHandle("command"), 0)
	z.fileFocus = false
	z.press(win.VK_DELETE, z.hwnd, 0)
	if z.modal != nil || sess.deleting {
		t.Fatal("Delete outside the file list must not act on the selected file")
	}
	z.files.tasks = true
	if z.canRun(cmdDeleteFile) {
		t.Fatal("must not delete an invisible selection")
	}
	z.files.tasks = false
	z.click("entry-readme.txt", false)
	if !z.press(win.VK_DELETE, z.hwnd, 0) || z.modal != nil || !sess.deleting || z.canRun(cmdDeleteFile) {
		t.Fatal("ordinary file deletion should begin once, without prompting")
	}
	z.press(win.VK_DELETE, z.hwnd, 0)
	z.wait("ordinary file removed", func() bool { return !sess.deleting && !z.files.loading })
	if !strings.Contains(z.notice, "已删除远程文件") || len(z.files.shown) != 3 || z.files.selected != "" {
		t.Fatal(z.notice, z.files.shown)
	}
	z.click("entry-文档", false)
	z.command(cmdDeleteFile)
	if z.modal != nil || !sess.deleting {
		t.Fatal("empty folder prompt")
	}
	z.wait("empty directory removed", func() bool { return !sess.deleting && !z.files.loading })
	if len(z.files.shown) != 2 || srv.TreeRequests.Load() != 0 {
		t.Fatal("Delete used recursive action")
	}

	if err := z.remote.CreateFile(sess.id, z.files.list.Path, "demo.pem"); err != nil {
		t.Fatal(err)
	}
	z.reloadFiles()
	z.wait("load key file", func() bool { return !z.files.loading })
	z.click("entry-demo.pem", false)
	if !z.press(win.VK_DELETE, z.hwnd, 0) || z.modal != nil || !sess.deleting {
		t.Fatal("a file extension must not trigger confirmation")
	}
	z.wait("key file removed", func() bool { return !sess.deleting && !z.files.loading })
	if len(z.files.shown) != 2 {
		t.Fatal("file not removed", z.notice)
	}
	if err := z.remote.CreateFile(sess.id, "/", "root-test.key"); err != nil {
		t.Fatal(err)
	}
	if err := z.remote.Mkdir(sess.id, "/", "empty-top"); err != nil {
		t.Fatal(err)
	}
	z.loadFiles("/", "go")
	z.wait("load root", func() bool { return !z.files.loading && z.files.list.Path == "/" })
	z.files.selected = "root-test.key"
	z.command(cmdDeleteFile)
	if z.modal != nil || !sess.deleting {
		t.Fatal("a regular file under / must not trigger confirmation")
	}
	z.wait("root file removed", func() bool { return !sess.deleting && !z.files.loading })
	n := len(z.files.shown)
	z.files.selected = "empty-top"
	z.command(cmdDeleteFile)
	if z.modal == nil || z.modal.kind != "delete-file" {
		t.Fatal("missing confirmation for top-level folder")
	}
	z.render()
	if text := z.value("notices"); !strings.Contains(text, "/empty-top") || !strings.Contains(text, login(sess.p)) {
		t.Fatal("missing destination", text)
	}
	z.press(win.VK_RETURN, z.hwnd, 0)
	if z.modal == nil || z.modal.busy {
		t.Fatal("Enter must never confirm folder deletion")
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	if z.modal != nil {
		t.Fatal("Escape must cancel")
	}
	z.command(cmdDeleteFile)
	z.click("cancel", false)
	z.click("delete-file", false)
	z.files.selected = "home"
	z.click("confirm-delete", false)
	if z.modal != nil || !strings.Contains(z.notice, "变化") || sess.deleting {
		t.Fatal("stale selection must cancel deletion", z.notice)
	}
	z.files.selected = "empty-top"
	z.click("delete-file", false)
	d := z.modal
	z.click("confirm-delete", false)
	z.dismissOrBack()
	if z.modal != d || !d.busy {
		t.Fatal("cannot dismiss a submitted request as cancelled")
	}
	z.wait("folder removal and refresh", func() bool { return z.modal == nil && !z.files.loading })
	if len(z.files.shown) != n-1 || !sess.online() || srv.TreeRequests.Load() != 0 {
		t.Fatal("top-level empty folder deletion", z.notice)
	}
}

func TestDesktop(t *testing.T) {
	z := newStudio(t)
	s, sess := z.launch()
	if z.files.list.Path != "/home/demo" || len(z.files.shown) != 4 {
		t.Fatalf("list %q, visible %d", z.files.list.Path, len(z.files.shown))
	}
	if strings.Contains(sess.term.String(), "�") {
		t.Fatal("split UTF-8 corruption")
	}
	for range 3 {
		z.sample()
		z.wait("monitor", func() bool { return !sess.sampling })
	}
	if sess.stats == nil || sess.stats.CPU != 25 {
		t.Fatal("missing monitor metrics", sess.sampleError)
	}
	z.mx, z.my = 0, 0
	z.snap("connected")
	cw, ch := z.cellSize()
	x, y := z.loc.term.x+14+cw, z.loc.term.y+10+ch/2
	z.pointer(win.WM_LBUTTONDBLCLK, x, y)
	if z.clipboard.s != "HShell" {
		t.Errorf("double click copied %q", z.clipboard.s)
	}
	z.pointer(win.WM_LBUTTONDBLCLK, x, y+ch)
	if z.clipboard.s != "终端已就绪" {
		t.Errorf("CJK double click copied %q", z.clipboard.s)
	}
	z.pointer(win.WM_LBUTTONDOWN, x, y)
	z.pointer(win.WM_LBUTTONUP, x, y)
	z.clipboard.s = "右键粘贴测试"
	z.pointer(win.WM_RBUTTONUP, x, y)
	z.wait("right click paste", func() bool { return strings.Contains(sess.term.String(), z.clipboard.s) })
	z.character('中')
	z.character('文')
	z.character('输')
	z.character('入')
	z.wait("WM_CHAR", func() bool { return strings.Contains(sess.term.String(), "中文输入") })
	edt := z.fields["command"].hwnd
	for _, v := range []string{"pwd", "echo 你好"} {
		z.set("command", v)
		z.key(win.VK_RETURN, edt)
		z.wait("command echo", func() bool { return strings.Contains(sess.term.String(), v) })
	}
	z.set("command", "草稿")
	for i, v := range []string{"echo 你好", "pwd", "pwd", "echo 你好", "草稿"} {
		k := win.VK_UP
		if i >= 3 {
			k = win.VK_DOWN
		}
		z.key(k, edt)
		if got := z.value("command"); got != v {
			t.Fatalf("arrow step %d: %q, want %q", i, got, v)
		}
	}
	z.key(win.VK_ESCAPE, edt)
	z.toggleFind(true)
	z.render()
	z.set("query", "你好")
	z.find(1)
	if got := sess.term.Text(sess.search.current.from, sess.search.current.to); !sess.search.chosen || got != "你好" {
		t.Errorf("find returned %q", got)
	}
	z.toggleFind(false)
	z.notice = ""
	z.click("entry-文档", true)
	z.wait("change directory", func() bool { return z.files.list.Path == "/home/demo/文档" })
	z.fileUp()
	z.wait("parent folder", func() bool { return z.files.list.Path == "/home/demo" })
	z.fileName("")
	z.render()
	z.set("filename", "项目")
	z.click("apply", false)
	z.wait("create folder", func() bool { return !z.files.loading && z.files.selected == "项目" })
	z.fileName("项目")
	z.render()
	z.set("filename", "程序")
	z.click("apply", false)
	z.wait("rename folder", func() bool { return !z.files.loading && z.files.selected == "程序" })
	tmp := t.TempDir()
	file := filepath.Join(tmp, "传输验证.txt")
	data := bytes.Repeat([]byte("HShell 你好\r\n"), 8192)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	z.upload([]string{file})
	z.wait("upload", func() bool { return len(z.transfers) == 1 && !z.transfers[0].busy() })
	dest := filepath.Join(tmp, "下载验证.txt")
	if err := z.remote.Download(sess.id, "/home/demo/传输验证.txt", dest); err != nil {
		t.Fatal(err)
	}
	z.wait("download", func() bool { return len(z.transfers) == 2 && z.pendingCount() == 0 })
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("transfer mismatch %v: %+v", err, z.transfers)
	}
	z.reloadFiles()
	z.wait("refresh", func() bool { return !z.files.loading })
	z.notice = ""
	z.files.tasks = true
	z.snap("transfers")
	z.files.tasks = false
	z.click("keys", false)
	z.snap("shortcuts")
	z.click("notices", false)
	if !strings.Contains(z.value("notices"), "golang.org/x/text") {
		t.Fatal("missing third-party notices")
	}
	z.click("apply", false)
	z.click("apply", false)
	z.click("settings", false)
	z.snap("settings")
	z.click("apply", false)
	z.savePrefs()
	z.visibility(false)
	if z.canSample() {
		t.Fatal("hidden monitor active")
	}
	z.visibility(true)
	z.dimensions(1364, 821, 96)
	if !z.canSample() {
		t.Fatal("monitor did not resume")
	}
	s.Drop()
	z.wait("remote close", func() bool { return sess.state == "closed" })
	z.click("retry", false)
	if len(z.tabs) != 1 || z.active == sess {
		t.Fatal("reconnect must replace the tab")
	}
	sess = z.active
	z.wait("reconnect", func() bool {
		return sess.online() && strings.Contains(sess.term.String(), "终端已就绪") && z.files.list.Path != ""
	})
	z.render()
	z.closeTab(sess, false)
	z.render()
	if z.active != nil || len(z.tabs) != 0 || z.fields["command"].shown {
		t.Fatal("stale tab state")
	}
	// Shutdown flushes batched last-use timestamps before the next launch.
	z.remote.Shutdown()
	saved, err := profiles.Load(filepath.Join(z.root, "connections.json"))
	if err != nil || len(saved.List()) != 1 || !saved.List()[0].Remembered || saved.List()[0].LastUsed == 0 {
		t.Fatal("persistence", err)
	}
	dump, _ := os.ReadFile(filepath.Join(z.root, "connections.json"))
	for _, v := range []string{s.Password, "echo 你好", "Linux 6.8", "worker", "文档", "传输验证"} {
		if bytes.Contains(dump, []byte(v)) {
			t.Fatal("unexpected data persisted")
		}
	}
	if err = saved.Delete(sess.p.ID); err != nil || len(saved.List()) != 0 {
		t.Fatal("delete", err)
	}
}

func TestHistory(t *testing.T) {
	var h history
	for i := 0; i < 500; i++ {
		h.push(strconv.Itoa(i))
	}
	if len(h.lines) != 100 || h.step(1, "draft") != "499" || h.step(-1, "") != "draft" {
		t.Fatal("history bounded recall")
	}
	for i := range 20 {
		h.push(fmt.Sprint(i) + strings.Repeat("x", 8000))
	}
	h.push(strings.Repeat("0", 64000))
	if h.total > 65536 || len(h.lines) != 8 {
		t.Fatalf("unexpected history size %d %d", h.total, len(h.lines))
	}
}
