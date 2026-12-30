package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/guard"
	"github.com/pkg/sftp"
)

// Only this static, bundled source ever enters the SSH exec request. The
// server reads the path as JSON on stdin. Never interpolate a remote name,
// run a command on the user's PTY, elevate or fall back to a recursive rm.
//
//go:embed delete_tree.py
var deleteTreeSource string

var deleteTreeCommand = "python3 -I -S -c '" + strings.ReplaceAll(deleteTreeSource, "'", "'\"'\"'") + "'"

var (
	errTreeSupport = diag.New(diag.TreeSupport, "整目录删除需要 Linux、Python 3.7+ 和 SSH 命令权限，未执行删除")
	errTreeGuard   = diag.New(diag.TreeGuard, "无法安全核对目录，请检查路径、权限、挂载点和未完成的传输")
	errTreePartial = diag.New(diag.TreeIncomplete, "删除未完成，部分内容可能已删除，请刷新核对")
)

func (e Entry) CanDeleteTree(dir string) bool {
	if e.Kind != "dir" || !e.SafeTarget(dir) || e.Size < 0 {
		return false
	}
	return !guard.SystemTree(path.Join(dir, e.Name))
}

// The ordinary path reservation covers the active queue. Also protect
// paused jobs (including downloads and other profiles for the same login).
func (s *session) protectPaused(target string) error {
	m := s.owner
	m.records.Lock()
	defer m.records.Unlock()
	dir, err := os.ReadDir(m.recordDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errTreeGuard
	}
	for _, e := range dir {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validJobID(id) {
			continue
		}
		c, err := m.readRecord(id)
		if err != nil {
			return diag.New(diag.Checkpoint, "无法核对传输断点，已阻止删除目录")
		}
		if c.Owner.sameLogin(s.identity()) && pathsOverlap(c.Remote, target) {
			return diag.New(diag.Busy, "目录中仍有未完成任务，请先继续或清理对应断点")
		}
	}
	return nil
}

func (m *Manager) DeleteTree(id, dir string, e Entry) error {
	return m.DeleteTreeWithEditConfirmation(id, dir, e, nil)
}

// DeleteTreeWithEditConfirmation asks separately before including interrupted
// saves. A missing confirmation, disconnection or timeout must keep the tree.
func (m *Manager) DeleteTreeWithEditConfirmation(id, dir string, e Entry, confirm func(context.Context) bool) error {
	if !e.CanDeleteTree(dir) {
		return errTreeGuard
	}
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	target := path.Join(dir, e.Name)
	_, err = runTimedFileOp(s, 5*time.Minute, func(ctx context.Context) (bool, error) {
		unlock, err := s.reserveChange(target)
		if err != nil {
			return false, err
		}
		defer unlock()
		if err = s.protectPaused(target); err != nil {
			return false, err
		}
		fc, err := s.openFiles(ctx, false)
		if err != nil {
			return false, err
		}
		defer fc.Close()
		if _, err = verifyEntry(ctx, fc.Client, dir, e); err != nil {
			return false, err
		}
		if err = verifyCanonicalPath(ctx, fc.Client, target); err != nil {
			return false, err
		}
		if err = s.removeOnServer(ctx, fc.Client, target, e, confirm); err != nil {
			return false, err
		}
		if _, err = fc.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			return false, ErrOutcomeUnknown
		}
		return true, nil
	})
	return err
}

func (s *session) removeOnServer(ctx context.Context, c *sftp.Client, target string, e Entry, confirm func(context.Context) bool) error {
	// Limit even a peer that never acknowledges SSH channel open or close.
	select {
	case s.streamSlots <- struct{}{}:
	default:
		return diag.New(diag.Busy, "SSH 命令通道繁忙，请稍后重试")
	}
	state := ctx.Value(requestKey{}).(*requestState)
	result := make(chan error, 1)
	go func() {
		var err error
		defer func() {
			<-s.streamSlots
			if recover() != nil {
				err = errTreeGuard
				if state.sent.Load() {
					err = ErrOutcomeUnknown
				}
			}
			result <- err
		}()
		err = s.runTreeRequest(ctx, c, target, e, state, confirm)
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *session) runTreeRequest(ctx context.Context, c *sftp.Client, target string, e Entry, state *requestState, confirm func(context.Context) bool) error {
	sh, err := s.client.NewSession()
	if err != nil {
		if channelUnavailable(err) {
			return diag.New(diag.ChannelLimit, "服务器未接受额外的 SSH 命令通道，无法同时核对 SFTP 路径，未执行删除")
		}
		return errTreeSupport
	}
	defer sh.Close()
	stop := context.AfterFunc(ctx, func() { _ = sh.Close() })
	defer stop()
	stdin, err := sh.StdinPipe()
	if err != nil {
		return errTreeSupport
	}
	defer stdin.Close()
	stdout, err := sh.StdoutPipe()
	if err != nil {
		return errTreeSupport
	}
	reader := bufio.NewReaderSize(stdout, 128)
	if ctx.Err() != nil || sh.Start(deleteTreeCommand) != nil {
		return errTreeSupport
	}
	marker := ".hshell-check-" + rand.Text() + ".part"
	request := []any{target, marker, e.Size, e.Modified / 1000, e.Perm, e.Owner}
	if err = json.NewEncoder(stdin).Encode(request); err != nil {
		return errTreeSupport
	}
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return errTreeSupport
	}
	if string(line) == "UNSUPPORTED\n" {
		return errTreeSupport
	}
	if string(line) != "READY\n" {
		return errTreeGuard
	}
	// A jailed SFTP server and an exec shell can map the *same* absolute
	// path to different filesystems. Only authorise a delete after reading
	// the 192-bit challenge from the selected SFTP directory.
	token, err := readChallenge(c, path.Join(target, marker))
	if err != nil || ctx.Err() != nil {
		return errTreeGuard
	}
	state.sent.Store(true)
	if _, err = io.WriteString(stdin, "DELETE "+token+"\n"); err != nil {
		return ErrOutcomeUnknown
	}
	line, err = reader.ReadSlice('\n')
	if err != nil {
		return ErrOutcomeUnknown
	}
	if string(line) == "CONFIRM_EDITS\n" {
		// The helper has completed preflight and cannot proceed without a
		// second, explicit response tied to this directory's challenge.
		state.sent.Store(false)
		ask, cancel := context.WithTimeout(ctx, 110*time.Second)
		defer cancel()
		if confirm == nil || !confirm(ask) || ask.Err() != nil {
			return diag.New(diag.TreeGuard, "未确认删除编辑临时文件，已保留目录内容")
		}
		state.sent.Store(true)
		if _, err = io.WriteString(stdin, "INCLUDE_EDITS "+token+"\n"); err != nil {
			return ErrOutcomeUnknown
		}
		line, err = reader.ReadSlice('\n')
		if err != nil {
			return ErrOutcomeUnknown
		}
	}
	switch string(line) {
	case "RECENT_EDIT\n":
		return diag.New(diag.Busy, "目录中有最近写入的编辑临时文件，请确认保存已结束，至少一分钟后再试")
	case "REFUSED\n":
		return errTreeGuard
	case "PARTIAL\n":
		return errTreePartial
	case "REMOVED\n":
		if sh.Wait() == nil {
			return nil
		}
	}
	return ErrOutcomeUnknown
}

func readChallenge(c *sftp.Client, name string) (string, error) {
	info, err := c.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 48 {
		return "", errTreeGuard
	}
	f, err := c.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var raw [48]byte
	if _, err = io.ReadFull(f, raw[:]); err != nil {
		return "", err
	}
	var decoded [24]byte
	if _, err = hex.Decode(decoded[:], raw[:]); err != nil {
		return "", err
	}
	return string(raw[:]), nil
}
