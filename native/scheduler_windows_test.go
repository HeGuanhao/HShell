package main

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/remote"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestOutputQueueOrderingAndFairness(t *testing.T) {
	d := &desktop{work: make(chan func(), 10), done: make(chan struct{})}
	for _, id := range []string{"a", "b", "c", "front"} {
		d.dispatchRemote(remote.Event{ID: id, Kind: "ready"})
		d.dispatchRemote(remote.Event{ID: id, Kind: "output", Data: bytes.Repeat([]byte("中文👋\r\n"), 3600)})
		d.dispatchRemote(remote.Event{ID: id, Kind: "closed"})
	}
	if len(d.work) != 1 {
		t.Fatal("wake storm")
	}
	seen := map[string][]byte{}
	open := map[string]bool{}
	counts := map[string]int{}
	for step := 0; ; step++ {
		e, part, ok := d.output.take("front")
		if !ok {
			break
		}
		if step == 1 && e.ID != "front" {
			t.Fatal("no foreground priority")
		}
		if step == 5 && counts["c"] == 0 {
			t.Fatal("background starvation")
		}
		counts[e.ID]++
		switch e.Kind {
		case "ready":
			open[e.ID] = true
		case "closed":
			open[e.ID] = false
		case "output":
			if !open[e.ID] || len(e.Data.([]byte)) > 8192 {
				t.Fatal(e.ID, part)
			}
			seen[e.ID] = append(seen[e.ID], e.Data.([]byte)...)
		}
	}
	if len(seen) != 4 {
		t.Fatal(seen)
	}
	for k, data := range seen {
		if !bytes.Equal(data, bytes.Repeat([]byte("中文👋\r\n"), 3600)) || open[k] {
			t.Fatal("lost/reordered output")
		}
	}
}

func TestLazyParserAndCompactSnapshot(t *testing.T) {
	tab := newSession(blank(), 80, 8, 1000)
	defer tab.close()
	e := tab.term
	var got string
	e.RegisterOscHandler(777, func(b []byte) bool { got = string(b); return true })
	payload := strings.Repeat("abc", 100000)
	data := []byte("\x1b]777;" + payload + "\x07")
	for len(data) > 0 {
		n := min(8101, len(data))
		e.Write(data[:n])
		data = data[n:]
	}
	if !strings.HasSuffix(got, payload) {
		t.Fatal("OSC truncated at growth boundary", len(got))
	}
	e.Write([]byte("\x1b]777;reset\x07"))
	if !strings.HasSuffix(got, "reset") {
		t.Fatal("OSC after shrink")
	}
	e.Write([]byte("中文é👋\r\n\x1b[31m色彩\x1b[0m\r\n" + strings.Repeat("text\r\n", 100)))
	n := e.ScrollbackLen()
	snap := e.SnapshotForSearch()
	before := e.Text(uv.Pos(0, -n), uv.Pos(79, -n+1))
	if !strings.Contains(before, "中文") || !strings.Contains(before, "色彩") {
		t.Fatal(before)
	}
	e.Write([]byte(strings.Repeat("\x1b[32mchanged\x1b[0m\r\n", 1300)))
	a, _ := snap.Row(-n, nil)
	b, _ := snap.Row(-n+1, nil)
	if a[0].Content != "中" || a[0].Width != 2 || a[1].Width != 0 || b[0].Content != "色" || b[0].Style.IsZero() {
		t.Fatal("snapshot corrupted by ring reuse")
	}
	e.Scrollback().SetByteBudget(4096)
	e.SetScrollOffset(50000)
	if e.ScrollbackLen() > 36 || e.ScrollbackLen() == 0 || e.ScrollOffset() != e.ScrollbackLen() {
		t.Fatal("byte budget", e.ScrollbackLen())
	}
	e.Resize(44, 12)
	e.Write([]byte("\x1b[?1049h临时\x1b[?1049l"))
	if e.IsAltScreen() {
		t.Fatal("alternate screen left active")
	}
}

func TestLongSearchAndDirectorySupersession(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	tab.term.SetScrollbackSize(5000)
	z.feed(tab, []byte("old-needle\r\n"+strings.Repeat("中文 some messages\r\n", 4400)+"new-needle\r\n"))
	z.command(cmdFind)
	z.render()
	z.set("query", "old-needle")
	z.find(1)
	z.set("query", "new-needle")
	z.find(1)
	z.wait("search", func() bool { return tab.search.pending == nil })
	if tab.search.total != 1 || !tab.search.chosen {
		t.Fatal("wrong result")
	}
	z.set("query", "old-needle")
	z.find(1)
	z.wait("history", func() bool { return tab.search.pending == nil })
	if tab.term.ScrollOffset() < 4000 {
		t.Fatal("history not reached")
	}
	z.toggleFind(false)
	z.files.list.Entries = make([]remote.Entry, 100000)
	for i := range z.files.list.Entries {
		z.files.list.Entries[i] = remote.Entry{Name: fmt.Sprintf("file-%d.txt", i), Kind: "file", Size: int64(i)}
	}
	z.set("filter", "file-7")
	z.set("filter", "file-9999")
	z.sortFiles(1, true)
	z.wait("large directory", func() bool { return !z.files.filtering })
	if len(z.files.shown) != 11 || z.files.shown[0] != 99999 || z.files.shown[10] != 9999 {
		t.Fatal("stale or unsorted filter")
	}
}

func TestStylesAndLinkHistory(t *testing.T) {
	tab := newSession(blank(), 80, 10, 256)
	defer tab.close()
	sb := tab.term.Scrollback()
	rows := make([]uv.Line, 401)
	for i := range rows {
		line := make(uv.Line, 80)
		for j := range line {
			// Include indexed and true colours, sparse links and a busy row
			// that must use the fallback instead of a style run.
			c := uv.Cell{Content: "x", Width: 1}
			if j < 42 {
				c.Style.Fg = ansi.BasicColor(i % 16)
			}
			if j >= 43 && j < 52 {
				c.Style.Bg = ansi.TrueColor(0x3388ff)
			}
			if i%8 == 0 {
				c.Style.Fg = ansi.ExtendedColor(j)
			}
			if j >= 12 && j <= 29 {
				c.Link = uv.Link{URL: "https://example.invalid", Params: "id=test"}
			}
			if j == 36 {
				c.Content = "中"
				c.Width = 2
			}
			if j == 37 {
				c.Content = ""
				c.Width = 0
			}
			line[j] = c
		}
		rows[i] = line
		sb.Push(line)
	}
	verify := func(i int, line uv.Line) {
		t.Helper()
		if len(line) != len(rows[i]) {
			t.Fatalf("row %d len %d", i, len(line))
		}
		for j, c := range line {
			if c != rows[i][j] {
				t.Fatalf("style/link/width mismatch row=%d col=%d", i, j)
			}
		}
	}
	snap := tab.term.SnapshotForSearch()
	for i := range 256 {
		verify(len(rows)-256+i, sb.Line(i))
	}
	for i := range 256 {
		sb.Push(rows[i])
	}
	scratch := make(uv.Line, 80)
	for i := range 256 {
		l, _ := snap.Row(i-256, scratch)
		verify(len(rows)-256+i, l)
		verify(i, sb.Line(i))
	}
}

func TestVisibleKeywordsRespectConcealAndScroll(t *testing.T) {
	tab := newSession(blank(), 24, 5, 1000)
	defer tab.close()
	if tab.highlight(tab.term.PaintView(), nil) != nil {
		t.Fatal("highlight enabled by default")
	}
	if err := tab.setKeywords("错误，WARN,密文"); err != nil {
		t.Fatal(err)
	}
	tab.term.Write([]byte("错误 Warn \x1b[8m密文\x1b[0m\r\n"))
	original := tab.term.String()
	m := tab.highlight(tab.term.PaintView(), nil)
	if m[0] != 1 || m[2] != 1 || m[5] != 2 || m[8] != 2 || m[10] != 0 || m[12] != 0 || tab.term.String() != original {
		t.Fatal("marks, conceal, or content changed", m[:14])
	}
	if &tab.highlight(tab.term.PaintView(), nil)[0] != &m[0] {
		t.Fatal("cache reallocated")
	}
	d := &desktop{hidden: true}
	d.feed(tab, []byte(strings.Repeat("other\r\n", 30)))
	if !bytes.Equal(tab.highlight(tab.term.PaintView(), nil), make([]byte, len(m))) {
		t.Fatal("stale visible highlights")
	}
	tab.term.SetScrollOffset(2000)
	if tab.highlight(tab.term.PaintView(), nil)[0] != 1 {
		t.Fatal("keyword in history")
	}
	if tab.setKeywords("1,2,3,4,5,6,7,8,9") == nil || tab.setKeywords(strings.Repeat("啊", 65)) == nil {
		t.Fatal("terms not bounded")
	}
	if err := tab.setKeywords(" "); err != nil || tab.highlight(tab.term.PaintView(), nil) != nil {
		t.Fatal("disable failed")
	}
}

func TestLongWrappedResizeAndOfflineView(t *testing.T) {
	tab := newSession(blank(), 480, 24, 5000)
	e := tab.term
	defer tab.close()
	marker := "TAIL-CHECK"
	input := strings.Repeat("log-", 480*5000/4) + marker
	if n, err := e.WriteString(input); err != nil || n != len(input) {
		t.Fatal(n, err)
	}
	if !strings.Contains(e.String(), marker) {
		t.Fatal("missing output")
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	e.Resize(72, 28)
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("2.4M characters to 72 columns: %.2f MiB allocated", float64(allocated)/(1<<20))
	if allocated > 64<<20 || e.ScrollbackLen() != 5000 {
		t.Fatal("excessive reflow memory or history loss", allocated, e.ScrollbackLen())
	}
	if !strings.Contains(e.String(), marker) {
		t.Fatal("reflow lost marker")
	}
	tab.close()
	e.Resize(120, 24)
	if !strings.Contains(e.String(), marker) || e.ScrollbackLen() < 2000 {
		t.Fatal("frozen terminal not readable")
	}
	if _, err := e.WriteString("new"); err == nil {
		t.Fatal("frozen terminal accepted output")
	}
	e.SetScrollOffset(e.ScrollbackLen())
	if line, _ := e.ReadRow(-e.ScrollOffset()); len(line) == 0 {
		t.Fatal("unreadable offline history")
	}
}
