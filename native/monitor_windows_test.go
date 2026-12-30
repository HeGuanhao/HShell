package main

import (
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestMonitorInitialDelay(t *testing.T) {
	p := defaultPrefs()
	for _, tc := range []struct {
		metric int
		stats  remote.Stats
	}{
		{metricCPU, remote.Stats{CPU: -1}},
		{metricNetwork, remote.Stats{Interfaces: []remote.NetworkDevice{{Name: "eth0"}}}},
		{metricIO, remote.Stats{Disks: []remote.DiskDevice{{Name: "sda"}}}},
	} {
		tab := &sessionTab{stats: &tc.stats}
		valid := &remote.Stats{CPU: 25, NetworkReady: true, DiskIO: remote.DiskRates{Ready: true}}
		if p.sampleDelayMS(tab, nil) != 500 || p.sampleDelayMS(tab, valid) != 500 || p.sampleDelayMS(tab, tab.stats) != 4000 {
			t.Fatalf("expected one fast follow-up for metric %d", tc.metric)
		}
		p.HiddenMetrics[tc.metric] = true
		if p.sampleDelayMS(tab, nil) != 4000 || p.sampleDelayMS(tab, valid) != 4000 {
			t.Fatalf("hidden metric %d requested a follow-up", tc.metric)
		}
		p.HiddenMetrics[tc.metric] = false
	}
	tab := &sessionTab{stats: &remote.Stats{CPU: 0, NetworkReady: true, DiskIO: remote.DiskRates{Ready: true}}}
	if p.sampleDelayMS(tab, nil) != 4000 {
		t.Fatal("unnecessary extra sample")
	}
	tab.stats, tab.sampleError = nil, "failed"
	if p.sampleDelayMS(tab, nil) != 30000 {
		t.Fatal("initial error bypassed retry backoff")
	}
}

func TestMonitorDisabledOnConnect(t *testing.T) {
	z := newStudio(t)
	z.prefs.NoMonitor = true
	server, tab := z.launch()
	if tab.sampling || tab.stats != nil || server.Samples() != 0 {
		t.Fatal("disabled monitor sampled on connect")
	}
}

func TestMonitorFirstRates(t *testing.T) {
	z := newStudio(t)
	z.prefs.Interval, z.prefs.FixedInterval = 60, true
	server, tab := z.launch()
	// launch only drains work, not timers. The ready event must start the
	// baseline even when Windows has not yet dispatched a WM_TIMER.
	z.wait("initial sample", func() bool { return !tab.sampling })
	if server.Samples() != 1 || tab.stats == nil || tab.stats.CPU >= 0 ||
		tab.stats.NetworkReady || tab.stats.DiskIO.Ready || len(tab.traffic)+len(tab.diskTraffic) != 0 {
		t.Fatalf("expected just the baseline on connect, samples=%d error=%q", server.Samples(), tab.sampleError)
	}
	const checkpoint = 909
	if win.SetTimer(z.hwnd, checkpoint, 1800, 0) == 0 {
		t.Fatal("checkpoint timer")
	}
	defer win.KillTimer(z.hwnd, checkpoint)
	start := time.Now()
	var first time.Duration
	for {
		if z.nextMessage() <= 0 {
			t.Fatal("message loop stopped")
		}
		m := &z.message
		if m.Message == win.WM_TIMER && m.WParam == checkpoint {
			break
		}
		win.TranslateMessage(m)
		win.DispatchMessage(m)
		if first == 0 && tab.stats.NetworkReady && tab.stats.DiskIO.Ready {
			first = time.Since(start)
		}
	}
	if server.Samples() != 2 || first == 0 || tab.stats.CPU != 25 || len(tab.traffic) != 1 || len(tab.diskTraffic) != 1 ||
		tab.stats.RX <= 0 || tab.stats.DiskIO.Read <= 0 || z.prefs.sampleInterval(tab) != 60 {
		t.Fatalf("expected one fast follow-up then normal interval, samples=%d delay=%v error=%q", server.Samples(), first, tab.sampleError)
	}
	t.Logf("first network and disk rates after baseline: %v", first)
}

func TestHomeLightingSelection(t *testing.T) {
	z := newStudio(t)
	for _, test := range []struct {
		theme           int
		darkPanels, day bool
	}{
		{0, false, false}, // first launch, 深海蓝 with light panels
		{dayTheme, false, true},
		{nightTheme, true, false},
		{8, false, true}, // 米黄纸
		{8, true, false},
	} {
		z.prefs.Theme, z.prefs.DarkPanels = test.theme, test.darkPanels
		before := z.prefs
		z.render()
		if z.c.daylight != test.day || z.prefs != before {
			t.Fatalf("unexpected welcome page for %+v", test)
		}
		// Sample the fill just to the left of each icon, away from text.
		buttons := 0
		for _, area := range z.areas {
			if area.id != "home-day" && area.id != "home-night" {
				continue
			}
			buttons++
			fill := win.GetPixel(z.c.dc, z.c.px(area.x+5), z.c.px(area.y+area.h/2))
			want := (area.id == "home-day") == test.day
			if (fill == bgr(blue)) != want {
				t.Errorf("%s selected=%t, want %t for %+v", area.id, fill == bgr(blue), want, test)
			}
		}
		if buttons != 2 {
			t.Fatal("missing lighting buttons")
		}
	}
}

func TestHomeLighting(t *testing.T) {
	z := newStudio(t)
	z.prefs.comfortable()
	z.prefs.StatusColors = true
	original := z.prefs
	z.render()
	if z.prefs != original {
		t.Fatal("visiting the home page changed existing colors")
	}
	z.set("quick", "demo@192.0.2.18")
	for _, dims := range [][3]int{{860, 530, 96}, {1080, 710, 120}, {1320, 800, 144}, {860, 560, 192}} {
		z.dimensions(dims[0], dims[1], dims[2])
		for _, night := range []bool{false, true} {
			button, theme := "home-day", dayTheme
			if night {
				button, theme = "home-night", nightTheme
			}
			z.click(button, false)
			want := original
			want.DarkPanels, want.Theme = night, theme
			if z.prefs != want || z.c.daylight == night || z.value("quick") != "demo@192.0.2.18" {
				t.Fatal("lighting changed an unrelated preference or edited the connection field", dims, night, z.prefs)
			}
			for _, area := range z.areas {
				if area.id == button && (area.rect.cut(z.loc.term) != area.rect || area.rect.cut(z.loc.files).h != 0) {
					t.Fatal("preset not accessible", dims)
				}
			}
		}
	}
	z.savePrefs()
	got, err := readPrefs(z.root)
	if err != nil || got != z.prefs {
		t.Fatal("lighting did not persist", err)
	}
}

func TestPanelChoicesAndMonitor(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.dimensions(1100, 760, 96)
	z.command(cmdPanelsDark)
	z.render()
	if !z.checked(cmdPanelsDark) || z.prefs.Theme != 0 || z.fields["filter"].bg != darkPanels.base {
		t.Fatal("panel menu affected terminal or missed native EDIT")
	}
	z.command(cmdAppearance)
	z.click("panels-light", false)
	z.click("scheme-8", false)
	z.click("cancel", false)
	if z.prefs.Theme != 0 || !z.prefs.DarkPanels {
		t.Fatal("cancel did not discard both draft selections")
	}
	z.command(cmdAppearance)
	z.click("scheme-8", false)
	z.snap("panel-choices")
	z.click("apply", false)
	z.savePrefs()
	got, err := readPrefs(z.root)
	if err != nil || !got.DarkPanels || schemes[got.Theme].name != "米黄纸" {
		t.Fatal("panel preferences lost", err)
	}
	z.command(cmdPanelsLight)
	z.render()
	if !z.checked(cmdPanelsLight) || z.prefs.Theme != 8 || z.fields["filter"].bg != white {
		t.Fatal("panel choice changed terminal preferences")
	}
	for poll := range 2 {
		// Two loopback polls can complete within the same Windows clock
		// tick. A rate is undefined until the clock has advanced.
		if poll > 0 {
			for tick := time.Now(); !time.Now().After(tick); {
				time.Sleep(time.Millisecond)
			}
		}
		z.sample()
		z.wait("disk poll", func() bool { return !tab.sampling })
	}
	if tab.stats == nil || !tab.stats.DiskIO.Ready || len(tab.diskTraffic) == 0 {
		t.Fatal("disk chart was not populated", tab.sampleError)
	}
	for i := range 1000 {
		tab.diskTraffic = pushRate(tab.diskTraffic, rate{rx: int64(i)})
	}
	if len(tab.diskTraffic) != monitorPoints || cap(tab.diskTraffic) != monitorPoints || tab.diskTraffic[0].rx != 970 {
		t.Fatal("disk history must stop growing")
	}
	tab.stats.ProcessTotal = 127
	z.monitorScroll = 10000
	z.render()
	for _, test := range []struct {
		id   string
		want remote.ProcessQuery
	}{
		{"process-next", remote.ProcessQuery{Page: 1}},
		{"process-memory", remote.ProcessQuery{Order: remote.MemoryHighest}},
		{"process-memory", remote.ProcessQuery{Order: remote.MemoryLowest}},
		{"process-memory", remote.ProcessQuery{Order: remote.ProcessUnsorted}},
		{"process-cpu", remote.ProcessQuery{}},
		{"process-cpu", remote.ProcessQuery{Order: remote.CPULowest}},
		{"process-cpu", remote.ProcessQuery{Order: remote.ProcessUnsorted}},
	} {
		z.click(test.id, false)
		if tab.processQuery != test.want {
			t.Fatal(test, tab.processQuery)
		}
	}
	z.click("process-next", false)
	z.sample()
	z.wait("process table shrank", func() bool { return !tab.sampling })
	if tab.processQuery.Page != 0 {
		t.Fatal("out-of-range process page")
	}
	z.sample()
	z.wait("process page", func() bool { return !tab.sampling })
	if tab.stats.ProcessQuery != tab.processQuery {
		t.Fatal("stale ordering")
	}
	z.command(cmdSettings)
	z.modal.prefs.NoMonitor = true
	z.click("apply", false)
	if tab.diskTraffic != nil || tab.traffic != nil || tab.stats != nil || z.canSample() {
		t.Fatal("monitoring stayed active after disabling")
	}
}
