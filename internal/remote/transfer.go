package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Transfer struct {
	source    Entry
	owner     transferOwner
	Persisted bool   `json:"persisted,omitempty"`
	Step      string `json:"step,omitempty"`
	ID        string `json:"id"`
	Direction string `json:"direction"`
	Name      string `json:"name"`
	Remote    string `json:"remote"`
	Local     string `json:"local"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	State     string `json:"state"`
	Message   string `json:"message"`
}

// The path lock covers transfers and mutations across tabs for one login.
// Recovery uses the stricter identity (including the saved profile ID).
func (t transferOwner) sameLogin(other transferOwner) bool {
	return t.Address == other.Address && t.HostKey == other.HostKey && t.User == other.User
}

func (j *job) overlaps(paths []string) bool {
	return overlapsAny(j.Remote, paths) || (j.Direction == "upload" && overlapsAny(uploadStage(j.Remote, j.ID), paths))
}

type job struct {
	Transfer
	s       *session
	ctx     context.Context
	last    time.Time
	cancel  context.CancelCauseFunc
	record  *checkpoint
	discard bool
}

func (m *Manager) Upload(id, dir, local string) error {
	if err := checkPath(dir); err != nil {
		return err
	}
	name := filepath.Base(local)
	if !validName(name) || !filepath.IsAbs(local) {
		return errors.New("请选择有效的本地文件")
	}
	return m.enqueue(id, Transfer{Direction: "upload", Name: name, Remote: path.Join(dir, name), Local: local})
}

func (m *Manager) Download(id, remote, local string) error {
	if checkPath(remote) != nil || !validName(path.Base(remote)) || !filepath.IsAbs(local) {
		return errors.New("请选择有效的下载路径")
	}
	return m.enqueue(id, Transfer{Direction: "download", Name: path.Base(remote), Remote: remote, Local: local})
}

const maxTransferQueue = 96

var (
	errPause       = errors.New("已暂停")
	errCancel      = errors.New("已取消")
	errOnlyCleanup = errors.New("已取消的任务只能清理临时文件")
)

type transferPool struct {
	mu      sync.Mutex
	all     map[string]*job
	order   []*session
	waiting map[*session][]*job
	workers int
	changes map[*session][]string
}

func (m *Manager) enqueue(id string, t Transfer) error {
	t.ID = rand.Text()
	return m.submit(id, t, false)
}
func (m *Manager) Resume(id string, t Transfer) error {
	if !t.CanResume() {
		return errors.New("任务无法继续")
	}
	return m.submit(id, t, false)
}

func (m *Manager) Discard(id string, t Transfer) error {
	if (!t.CanResume() && t.State != "cleanup") || !t.Persisted {
		return errors.New("没有可清理的断点")
	}
	return m.submit(id, t, true)
}

func (t Transfer) CanResume() bool {
	return t.Direction != "archive" && (t.State == "paused" || t.State == "failed" || t.State == "unknown")
}

func (m *Manager) Matches(id string, t Transfer) bool {
	s, err := m.ready(id)
	return err == nil && t.owner == s.identity()
}

func (m *Manager) submit(id string, t Transfer, discard bool) error {
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	if t.State != "" && t.owner != s.identity() {
		return errors.New("请先连接原来的主机和用户，核对主机指纹")
	}
	t.owner = s.identity()
	t.State, t.Message, t.Step = "queued", "", ""
	if !t.Persisted {
		t.Completed = 0
	}
	if discard {
		t.Step = "等待清理"
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j := &job{Transfer: t, s: s, ctx: ctx, cancel: cancel, discard: discard}
	if err = m.reserveJob(j); err != nil {
		cancel(err)
		return err
	}
	// No callbacks while holding queue locks. Announce before a worker can run.
	s.send("transfer", t)
	q := &m.queue
	q.mu.Lock()
	if len(q.waiting[s]) == 0 {
		q.order = append(q.order, s)
	}
	q.waiting[s] = append(q.waiting[s], j)
	if q.workers < cap(m.slots) {
		q.workers++
		go m.worker()
	}
	q.mu.Unlock()
	return nil
}

func (m *Manager) reserveJob(j *job) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closing || j.ctx.Err() != nil {
		return errClosed
	}
	s, q := j.s, &m.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.all == nil {
		q.all = make(map[string]*job)
		q.waiting = make(map[*session][]*job)
	}
	if len(q.all) >= maxTransferQueue {
		return errors.New("全局传输队列已满，请稍后再试")
	}
	if q.all[j.ID] != nil {
		return errors.New("该任务已在队列中")
	}
	for other, paths := range q.changes {
		if j.owner.sameLogin(other.identity()) && j.overlaps(paths) {
			return errors.New("该路径正在修改，请刷新目录后重试")
		}
	}
	inTab := 0
	for _, other := range q.all {
		if other.s == s {
			inTab++
		}
		if j.Direction != "upload" && other.Direction != "upload" && sameLocal(j.Local, other.Local) ||
			j.Direction == "upload" && other.Direction == "upload" && j.owner.sameLogin(other.owner) && j.Remote == other.Remote {
			return errors.New("同一目标已有传输任务")
		}
	}
	if inTab >= 64 {
		return errors.New("当前标签的传输队列已满，请稍后再试")
	}
	q.all[j.ID] = j
	m.wg.Add(1)
	return nil
}

// At most three workers, retired as soon as the queue drains. Rotate whole
// sessions, not jobs, so a large selection cannot starve later tabs.
func (q *transferPool) take() *job {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		q.workers--
		return nil
	}
	s := q.order[0]
	q.order = slices.Delete(q.order, 0, 1)
	jobs := q.waiting[s]
	j := jobs[0]
	jobs[0] = nil
	if len(jobs) > 1 {
		q.waiting[s] = jobs[1:]
		q.order = append(q.order, s)
	} else {
		delete(q.waiting, s)
	}
	return j
}

func (m *Manager) worker() {
	for {
		j := m.queue.take()
		if j == nil {
			return
		}
		j.execute()
	}
}

func (m *Manager) Cancel(id, jobID string) { m.interrupt(id, jobID, errCancel) }
func (m *Manager) Pause(id, jobID string)  { m.interrupt(id, jobID, errPause) }

func (m *Manager) interrupt(id, jobID string, cause error) {
	q := &m.queue
	q.mu.Lock()
	j := q.all[jobID]
	if j == nil || j.s.id != id || j.discard || cause == errPause && j.Direction == "archive" {
		q.mu.Unlock()
		return
	}
	j.cancel(cause)
	list := q.waiting[j.s]
	i := slices.Index(list, j)
	// A persisted upload may need a new channel for cleanup. Leave it to
	// the pool. Plain waiting jobs can leave the queue immediately.
	immediate := i >= 0 && (!j.Persisted || cause == errPause)
	if immediate {
		list = slices.Delete(list, i, i+1)
		if len(list) == 0 {
			delete(q.waiting, j.s)
			idx := slices.Index(q.order, j.s)
			q.order = slices.Delete(q.order, idx, idx+1)
		} else {
			q.waiting[j.s] = list
		}
	}
	q.mu.Unlock()
	if immediate {
		j.finish(j.ctx.Err())
	}
}

func (j *job) execute() {
	var err error
	defer func() {
		if recover() != nil {
			err = errors.New("传输中断，请核对文件后重试")
		}
		j.finish(err)
	}()
	if j.Persisted {
		j.record, err = j.s.loadCheckpoint(j.Transfer)
		if err != nil {
			return
		}
	}
	if j.record != nil && j.record.Discarding && !j.discard {
		err = errOnlyCleanup
		return
	}
	if j.discard {
		err = j.cleanup()
		return
	}
	select {
	case <-j.ctx.Done():
		err = j.ctx.Err()
	case j.s.owner.slots <- struct{}{}:
		defer func() { <-j.s.owner.slots }()
		if err = j.ctx.Err(); err != nil {
			return
		}
		j.State = "running"
		j.s.send("transfer", j.Transfer)
		// Allow CLOSE to reach the server between blocks. Interrupt stalled
		// I/O after a bounded grace period, without closing the shell.
		wire, stop := context.WithCancel(j.s.ctx)
		defer stop()
		grace := context.AfterFunc(j.ctx, func() { time.AfterFunc(300*time.Millisecond, stop) })
		defer grace()
		fc, e := j.s.openFiles(wire, false)
		if e != nil {
			err = e
			return
		}
		defer fc.Close()
		if j.Direction == "archive" {
			err = j.archive(fc.Client)
		} else {
			err = j.copyFile(fc.Client)
		}
	}
}

func (j *job) finish(err error) {
	s := j.s
	m := s.owner
	defer m.wg.Done()
	defer j.cancel(nil)
	cause := context.Cause(j.ctx)
	j.Step = ""
	switch {
	case j.discard && err == nil:
		j.State, j.Message = "cancelled", "断点已清理"
	case err == nil:
		j.State, j.Completed = "done", j.Total
	case errors.Is(err, ErrOutcomeUnknown):
		j.State, j.Message = "unknown", friendly(err)
	case j.discard || errors.Is(err, errOnlyCleanup):
		j.State, j.Message = "cleanup", "清理失败，请重试 · "+friendly(err)
	case errors.Is(cause, errCancel):
		j.State, j.Message = "cancelled", "已取消"
		if e := j.cleanup(); e != nil {
			j.State, j.Message = "cleanup", "清理未完成，请重试 · "+friendly(e)
		}
	case errors.Is(cause, errPause) || (cause != nil && j.Persisted):
		j.State, j.Message = "paused", "已暂停，可在原主机继续"
	case cause != nil:
		j.State, j.Message = "cancelled", "会话已断开"
	default:
		j.State, j.Message = "failed", friendly(err)
	}
	m.queue.mu.Lock()
	delete(m.queue.all, j.ID)
	m.queue.mu.Unlock()
	s.send("transfer", j.Transfer)
}

func (j *job) progress(n int) {
	j.Completed += int64(n)
	if time.Since(j.last) >= 150*time.Millisecond {
		j.s.send("transfer", j.Transfer)
		j.last = time.Now()
	}
}
func (j *job) step(step string) {
	j.Step = step
	j.s.send("transfer", j.Transfer)
}
