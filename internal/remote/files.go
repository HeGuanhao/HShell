package remote

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
)

type Entry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Mode     string `json:"mode"`
	Owner    string `json:"owner"`
	Perm     uint32 `json:"perm"`
}

type Listing struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	Skipped int     `json:"skipped"`
}

// A slow or unavailable SFTP subsystem must never stall the interactive shell.
// Bound both request latency and the number of pending operations per tab.
func fileOp[T any](m *Manager, id string, op func(context.Context, *sftp.Client) (T, error)) (T, error) {
	var zero T
	s, err := m.ready(id)
	if err != nil {
		return zero, err
	}
	return runFileOp(s, func(ctx context.Context) (T, error) {
		fc, err := s.openFiles(ctx, false)
		if err != nil {
			return zero, err
		}
		defer fc.Close()
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return op(ctx, fc.Client)
	})
}

func runFileOp[T any](s *session, op func(context.Context) (T, error)) (val T, err error) {
	return runTimedFileOp(s, 18*time.Second, op)
}

func runTimedFileOp[T any](s *session, limit time.Duration, op func(context.Context) (T, error)) (val T, err error) {
	if err = s.beginFile(); err != nil {
		return val, err
	}
	defer s.endFile()
	select {
	case s.fileSlots <- struct{}{}:
	default:
		return val, diag.New(diag.Busy, "文件通道正忙，请稍后刷新")
	}
	ctx, cancel := context.WithTimeout(s.ctx, limit)
	defer cancel()
	state := new(requestState)
	defer func() {
		<-s.fileSlots
		if recover() != nil {
			err = diag.New(diag.SFTP, "SFTP 返回了无法处理的数据")
			if state.sent.Load() {
				err = ErrOutcomeUnknown
			}
		}
	}()
	val, err = op(context.WithValue(ctx, requestKey{}, state))
	return val, operationError(ctx, state, err)
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00") && utf8.ValidString(name)
}

func checkPath(p string) error {
	if !path.IsAbs(p) || strings.IndexByte(p, 0) != -1 || !utf8.ValidString(p) {
		return diag.New(diag.FilePath, "远程路径无效")
	}
	return nil
}

func (m *Manager) List(id, dir string) (Listing, error) {
	return m.ListContext(context.Background(), id, dir)
}

func (m *Manager) ListContext(parent context.Context, id, dir string) (Listing, error) {
	s, err := m.ready(id)
	if err != nil {
		return Listing{}, err
	}
	return runFileOp(s, func(ctx context.Context) (listing Listing, err error) {
		defer func() {
			if err != nil && parent.Err() != nil {
				err = parent.Err()
			}
		}()
		request, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(parent, cancel)
		defer stop()
		if err := parent.Err(); err != nil {
			return Listing{}, err
		}
		fc, err := s.openFiles(request, false)
		if err != nil {
			return Listing{}, err
		}
		defer fc.Close()
		if dir == "" || dir == "~" {
			dir = "."
		} else if strings.HasPrefix(dir, "~/") {
			dir = dir[2:]
		}
		if dir == "" {
			dir = "."
		}
		full, err := fc.RealPath(dir)
		if err != nil {
			return Listing{}, diag.Errorf(diag.FileIO, "无法定位目录: %w", err)
		}
		if err = checkPath(full); err != nil {
			return Listing{}, err
		}
		out := Listing{Path: path.Clean(full)}
		names := 0
		// Consume READDIR packets immediately. Retain only the compact UI
		// entries, never a second full directory or a partially valid result.
		err = fc.VisitDirContext(request, full, func(f fs.FileInfo) error {
			if err := request.Err(); err != nil {
				return err
			}
			names += len(f.Name())
			if len(out.Entries)+out.Skipped >= 200000 || names > 32<<20 {
				return diag.New(diag.Limit, "目录过大，超过 20 万项或文件名总长超过 32 MiB，请进入子目录")
			}
			if !validName(f.Name()) {
				out.Skipped++
				return nil
			}
			out.Entries = append(out.Entries, fileEntry(f))
			return nil
		})
		if err != nil {
			return Listing{}, diag.Errorf(diag.FileIO, "无法读取目录: %w", err)
		}
		return out, request.Err()
	})
}

func fileEntry(f fs.FileInfo) Entry {
	entry := Entry{Name: f.Name(), Kind: "file", Size: f.Size(), Modified: f.ModTime().UnixMilli(), Mode: f.Mode().String(), Perm: uint32(f.Mode().Perm())}
	switch {
	case f.IsDir():
		entry.Kind = "dir"
	case f.Mode()&os.ModeSymlink != 0:
		entry.Kind = "link"
	case !f.Mode().IsRegular():
		entry.Kind = "special"
	}
	if stat, ok := f.Sys().(*sftp.FileStat); ok {
		entry.Owner = fmt.Sprintf("%d/%d", stat.UID, stat.GID)
	}
	return entry
}

// Only accept a single, unambiguous name from a canonical directory listing.
func (e Entry) RegularFile(dir string) bool {
	return e.Kind == "file" && e.SafeTarget(dir)
}

func (e Entry) SafeTarget(dir string) bool {
	if (e.Kind != "file" && e.Kind != "dir") || !validName(e.Name) || checkPath(dir) != nil || dir != path.Clean(dir) || len(dir)+len(e.Name) > 32767 {
		return false
	}
	unsafe := func(r rune) bool {
		return r == '\\' || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}
	return strings.IndexFunc(e.Name, unsafe) < 0 && strings.IndexFunc(dir, unsafe) < 0
}

// pkg/sftp's Remove tries SSH_FXP_RMDIR on any failed SSH_FXP_REMOVE.
// Use a short-lived subsystem with a restricted writer so even a racing
// replacement of the selected file with an empty directory cannot trigger it.
// Each allowed request in pkg/sftp v1.13 is a single, length-prefixed frame.
type fileDeleteWriter struct{ io.WriteCloser }

func (w fileDeleteWriter) Write(p []byte) (int, error) {
	if len(p) >= 5 && int(binary.BigEndian.Uint32(p)) == len(p)-4 {
		switch p[4] {
		case 1, 7, 13, 16, 17: // INIT, LSTAT, REMOVE, REALPATH, STAT
			return w.WriteCloser.Write(p)
		}
	}
	return 0, diag.New(diag.FilePath, "只允许删除单个普通文件")
}

func (s *session) deleteFile(ctx context.Context, dir string, expected Entry) error {
	target := path.Join(dir, expected.Name)
	unlock, err := s.reserveChange(target)
	if err != nil {
		return err
	}
	defer unlock()

	fc, err := s.openFiles(ctx, true)
	if err != nil {
		return err
	}
	defer fc.Close()
	c := fc.Client
	if _, err = verifyEntry(ctx, c, dir, expected); err != nil {
		return err
	}
	return c.Remove(target)
}

func (m *Manager) DeleteFile(id, dir string, expected Entry) error {
	if !expected.RegularFile(dir) {
		return diag.New(diag.FilePath, "仅可删除当前目录中名称有效的普通文件")
	}
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	_, err = runFileOp(s, func(ctx context.Context) (bool, error) {
		return true, s.deleteFile(ctx, dir, expected)
	})
	return err
}

func available(c *sftp.Client, p string) error {
	_, err := c.Lstat(p)
	if err == nil {
		return diag.New(diag.Exists, "目标已存在，请先重命名，已保留原文件")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return diag.Errorf(diag.FileIO, "不能确认目标是否存在: %w", err)
	}
	return nil
}

func (m *Manager) Mkdir(id, dir, name string) error {
	return m.change(id, dir, Entry{Name: name, Kind: "dir"}, func(ctx context.Context, c *sftp.Client, target string) error {
		if err := verifyCanonicalPath(ctx, c, dir); err != nil {
			return err
		}
		return c.Mkdir(target)
	})
}

func (m *Manager) Rename(id, dir, from, to string) error {
	source := Entry{Name: from, Kind: "file"}
	if !source.SafeTarget(dir) || !(Entry{Name: to, Kind: "file"}).SafeTarget(dir) {
		return diag.New(diag.FilePath, "文件名或路径无效")
	}
	if from == to {
		return nil
	}
	target := path.Join(dir, to)
	// Reserve both paths, including their children if a directory is renamed.
	return m.change(id, dir, source, func(ctx context.Context, c *sftp.Client, original string) error {
		if err := verifyCanonicalPath(ctx, c, dir); err != nil {
			return err
		}
		if err := available(c, target); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return c.Rename(original, target)
	}, target)
}
