package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
)

type Transfer struct {
	Folder bool `json:"folder,omitempty"`
	// A verification pass has its own counter. Completed is reserved for
	// acknowledged writes and must never include a second read of the data.
	Checked        int64     `json:"checked,omitempty"`
	CheckTotal     int64     `json:"checkTotal,omitempty"`
	BytesPerSecond int64     `json:"bytesPerSecond,omitempty"`
	Code           diag.Code `json:"code,omitempty"`
	source         Entry
	owner          transferOwner
	Persisted      bool   `json:"persisted,omitempty"`
	Step           string `json:"step,omitempty"`
	ID             string `json:"id"`
	Direction      string `json:"direction"`
	Name           string `json:"name"`
	Remote         string `json:"remote"`
	Local          string `json:"local"`
	Total          int64  `json:"total"`
	Completed      int64  `json:"completed"`
	State          string `json:"state"`
	Message        string `json:"message"`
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
	started         time.Time
	startOffset     int64
	sampleTime      time.Time
	sampleOffset    int64
	s               *session
	ctx             context.Context
	last            time.Time
	cancel          context.CancelCauseFunc
	record          *checkpoint
	discard         bool
	folderRemainder string
}

func (m *Manager) Upload(id, dir, local string) error {
	if err := checkPath(dir); err != nil {
		return err
	}
	name := filepath.Base(local)
	if !validName(name) || !filepath.IsAbs(local) {
		return diag.New(diag.FilePath, "请选择有效的本地文件")
	}
	// Picker batches run off the UI thread. Keep missing-file errors in the
	// normal queue (the source may not be accessible until a worker runs).
	if info, err := os.Lstat(filepath.Clean(local)); err == nil && info.IsDir() {
		return m.UploadFolder(id, dir, local)
	}
	return m.enqueue(id, Transfer{Direction: "upload", Name: name, Remote: path.Join(dir, name), Local: local})
}

// PendingUploads looks up an entire picker/drop batch with one disk scan.
// Recover filters by saved profile, address, username and actual host key.
// The result is only an offer. Resume rereads the authenticated record and
// verifies the source and both prefixes before writing any more bytes.
func (m *Manager) PendingUploads(id, dir string, files []string) (map[string]Transfer, error) {
	if err := checkPath(dir); err != nil {
		return nil, err
	}
	if len(files) > MaxFileBatch {
		return nil, diag.Errorf(diag.Limit, "请分批上传，每批最多 %d 个文件", MaxFileBatch)
	}
	tasks, err := m.Recover(id)
	if err != nil {
		return nil, err
	}
	matches := make(map[string]Transfer)
	targets := make(map[string]bool)
	for _, local := range files {
		name := filepath.Base(local)
		if !filepath.IsAbs(local) || !validName(name) {
			return nil, diag.New(diag.FilePath, "请选择有效的本地文件")
		}
		target := path.Join(dir, name)
		if targets[target] {
			return nil, diag.New(diag.Busy, "同一批次中有多个文件指向同一上传目标")
		}
		targets[target] = true
		for _, task := range tasks {
			if task.Direction != "upload" || task.Remote != target {
				continue
			}
			if !task.CanResume() || task.Local != filepath.Clean(local) || matches[local].ID != "" {
				return nil, diag.New(diag.Checkpoint, "目标路径已有其他未完成的上传，请先在传输列表核对或清理断点")
			}
			matches[local] = task
		}
	}
	return matches, nil
}

func (m *Manager) Download(id, remote, local string) error {
	if checkPath(remote) != nil || !validName(path.Base(remote)) || !filepath.IsAbs(local) {
		return diag.New(diag.FilePath, "请选择有效的下载路径")
	}
	return m.enqueue(id, Transfer{Direction: "download", Name: path.Base(remote), Remote: remote, Local: local})
}

const (
	MaxFileBatch             = 256
	maxTransferQueue         = 384
	maxFolderTransfers       = 2 // directory plans are larger than ordinary file jobs
	DefaultParallelTransfers = 10
	MaxParallelTransfers     = 20
)

var (
	errPause       = errors.New("已暂停")
	errCancel      = errors.New("已取消")
	errOnlyCleanup = diag.New(diag.Checkpoint, "已取消的任务只能清理临时文件")
)

type transferPool struct {
	mu                                  sync.Mutex
	all                                 map[string]*job
	order                               []*session
	waiting                             map[*session][]*job
	workers, activeFolders, folderCount int
	limit                               int
	changes                             map[*session][]string
}

func (m *Manager) enqueue(id string, t Transfer) error {
	t.ID = rand.Text()
	return m.submit(id, t, false)
}
func (m *Manager) Resume(id string, t Transfer) error {
	if !t.CanResume() {
		return diag.New(diag.Transfer, "任务无法继续")
	}
	return m.submit(id, t, false)
}

func (m *Manager) Discard(id string, t Transfer) error {
	if (!t.CanResume() && t.State != "cleanup") || !t.Persisted {
		return diag.New(diag.Checkpoint, "没有可清理的断点")
	}
	return m.submit(id, t, true)
}

func (t Transfer) CanResume() bool {
	return !t.Folder && t.Direction != "archive" && (t.State == "paused" || t.State == "failed" || t.State == "unknown")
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
		return diag.New(diag.Owner, "请先连接原来的主机和用户，核对主机指纹")
	}
	t.owner = s.identity()
	t.State, t.Message, t.Step, t.Code = "queued", "", "", ""
	t.BytesPerSecond, t.Checked, t.CheckTotal = 0, 0, 0
	if !t.Persisted {
		t.Completed = 0
	}
	if discard {
		t.Step = "等待清理"
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j := &job{Transfer: t, s: s, ctx: ctx, cancel: cancel, discard: discard}
	if err = s.beginFile(); err != nil {
		cancel(err)
		return err
	}
	if err = m.reserveJob(j); err != nil {
		s.endFile()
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
	m.startWorkersLocked()
	q.mu.Unlock()
	return nil
}

// Shrinking the pool never cancels an active file. Surplus workers retire
// after their current job. Raising the limit starts waiting jobs immediately.
func (m *Manager) SetTransferLimit(n int) {
	if n < 1 || n > MaxParallelTransfers {
		return
	}
	q := &m.queue
	q.mu.Lock()
	q.limit = n
	m.startWorkersLocked()
	q.mu.Unlock()
}
func (m *Manager) startWorkersLocked() {
	q := &m.queue
	available := len(q.all) - max(0, q.folderCount-maxFolderTransfers)
	for len(q.order) > 0 && q.workers < min(q.limit, available) {
		q.workers++
		go m.worker()
	}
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
		return diag.New(diag.Limit, "全局传输队列已满，请稍后再试")
	}
	if q.all[j.ID] != nil {
		return diag.New(diag.Busy, "该任务已在队列中")
	}
	for other, paths := range q.changes {
		if j.owner.sameLogin(other.identity()) && j.overlaps(paths) {
			return diag.New(diag.Busy, "该路径正在修改，请刷新目录后重试")
		}
	}
	inTab := 0
	for _, other := range q.all {
		if other.s == s {
			inTab++
		}
		if (j.Folder || other.Folder) && folderConflict(j, other) ||
			j.Direction != "upload" && other.Direction != "upload" && sameLocal(j.Local, other.Local) ||
			j.Direction == "upload" && other.Direction == "upload" && j.owner.sameLogin(other.owner) && j.Remote == other.Remote {
			return diag.New(diag.Busy, "同一目标已有传输任务")
		}
	}
	if inTab >= MaxFileBatch {
		return diag.New(diag.Limit, "当前标签的传输队列已满，请稍后再试")
	}
	q.all[j.ID] = j
	if j.Folder {
		q.folderCount++
	}
	m.wg.Add(1)
	return nil
}

// Workers retire as soon as the queue drains. Rotate whole
// sessions, not jobs, so a large selection cannot starve later tabs.
func (q *transferPool) take() *job {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 || q.limit > 0 && q.workers > q.limit {
		q.workers--
		return nil
	}
	// Two trees can keep their bounded traversal lists resident. Let later
	// single files pass a tree waiting for a slot; keep rotating tabs.
	for range len(q.order) {
		s := q.order[0]
		q.order = slices.Delete(q.order, 0, 1)
		jobs := q.waiting[s]
		idx := 0
		if q.activeFolders >= maxFolderTransfers {
			idx = slices.IndexFunc(jobs, func(j *job) bool { return !j.Folder })
			if idx < 0 {
				q.order = append(q.order, s)
				continue
			}
		}
		j := jobs[idx]
		if j.Folder {
			q.activeFolders++
		}
		if len(jobs) > 1 {
			if idx == 0 {
				jobs[0] = nil
				q.waiting[s] = jobs[1:]
			} else {
				q.waiting[s] = slices.Delete(jobs, idx, idx+1)
			}
			q.order = append(q.order, s)
		} else {
			delete(q.waiting, s)
		}
		return j
	}
	q.workers--
	return nil
}

func (m *Manager) worker() {
	var link transferLink
	defer link.close()
	for {
		j := m.queue.take()
		if j == nil {
			return
		}
		if link.pool != &j.s.transfers || j.discard {
			link.close()
		}
		j.execute(&link)
		if j.Folder {
			m.queue.mu.Lock()
			m.queue.activeFolders--
			m.queue.mu.Unlock()
		}
	}
}

func (m *Manager) Cancel(id, jobID string) { m.interrupt(id, jobID, errCancel) }
func (m *Manager) Pause(id, jobID string)  { m.interrupt(id, jobID, errPause) }

func (m *Manager) interrupt(id, jobID string, cause error) {
	q := &m.queue
	q.mu.Lock()
	j := q.all[jobID]
	if j == nil || j.s.id != id || j.discard || cause == errPause && (j.Direction == "archive" || j.Folder) {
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

func (j *job) execute(link *transferLink) {
	var err error
	var grace func() bool
	defer func() {
		if recover() != nil {
			err = diag.New(diag.Transfer, "传输中断，请核对文件后重试")
		}
		if grace == nil || !grace() || err != nil || j.ctx.Err() != nil {
			link.close()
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
		j.started, j.startOffset = time.Now(), j.Completed
		j.s.send("transfer", j.Transfer)
		var fc *fileChannel
		fc, grace, err = link.acquire(j.ctx, j, false)
		if err != nil {
			return
		}
		if j.Folder {
			err = j.copyFolder(fc.Client)
		} else if j.Direction == "archive" {
			j.startCopy()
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
	defer s.endFile()
	defer j.cancel(nil)
	cause := context.Cause(j.ctx)
	j.Step = ""
	j.BytesPerSecond, j.Checked, j.CheckTotal = 0, 0, 0
	j.Code = ""
	switch {
	case j.discard && err == nil:
		j.State, j.Message = "cancelled", "断点已清理"
	case err == nil:
		j.State, j.Completed = "done", j.Total
		// Keep an end-to-end average for jobs that finish between UI frames.
		if n := j.Total - j.startOffset; n > 0 && !j.started.IsZero() {
			j.BytesPerSecond = max(1, int64(float64(n)/max(time.Since(j.started).Seconds(), 0.001)))
		}
	case errors.Is(err, ErrOutcomeUnknown):
		j.State, j.Message, j.Code = "unknown", friendly(err), diag.UnknownResult
	case j.discard || errors.Is(err, errOnlyCleanup):
		j.State, j.Message, j.Code = "cleanup", "清理失败，请重试 · "+friendly(err), diag.Of(err, diag.Checkpoint)
	case errors.Is(cause, errCancel):
		j.State, j.Message = "cancelled", "已取消"
		if e := j.cleanup(); e != nil {
			j.State, j.Message, j.Code = "cleanup", "清理未完成，请重试 · "+friendly(e), diag.Of(e, diag.Checkpoint)
		}
	case errors.Is(cause, errPause) || (cause != nil && j.Persisted):
		j.State, j.Message = "paused", "已暂停，可在原主机继续"
	case cause != nil:
		j.State, j.Message = "cancelled", "会话已断开"
	default:
		j.State, j.Message, j.Code = "failed", friendly(err), diag.Of(err, diag.Transfer)
	}
	if j.folderRemainder != "" {
		j.Message += " · 请核对临时目录 " + j.folderRemainder
	}
	m.queue.mu.Lock()
	delete(m.queue.all, j.ID)
	if j.Folder {
		m.queue.folderCount--
	}
	m.queue.mu.Unlock()
	s.send("transfer", j.Transfer)
}

func (j *job) startCopy() {
	j.Checked, j.CheckTotal, j.BytesPerSecond = 0, 0, 0
	j.sampleTime, j.sampleOffset = time.Now(), j.Completed
	j.last = time.Time{} // always report the first acknowledged block
}

func (j *job) progress(n int) {
	j.Completed += int64(n)
	j.report(j.Completed)
}

func (j *job) beginCheck(step string, total int64) {
	j.Step, j.Checked, j.CheckTotal, j.BytesPerSecond = step, 0, total, 0
	j.sampleTime, j.sampleOffset = time.Now(), 0
	j.last = j.sampleTime
	j.s.send("transfer", j.Transfer)
}

func (j *job) checked(n int) {
	j.Checked += int64(n)
	j.report(j.Checked)
}

func (j *job) report(offset int64) {
	now := time.Now()
	if now.Sub(j.last) < 150*time.Millisecond {
		return
	}
	if elapsed := now.Sub(j.sampleTime); !j.sampleTime.IsZero() && elapsed >= 100*time.Millisecond {
		rate := int64(float64(offset-j.sampleOffset) / elapsed.Seconds())
		if j.BytesPerSecond > 0 {
			rate = (j.BytesPerSecond*2 + rate) / 3
		}
		j.BytesPerSecond = rate
		j.sampleTime, j.sampleOffset = now, offset
	}
	j.s.send("transfer", j.Transfer)
	j.last = now
}
func (j *job) step(step string) {
	j.Step = step
	j.BytesPerSecond, j.Checked, j.CheckTotal = 0, 0, 0
	j.s.send("transfer", j.Transfer)
}
