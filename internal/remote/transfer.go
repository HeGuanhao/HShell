package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/pkg/sftp"
)

type Transfer struct {
	source    Entry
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

type activeTransfer struct {
	remote string
	cancel context.CancelFunc
}

type job struct {
	Transfer
	s    *session
	ctx  context.Context
	last time.Time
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

func (m *Manager) enqueue(id string, t Transfer) error {
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	t.ID = rand.Text()
	t.State = "queued"
	ctx, cancel := context.WithCancel(s.ctx)
	s.jobsMu.Lock()
	if overlapsAny(t.Remote, s.changing) {
		s.jobsMu.Unlock()
		cancel()
		return errors.New("该路径正在修改，请刷新目录后重试")
	}
	if len(s.jobs) >= 100 {
		s.jobsMu.Unlock()
		cancel()
		return errors.New("当前标签的传输队列已满，请稍后再试")
	}
	s.jobs[t.ID] = activeTransfer{remote: t.Remote, cancel: cancel}
	s.jobsMu.Unlock()
	m.mu.Lock()
	if m.closing || ctx.Err() != nil {
		m.mu.Unlock()
		s.jobsMu.Lock()
		delete(s.jobs, t.ID)
		s.jobsMu.Unlock()
		cancel()
		return errClosed
	}
	m.wg.Add(1)
	m.mu.Unlock()
	j := &job{Transfer: t, s: s, ctx: ctx}
	s.send("transfer", t)
	go func() {
		defer m.wg.Done()
		defer cancel()
		defer func() {
			s.jobsMu.Lock()
			delete(s.jobs, t.ID)
			s.jobsMu.Unlock()
			if recover() != nil {
				j.State = "failed"
				j.Message = "传输中断，请重新尝试"
				s.send("transfer", j.Transfer)
			}
		}()
		e := j.run()
		switch {
		case e == nil:
			j.State = "done"
			j.Completed = j.Total
		case ctx.Err() != nil:
			j.State = "cancelled"
			j.Message = "传输已取消或连接已断开"
		default:
			j.State = "failed"
			j.Message = friendly(e)
		}
		s.send("transfer", j.Transfer)
	}()
	return nil
}

func (m *Manager) Cancel(id, jobID string) {
	s := m.get(id)
	if s == nil {
		return
	}
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	if cancel := s.jobs[jobID].cancel; cancel != nil {
		cancel()
	}
}

func (j *job) run() error {
	select {
	case <-j.ctx.Done():
		return j.ctx.Err()
	case j.s.owner.slots <- struct{}{}:
	}
	defer func() { <-j.s.owner.slots }()
	if err := j.ctx.Err(); err != nil {
		return err
	}
	j.State = "running"
	j.s.send("transfer", j.Transfer)
	fc, err := j.s.files()
	if err != nil {
		return err
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	if j.Direction == "archive" {
		return j.archive(fc.Client)
	}
	if j.Direction == "upload" {
		return j.upload(fc.Client)
	}
	return j.download(fc.Client)
}

func (j *job) progress(n int) {
	j.Completed += int64(n)
	if time.Since(j.last) >= 150*time.Millisecond {
		j.s.send("transfer", j.Transfer)
		j.last = time.Now()
	}
}

type uploadReader struct {
	job  *job
	file *os.File
}

func (r uploadReader) Read(b []byte) (int, error) {
	if err := r.job.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.file.Read(b)
	r.job.progress(n)
	return n, err
}

type downloadWriter struct {
	job  *job
	file *os.File
}

func (w downloadWriter) Write(b []byte) (int, error) {
	if err := w.job.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.file.Write(b)
	w.job.progress(n)
	return n, err
}

func (j *job) upload(c *sftp.Client) error {
	f, err := os.Open(j.Local)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("请选择普通文件，文件夹需要先打包")
	}
	j.Total = info.Size()
	if err = available(c, j.Remote); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(j.Remote), ".hshell-"+j.ID+".part")
	dest, err := c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = c.Remove(tmp)
		}
	}()
	n, err := dest.ReadFromWithConcurrency(uploadReader{j, f}, 8)
	if closeErr := dest.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	if n != j.Total {
		return errors.New("上传过程中源文件大小发生变化，已取消写入")
	}
	remote, err := c.Stat(tmp)
	if err != nil {
		return err
	}
	if remote.Size() != j.Total {
		return errors.New("远程文件大小不符，已取消写入")
	}
	if err = available(c, j.Remote); err != nil {
		return err
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	// SFTP v3 RENAME rejects an existing target, unlike POSIX rename.
	if err = c.Rename(tmp, j.Remote); err != nil {
		return err
	}
	committed = true
	return nil
}

func (j *job) download(c *sftp.Client) error {
	info, err := c.Stat(j.Remote)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("只支持下载普通文件")
	}
	j.Total = info.Size()
	f, err := c.Open(j.Remote)
	if err != nil {
		return err
	}
	defer f.Close()
	dir := filepath.Dir(j.Local)
	dest, err := os.CreateTemp(dir, ".hshell-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(dest.Name())
	n, err := f.WriteTo(downloadWriter{j, dest})
	if err == nil {
		err = dest.Sync()
	}
	if closeErr := dest.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != j.Total {
		return errors.New("下载文件不完整，已保留原文件")
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	// The native Save As dialog confirms replacement before a download starts.
	return os.Rename(dest.Name(), j.Local)
}
