package main

import (
	"bytes"
	"slices"
	"sync"
	"time"

	"github.com/HeGuanhao/HShell/internal/remote"
)

const (
	tabHistoryBytes    = 24 << 20
	globalHistoryBytes = 192 << 20
)

func (a *desktop) balanceHistory() {
	limit := min(tabHistoryBytes, globalHistoryBytes/max(1, len(a.tabs)))
	for _, t := range a.tabs {
		if t.term == nil {
			continue
		}
		before := t.term.ScrollbackLen()
		t.term.Scrollback().SetByteBudget(limit)
		if t.term.ScrollbackLen() != before {
			t.clearSelection()
			t.invalidateColors()
			t.search.invalidate()
		}
	}
}

// Each SSH pump keeps at most two unacknowledged batches. Keep lifecycle
// events in that same FIFO so a disconnect cannot overtake the last bytes.
// CVT and all UI state remain exclusively owned by the window thread.
type outputQueue struct {
	mu                  sync.Mutex
	order               []string
	pending             map[string][]remote.Event
	scheduled, priority bool
}

func (a *desktop) dispatchRemote(e remote.Event) {
	switch e.Kind {
	case "ready", "output", "closed", "passphrase":
	default:
		a.post(func() { a.receive(e) })
		return
	}
	q := &a.output
	q.mu.Lock()
	if q.pending == nil {
		q.pending = make(map[string][]remote.Event)
	}
	if len(q.pending[e.ID]) == 0 {
		q.order = append(q.order, e.ID)
	}
	q.pending[e.ID] = append(q.pending[e.ID], e)
	start := !q.scheduled
	q.scheduled = true
	q.mu.Unlock()
	if start {
		a.post(a.drainOutput)
	}
}

// One foreground turn, then one round-robin turn, including when new
// foreground bytes arrive continuously. Prefer cutting at a complete line.
func (q *outputQueue) take(active string) (e remote.Event, partial, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		q.scheduled = false
		return
	}
	i := 0
	if q.priority && len(q.pending[active]) > 0 {
		i = slices.Index(q.order, active)
	}
	id := q.order[i]
	q.priority = id != active
	queue := q.pending[id]
	e = queue[0]
	ok = true
	if e.Kind == "output" {
		data := e.Data.([]byte)
		const size = 8 << 10
		if len(data) > size {
			cut := size
			if end := bytes.LastIndexByte(data[:size], '\n'); end >= size/2 {
				cut = end + 1
			}
			e.Data = data[:cut]
			queue[0].Data = data[cut:]
			partial = true
		}
	}
	if !partial {
		queue[0] = remote.Event{}
		queue = queue[1:]
	}
	q.order = slices.Delete(q.order, i, i+1)
	if len(queue) == 0 {
		delete(q.pending, id)
	} else {
		q.pending[id] = queue
		q.order = append(q.order, id)
	}
	return
}

func (a *desktop) drainOutput() {
	end := time.Now().Add(2 * time.Millisecond)
	for {
		active := ""
		if a.active != nil {
			active = a.active.id
		}
		e, partial, ok := a.output.take(active)
		if !ok {
			return
		}
		if partial {
			if t := a.tabByID(e.ID); t != nil && t.state != "closed" {
				a.feed(t, e.Data.([]byte))
			}
		} else {
			a.receive(e)
		}
		if !time.Now().Before(end) {
			a.yieldWork(a.drainOutput)
			return
		}
	}
}

// Never wait for space on the consuming thread. There is at most one
// continuation for each independently scheduled state machine.
func (a *desktop) yieldWork(fn func()) {
	if a.stopping.Load() {
		return
	}
	select {
	case a.work <- fn:
		a.signalWork()
	default:
		go a.post(fn)
	}
}
