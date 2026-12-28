package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
)

// Only one complete batch of independently acknowledged SFTP writes can
// advance the checkpoint. An interrupted batch is overwritten in full.
const (
	transferBlock = 256 << 10
	// Allow a larger in-flight window on large files. Each SFTP request
	// remains 32 KiB. Memory and the number of pending requests stay bounded.
	transferWindow = 1 << 20
)

// Keep the aggregate number of 32 KiB SFTP requests close to the old
// six-file budget. Powers of two preserve checkpoint alignment and allow
// a file to resume with a different window after changing the limit.
func transferBuffer(total int64, active int) int {
	window := transferBlock
	if total >= transferWindow {
		window = transferWindow
		for window > transferBlock && window*active > 6*transferWindow {
			window /= 2
		}
	}
	return int(max(1, min(total, int64(window))))
}

type endpoint struct {
	name   string
	remote *sftp.Client
}

type transferFile interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Stat() (fs.FileInfo, error)
}

func (e endpoint) open(flags int) (transferFile, error) {
	if e.remote != nil {
		if flags&os.O_CREATE != 0 {
			return e.remote.OpenFileMode(e.name, flags, 0600)
		}
		return e.remote.OpenFile(e.name, flags)
	}
	return os.OpenFile(e.name, flags, 0600)
}
func (e endpoint) stat() (fs.FileInfo, error) {
	if e.remote != nil {
		return e.remote.Lstat(e.name)
	}
	return os.Lstat(e.name)
}

func (e endpoint) regular() (fs.FileInfo, error) {
	info, err := e.stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return nil, diag.New(diag.FilePath, "仅支持普通文件，不跟随符号链接")
	}
	return info, nil
}

func (e endpoint) verify(ctx context.Context, total int64, expected [32]byte, buf []byte) error {
	info, err := e.regular()
	if err != nil {
		return err
	}
	if info.Size() != total {
		return diag.New(diag.Checksum, "文件长度不符")
	}
	f, err := e.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if err = hashRange(ctx, h, f, total, buf); err != nil {
		return err
	}
	if digest(h) != expected {
		return diag.New(diag.Checksum, "文件 SHA-256 校验失败，已保留原文件")
	}
	info, err = e.regular()
	if err != nil {
		return err
	}
	if info.Size() != total {
		return diag.New(diag.Checksum, "校验过程中长度发生变化")
	}
	return nil
}

func digest(h hash.Hash) (out [32]byte) { h.Sum(out[:0]); return }
func exactRead(r io.ReaderAt, b []byte, off int64) error {
	n, err := r.ReadAt(b, off)
	if n == len(b) && (err == nil || errors.Is(err, io.EOF)) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func hashRange(ctx context.Context, h hash.Hash, r io.ReaderAt, n int64, scratch []byte) error {
	for off := int64(0); off < n; {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := scratch[:min(int64(len(scratch)), n-off)]
		if err := exactRead(r, part, off); err != nil {
			return err
		}
		h.Write(part)
		off += int64(len(part))
	}
	return ctx.Err()
}

// At most 32 KiB of remote overlap irrespective of the resume offset.
// Full integrity is checked against the original SHA-256 before publication.
func verifyBoundary(source, part io.ReaderAt, offset int64, buf []byte) error {
	n := min(int64(len(buf)/2), int64(32<<10), offset)
	if n == 0 {
		return nil
	}
	if err := exactRead(source, buf[:n], offset-n); err != nil {
		return err
	}
	if err := exactRead(part, buf[n:2*n], offset-n); err != nil {
		return err
	}
	if !bytes.Equal(buf[:n], buf[n:2*n]) {
		return diag.New(diag.Checksum, "远端内容与本地断点不匹配")
	}
	return nil
}

func (j *job) hashSource(h hash.Hash, input io.ReaderAt, buf []byte) error {
	report := time.Now()
	for off := int64(0); off < j.Total; {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		part := buf[:min(int64(len(buf)), j.Total-off)]
		if err := exactRead(input, part, off); err != nil {
			return err
		}
		h.Write(part)
		off += int64(len(part))
		if time.Since(report) >= 650*time.Millisecond {
			j.step(fmt.Sprintf("核对源文件 · %.0f%%", 100*float64(off)/float64(j.Total)))
			report = time.Now()
		}
	}
	return j.ctx.Err()
}

func (j *job) copyFile(client *sftp.Client) (err error) {
	if err := verifyCanonicalPath(j.ctx, client, path.Dir(j.Remote)); err != nil {
		return err
	}
	src, dst := endpoint{j.Local, nil}, endpoint{j.Remote, client}
	if j.Direction == "download" {
		src, dst = dst, src
	}
	var buf []byte
	rec := j.record
	fresh := rec == nil
	if !fresh {
		j.Total, j.Completed = rec.Total, rec.Offset
		tmp := endpoint{rec.temp(), dst.remote}
		if _, err := tmp.regular(); err != nil {
			if errors.Is(err, fs.ErrNotExist) && rec.Committing {
				// If the rename response was lost, reconcile without resending.
				j.step("核实上次提交")
				if dst.verify(j.ctx, rec.Total, rec.Source, make([]byte, transferBlock)) == nil {
					return j.confirmed()
				}
				return ErrOutcomeUnknown
			}
			return diag.Errorf(diag.Checkpoint, "临时文件不可用，未重新提交: %w", err)
		}
	}
	if dst.remote != nil {
		if err := available(client, dst.name); err != nil {
			return err
		}
	} else if _, err := dst.stat(); err == nil {
		return diag.New(diag.Exists, "本地目标已存在，已保留原文件")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return diag.Errorf(diag.FileIO, "无法核对本地目标: %w", err)
	}
	info, err := src.regular()
	if err != nil {
		return err
	}
	j.Total = info.Size()
	buf = make([]byte, transferBuffer(j.Total, len(j.s.owner.slots)))
	mod := info.ModTime().UnixNano()
	if !fresh && (rec.Total != j.Total || rec.Modified != mod) {
		return diag.New(diag.Stale, "源文件大小或修改时间已变化，请清理断点后重新传输")
	}
	input, err := src.open(os.O_RDONLY)
	if err != nil {
		return err
	}
	defer input.Close()
	var original [32]byte
	if !fresh && j.Direction == "download" {
		// The initial source digest is protected by DPAPI and bound to the
		// server identity. Do not fetch the entire source again on reconnect.
		original = rec.Source
	} else {
		j.step("核对源文件")
		sourceHash := sha256.New()
		if err = j.hashSource(sourceHash, input, buf); err != nil {
			return err
		}
		original = digest(sourceHash)
		if !fresh && rec.Source != original {
			return diag.New(diag.Stale, "源文件内容已变化，已停止续传")
		}
	}
	prefix := sha256.New()
	if fresh {
		rec = &checkpoint{Version: 1, ID: j.ID, Owner: j.owner, Direction: j.Direction, Local: j.Local, Remote: j.Remote, Total: j.Total, Modified: mod, Source: original, Prefix: digest(prefix)}
		if !rec.valid(j.ID) {
			return diag.New(diag.FilePath, "文件路径或连接信息无效")
		}
	}
	tmp := endpoint{rec.temp(), dst.remote}
	flags := os.O_WRONLY
	if fresh {
		flags |= os.O_CREATE | os.O_EXCL
	} else {
		j.step("校验断点")
		st, err := tmp.regular()
		if err != nil {
			return err
		}
		if st.Size() < rec.Offset || st.Size() > rec.Total {
			return diag.New(diag.Checksum, "临时文件长度异常，已停止续传")
		}
		if j.Direction == "upload" {
			if err = hashRange(j.ctx, prefix, input, rec.Offset, buf); err != nil {
				return err
			}
			if digest(prefix) != rec.Prefix {
				return diag.New(diag.Checksum, "源文件断点校验失败")
			}
		}
		f, err := tmp.open(os.O_RDONLY)
		if err != nil {
			return err
		}
		targetHash := sha256.New()
		err = hashRange(j.ctx, targetHash, f, rec.Offset, buf)
		if err == nil && j.Direction == "download" {
			prefix = targetHash
			err = verifyBoundary(input, f, rec.Offset, buf)
		}
		f.Close()
		if err != nil {
			return err
		}
		if digest(targetHash) != rec.Prefix {
			return diag.New(diag.Checksum, "临时文件断点校验失败，未写入任何数据")
		}
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	output, err := tmp.open(flags)
	if err != nil {
		return err
	}
	j.record = rec // cleanup is only allowed after exclusive creation succeeds
	if fresh {
		if err = j.saveRecord(); err != nil {
			output.Close()
			return errors.Join(err, j.cleanup())
		}
	}
	// A single-block source is still in buf after hashing. Reuse the
	// validated bytes instead of a second round trip for a small file.
	var r io.ReaderAt = input
	if fresh && j.Total <= int64(len(buf)) {
		r = bytes.NewReader(buf[:j.Total])
	}
	err = j.writeBlocks(r, output, prefix, buf)
	if f, ok := output.(*os.File); ok && err == nil {
		err = f.Sync()
	}
	if closeErr := output.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.Join(err, j.saveRecord())
	}
	// Preserve the final acknowledged offset if verification fails or the
	// user pauses before committing. In the usual case, avoid an extra
	// encrypted write and filesystem sync for every small file.
	defer func() {
		if j.Persisted && !rec.Committing && j.record != nil {
			err = errors.Join(err, j.saveRecord())
		}
	}()
	if digest(prefix) != original {
		return diag.New(diag.Stale, "传输过程中源文件内容已变化")
	}
	j.step("校验完整文件")
	if err = tmp.verify(j.ctx, j.Total, original, buf); err != nil {
		return err
	}
	latest, err := src.regular()
	if err != nil {
		return err
	}
	if latest.Size() != j.Total || latest.ModTime().UnixNano() != mod {
		return diag.New(diag.Stale, "传输过程中源文件发生变化，已阻止提交")
	}
	if dst.remote != nil {
		if err = available(client, dst.name); err != nil {
			return err
		}
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	rec.Committing = true
	if err = j.saveRecord(); err != nil {
		return err
	}
	j.step("安全提交")
	if err = j.ctx.Err(); err != nil {
		return err
	}
	if dst.remote != nil {
		// Never use the POSIX overwrite extension.
		if err = renameNew(client, tmp.name, dst.name); err != nil {
			return err
		}
	} else if err = installNew(tmp.name, dst.name); err != nil {
		return diag.Errorf(diag.Transfer, "无法保存到目标位置，未覆盖已有文件: %w", err)
	}
	return j.confirmed()
}

func definiteSFTPError(err error) bool {
	var failure *sftp.StatusError
	return errors.As(err, &failure) && failure.Code != 6 && failure.Code != 7 || errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist)
}

func renameNew(client *sftp.Client, from, to string) error {
	err := client.Rename(from, to)
	if err == nil || definiteSFTPError(err) {
		return err
	}
	return fmt.Errorf("%w (%v)", ErrOutcomeUnknown, err)
}

func (j *job) confirmed() error {
	if err := j.forget(); err != nil {
		j.Message = "文件已完成，断点记录清理失败"
	}
	return nil
}

func (j *job) writeBlocks(input io.ReaderAt, output io.WriterAt, prefix hash.Hash, buf []byte) error {
	j.Step = ""
	j.sampleTime, j.sampleOffset = time.Now(), j.Completed
	checkpointAt, when := j.Completed, time.Now()
	for j.Completed < j.Total {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		// Start with a smaller batch to make the first progress event and
		// pause responsive. Align subsequent acknowledgements and durable
		// checkpoints even when continuing an older 256 KiB partial file.
		nbytes := int64(len(buf)) - j.Completed%int64(len(buf))
		if j.Completed == 0 {
			nbytes = min(nbytes, transferBlock)
		}
		block := buf[:min(nbytes, j.Total-j.Completed)]
		if err := exactRead(input, block, j.Completed); err != nil {
			return err
		}
		if err := j.ctx.Err(); err != nil {
			return err
		}
		n, err := output.WriteAt(block, j.Completed)
		if err != nil {
			return err
		}
		if n != len(block) {
			return io.ErrShortWrite
		}
		prefix.Write(block)
		j.record.Offset = j.Completed + int64(n)
		j.record.Prefix = digest(prefix)
		j.progress(n)
		if j.Completed < j.Total && (j.Completed-checkpointAt >= 4<<20 || time.Since(when) >= 5*time.Second) {
			if err = j.saveRecord(); err != nil {
				return err
			}
			checkpointAt, when = j.Completed, time.Now()
		}
	}
	if err := j.ctx.Err(); err != nil {
		return err
	}
	// The next durable record is the commit intent. A completed batch
	// interrupted before that point is still safe to repeat from disk.
	return nil
}
