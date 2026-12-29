package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"github.com/lxn/win"
)

func (z *studio) loadTestAppearance() {
	if os.Getenv("HSHELL_TEST_APPEARANCE") != "1" {
		return
	}
	z.prefs.comfortable()
	z.prefs.CommandColors = true
	z.prefs.StatusColors = true
	z.t.Log("JetBrains Mono Medium 17 px, bold CJK, relaxed spacing, command + status colors")
}

func TestAppearanceLegacy(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "settings.json")
	legacy := "{\"Font\":18,\"Theme\":2,\"Scrollback\":500,\"Interval\":10,\"LineNumbers\":true}"
	if err := os.WriteFile(file, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := readPrefs(root)
	if err != nil || p.appearance != (appearance{Font: 18, Theme: 2}) || !p.LineNumbers || p.Scrollback != 500 || p.Interval != 10 {
		t.Fatal("old preferences changed", p, err)
	}
	if defaultPrefs().appearance != (appearance{Font: 15}) {
		t.Fatal("new installation must retain old appearance")
	}
	bad := appearance{Font: 62, Theme: 98, Face: -1, Weight: 1, Spacing: -2}
	bad.normalize()
	if bad != (appearance{Font: 25}) {
		t.Fatal("invalid choices", bad)
	}
}

func TestBundledFontNotices(t *testing.T) {
	sources, err := os.ReadFile("assets/fonts/SOURCES.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range fontChoices[1:] {
		raw, err := fontAssets.ReadFile("assets/fonts/" + choice.archive + ".zip")
		if err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range zr.File {
			reader, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			h := sha256.New()
			_, err = io.Copy(h, reader)
			reader.Close()
			if err != nil || !bytes.Contains(sources, []byte(fmt.Sprintf("%x  %s", h.Sum(nil), entry.Name))) {
				t.Fatalf("font source mismatch %s", entry.Name)
			}
		}
		f, err := zr.Open(choice.archive + "-OFL.txt")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimRight(line, " \t\r")
		}
		if len(zr.File) != 4 || !strings.Contains(string(body), "SIL OPEN FONT LICENSE") || !strings.Contains(notices, strings.Join(lines, "\n")) {
			t.Fatalf("archive or notice mismatch for %s", choice.name)
		}
	}
}

func TestAppearanceWindow(t *testing.T) {
	z := newStudio(t)
	old := z.prefs
	z.command(cmdComfortable)
	z.render()
	if z.modal == nil || z.modal.kind != "appearance" || z.prefs != old || z.modal.prefs.Font != 17 {
		t.Fatal("preset applied without confirmation")
	}
	z.click("appearance-commands", false)
	z.click("appearance-status", false)
	z.click("scheme-3", false)
	z.snap("appearance")
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	z.render()
	if z.modal != nil || z.prefs != old || z.c.sample.spec.face != 0 || z.c.families[1].tried {
		t.Fatal("cancel must discard the preview")
	}
	z.command(cmdSettings)
	z.modal.prefs.NoMonitor = true
	z.click("settings-appearance", false)
	z.click("scheme-6", false)
	z.click("cancel", false)
	if z.modal.kind != "settings" || !z.modal.prefs.NoMonitor || z.modal.prefs.Theme != old.Theme {
		t.Fatal("lost parent settings on cancel")
	}
	z.click("settings-appearance", false)
	z.click("comfortable", false)
	z.click("scheme-6", false)
	z.click("apply", false)
	if z.modal.kind != "settings" || z.prefs != old || z.modal.prefs.Face != 1 || z.modal.prefs.Theme != 6 {
		t.Fatal("parent draft not isolated")
	}
	z.click("cancel", false)
	z.click("appearance", false)
	z.click("comfortable", false)
	z.click("appearance-commands", false)
	z.click("scheme-5", false)
	z.click("apply", false)
	if z.modal != nil || !z.checked(cmdCommandColors) || z.checked(cmdStatusColors) || z.prefs.Face != 1 || z.prefs.Theme != 5 {
		t.Fatal(z.prefs)
	}
	z.command(cmdStatusColors)
	z.savePrefs()
	saved, err := readPrefs(z.root)
	if err != nil || saved != z.prefs || !saved.StatusColors {
		t.Fatal("lost appearance settings", err)
	}
	z.command(cmdAppearance)
	z.click("appearance-reset", false)
	z.click("apply", false)
	if z.prefs != old {
		t.Fatalf("reset changed unrelated settings: %+v", z.prefs)
	}
}

func selectedFace(c *canvas, f gridFont) (string, int32) {
	prev := win.SelectObject(c.dc, win.HGDIOBJ(f.handle))
	defer win.SelectObject(c.dc, prev)
	var tm win.TEXTMETRIC
	win.GetTextMetrics(c.dc, &tm)
	var name [96]uint16
	n, _, _ := gdi.NewProc("GetTextFaceW").Call(uintptr(c.dc), uintptr(len(name)), uintptr(unsafe.Pointer(&name[0])))
	if n == 0 || n > uintptr(len(name)) {
		return "", 0
	}
	return strings.TrimRight(string(utf16.Decode(name[:n])), "\x00"), tm.TmWeight
}

func TestAppearanceFontsAndDPI(t *testing.T) {
	z := newStudio(t)
	z.command(cmdAppearance)
	for _, dpi := range []int{96, 120, 144, 168, 192} {
		z.dimensions(860, 530, dpi)
		for i, choice := range fontChoices {
			for w := 0; w < 3; w++ {
				if i == 0 && w == 1 {
					continue
				}
				p := &z.modal.prefs.appearance
				p.Face, p.Weight, p.Font, p.Spacing = i, w, 17, 2
				p.CJKWeight = 2 - w
				p.CommandColors, p.StatusColors = true, true
				z.render()
				g := &z.c.sample
				f := g.get(&z.c, mono)
				name, weight := selectedFace(&z.c, f)
				expected := choice.name
				if w == 1 {
					expected = choice.medium
				}
				if g.fallback || f.handle == 0 || f.height == 0 || name != expected || w == 2 && weight < 600 || w == 1 && weight != 500 {
					t.Errorf("%d DPI %s weight %d: got %s %d height %d", dpi, expected, w, name, weight, f.height)
				}
				if _, chineseWeight := selectedFace(&z.c, g.get(&z.c, normal)); chineseWeight < 600 && w != 1 || chineseWeight >= 600 && w == 1 {
					t.Fatalf("CJK weight %d, English %d, preference %d", chineseWeight, w, p.CJKWeight)
				}
				if _, ansiWeight := selectedFace(&z.c, g.get(&z.c, bold)); ansiWeight < 600 {
					t.Fatal("ANSI bold lost in CJK")
				}
				if dpi == 96 {
					t.Logf("%s weight=%d height=%d", name, weight, f.height)
				}
				if name, weight := selectedFace(&z.c, g.get(&z.c, mono|bold)); name != choice.name || weight < 600 {
					t.Fatalf("ANSI bold lost: %s %d", name, weight)
				}
				for _, a := range z.areas {
					if !z.loc.modal.in(a.x, a.y) || !z.loc.modal.in(a.right()-1, a.bottom()-1) {
						t.Fatalf("%s outside %v: %+v", a.id, z.loc.modal, a.rect)
					}
				}
			}
		}
	}
	z.modal.prefs.Font = 25
	z.modal.prefs.Theme = 6
	z.snap("appearance-compact")
	z.dismiss()
	z.render()
	for _, f := range z.c.families {
		if f.tried {
			t.Fatal("family left loaded after preview")
		}
	}
}

func TestAppearanceHideRestore(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	p := z.prefs.appearance
	p.comfortable()
	p.StatusColors = true
	p.CommandColors = true
	z.applyAppearance(p)
	z.render()
	z.set("command", "kubectl get pods -n prod")
	if err := tab.setKeywords("demo"); err != nil {
		t.Fatal(err)
	}
	z.feed(tab, []byte(strings.Repeat("INFO demo 服务 Running\r\n", 36)))
	tab.term.SetScrollOffset(2)
	for i := 0; i < 15; i++ {
		z.render()
		if z.c.live.fallback || z.c.live.spec.face != 1 || !z.c.families[1].tried || !tab.colors.valid || !tab.keywords.valid || len(z.c.historyRow) == 0 {
			t.Fatalf("not rendered on cycle %d", i)
		}
		z.visibility(false)
		if z.c.families[1].tried || z.fields["command"].font != 0 || tab.colors.marks != nil || tab.keywords.marks != nil || z.c.historyRow != nil {
			t.Fatal("hidden resources retained")
		}
		z.visibility(true)
		z.dimensions(1364, 821, 96)
		if z.value("command") != "kubectl get pods -n prod" || !tab.online() || z.prefs.appearance != p || tab.term.ScrollOffset() != 2 {
			t.Fatal("session state lost on hide")
		}
	}
	z.command(cmdAppearance)
	z.click("scheme-4", false)
	z.visibility(false)
	z.visibility(true)
	z.dimensions(1364, 821, 96)
	if z.modal.kind != "appearance" || z.modal.prefs.Theme != 4 || z.c.sample.fallback {
		t.Fatal("appearance draft lost")
	}
}

func TestAppearanceResources(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.set("command", "echo '只预览 不执行'")
	original := z.value("command")
	loop := func(n int) {
		for j := 0; j < n; j++ {
			z.command(cmdAppearance)
			p := &z.modal.prefs
			p.Face, p.Weight, p.Spacing, p.Font, p.Theme = 1+j%3, j%3, j%3, 11+j%15, j%len(schemes)
			z.render()
			z.submitDialog(true)
			z.render()
			if !tab.online() || z.value("command") != original || z.fields["command"].font != z.c.live.get(&z.c, commandFont).handle {
				t.Fatal("command editor lost its draft or font")
			}
		}
		z.applyAppearance(defaultAppearance())
		z.render()
		z.wait("all resize requests", func() bool { return !tab.resizing })
		z.drain()
		z.wait("monitor before measuring", func() bool { return !tab.sampling })
		gdi.NewProc("GdiFlush").Call()
		runtime.GC()
	}
	// Compare identical workloads. The first full pass also initializes
	// runtime worker threads and timers used by the initial rate sample.
	const changes = 72
	loop(changes)
	before := readFootprint()
	loop(changes)
	after := readFootprint()
	t.Logf("%d changes before %s after %s", changes, before, after)
	if after.gdi > before.gdi+4 || after.objects > before.objects+2 || after.handles > before.handles+10 {
		t.Fatal("unexpected resource growth")
	}
	for _, f := range z.c.families {
		if f.tried {
			t.Fatal("unused private family loaded")
		}
	}
}

const exampleSyntax = "\x1b[2J\x1b[H" +
	"\x1b[1;32mops@web-01\x1b[0m:\x1b[1;34m~\x1b[0m$ kubectl get pods -n prod | grep \"api\"\r\n" +
	"api-5db49676b7-4rj2m       2/2     Running     0        3d21h\r\n" +
	"api-5db49676b7-lk8hv       2/2     Running     0        3d21h\r\n" +
	"api-6bb7859dd7-fhxn9       0/2     Pending     0        14s\r\n\r\n" +
	"\x1b[1;32mops@web-01\x1b[0m:\x1b[1;34m~\x1b[0m$ tail -n 4 /var/log/api.log\r\n" +
	"10:28:01  INFO   配置已加载  /etc/api/config.yaml\r\n" +
	"10:28:02  WARN   上游响应较慢  latency=638ms\r\n" +
	"10:28:05  ERROR  Connection refused on 192.0.2.40:8080\r\n" +
	"10:28:06  OK     服务已恢复  request_id=01IlO0\r\n\r\n" +
	"\x1b[1;32mops@web-01\x1b[0m:\x1b[1;34m~\x1b[0m$ echo $HOME && ls -lh \"配置备份\"\r\n" +
	"/home/ops\r\n" +
	"-rw-r--r-- 1 ops ops   2048 Dec 26 10:30 app.yaml\r\n" +
	"\x1b[1;32mops@web-01\x1b[0m:\x1b[1;34m~\x1b[0m$ "

func TestAppearancePreview(t *testing.T) {
	if os.Getenv("HSHELL_SNAPSHOT_DIR") == "" {
		t.Skip("optional screenshots")
	}
	z := newStudio(t)
	_, sess := z.launch()
	z.prefs.Bottom = 198
	z.dimensions(1364, 840, 96)
	z.previewData(sess)
	z.feed(sess, []byte(exampleSyntax))
	z.mx, z.my = 0, 0
	z.notice = ""
	z.snap("full-default")
	z.command(cmdComfortable)
	z.click("appearance-commands", false)
	z.click("appearance-status", false)
	z.mx, z.my = 0, 0
	z.snap("full-appearance")
	z.click("apply", false)
	z.set("command", "kubectl logs -n prod api-01 | grep -i \"timeout\"")
	for i, name := range []string{"jetbrains", "sourcecode", "plex"} {
		p := z.prefs.appearance
		p.Face, p.Theme = i+1, []int{0, 6, 3}[i]
		z.applyAppearance(p)
		z.render()
		z.feed(sess, []byte(exampleSyntax))
		z.mx, z.my = 0, 0
		z.snap("full-" + name)
	}
}
