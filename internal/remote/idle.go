package remote

import (
	"sync"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
)

// MaxIdleMinutes is the common desktop limit. Zero disables idle expiry.
const MaxIdleMinutes = 7 * 24 * 60

// Each shell has its own deadline. A quiet, minimised desktop still expires
// even inside a native dialog. Keepalives, monitor samples and server output
// (including terminal-generated DSR replies) are not user input.
type idleClock struct {
	mu    sync.Mutex
	last  time.Time
	limit time.Duration
	timer *time.Timer
	files int
}

// SetIdleTimeout starts a fresh interval for every current and future tab.
// Zero disables expiry. Updating a preference never disconnects immediately.
func (m *Manager) SetIdleTimeout(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.idleTimeout = max(d, 0)
	for _, s := range m.sessions {
		if s.active.Load() {
			s.setIdle(m.idleTimeout)
		}
	}
}

func (s *session) setIdle(d time.Duration) {
	i := &s.idle
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.timer != nil {
		i.timer.Stop()
		i.timer = nil
	}
	i.limit = d
	i.last = time.Now()
	if d > 0 && i.files == 0 && s.ctx.Err() == nil {
		s.armIdleLocked(d)
	}
}

func (s *session) armIdleLocked(d time.Duration) {
	i := &s.idle
	var timer *time.Timer
	timer = time.AfterFunc(d, func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		if timer != i.timer {
			return
		}
		i.timer = nil
		if i.limit == 0 || i.files > 0 || s.ctx.Err() != nil {
			return
		}
		if remaining := i.limit - time.Since(i.last); remaining > 0 {
			s.armIdleLocked(remaining)
			return
		}
		s.cancel(diag.New(diag.Idle, "会话因空闲超时已断开，可重连或在“连接”菜单调整全局会话超时"))
	})
	i.timer = timer
}

// Activity is called at the user-input boundary, before terminal encoding
// or buffering. Repeated keystrokes never allocate or recreate a timer.
func (m *Manager) Activity(id string) {
	if s := m.get(id); s != nil && s.active.Load() {
		i := &s.idle
		i.mu.Lock()
		i.last = time.Now()
		i.mu.Unlock()
	}
}

// Hold from queue admission (including time waiting for a worker) through
// the final acknowledgement or error. The last job grants a full interval.
func (s *session) beginFile() error {
	i := &s.idle
	i.mu.Lock()
	defer i.mu.Unlock()
	if s.ctx.Err() != nil {
		return errClosed
	}
	i.files++
	if i.timer != nil {
		i.timer.Stop()
		i.timer = nil
	}
	return nil
}
func (s *session) endFile() {
	i := &s.idle
	i.mu.Lock()
	defer i.mu.Unlock()
	i.files--
	if i.files == 0 && i.limit > 0 && s.ctx.Err() == nil {
		i.last = time.Now()
		s.armIdleLocked(i.limit)
	}
}
