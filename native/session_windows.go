package main

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/guard"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lxn/win"
)

type preferences struct {
	appearance
	HiddenMetrics                                    [metricCount]bool
	IdleMinutes                                      int
	TransferLimit                                    int
	Sound                                            soundPrefs
	ManualCopy, LineNumbers                          bool
	MonitorAll                                       bool
	FixedInterval                                    bool
	Scrollback, Interval, Left, Bottom               int
	NoMonitor, NoSidebar, Folded, ShowHidden, NoTree bool
}

func defaultPrefs() preferences {
	return preferences{appearance: defaultAppearance(), Sound: defaultSounds(), IdleMinutes: defaultIdleMinutes, TransferLimit: remote.DefaultParallelTransfers, Scrollback: 1000, Interval: 4, Left: 246, Bottom: 245}
}
func readPrefs(root string) (preferences, error) {
	// Seed only the new fields. Legacy format validation must still catch
	// missing required values such as Font and Scrollback.
	p := preferences{Sound: defaultSounds(), IdleMinutes: defaultIdleMinutes}
	path := filepath.Join(root, "settings.json")
	legacy, err := profiles.ReadConfig(path, &p)
	if errors.Is(err, os.ErrNotExist) {
		return defaultPrefs(), nil
	}
	if err != nil {
		return defaultPrefs(), err
	}
	if legacy && (p.Font == 0 || p.Scrollback == 0 || p.Interval == 0) {
		return defaultPrefs(), diag.New(diag.Format, "旧设置格式无效，已保留原文件")
	}
	if !slices.Contains([]int{500, 1000, 2000, 3000, 5000}, p.Scrollback) {
		p.Scrollback = 1000
	}
	if !slices.Contains([]int{3, 4, 5, 10, 15, 30, 60}, p.Interval) {
		p.Interval = 4
	}
	p.appearance.normalize()
	if p.IdleMinutes < 0 || p.IdleMinutes > maxIdleMinutes {
		p.IdleMinutes = defaultIdleMinutes
	}
	if p.TransferLimit < 1 || p.TransferLimit > remote.MaxParallelTransfers {
		p.TransferLimit = remote.DefaultParallelTransfers
	}
	p.Sound.normalize()
	p.Left = clamp(p.Left, 204, 2000)
	p.Bottom = clamp(p.Bottom, 165, 2400)
	if legacy {
		if err = profiles.WriteConfig(path, p); err != nil {
			return p, err
		}
	}
	return p, nil
}
func (a *desktop) savePrefs() {
	if a.prefs == a.savedPrefs {
		return
	}
	if a.prefsError != nil {
		a.warn(a.prefsError)
		return
	}
	if err := profiles.WriteConfig(filepath.Join(a.root, "settings.json"), a.prefs); err != nil {
		a.warn(err)
		return
	}
	a.savedPrefs = a.prefs
}
func (a *desktop) prefsChanged() {
	win.SetTimer(a.hwnd, prefsTimer, 450, 0)
	win.SetTimer(a.hwnd, sizeTimer, 55, 0)
	a.invalidate()
}

// Command-field history deliberately never receives the terminal key stream.
// Memory is bounded both by count and by bytes, independently for each tab.
type history struct {
	lines         []string
	total, offset int
	draft         string
	recalling     bool
}

func (h *history) reset() { h.offset = 0; h.draft = "" }
func (h *history) push(s string) {
	h.reset()
	if strings.TrimSpace(s) == "" || len(s) > 16384 || len(h.lines) > 0 && s == h.lines[len(h.lines)-1] {
		return
	}
	h.lines = append(h.lines, s)
	h.total += len(s)
	for len(h.lines) > 100 || h.total > 65536 {
		h.total -= len(h.lines[0])
		h.lines[0] = ""
		h.lines = h.lines[1:]
	}
}
func (h *history) step(delta int, current string) string {
	if len(h.lines) == 0 {
		return current
	}
	if h.offset == 0 {
		if delta < 0 {
			return current
		}
		h.draft = current
	}
	h.offset = clamp(h.offset+delta, 0, len(h.lines))
	if h.offset == 0 {
		return h.draft
	}
	return h.lines[len(h.lines)-h.offset]
}
func (a *desktop) sendCommand() {
	t := a.active
	if !t.online() {
		return
	}
	cmd := a.value("command")
	if strings.TrimSpace(cmd) == "" {
		return
	}
	a.remote.Activity(t.id)
	if !a.allowCommand(t, cmd, "发送命令") {
		return
	}
	if !t.online() || a.active != t || cmd != a.value("command") {
		return
	}
	t.pending.Clear()
	t.clearSelection()
	t.term.SetScrollOffset(0)
	t.term.SendText(cmd + "\r")
	t.history.push(cmd)
	a.set("command", "")
	t.draft = ""
	a.focus("command")
	a.invalidate()
}

type sessionTab struct {
	deleting           bool
	pending            guard.Pending
	approvedPaste      [sha256.Size]byte
	recording          *recording
	keywords           *keywords
	colors             colorGrid
	reconnecting       bool
	bellPending        bool
	paneDirty          bool
	prompt             *profiles.Profile
	id                 string
	p                  profiles.Profile
	state, msg         string
	term               *cvt.Emulator
	mouseModes         map[ansi.Mode]bool
	path, draft        string
	recentDirs         []string
	fileSort           int
	fileDesc           bool
	history            history
	selection, block   bool
	picked             string
	start, end         uv.Position
	finding            bool
	search             terminalSearch
	stats              *remote.Stats
	processQuery       remote.ProcessQuery
	traffic            []rate
	diskTraffic        []rate
	sampling           bool
	sampleDue          time.Time
	sampleCost         time.Duration
	sampleError        string
	resizing           bool
	lastCols, lastRows int
}
type rate struct {
	rx, tx      int64
	breakBefore bool // Don't draw a line through an unavailable measurement.
}

const monitorPoints = 30

func pushRate(history []rate, r rate) []rate {
	if history == nil {
		history = make([]rate, 0, monitorPoints)
	}
	if len(history) == monitorPoints {
		copy(history, history[1:])
		history = history[:monitorPoints-1]
	}
	return append(history, r)
}

func (t *sessionTab) online() bool { return t != nil && t.state == "online" }
func (t *sessionTab) close() {
	t.forgetPasteApproval()
	t.pending.Clear()
	t.recording.stop()
	t.clearSelection()
	t.search = terminalSearch{}
	t.colors = colorGrid{}
	if t.term != nil {
		_ = t.term.Close()
		t.term.Freeze()
	}
	t.history = history{}
	t.draft = ""
	t.recentDirs = nil
	t.traffic = nil
	t.diskTraffic = nil
	t.stats = nil
	t.sampleCost = 0
}
func (t *sessionTab) mouseOn() bool { return t.online() && len(t.mouseModes) > 0 }
func newSession(p profiles.Profile, cols, rows, scroll int) *sessionTab {
	e := cvt.NewEmulator(cols, rows)
	e.TextOnly()
	e.SetScrollbackSize(scroll)
	e.Scrollback().SetByteBudget(tabHistoryBytes)
	// HShell is a text terminal. Ignore inline images and never allow a remote
	// program to access the Windows clipboard via escape sequences.
	e.RegisterApcHandler(func([]byte) bool { return true })
	e.RegisterDcsHandler(ansi.Command(0, 0, 'q'), func(ansi.Params, []byte) bool { return true })
	e.RegisterOscHandler(52, func([]byte) bool { return true })
	t := &sessionTab{id: rand.Text(), p: p, state: "opening", term: e, lastCols: cols, lastRows: rows, mouseModes: make(map[ansi.Mode]bool), path: p.StartDir}
	e.SetCallbacks(cvt.Callbacks{
		Bell: func() { t.bellPending = true },
		EnableMode: func(m ansi.Mode) {
			switch m {
			case ansi.ModeMouseX10, ansi.ModeMouseNormal, ansi.ModeMouseHighlight, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent:
				t.mouseModes[m] = true
			}
		},
		DisableMode: func(m ansi.Mode) { delete(t.mouseModes, m) },
		AltScreen:   func(bool) { t.clearSelection(); t.search.invalidate(); t.pending.Clear(); t.forgetPasteApproval() },
	})
	return t
}

// CVT uses a synchronous pipe for DSR replies, keys and bracketed paste.
// Drain it independently of network writes. A stalled SSH link must neither
// stall the Windows message loop nor allow a growing input backlog.
func (a *desktop) pumpInput(t *sessionTab) {
	id, e := t.id, t.term
	data := make(chan string, 96)
	go func() {
		for chunk := range data {
			var err error
			if strings.HasPrefix(chunk, "\x1b[M") && !utf8.ValidString(chunk) {
				err = a.remote.Binary(id, []byte(chunk))
			} else {
				err = a.remote.Input(id, chunk)
			}
			if err != nil {
				a.remote.AbortInput(id)
				a.post(func() {
					if t.online() {
						a.warn(err)
					}
				})
				return
			}
		}
	}()
	go func() {
		defer close(data)
		buf := make([]byte, 32768)
		carry := 0
		for {
			n, err := e.Read(buf[carry:])
			if n > 0 {
				n += carry
				end := n
				if n == len(buf) && buf[n-1] >= utf8.RuneSelf {
					i := n - 1
					for i > n-utf8.UTFMax && !utf8.RuneStart(buf[i]) {
						i--
					}
					if !utf8.FullRune(buf[i:n]) {
						end = i
					}
				}
				select {
				case data <- string(buf[:end]):
				default:
					a.remote.AbortInput(id)
					// Posting can block on the UI's bounded queue. Keep this pipe reader
					// available while the UI finishes its current large write.
					go a.post(func() { a.problem(diag.Terminal, "SSH 输入积压过多，已断开该会话以避免误发命令") })
					// Keep draining until the UI observes the disconnect and closes CVT.
					for {
						if _, err = e.Read(buf); err != nil {
							return
						}
					}
				}
				carry = copy(buf, buf[end:n])
			}
			if err != nil {
				return
			}
		}
	}()
}

func (a *desktop) tabByID(id string) *sessionTab {
	for _, t := range a.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}
func (a *desktop) activate(t *sessionTab) {
	a.dismissTabMenu()
	if t == a.active {
		return
	}
	a.resetPointer()
	if old := a.active; old != nil {
		if old.online() {
			old.draft = a.value("command")
		}
		old.finding = false
		old.search = terminalSearch{}
		old.clearSelection()
	}
	a.lastClick = multiClick{}
	a.active = t
	a.panesChanged()
	a.fileFocus = false
	a.files.cancelWork()
	a.files = fileView{}
	a.monitorScroll = 0
	a.set("filter", "")
	a.set("query", "")
	if t != nil {
		a.files.sort, a.files.desc = t.fileSort, t.fileDesc
		t.history.recalling = true
		a.set("command", t.draft)
		t.history.recalling = false
		a.focus("terminal")
		a.resizeTerminal()
		if t.online() {
			a.loadFiles(t.path, "reload")
		}
	} else {
		a.set("command", "")
	}
	if a.prefs.MonitorAll {
		// A freshly sampled background tab already has a deadline.
		a.pollSamples()
	} else {
		a.queueSample(60)
	}
	a.invalidate()
}
func (a *desktop) connect(p profiles.Profile, secret string, replace *sessionTab) {
	if p.Auth == "password" && secret == "" && !p.Remembered {
		a.credential(p, replace)
		return
	}
	if replace != nil && a.tabByID(replace.id) != replace {
		return
	}
	a.dismissTabMenu()
	a.dismiss()
	cols, rows := a.cellCount()
	t := newSession(p, cols, rows, a.prefs.Scrollback)
	idx := slices.Index(a.tabs, replace)
	if idx >= 0 {
		t.reconnecting = true
		replace.state = "closed"
		a.discardChallenge(replace.id)
		replace.close()
		a.remote.Stop(replace.id)
		a.tabs[idx] = t
		a.panesChanged()
	} else {
		a.tabs = append(a.tabs, t)
	}
	a.balanceHistory()
	if replace == nil || a.active == replace {
		a.activate(t)
	}
	a.pumpInput(t)
	if err := a.remote.Open(t.id, p.ID, secret, cols, rows); err != nil {
		t.close()
		t.state = "closed"
		t.msg = a.errorText(diag.Of(err, diag.SSH), err.Error())
	}
	a.invalidate()
}
func (a *desktop) reconnect(t *sessionTab, edit bool) {
	if t == nil {
		return
	}
	if p, ok := a.savedProfile(t); ok {
		if edit {
			a.editor(p, t)
		} else {
			a.connect(p, "", t)
		}
		return
	}
	a.problem(diag.Missing, "连接记录已删除，请新建连接")
}
func (a *desktop) closeTab(t *sessionTab, ask bool) {
	a.dismissTabMenu()
	if t == nil {
		return
	}
	if ask && t.online() && !a.confirm("关闭会话", "确认断开「"+t.p.Name+"」并停止这个会话的传输吗？") {
		return
	}
	idx := slices.Index(a.tabs, t)
	if idx < 0 {
		return
	}
	t.state = "closed"
	t.close()
	a.remote.Stop(t.id)
	a.tabs = slices.Delete(a.tabs, idx, idx+1)
	a.panesChanged()
	a.balanceHistory()
	if a.active == t {
		var next *sessionTab
		if len(a.tabs) > 0 {
			next = a.tabs[min(idx, len(a.tabs)-1)]
		}
		a.activate(next)
	}
	a.firstTab = clamp(a.firstTab, 0, len(a.tabs)-1)
	a.discardChallenge(t.id)
	a.invalidate()
}
func (a *desktop) receive(e remote.Event) {
	if d := a.modal; d != nil && d.testID != "" && e.ID == d.testID {
		a.testEvent(e)
		return
	}
	if e.Kind == "transfer" {
		a.transfer(e.ID, e.Data.(remote.Transfer))
		return
	}
	t := a.tabByID(e.ID)
	if e.Kind == "output" {
		defer a.remote.Ack(e.ID)
		if t == nil || t.state == "closed" {
			return
		}
		a.feed(t, e.Data.([]byte))
		return
	}
	if t == nil {
		return
	}
	switch e.Kind {
	case "question":
		if t.state == "opening" {
			a.questions = append(a.questions, authQuestion{e.ID, e.Data.(remote.Question)})
			a.nextChallenge()
		}
	case "host":
		if t.state != "opening" {
			return
		}
		a.queues = append(a.queues, challenge{e.ID, e.Data.(remote.HostCheck)})
		a.nextChallenge()
	case "ready":
		if t.state != "opening" {
			return
		}
		t.state = "online"
		if t.reconnecting {
			a.notify(soundRestored)
		} else {
			a.notify(soundOnline)
		}
		a.restoreTransfers(t)
		a.profiles = a.book.List()
		if t == a.active {
			a.resizeTerminal()
			a.loadFiles(t.path, "reload")
			if a.modal == nil {
				a.focus("terminal")
			}
		}
		// A new session has no deadline yet, so its baseline is due now.
		a.pollSamples()
	case "warning":
		a.problem(diag.ConfigWrite, e.Data.(string))
	case "closed", "passphrase":
		if t.online() && e.Unexpected {
			a.notify(soundLost)
		}
		t.state = "closed"
		t.msg = a.errorText(e.Code, e.Data.(string))
		t.close()
		if t == a.active {
			a.files.cancelWork()
			a.files = fileView{}
			a.set("command", "")
		}
		a.pollSamples()
		a.discardChallenge(t.id)
		if e.Kind == "passphrase" {
			p := t.p
			t.prompt = &p
			a.nextChallenge()
		}
	}
	a.invalidate()
}
func (a *desktop) feed(t *sessionTab, b []byte) {
	defer func() {
		if recover() != nil {
			a.remote.Stop(t.id)
			t.state = "closed"
			t.msg = a.errorText(diag.Terminal, "终端输出异常，请重新连接")
			t.close()
			t.term = nil
			a.invalidate()
		}
	}()
	oldLines, oldOffset := 0, 0
	var added uint64
	if t.finding {
		oldLines, oldOffset = t.term.ScrollbackLen(), t.term.ScrollOffset()
		added = t.term.AddedRows()
	}
	_, _ = t.term.Write(b)
	if t.bellPending {
		t.bellPending = false
		if t == a.active && t.online() {
			a.notify(soundBell)
		}
	}
	t.invalidateColors()
	a.appendOutput(t, b)
	if t.finding {
		// Keep navigation anchored as log output scrolls past the viewport.
		delta := max(0, t.term.ScrollbackLen()-oldLines, t.term.ScrollOffset()-oldOffset, int(t.term.AddedRows()-added))
		q := &t.search
		q.valid = false
		q.index, q.total = 0, 0
		if q.chosen {
			q.current.from.Y -= delta
			q.current.to.Y -= delta
			if q.current.to.Y < -t.term.ScrollbackLen() {
				q.chosen = false
			}
		}
	}
	if a.visibleTab(t) {
		t.paneDirty = true
		a.scheduleOutput()
	}
}

// Four seconds was the legacy default. Keep explicit custom intervals,
// including a fixed four seconds. Only automatic mode backs off under load.
func (p preferences) adaptiveMonitor() bool { return p.Interval == 4 && !p.FixedInterval }
func (p preferences) sampleInterval(t *sessionTab) int {
	if t != nil && t.sampleError != "" {
		return max(30, p.Interval)
	}
	if !p.adaptiveMonitor() || t == nil || t.stats == nil {
		return p.Interval
	}
	s := t.stats
	devices := len(s.Disks) + len(s.Interfaces)
	switch {
	case t.sampleCost >= 3*time.Second || devices >= 128 || s.DiskLimited || s.NetworkLimited || s.ProcessTotal >= 8000:
		return 15
	case t.sampleCost >= time.Second || devices >= 64 || s.ProcessTotal >= 2000:
		return 10
	default:
		return p.Interval
	}
}

// A new device or counter reset can require a fresh baseline long after
// connect. Retry once on the transition, never on every unavailable sample.
func (p preferences) sampleDelayMS(t *sessionTab, prev *remote.Stats) int {
	if s := t.stats; s != nil && t.sampleError == "" {
		h := p.HiddenMetrics
		cpu := !h[metricCPU] && s.CPU < 0 && (prev == nil || prev.CPU >= 0)
		network := !h[metricNetwork] && !s.NetworkReady && len(s.Interfaces) > 0 &&
			(prev == nil || prev.NetworkReady || len(prev.Interfaces) == 0)
		disk := !h[metricIO] && !s.DiskIO.Ready && !s.DiskLimited && len(s.Disks) > 0 &&
			(prev == nil || prev.DiskIO.Ready || prev.DiskLimited || len(prev.Disks) == 0)
		if cpu || network || disk {
			return 500
		}
	}
	return p.sampleInterval(t) * 1000
}

func (a *desktop) canSample() bool {
	return a.monitors(a.active)
}

func (a *desktop) monitors(t *sessionTab) bool {
	return !a.hidden && !a.closing && !a.prefs.NoMonitor && !a.prefs.NoSidebar &&
		t.online() && (t == a.active || a.prefs.MonitorAll)
}

// Sort, page and retry actions only advance the current terminal's deadline.
func (a *desktop) queueSample(ms int) {
	if a.canSample() {
		a.active.sampleDue = time.Now().Add(time.Duration(ms) * time.Millisecond)
	}
	a.pollSamples()
}

func (a *desktop) queueMonitorRefresh(ms int) {
	due := time.Now().Add(time.Duration(ms) * time.Millisecond)
	for _, t := range a.tabs {
		if a.monitors(t) {
			t.sampleDue = due
		}
	}
	a.pollSamples()
}

const maxMonitorPolls = 4

// A single UI timer serves all tabs. Reserve capacity for the foreground
// terminal and serve the rest in deadline order, including overdue polls.
func (a *desktop) nextSample(now time.Time) *sessionTab {
	if a.monitorPolls >= maxMonitorPolls {
		return nil
	}
	var next *sessionTab
	if a.canSample() && !a.active.sampling {
		next = a.active
		if !next.sampleDue.After(now) || a.monitorPolls == maxMonitorPolls-1 {
			return next
		}
	}
	if a.prefs.MonitorAll {
		for _, t := range a.tabs {
			if !t.sampling && a.monitors(t) && (next == nil || t.sampleDue.Before(next.sampleDue)) {
				next = t
			}
		}
	}
	return next
}

func (a *desktop) pollSamples() {
	win.KillTimer(a.hwnd, sampleTimer)
	now := time.Now()
	for {
		t := a.nextSample(now)
		if t == nil {
			return // In-flight polls also wake the scheduler on completion.
		}
		if wait := t.sampleDue.Sub(now); wait > 0 {
			win.SetTimer(a.hwnd, sampleTimer, uint32((wait+time.Millisecond-1)/time.Millisecond), 0)
			return
		}
		a.startSample(t)
	}
}

func (a *desktop) startSample(t *sessionTab) {
	a.monitorPolls++
	t.sampling = true
	query := a.monitorRequest(t)
	go func() {
		start := time.Now()
		values, err := a.remote.SampleWith(t.id, query)
		cost := time.Since(start)
		a.post(func() {
			t.sampling = false
			a.monitorPolls--
			defer a.pollSamples()
			if !a.monitors(t) {
				return
			}
			if a.monitorRequest(t) != query {
				// Coalesce sort/page changes that raced an in-flight poll.
				t.sampleDue = time.Now().Add(100 * time.Millisecond)
				return
			}
			if t == a.active {
				defer a.invalidate()
			}
			prev := t.stats
			if err != nil {
				if t == a.active && t.sampleError == "" {
					a.lastCode = diag.Of(err, diag.Monitor)
				}
				t.sampleError = diag.Of(err, diag.Monitor).Text(err.Error())
			} else {
				t.stats = &values
				t.sampleCost = cost
				t.sampleError = ""
				// A temporary gap invalidates the live rate, not earlier points.
				// Hiding a metric or closing the tab clears its history separately.
				if !query.SkipNetwork && values.NetworkReady {
					t.traffic = pushRate(t.traffic, rate{rx: values.RX, tx: values.TX, breakBefore: prev != nil && !prev.NetworkReady})
				}
				if io := values.DiskIO; !query.SkipIO && io.Ready {
					t.diskTraffic = pushRate(t.diskTraffic, rate{rx: io.Read, tx: io.Write, breakBefore: prev != nil && !prev.DiskIO.Ready})
				}
				if last := max(0, values.ProcessTotal-1) / remote.ProcessesPerPage; query.Page > last {
					t.processQuery.Page = last
					t.sampleDue = time.Now().Add(150 * time.Millisecond)
					return
				}
			}
			t.sampleDue = time.Now().Add(time.Duration(a.prefs.sampleDelayMS(t, prev)) * time.Millisecond)
		})
	}()
}
func pretty(n int64) string {
	if n < 0 {
		return "—"
	}
	v := float64(n)
	for _, unit := range []string{"B", "KB", "MB", "GB", "TB", "PB"} {
		if v < 1024 || unit == "PB" {
			if v < 100 && v != float64(int64(v)) {
				return fmt.Sprintf("%.1f %s", v, unit)
			}
			return fmt.Sprintf("%.0f %s", v, unit)
		}
		v /= 1024
	}
	return "—"
}
func when(ms int64) string {
	if ms == 0 {
		return "—"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}
func login(p profiles.Profile) string { return p.User + "@" + p.Address() }

func connectionLabel(p profiles.Profile) string {
	address := login(p)
	// Unnamed profiles default to user@host. Show the endpoint only once,
	// including its port and any brackets required for IPv6.
	if p.Name == "" || p.Name == address || p.Name == p.User+"@"+p.Host {
		return address
	}
	return p.Name + " · " + address
}

// Use the position in the complete tab strip, even when tabs overflow.
func terminalLabel(index int, p profiles.Profile) string {
	return fmt.Sprintf("终端 %d · %s", index+1, connectionLabel(p))
}
