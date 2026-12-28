package main

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestFloatingPanelTerminals(t *testing.T) {
	z := newStudio(t)
	_, first := z.launch()
	z.click("detach-monitor", false)
	z.click("detach-files", false)
	m, f := z.floatMonitor, z.floatFiles
	if m == nil || f == nil {
		t.Fatal("missing detached windows")
	}
	caption := func(p *floatingPanel) string {
		var buf [512]uint16
		sendWide.Call(uintptr(p.hwnd), win.WM_GETTEXT, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
		return readWide(buf[:])
	}
	check := func(tab *sessionTab, target string) {
		t.Helper()
		z.render()
		for p, kind := range map[*floatingPanel]string{m: "系统监控", f: "远程文件与传输"} {
			got := caption(p)
			if p.tab != tab || !strings.Contains(got, kind+" · "+target) {
				t.Fatalf("expected %s for %s, got %q", kind, target, got)
			}
		}
	}
	label := first.p.Name + " · " + login(first.p)
	check(first, "终端 1 · "+label)
	z.connect(first.p, "", nil)
	second := z.active
	z.wait("duplicate session", func() bool { return second.online() })
	check(second, "终端 2 · "+label)
	z.click("tab"+first.id, false)
	check(first, "终端 1 · "+label)
	z.click("tab"+second.id, false)
	for _, tab := range z.tabs {
		z.transfer(tab.id, remote.Transfer{ID: tab.id, State: "queued", Name: "report.csv", Remote: "/data/report.csv"})
	}
	z.command(cmdTransfers)
	z.render()
	if !strings.Contains(caption(f), "全部终端") || !strings.Contains(caption(m), "终端 2 · "+label) {
		t.Fatal("incorrect queue scope", caption(m), caption(f))
	}
	z.snapWindow("full-transfer-sources", f.hwnd, &f.c)
	if len(z.transfers) != 2 {
		t.Fatal("the shared queue must show both terminals")
	}
	for i, job := range z.transfers {
		prefix := []string{"终端 2 · ", "终端 1 · "}[i]
		if row, detail := z.transferSource(job); row != prefix+first.p.Name || detail != prefix+label {
			t.Fatalf("task source %q, detail %q, want %s", row, detail, prefix+label)
		}
	}
	z.files.tasks = false
	z.closeTab(first, false)
	check(second, "终端 1 · "+label)
	if _, got := z.transferSource(z.transfers[1]); got != label {
		t.Fatal("closed session reused another tab's number", got)
	}
	z.click("home", false)
	check(nil, "未选择终端")
}

func TestTerminalDefaultName(t *testing.T) {
	p := blank()
	p.Host, p.Port = "2001:db8::10", 2222
	p.Name = p.User + "@" + p.Host
	if got := terminalLabel(1, p); got != "终端 2 · root@[2001:db8::10]:2222" {
		t.Fatal(got)
	}
}

func TestUnavailableMetricsLast(t *testing.T) {
	for _, desc := range []bool{false, true} {
		for _, col := range []int{2, 4, 5, 8} {
			rows := []deviceRow{{name: "waiting"}, {name: "no timing", ready: true}, {name: "valid", ready: true, timing: true}}
			d := metricDialog{column: col, desc: desc}
			d.sortRows(rows)
			if rows[0].name != "valid" || rows[1].name != "waiting" || rows[2].name != "no timing" {
				t.Fatalf("col=%d desc=%t %+v", col, desc, rows)
			}
		}
	}
}

func TestMonitorDetails(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.previewData(tab)
	z.command(cmdPanelsDark)
	z.prefs.Theme = 1
	z.feed(tab, []byte(exampleOutput))
	z.notice = ""
	data := tab.stats
	data.Disks = []remote.DiskDevice{
		{Name: "rbd0", Ready: true, Timing: true, Read: 10 << 20, ReadOps: 1024, ReadWait: 2.5, Write: 3 << 20, WriteOps: 384, WriteWait: 1.62, Queue: 3.2, Busy: 56},
		{Name: "rbd1", Ready: true, Timing: true},
		{Name: "rbd2", Ready: true, Timing: true, Write: 31457, WriteOps: 8, WriteWait: 3, Queue: 0.02, Busy: 0.2},
		{Name: "vda", Ready: true, Timing: true, Read: 6 << 20, ReadOps: 76, ReadWait: 1.25, Write: 1709179, WriteOps: 63, WriteWait: 2.97, Queue: 0.28, Busy: 16},
		{Name: "vdb", Ready: true, Timing: true, Read: 2 << 20, ReadOps: 24, ReadWait: 3.47, Write: 1 << 19, WriteOps: 16, WriteWait: 1, Queue: 0.1, Busy: 9},
		{Name: "vdc"},
		{Name: "dm-0", Stacked: true, Ready: true, Timing: true, Read: 3 << 20, ReadWait: 1.8, ReadOps: 42, Busy: 7.4, Queue: .07},
	}
	data.Interfaces = []remote.NetworkDevice{
		{Name: "eth0", Ready: true, RX: 2 << 20, TX: 1 << 19, RXPackets: 1982, TXPackets: 563},
		{Name: "eth1", Ready: true, RX: 45839, TX: 123990, RXPackets: 85, TXPackets: 216, TXDrops: 1},
		{Name: "lo", Ready: true, RX: 12301, TX: 12301, RXPackets: 40, TXPackets: 40},
	}
	data.DiskIO = remote.DiskRates{Devices: 6, Ready: true}
	for _, disk := range data.Disks {
		if disk.Stacked {
			continue
		}
		data.DiskIO.Read += disk.Read
		data.DiskIO.Write += disk.Write
		data.DiskIO.IOPS += int64(disk.ReadOps + disk.WriteOps)
	}
	data.RX, data.TX = data.Interfaces[0].RX+data.Interfaces[1].RX, data.Interfaces[0].TX+data.Interfaces[1].TX
	tab.traffic[len(tab.traffic)-1] = rate{data.RX, data.TX}
	tab.diskTraffic[len(tab.diskTraffic)-1] = rate{data.DiskIO.Read, data.DiskIO.Write}
	z.snap("monitor-workspace")
	for _, id := range []string{"disk-io", "network-io"} {
		z.click(id, false)
		d := z.modal
		if d == nil || d.kind != "metrics" || d.metrics.network != (id == "network-io") {
			t.Fatal(id, d)
		}
		z.snap(id + "-details")
		z.snap("full-" + id + "-details")
		for _, col := range []int{1, 1, serverOrder} {
			z.click("device-sort-1", false)
			if d.metrics.column != col {
				t.Fatal("sort", col)
			}
			rows := deviceRows(data, d.metrics.network)
			d.metrics.sortRows(rows)
			if col == serverOrder && rows[0].name != deviceRows(data, d.metrics.network)[0].name {
				t.Fatal("server order")
			}
			if col == 1 && !d.metrics.desc && rows[0].values[0] > rows[1].values[0] {
				t.Fatal("not sorted")
			}
			if col == 1 && d.metrics.desc && rows[0].values[0] < rows[1].values[0] {
				t.Fatal("not sorted")
			}
		}
		z.click("dialog-close", false)
	}
	z.click("monitor-items", false)
	z.click("metric-3", false)
	z.click("metric-6", false)
	z.snap("customize")
	z.click("apply", false)
	z.savePrefs()
	p, e := readPrefs(z.root)
	if e != nil || !p.HiddenMetrics[metricSwap] || !p.HiddenMetrics[metricSpace] || !z.monitorRequest(tab).SkipSpace || z.monitorRequest(tab).SkipIO {
		t.Fatal("wrong persisted selection", e)
	}
	z.click("monitor-items", false)
	z.click("monitor-all", false)
	z.click("apply", false)
	if z.prefs.HiddenMetrics != [metricCount]bool{} {
		t.Fatal("restore all")
	}
}

func TestDevicePagingAndDPI(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.previewData(tab)
	tab.stats.Disks = make([]remote.DiskDevice, 128)
	tab.stats.Interfaces = make([]remote.NetworkDevice, 256)
	for _, v := range [][3]int{{860, 530, 96}, {920, 570, 120}, {1040, 640, 144}, {860, 560, 192}} {
		z.dimensions(v[0], v[1], v[2])
		for _, network := range []bool{false, true} {
			z.openMetrics(tab, network)
			z.render()
			d := z.modal
			if d == nil || d.kind != "metrics" {
				t.Fatal("missing detail window")
			}
			cols := 0
			for _, area := range z.areas {
				if area.rect.cut(z.loc.modal) != area.rect {
					t.Fatalf("control %s outside dialog at %d dpi", area.id, v[2])
				}
				if strings.HasPrefix(area.id, "device-sort-") {
					cols++
				}
			}
			if cols != 9 {
				t.Fatal("missing table headings", cols)
			}
			z.click("device-ArrowRight", false)
			if d.top <= 0 {
				t.Fatal("next page")
			}
			z.click("device-ArrowLeft", false)
			if d.top != 0 {
				t.Fatal("previous page")
			}
			z.wheel(z.loc.modal.x+60, z.loc.modal.y+100, -120)
			z.render()
			if d.top != 3 {
				t.Fatal("mouse wheel not routed to detail window")
			}
			z.click("device-sort-4", false)
			if d.top != 0 {
				t.Fatal("sort did not rewind page")
			}
			d.top = 10000
			z.render()
			n := len(tab.stats.Disks)
			if network {
				n = len(tab.stats.Interfaces)
			}
			if d.top < n-20 || d.top >= n {
				t.Fatal("last page", d.top, n)
			}
			z.click("dialog-close", false)
		}
	}
}

func TestFloatingPanels(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.previewData(tab)
	z.prefs.DarkPanels = true
	z.set("filter", "report")
	z.render()
	original := z.loc.term
	var first testFootprint
	for i := range 15 {
		z.click("detach-monitor", false)
		z.click("detach-files", false)
		m, f := z.floatMonitor, z.floatFiles
		if m == nil || f == nil || m.tab != tab || f.tab != tab || win.GetParent(z.fields["filter"].hwnd) != f.hwnd || z.value("filter") != "report" {
			t.Fatal("lost field/session", i)
		}
		if z.loc.term.w <= original.w || z.loc.term.h <= original.h || z.loc.files.h != 0 || z.loc.left.w != 0 || !z.canSample() {
			t.Fatal("main bounds")
		}
		if i == 0 {
			z.snapWindow("full-monitor", m.hwnd, &m.c)
			z.snapWindow("full-files", f.hwnd, &f.c)
			for _, area := range f.areas {
				if area.id == "task-tab" {
					l := uintptr(f.c.px(area.x+4)) | uintptr(f.c.px(area.y+4))<<16
					queued := z.frameQueued
					win.SendMessage(f.hwnd, win.WM_MOUSEMOVE, 0, l)
					if f.hot != area.id || !f.redraw || z.frameQueued != queued || m.redraw {
						t.Fatal("hover escaped its window")
					}
					win.SendMessage(f.hwnd, win.WM_PAINT, 0, 0)
					if f.redraw || z.renderingPanel != nil || z.painting {
						t.Fatal("floating hover never finished drawing")
					}
					win.SendMessage(f.hwnd, win.WM_MOUSELEAVE, 0, 0)
					if f.hot != "" {
						t.Fatal("stale file row hover")
					}
					win.SendMessage(f.hwnd, win.WM_LBUTTONDOWN, 0, l)
					win.SendMessage(f.hwnd, win.WM_LBUTTONUP, 0, l)
					break
				}
			}
			if !z.files.tasks {
				t.Fatal("no input in floating window")
			}
			z.files.tasks = false
			z.handleWheel(m.loc, 35, 50, -120, &m.wheel, false)
			if z.monitorScroll == 0 {
				t.Fatal("wheel on detached monitor")
			}
		}
		win.SendMessage(m.hwnd, win.WM_CLOSE, 0, 0)
		win.SendMessage(f.hwnd, win.WM_CLOSE, 0, 0)
		z.render()
		if z.floatMonitor != nil || z.floatFiles != nil || win.GetParent(z.fields["filter"].hwnd) != z.hwnd || z.loc.term != original || z.value("filter") != "report" {
			t.Fatal("failed to dock", i)
		}
		if i == 2 {
			first = readFootprint()
		}
	}
	last := readFootprint()
	t.Log("after warm-up", first, "after 12 cycles", last)
	if last.gdi > first.gdi+2 || last.objects > first.objects+2 || last.handles > first.handles+4 {
		t.Fatal("panel resource growth")
	}
	// Start a real header drag. The test owner stays hidden.
	z.pointer(win.WM_LBUTTONDOWN, 40, 60)
	z.pointer(win.WM_MOUSEMOVE, 65, 70)
	if z.floatMonitor == nil {
		t.Fatal("header drag did not detach")
	}
	z.command(cmdFloatFiles)
	z.render()
	z.visibility(false)
	if z.floatMonitor.c.dc != 0 || z.floatFiles.c.dc != 0 || z.canSample() {
		t.Fatal("did not suspend hidden panels")
	}
	z.visibility(true)
	z.render()
	if z.floatMonitor.c.dc == 0 || z.floatFiles.c.dc == 0 {
		t.Fatal("panels not restored")
	}
}
