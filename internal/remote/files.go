package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"
)

type Entry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Mode     string `json:"mode"`
	Owner    string `json:"owner"`
}

type Listing struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	Skipped int     `json:"skipped"`
}

type fileChannel struct {
	*sftp.Client
	dead chan struct{}
}

func (s *session) files() (*fileChannel, error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if c := s.fileClient; c != nil {
		select {
		case <-c.dead:
			s.fileClient = nil
		default:
			return c, nil
		}
	}
	if s.ctx.Err() != nil {
		return nil, errClosed
	}
	client, err := sftp.NewClient(s.client, sftp.MaxConcurrentRequestsPerFile(8))
	if err != nil {
		return nil, fmt.Errorf("SFTP 不可用，请确认服务器已启用此服务: %w", err)
	}
	fc := &fileChannel{client, make(chan struct{})}
	s.fileClient = fc
	go func() { client.Wait(); close(fc.dead) }()
	return fc, nil
}

// A slow or unavailable SFTP subsystem must never stall the interactive shell.
// Bound both request latency and the number of pending operations per tab.
func fileOp[T any](m *Manager, id string, op func(context.Context, *sftp.Client) (T, error)) (T, error) {
	var zero T
	s, err := m.ready(id)
	if err != nil {
		return zero, err
	}
	select {
	case s.fileSlots <- struct{}{}:
	default:
		return zero, errors.New("文件通道正忙，请稍后刷新")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 18*time.Second)
	defer cancel()
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			<-s.fileSlots
			if recover() != nil {
				done <- result{zero, errors.New("SFTP 返回了无法处理的数据")}
			}
		}()
		fc, err := s.files()
		if err != nil {
			done <- result{zero, err}
			return
		}
		if ctx.Err() != nil {
			return
		}
		val, err := op(ctx, fc.Client)
		done <- result{val, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, errors.New("SFTP 请求超时或连接已断开")
	}
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00") && utf8.ValidString(name)
}

func checkPath(p string) error {
	if !path.IsAbs(p) || strings.IndexByte(p, 0) != -1 || !utf8.ValidString(p) {
		return errors.New("远程路径无效")
	}
	return nil
}

func (m *Manager) List(id, dir string) (Listing, error) {
	return fileOp(m, id, func(ctx context.Context, c *sftp.Client) (Listing, error) {
		if dir == "" || dir == "~" {
			dir = "."
		} else if strings.HasPrefix(dir, "~/") {
			dir = dir[2:]
		}
		if dir == "" {
			dir = "."
		}
		full, err := c.RealPath(dir)
		if err != nil {
			return Listing{}, fmt.Errorf("无法定位目录: %w", err)
		}
		if err = checkPath(full); err != nil {
			return Listing{}, err
		}
		files, err := c.ReadDirContext(ctx, full)
		if err != nil {
			return Listing{}, fmt.Errorf("无法读取目录: %w", err)
		}
		out := Listing{Path: path.Clean(full), Entries: make([]Entry, 0, len(files))}
		for _, f := range files {
			if !validName(f.Name()) {
				out.Skipped++
				continue
			}
			entry := Entry{Name: f.Name(), Kind: "file", Size: f.Size(), Modified: f.ModTime().UnixMilli(), Mode: f.Mode().String()}
			if f.IsDir() {
				entry.Kind = "dir"
			} else if f.Mode()&os.ModeSymlink != 0 {
				entry.Kind = "link"
			} else if !f.Mode().IsRegular() {
				entry.Kind = "special"
			}
			if stat, ok := f.Sys().(*sftp.FileStat); ok {
				entry.Owner = fmt.Sprintf("%d/%d", stat.UID, stat.GID)
			}
			out.Entries = append(out.Entries, entry)
		}
		slices.SortFunc(out.Entries, func(a, b Entry) int {
			if a.Kind == "dir" && b.Kind != "dir" {
				return -1
			}
			if b.Kind == "dir" && a.Kind != "dir" {
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		return out, nil
	})
}

func available(c *sftp.Client, p string) error {
	_, err := c.Lstat(p)
	if err == nil {
		return errors.New("目标已存在，请先重命名，已保留原文件")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("不能确认目标是否存在: %w", err)
	}
	return nil
}

func (m *Manager) Mkdir(id, dir, name string) error {
	if !validName(name) || checkPath(dir) != nil {
		return errors.New("目录名或路径无效")
	}
	_, err := fileOp(m, id, func(_ context.Context, c *sftp.Client) (bool, error) {
		return true, c.Mkdir(path.Join(dir, name))
	})
	return err
}

func (m *Manager) Rename(id, dir, from, to string) error {
	if !validName(from) || !validName(to) || checkPath(dir) != nil {
		return errors.New("文件名或路径无效")
	}
	if from == to {
		return nil
	}
	_, err := fileOp(m, id, func(_ context.Context, c *sftp.Client) (bool, error) {
		target := path.Join(dir, to)
		if err := available(c, target); err != nil {
			return false, err
		}
		return true, c.Rename(path.Join(dir, from), target)
	})
	return err
}
