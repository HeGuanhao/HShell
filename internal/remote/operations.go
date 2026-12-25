package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"
)

func pathsOverlap(a, b string) bool {
	return a != "" && b != "" && (a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/"))
}

func overlapsAny(target string, paths []string) bool {
	for _, p := range paths {
		if pathsOverlap(target, p) {
			return true
		}
	}
	return false
}

// A mutation reserves its paths until the worker has finished, even if its
// caller has timed out. Never hold jobsMu across slow network calls.
func (s *session) reserveChange(targets ...string) (func(), error) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	if len(s.changing) != 0 {
		return nil, errors.New("请等待上一次文件操作完成")
	}
	for _, j := range s.jobs {
		if overlapsAny(j.remote, targets) {
			return nil, errors.New("选中路径正在传输，请等待传输完成")
		}
	}
	s.changing = targets
	return func() { s.jobsMu.Lock(); s.changing = nil; s.jobsMu.Unlock() }, nil
}

func verifyCanonicalPath(ctx context.Context, c *sftp.Client, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	canonical, err := c.RealPath(dir)
	if err != nil || canonical != dir {
		return errors.New("远程目录已变化或无法访问，请刷新后重试")
	}
	return ctx.Err()
}

func verifyEntry(ctx context.Context, c *sftp.Client, dir string, e Entry) (fs.FileInfo, error) {
	if !e.SafeTarget(dir) {
		return nil, errors.New("请选择有效的普通文件或文件夹")
	}
	if err := verifyCanonicalPath(ctx, c, dir); err != nil {
		return nil, err
	}
	info, err := c.Lstat(path.Join(dir, e.Name))
	if err != nil {
		return nil, fmt.Errorf("无法核对文件，请刷新目录: %w", err)
	}
	if fileEntry(info) != e {
		return nil, errors.New("文件信息已变化，已取消操作，请刷新后重新选择")
	}
	return info, ctx.Err()
}

func (m *Manager) change(id, dir string, e Entry, op func(context.Context, *sftp.Client, string) error, extraPaths ...string) error {
	if !e.SafeTarget(dir) {
		return errors.New("文件名或远程路径无效")
	}
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	target := path.Join(dir, e.Name)
	_, err = runFileOp(s, func(ctx context.Context) (bool, error) {
		unlock, err := s.reserveChange(append(extraPaths, target)...)
		if err != nil {
			return false, err
		}
		defer unlock()
		fc, err := s.files()
		if err != nil {
			return false, err
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		return true, op(ctx, fc.Client, target)
	})
	return err
}

func (m *Manager) CreateFile(id, dir, name string) error {
	return m.change(id, dir, Entry{Name: name, Kind: "file"}, func(ctx context.Context, c *sftp.Client, target string) error {
		if err := verifyCanonicalPath(ctx, c, dir); err != nil {
			return err
		}
		f, err := c.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err != nil {
			return fmt.Errorf("无法新建文件，请检查重名或写入权限: %w", err)
		}
		return f.Close()
	})
}

// SFTP RMDIR is non-recursive. Never list and delete a directory's children.
func (m *Manager) DeleteEmptyDir(id, dir string, e Entry) error {
	if e.Kind != "dir" {
		return errors.New("请选择空文件夹")
	}
	return m.change(id, dir, e, func(ctx context.Context, c *sftp.Client, target string) error {
		if _, err := verifyEntry(ctx, c, dir, e); err != nil {
			return err
		}
		if err := c.RemoveDirectory(target); err != nil {
			return fmt.Errorf("仅可删除空文件夹，请检查内容与权限: %w", err)
		}
		return nil
	})
}

func (m *Manager) Chmod(id, dir string, e Entry, mode uint32) error {
	if mode > 0777 {
		return errors.New("请使用 000 至 777 的八进制权限")
	}
	return m.change(id, dir, e, func(ctx context.Context, c *sftp.Client, target string) error {
		info, err := verifyEntry(ctx, c, dir, e)
		if err != nil {
			return err
		}
		// Only the nine rwx bits are editable. Preserve existing special bits.
		special := info.Mode() & (os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		if err = c.Chmod(target, os.FileMode(mode)|special); err != nil {
			return fmt.Errorf("修改权限失败: %w", err)
		}
		after, err := c.Lstat(target)
		if err != nil || uint32(after.Mode().Perm()) != mode {
			return errors.New("服务器未确认新权限，请刷新核对")
		}
		return nil
	})
}
