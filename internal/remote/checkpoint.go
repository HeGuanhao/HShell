package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
)

// A checkpoint is bound to the actual key seen by this session, not the
// current contents of the address book (another tab might change the pin).
type transferOwner struct {
	Profile, Address, User, HostKey string
}

func (s *session) identity() transferOwner {
	return transferOwner{s.profile.ID, s.profile.Address(), s.profile.User, s.fingerprint}
}

type checkpoint struct {
	Version                      int
	Owner                        transferOwner
	ID, Direction, Local, Remote string
	Total, Modified, Offset      int64
	Source, Prefix               [sha256.Size]byte
	Committing, Discarding       bool
}

func sameLocal(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }
func validJobID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}

func (m *Manager) recordDir() string           { return filepath.Join(m.book.Directory(), "transfers") }
func (m *Manager) recordPath(id string) string { return filepath.Join(m.recordDir(), id+".json") }

func uploadStage(remote, id string) string {
	return path.Join(path.Dir(remote), ".hshell-"+id+".part")
}

func (c *checkpoint) temp() string {
	if c.Direction == "upload" {
		return uploadStage(c.Remote, c.ID)
	}
	return filepath.Join(filepath.Dir(c.Local), ".hshell-"+c.ID+".part")
}

func (c *checkpoint) valid(id string) bool {
	return c.Version == 1 && c.ID == id && validJobID(id) && c.Owner.HostKey != "" && c.Owner.Profile != "" &&
		(c.Direction == "upload" || c.Direction == "download") && c.Offset >= 0 && c.Total >= c.Offset && (!c.Committing || c.Offset == c.Total) &&
		checkPath(c.Remote) == nil && path.Clean(c.Remote) == c.Remote && validName(path.Base(c.Remote)) &&
		filepath.IsAbs(c.Local) && filepath.Clean(c.Local) == c.Local && c.temp() != c.Remote && !sameLocal(c.Local, c.temp())
}

func (c *checkpoint) task() Transfer {
	t := Transfer{owner: c.Owner, ID: c.ID, Direction: c.Direction, Name: path.Base(c.Remote), Remote: c.Remote, Local: c.Local, Total: c.Total, Completed: c.Offset, Persisted: true, State: "paused", Message: "已找到断点，继续前将校验文件"}
	if c.Committing {
		t.State = "unknown"
		t.Message = "上次提交结果待核实，点击继续核验"
	}
	if c.Discarding {
		t.State = "cleanup"
		t.Message = "已取消，待清理临时文件"
	}
	return t
}

func (m *Manager) readRecord(id string) (*checkpoint, error) {
	if !validJobID(id) {
		return nil, diag.New(diag.Checkpoint, "无效的断点编号")
	}
	var c checkpoint
	file := m.recordPath(id)
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<10 {
		return nil, diag.New(diag.Checkpoint, "断点文件无效")
	}
	legacy, err := profiles.ReadConfig(file, &c)
	if err != nil || legacy || !c.valid(id) {
		return nil, diag.New(diag.Checkpoint, "断点数据无效或无法解密，已保留文件")
	}
	return &c, nil
}

func (s *session) loadCheckpoint(t Transfer) (*checkpoint, error) {
	m := s.owner
	m.records.Lock()
	defer m.records.Unlock()
	c, err := m.readRecord(t.ID)
	if err != nil {
		return nil, err
	}
	if c.Owner != s.identity() || c.Local != t.Local || c.Remote != t.Remote || c.Direction != t.Direction {
		return nil, diag.New(diag.Owner, "主机身份或文件路径变化，已阻止恢复")
	}
	return c, nil
}

// Recover only offers matching tasks. It never initiates a transfer.
func (m *Manager) Recover(id string) ([]Transfer, error) {
	s, err := m.ready(id)
	if err != nil {
		return nil, err
	}
	m.records.Lock()
	defer m.records.Unlock()
	if m.recovered == nil {
		m.recovered = make(map[string]Transfer)
	}
	entries, err := os.ReadDir(m.recordDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tasks []Transfer
	var invalid error
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !validJobID(key) {
			continue
		}
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		m.queue.mu.Lock()
		active := m.queue.all[key] != nil
		m.queue.mu.Unlock()
		if active {
			continue
		}
		// Reconnecting a workspace must not decrypt the same records in
		// every tab. This is a bounded display cache only. loadCheckpoint
		// always checks the encrypted file before any I/O or deletion.
		t, known := m.recovered[key]
		if !known {
			c, e := m.readRecord(key)
			if e != nil {
				invalid = e
				continue
			}
			t = c.task()
			if len(m.recovered) < maxCheckpoints {
				m.recovered[key] = t
			}
		}
		if t.owner == s.identity() {
			tasks = append(tasks, t)
		}
	}
	return tasks, invalid
}

const maxCheckpoints = 256

// reserveRecord counts a new record once, even in the gap between the
// atomic rename and releasing the reservation. Each job owns a different
// file, so DPAPI and disk flushes need not serialize the workers.
func (m *Manager) reserveRecord(name string) error {
	m.records.Lock()
	defer m.records.Unlock()
	entries, err := os.ReadDir(m.recordDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	used := len(m.creating)
	for _, e := range entries {
		if strings.EqualFold(e.Name(), name) {
			return diag.New(diag.Checkpoint, "断点编号已存在，原记录未修改")
		}
		if !m.creating[e.Name()] && strings.HasSuffix(e.Name(), ".json") {
			used++
		}
	}
	if used >= maxCheckpoints {
		return diag.New(diag.Limit, "未完成传输已达上限，请清理旧断点")
	}
	if m.creating == nil {
		m.creating = make(map[string]bool)
	}
	if m.creating[name] {
		return diag.New(diag.Busy, "断点正在创建")
	}
	m.creating[name] = true
	return nil
}

func (j *job) saveRecord() error {
	c := j.record
	if c == nil || !c.valid(j.ID) {
		return diag.New(diag.Checkpoint, "断点记录无效")
	}
	m := j.s.owner
	file := m.recordPath(c.ID)
	name := filepath.Base(file)
	if !j.Persisted {
		if err := m.reserveRecord(name); err != nil {
			return err
		}
	}
	// queue.all guarantees a single writer per ID until finish. Recover
	// skips active IDs, and revalidates persisted records on every resume.
	defer func() {
		m.records.Lock()
		delete(m.creating, name)
		delete(m.recovered, j.ID)
		m.records.Unlock()
	}()
	if err := profiles.WriteConfig(file, c); err != nil {
		return diag.Errorf(diag.Checkpoint, "加密保存断点失败: %w", err)
	}
	j.Persisted = true
	return nil
}

func (j *job) forget() error {
	if !j.Persisted {
		return nil
	}
	m := j.s.owner
	m.records.Lock()
	defer m.records.Unlock()
	if err := os.Remove(m.recordPath(j.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(m.recovered, j.ID)
	j.Persisted = false
	return nil
}

// Cancellations share a bounded delete-only subsystem, separate from file
// transfers. Never remove a destination, directory or symlink. A failed
// cleanup keeps the record.
func (j *job) cleanup() error {
	c := j.record
	if c == nil {
		if j.Persisted {
			return diag.New(diag.Owner, "无法确认断点所有权")
		}
		return nil
	}
	if c.Owner != j.s.identity() || !c.valid(j.ID) {
		return diag.New(diag.Owner, "断点与当前连接不匹配")
	}
	// Persist the user's cancellation intent before remote I/O. A failed
	// cleanup must not turn into a resumed upload after the next restart.
	if j.Persisted && !c.Discarding {
		c.Discarding = true
		if err := j.saveRecord(); err != nil {
			return err
		}
	}
	tmp := c.temp()
	if c.Direction == "download" {
		st, err := os.Lstat(tmp)
		if err == nil {
			if !st.Mode().IsRegular() {
				return diag.New(diag.Checksum, "临时文件类型发生变化")
			}
			err = os.Remove(tmp)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else {
		ctx, cancel := context.WithTimeout(j.s.ctx, 8*time.Second)
		defer cancel()
		var link transferLink
		defer link.close()
		fc, grace, err := link.acquire(ctx, j, true)
		if grace != nil {
			defer grace()
		}
		if err != nil {
			return err
		}
		if err = verifyCanonicalPath(ctx, fc.Client, path.Dir(tmp)); err != nil {
			return err
		}
		st, err := fc.Lstat(tmp)
		if err == nil {
			if !st.Mode().IsRegular() {
				return diag.New(diag.Checksum, "临时文件类型发生变化")
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			err = fc.Remove(tmp)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return j.forget()
}
