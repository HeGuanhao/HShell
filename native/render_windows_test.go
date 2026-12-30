package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

// Only the screenshot test uses this fictional transcript. It doesn't send
// commands or add any demo profiles to the shipping application.
const exampleOutput = "\x1b[2J\x1b[H" +
	"Welcome to Ubuntu 24.04 LTS (GNU/Linux 6.8.0 x86_64)\r\n\r\n" +
	"  System load:  0.42              Processes:             129\r\n" +
	"  Usage of /:   40.1% of 100GB    Users logged in:       1\r\n" +
	"  Memory usage: 36%               IPv4 address for eth0: 192.0.2.18\r\n" +
	"  Swap usage:   3%\r\n\r\n" +
	"\x1b[1;32mdemo@dev-linux\x1b[0m:\x1b[1;34m~\x1b[0m$ pwd\r\n/home/demo\r\n" +
	"\x1b[1;32mdemo@dev-linux\x1b[0m:\x1b[1;34m~\x1b[0m$ ls -lh\r\n" +
	"total 16K\r\n" +
	"drwxr-xr-x 2 demo demo 4.0K Dec 25 09:18 \x1b[1;34m文档\x1b[0m\r\n" +
	"-rw-r--r-- 1 demo demo   21 Dec 25 09:25 readme.txt\r\n" +
	"-rw-r--r-- 1 demo demo   21 Dec 25 09:30 report.csv\r\n" +
	"-rw-r--r-- 1 demo demo   21 Dec 25 09:42 配置示例.yaml\r\n" +
	"\x1b[1;32mdemo@dev-linux\x1b[0m:\x1b[1;34m~\x1b[0m$ echo '你好，HShell'\r\n" +
	"你好，HShell\r\n" +
	"\x1b[1;32mdemo@dev-linux\x1b[0m:\x1b[1;34m~\x1b[0m$ "

func (z *studio) previewData(sess *sessionTab) {
	z.t.Helper()
	z.sample()
	z.wait("sample", func() bool { return !sess.sampling })
	if sess.stats == nil {
		z.t.Fatal(sess.sampleError)
	}
	sess.p.Host = "192.0.2.18"
	sess.p.Port = 22
	sess.stats.OS = "Linux 6.8.0"
	sess.stats.Latency = 28
	sess.stats.CPU = 25
	sess.stats.NetworkReady = true
	sess.stats.Processes = []remote.Process{{Name: "worker", CPU: 12.3, Memory: 6.4}, {Name: "nginx", CPU: 3.8, Memory: 2.1}, {Name: "sshd", CPU: 1.1, Memory: 0.2}}
	for i, v := range []int64{42, 37, 48, 25, 22, 48, 88, 69, 74, 64, 48, 58, 38, 45, 40, 47, 77, 74, 91, 56, 57, 40, 46, 32, 47, 71, 62, 80, 64, 58} {
		in, out := v*32768, (v/4+int64((i*29)%16))*32768
		sess.stats.RX, sess.stats.TX = in, out
		sess.traffic = append(sess.traffic, rate{rx: in, tx: out})
		read, write := (v+int64(i*19%37))*131072, (v/6+int64(i*11%23))*131072
		sess.stats.DiskIO = remote.DiskRates{Devices: 2, Ready: true, Read: read, Write: write, IOPS: 386}
		sess.diskTraffic = pushRate(sess.diskTraffic, rate{rx: read, tx: write})
	}
	sess.traffic = sess.traffic[len(sess.traffic)-30:]
	z.profiles[0] = sess.p
	z.profiles = append(z.profiles, profiles.Profile{ID: "sample-two", Name: "应用服务", Host: "192.0.2.36", User: "deploy", Port: 22}, profiles.Profile{ID: "sample-three", Name: "测试环境", Host: "192.0.2.50", User: "test", Port: 2222})
	minutes := map[string]int{"文档": 18, "readme.txt": 25, "report.csv": 30, "配置示例.yaml": 42}
	for i := range z.files.list.Entries {
		e := &z.files.list.Entries[i]
		e.Owner = "1000/1000"
		e.Modified = time.Date(2026, 12, 25, 9, minutes[e.Name], 0, 0, time.Local).UnixMilli()
	}
}

func TestPreview(t *testing.T) {
	if os.Getenv("HSHELL_SNAPSHOT_DIR") == "" {
		t.Skip("no screenshot directory")
	}
	z := newStudio(t)
	_, sess := z.launch()
	z.previewData(sess)
	z.feed(sess, []byte(exampleOutput))
	z.mx, z.my = 0, 0
	z.notice = ""
	z.snap("workspace")
	z.snap("full-workspace")
	z.click("entry-report.csv", false)
	z.snap("full-file-toolbar")
	for i, e := range z.files.list.Entries {
		if e.Name == "report.csv" {
			previousPath := z.files.list.Path
			z.files.list.Path = "/"
			z.files.list.Entries[i].Name = "projects"
			z.files.list.Entries[i].Kind = "dir"
			z.files.selected = "projects"
			z.click("delete-file", false)
			z.snap("full-file-delete")
			z.click("cancel", false)
			z.files.list.Path = previousPath
			z.files.list.Entries[i] = e
			break
		}
	}
	z.files.selected = ""
	z.showActions(sess)
	item := z.tabMenu.items[1]
	z.pointer(win.WM_MOUSEMOVE, item.x+20, item.y+12)
	z.snap("tab-hover")
	z.snap("full-tab-hover")
	z.mouseLeave()
	z.mx, z.my = 0, 0
	z.process = processIdentity{file: "HShell.exe", pid: "24680"}
	z.command(cmdAbout)
	z.snap("about")
	z.snap("full-about")
	z.dismiss()
	z.toggleNumbers()
	z.toggleFind(true)
	z.render()
	z.set("query", "demo")
	z.find(1)
	z.snap("search")
	z.snap("full-search")
	z.toggleFind(false)
	z.toggleNumbers()
	z.render()
	z.prefs.Theme = 2
	z.snap("light")
	z.dimensions(1460, 930, 96)
	z.prefs.DarkPanels = true
	z.prefs.Theme = 1
	z.snap("dark-panels")
	z.snap("full-dark-panels")
	z.prefs.Theme = 8
	z.snap("rice-dark")
	z.prefs.DarkPanels = false
	z.snap("rice-light")
	z.prefs.Theme = 0
	z.dimensions(1024, 682, 120)
	z.snap("scaled")
	z.dimensions(860, 562, 96)
	z.snap("compact")
	z.dimensions(1364, 821, 96)
	z.activate(nil)
	z.snap("start")
	z.snap("full-start")
	z.click("home-day", false)
	z.snap("start-day")
	z.snap("full-start-day")
	z.click("home-night", false)
	z.snap("start-night")
}
func TestDPILayout(t *testing.T) {
	z := newStudio(t)
	_, sess := z.launch()
	z.feed(sess, []byte(exampleOutput))
	for i, v := range []struct{ w, h, dpi int }{{860, 560, 96}, {1024, 660, 120}, {1296, 743, 144}, {860, 576, 168}, {1364, 821, 96}} {
		z.dimensions(v.w, v.h, v.dpi)
		if sess.term.Width() < 30 || sess.term.Height() < 4 || strings.Contains(sess.term.String(), "�") {
			t.Errorf("DPI %d: broken terminal", v.dpi)
		}
		if z.loc.term.bottom() != z.loc.files.y || z.loc.files.bottom() != v.h-25 {
			t.Fatal("panels overlap")
		}
		for _, key := range []string{"command", "filter"} {
			f := z.fields[key]
			if f == nil || !f.shown || f.area.Right > z.c.w || f.area.Bottom > z.c.h {
				t.Fatalf("unexpected %s bounds, size #%d", key, i)
			}
		}
		z.newConnection()
		z.modal.auth = "key"
		z.render()
		if f := z.fields["dir"]; f == nil || z.c.logical(f.area.Bottom) > z.loc.modal.bottom()-57 {
			t.Fatal(fmt.Sprint("editor overflow at DPI ", v.dpi))
		}
		z.dismiss()
		z.render()
	}
}
