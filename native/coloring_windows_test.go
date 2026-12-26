package main

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestShellWordColors(t *testing.T) {
	cases := []struct {
		line   string
		tokens map[string]paintRole
	}{
		{"[root@node-1 ~]# kubectl get pods -n prod | grep \"api side\" && echo $HOME # note", map[string]paintRole{"root": plainText, "kubectl": executable, "-n": option, "prod": plainText, "|": operator, "grep": executable, "api side": literal, "&&": operator, "echo": executable, "$HOME": variable, "# note": comment}},
		{"ops@web:~$ NAME=value sudo -E env cat --file='a b' | head -5", map[string]paintRole{"NAME": variable, "sudo": executable, "-E": option, "env": executable, "cat": executable, "--file=": option, "'a b'": literal, "head": executable, "-5": option}},
		{"PS C:\\Users\\Demo> Get-ChildItem -Force", map[string]paintRole{"Get-ChildItem": executable, "-Force": option}},
		{"$ echo 'ERROR' $HOME/test && printf \"unclosed", map[string]paintRole{"ERROR": literal, "$HOME": variable, "printf": executable, "unclosed": literal}},
		{"[INFO] WARNING: Timeout ready OK ERROR Failure CrashLoopBackOff retrying", map[string]paintRole{"INFO": information, "WARNING": warning, "Timeout": warning, "ready": good, "OK": good, "ERROR": failure, "Failure": failure, "CrashLoopBackOff": failure, "retrying": warning}},
		{"error_count fooERROR OK2 warned debugging already xRunning exit=1", map[string]paintRole{"error": plainText, "ERROR": plainText, "OK": plainText, "warn": plainText, "debug": plainText, "ready": plainText, "Running": plainText}},
		{"2026-01-01  ERROR  total $ 100.00", map[string]paintRole{"ERROR": failure, "100": plainText}},
		{"[WARN] ops@node-1 total $ 99.00", map[string]paintRole{"WARN": warning, "99": plainText}},
		{"(venv) user@host:~$ python -V", map[string]paintRole{"python": executable, "-V": option}},
		{"# echo 'unfinished", map[string]paintRole{"echo": executable, "unfinished": literal}},
	}
	for _, test := range cases {
		roles := make([]paintRole, len(test.line))
		paintWords([]byte(test.line), roles, true, true)
		for word, want := range test.tokens {
			start := strings.Index(test.line, word)
			if start < 0 {
				t.Fatalf("test token missing %q", word)
			}
			for i := start; i < start+len(word); i++ {
				if roles[i] != want {
					t.Errorf("%q: %q at %d got %d want %d", test.line, word, i, roles[i], want)
					break
				}
			}
		}
	}
	for _, v := range []struct {
		line            string
		command, status bool
	}{
		{"$ echo ERROR", false, true}, {"LOG ERROR", true, false}, {"$ tail -f file", false, false},
	} {
		roles := make([]paintRole, len(v.line))
		paintWords([]byte(v.line), roles, v.command, v.status)
		for _, role := range roles {
			if role != plainText {
				t.Errorf("disabled category painted: %s", v.line)
			}
		}
	}
}

func testMarks(tab *sessionTab, p appearance) []paintRole {
	return tab.colorMarks(p, tab.term.PaintView(), nil)
}
func TestColorGridLayout(t *testing.T) {
	tab := newSession(blank(), 12, 4, 100)
	defer tab.close()
	var a desktop
	p := defaultAppearance()
	a.feed(tab, []byte("中文 ERROR\r\n$ grep \"中文数据\" | sort\r\nOK"))
	if testMarks(tab, p) != nil || tab.colors.marks != nil {
		t.Fatal("disabled highlighting allocated a cache")
	}
	text := tab.term.String()
	p.CommandColors, p.StatusColors = true, true
	roles := testMarks(tab, p)
	if len(roles) != 48 || roles[5] != failure || roles[14] != executable || roles[20] != literal || roles[24] != literal || roles[32] != executable || roles[36] != good {
		t.Fatalf("wide or wrapped: %q %v", text, roles)
	}
	if tab.term.String() != text {
		t.Fatal("changed scrollback text")
	}
	if n := testing.AllocsPerRun(200, func() { testMarks(tab, p) }); n != 0 {
		t.Errorf("warm viewport allocates: %f", n)
	}
	a.feed(tab, []byte("\r\x1b[KINFO"))
	if tab.colors.valid || testMarks(tab, p)[36] != information {
		t.Fatal("stale line after repaint")
	}
	a.feed(tab, []byte("\r\nWARN"))
	if testMarks(tab, p)[36] != warning {
		t.Fatal("scroll did not invalidate cache")
	}
	tab.term.SetScrollOffset(1)
	if testMarks(tab, p)[5] != failure {
		t.Fatal("history offset not respected")
	}
	tab.term.SetScrollOffset(0)
	a.feed(tab, []byte("\x1b[?1049hERROR"))
	if testMarks(tab, p) != nil {
		t.Fatal("should never repaint a full-screen program")
	}
	a.feed(tab, []byte("\x1b[?1049l"))
	if testMarks(tab, p)[36] != warning {
		t.Fatal("normal screen after full-screen program")
	}
	a.feed(tab, []byte("\r\n\x1b[8mERROR\x1b[0m"))
	if testMarks(tab, p)[36] != plainText {
		t.Fatal("concealed text was matched")
	}
}

func TestColorBoundsAndControls(t *testing.T) {
	p := appearance{Font: 17, CommandColors: true, StatusColors: true}
	tab := newSession(blank(), 600, 30, 10)
	defer tab.close()
	_, _ = tab.term.Write([]byte("$ echo '" + strings.Repeat("q", 14900) + "'\r\nERROR"))
	got := testMarks(tab, p)
	if len(got) != 600*30 || got[2] != executable || got[25*600] != failure {
		t.Fatal("long wrapped lines must remain bounded")
	}
	if n := testing.AllocsPerRun(12, func() { tab.invalidateColors(); testMarks(tab, p) }); n != 0 {
		t.Errorf("steady-state grid indexing allocates: %f", n)
	}
}

func TestColorSynchronizedFrame(t *testing.T) {
	tab := newSession(blank(), 20, 4, 100)
	defer tab.close()
	p := appearance{Font: 15, StatusColors: true}
	var a desktop
	a.feed(tab, []byte("READY\r\x1b[?2026hERROR"))
	v := tab.term.PaintView()
	row, _ := v.Row(0, nil)
	if !v.Held() || row[0].Content != "R" || testMarks(tab, p)[0] != good {
		t.Fatal("a held update must display previous cells and colors")
	}
	a.feed(tab, []byte("\x1b[?2026l"))
	if tab.term.PaintView().Held() || testMarks(tab, p)[0] != failure {
		t.Fatal("new frame was not released")
	}
}

func TestVisibleMarksFollowHeldWideWrap(t *testing.T) {
	tab := newSession(blank(), 10, 4, 30)
	defer tab.close()
	var a desktop
	tab.finding = true
	tab.search.set("ab中文", false)
	if err := tab.setKeywords("ab中文"); err != nil {
		t.Fatal(err)
	}
	a.feed(tab, []byte("1234567ab中文\r\n\x1b[?2026h\x1b[2J\x1b[Hnew"))
	check := func(m []byte) {
		t.Helper()
		if len(m) != 40 || m[7] == 0 || m[8] == 0 || m[9] != 0 || m[10] == 0 || m[12] == 0 {
			t.Fatalf("wide glyph padding counted or held row missing: %v", m)
		}
	}
	view := tab.term.PaintView()
	if !view.Held() {
		t.Fatal("test requires a held frame")
	}
	check(tab.highlight(view, nil))
	check(tab.visibleMatches(view, nil))
	frozen := tab.term.SnapshotForSearch()
	a.feed(tab, []byte("\x1b[?2026l"))
	view = tab.term.PaintView()
	for _, m := range [][]byte{tab.highlight(view, nil), tab.visibleMatches(view, nil)} {
		if !bytes.Equal(m, make([]byte, 40)) {
			t.Fatal("old marks persisted after release")
		}
	}
	line, wrap := frozen.Row(0, nil)
	if !wrap || len(line) != 9 || line[8].Content != "b" {
		t.Fatal("search took a snapshot of the hidden frame")
	}
	// Repeat with the first half of the match now stored in history.
	a.feed(tab, []byte("\x1b[2J\x1b[H1234567ab中文\r\nnext\r\nnext\r\nnext"))
	tab.term.SetScrollOffset(1)
	view = tab.term.PaintView()
	scratch := make(uv.Line, 10)
	check(tab.highlight(view, scratch))
	check(tab.visibleMatches(view, scratch))
	if n := testing.AllocsPerRun(50, func() {
		tab.keywords.valid = false
		tab.search.valid = false
		tab.highlight(view, scratch)
		tab.visibleMatches(view, scratch)
	}); n != 0 {
		t.Errorf("unexpected history highlight allocations: %f", n)
	}
}

func TestPaintHistoryRowReuse(t *testing.T) {
	tab := newSession(blank(), 64, 5, 100)
	defer tab.close()
	_, _ = tab.term.Write([]byte(strings.Repeat("ASCII sample\r\n中文 数据 \x1b[31mERROR\x1b[0m\r\na\u0301 text\r\n", 12)))
	tab.term.SetScrollOffset(5)
	v := tab.term.PaintView()
	scratch := make(uv.Line, tab.term.Width())
	for y := -tab.term.ScrollbackLen(); y < tab.term.Height(); y++ {
		cells, wrap := v.Row(y, scratch)
		line, next := tab.term.ReadRow(y)
		if wrap != next || len(line) != len(cells) {
			t.Fatalf("wrong row %d", y)
		}
		for i := range cells {
			if cells[i] != line[i] {
				t.Fatalf("compressed history differs at %d,%d", i, y)
			}
		}
	}
	p := appearance{StatusColors: true}
	if n := testing.AllocsPerRun(100, func() {
		tab.invalidateColors()
		tab.colorMarks(p, v, scratch)
		for i := -5; i < 0; i++ {
			v.Row(i, scratch)
		}
	}); n != 0 {
		t.Errorf("repainting compacted history allocates: %f", n)
	}
}

func TestLocalColorPrecedence(t *testing.T) {
	z := newStudio(t)
	tab := newSession(blank(), 60, 4, 20)
	defer tab.close()
	z.feed(tab, []byte("ERROR \x1b[31mERROR\x1b[0m \x1b[44mERROR\x1b[0m \x1b[7mERROR\x1b[0m \x1b[8mERROR\x1b[0m \x1b[38;2;33;170;200mERROR\x1b[0m"))
	z.active = tab
	z.prepareFonts()
	w, h := z.cellSize()
	capture := func(colors bool) []byte {
		r := rect{0, 0, 650, 160}
		z.prefs.StatusColors = colors
		z.c.fill(r, schemes[0].bg)
		z.drawCells(tab, schemes[0], r)
		gdi.NewProc("GdiFlush").Call()
		pixels := unsafe.Slice((*byte)(z.c.data), int(z.c.w*z.c.h)*4)
		var out []byte
		for _, x := range []int{0, 6, 12, 18, 24, 30} {
			for y := 10; y < 10+h; y++ {
				first := (int(z.c.w)*y + 14 + x*w) * 4
				out = append(out, pixels[first:first+w*5*4]...)
			}
		}
		return out
	}
	before, after := capture(false), capture(true)
	first := w * 5 * h * 4
	if bytes.Equal(before[:first], after[:first]) || !bytes.Equal(before[first:], after[first:]) {
		t.Fatal("local paint changed an explicit ANSI color, reverse or hidden field")
	}
	if err := tab.setKeywords("ERROR"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(capture(false), capture(true)) {
		t.Fatal("custom keywords lost priority")
	}
	tab.keywords = nil
	tab.finding = true
	tab.search.set("ERROR", false)
	if !bytes.Equal(capture(false), capture(true)) {
		t.Fatal("search lost priority")
	}
	tab.finding = false
	tab.start, tab.end, tab.selection = uv.Pos(0, 0), uv.Pos(4, 0), true
	if !bytes.Equal(capture(false), capture(true)) || tab.text() != "ERROR" {
		t.Fatal("selection or copied content changed")
	}
}

func TestAppearanceContrast(t *testing.T) {
	lum := func(col ink) float64 {
		channel := func(v ink) float64 {
			s := float64(v&255) / 255
			if s <= 0.04045 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(col>>16) + 0.7152*channel(col>>8) + 0.0722*channel(col)
	}
	minimum := [2]float64{100, 100}
	for _, p := range schemes {
		for j, bg := range [...]ink{p.bg, p.bar} {
			for _, color := range append([]ink{p.fg}, p.tints[1:]...) {
				a, b := lum(bg), lum(color)
				ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05)
				minimum[j] = min(minimum[j], ratio)
				if ratio < 4.5 {
					t.Errorf("%s, %06x on %06x low contrast %.2f", p.name, color, bg, ratio)
				}
			}
		}
	}
	t.Logf("minimum local text contrast: terminal %.2f:1, command bar %.2f:1", minimum[0], minimum[1])
}
