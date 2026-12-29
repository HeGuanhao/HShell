package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
)

// A tree occupies a single fair-queue slot. An incomplete tree is never
// merged into an existing directory. The final name is installed once.
func (m *Manager) UploadFolder(id, dir, local string) error {
	local = filepath.Clean(local)
	name := filepath.Base(local)
	if !filepath.IsAbs(local) || filepath.Dir(local) == local || !(Entry{Name: name, Kind: "dir"}).SafeTarget(dir) {
		return diag.New(diag.FilePath, "请选择有效的本地文件夹，不支持直接上传整个磁盘")
	}
	return m.enqueue(id, Transfer{Folder: true, Direction: "upload", Name: name, Remote: path.Join(dir, name), Local: local})
}

func (m *Manager) DownloadFolder(id, dir string, e Entry, parent string) error {
	if e.Kind != "dir" || !e.SafeTarget(dir) || !archiveNameOK(e.Name) || !filepath.IsAbs(parent) {
		return diag.New(diag.FilePath, "请选择可安全保存到 Windows 的文件夹和目标位置")
	}
	return m.enqueue(id, Transfer{Folder: true, Direction: "download", Name: e.Name, Remote: path.Join(dir, e.Name), Local: filepath.Join(parent, e.Name), source: e})
}

func folderConflict(a, b *job) bool {
	// A download may not write into the root being uploaded, or vice versa.
	if a.owner.sameLogin(b.owner) && (a.Direction == "upload" || b.Direction == "upload") {
		if a.overlaps([]string{b.Remote}) || b.overlaps([]string{a.Remote}) {
			return true
		}
	}
	if a.Direction == "upload" && b.Direction == "upload" {
		return false
	}
	key := func(p string) string { return strings.ToUpper(filepath.ToSlash(filepath.Clean(p))) }
	return pathsOverlap(key(a.Local), key(b.Local)) ||
		(a.Direction != "upload" && pathsOverlap(key(a.localPart()), key(b.Local))) ||
		(b.Direction != "upload" && pathsOverlap(key(b.localPart()), key(a.Local)))
}

func (j *job) localPart() string {
	return filepath.Join(filepath.Dir(j.Local), ".hshell-"+j.ID+".part")
}

const maxFolderEntries = 10000
const maxFolderNames = 4 << 20

var errTreeChanged = diag.New(diag.Stale, "文件夹内容或路径已变化，已停止提交")

type folderItem struct {
	rel       string // validated slash-separated path within the root
	dir       bool
	size, mod int64
	// Only completed, regular files carry a fingerprint. Check them as a
	// group immediately before publishing, using the shared transfer buffer.
	staged *stagedFile
}

type stagedFile struct {
	sum     [sha256.Size]byte
	mod     int64
	changed bool
}

func (it folderItem) stillOurs(info fs.FileInfo) bool {
	f := it.staged
	return f == nil || !f.changed && info.Mode().IsRegular() && info.Size() == it.size && info.ModTime().UnixNano() == f.mod
}

func itemOf(rel string, i fs.FileInfo) folderItem {
	return folderItem{rel: rel, dir: i.IsDir(), size: i.Size(), mod: i.ModTime().UnixNano()}
}
func (it folderItem) matches(i fs.FileInfo) bool {
	return i != nil && !reparse(i) && i.IsDir() == it.dir && (it.dir || i.Mode().IsRegular() && i.Size() == it.size) && i.ModTime().UnixNano() == it.mod
}

// Local operations use os.Root so that a link or concurrent rename cannot
// redirect a child outside the chosen directory. An SFTP server offers no
// directory-relative open; recheck LSTAT and REALPATH at each boundary.
type folderSide struct {
	name   string
	root   *os.Root
	c      *sftp.Client
	rootID fs.FileInfo // bind local cleanup to the very directory we opened
}

func (s folderSide) stat(rel string) (fs.FileInfo, error) {
	if s.root != nil {
		return s.root.Lstat(filepath.FromSlash(rel))
	}
	return s.c.Lstat(path.Join(s.name, rel))
}
func (s folderSide) open(rel string, flags int) (transferFile, error) {
	if s.root != nil {
		return s.root.OpenFile(filepath.FromSlash(rel), flags, 0600)
	}
	return (endpoint{path.Join(s.name, rel), s.c}).open(flags)
}
func (s folderSide) mkdir(rel string) error {
	if s.root != nil {
		return s.root.Mkdir(filepath.FromSlash(rel), 0700)
	}
	return s.c.MkdirMode(path.Join(s.name, rel), 0700)
}
func (s folderSide) canonical(ctx context.Context, rel string) error {
	if s.root != nil {
		return ctx.Err()
	}
	return verifyCanonicalPath(ctx, s.c, path.Join(s.name, rel))
}

func (s folderSide) check(ctx context.Context, it folderItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	i, err := s.stat(it.rel)
	if err != nil {
		return err
	}
	if !it.matches(i) {
		return errTreeChanged
	}
	return s.canonical(ctx, it.rel)
}

// On NTFS the parent directory index can lag behind a write to a child.
// Use the same root-relative handle metadata as check and copyMember in
// both passes. Never follow a link or accept a change of entry type.
func (s folderSide) localEntry(dir string, listed fs.FileInfo) (fs.FileInfo, error) {
	if reparse(listed) || !listed.IsDir() && !listed.Mode().IsRegular() {
		return listed, nil // counted as skipped, never opened
	}
	if !archiveNameOK(listed.Name()) {
		return nil, diag.Errorf(diag.FilePath, "文件名不适用于 Windows 或不安全，已停止传输 · %q", listed.Name())
	}
	current, err := s.stat(path.Join(dir, listed.Name()))
	if err != nil {
		return nil, err
	}
	if reparse(current) || current.Mode().Type() != listed.Mode().Type() || current.Name() != listed.Name() {
		return nil, errTreeChanged
	}
	return current, nil
}

func (s folderSide) visit(ctx context.Context, dir folderItem, add func(fs.FileInfo) error) error {
	if err := s.check(ctx, dir); err != nil {
		return err
	}
	if s.c != nil {
		return s.c.VisitDirContext(ctx, path.Join(s.name, dir.rel), add)
	}
	d, err := s.root.Open(filepath.FromSlash(dir.rel))
	if err != nil {
		return err
	}
	defer d.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, err := d.Readdir(64)
		for _, listed := range batch {
			if e := ctx.Err(); e != nil {
				return e
			}
			info, e := s.localEntry(dir.rel, listed)
			if e != nil {
				return e
			}
			if e := add(info); e != nil {
				return e
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

type folderPlan struct {
	items                 []folderItem // root first, then breadth-first, entries precede their children
	total                 int64
	files, skipped, names int
}

func (p *folderPlan) add(parent string, info fs.FileInfo, seen map[string]bool) error {
	name := info.Name()
	if !archiveNameOK(name) {
		return diag.Errorf(diag.FilePath, "文件名不适用于 Windows 或不安全，已停止传输 · %q", name)
	}
	rel := path.Join(parent, name)
	p.names += len(rel)
	if len(p.items)+p.skipped > maxFolderEntries || p.names > maxFolderNames || len(rel) > 4096 || strings.Count(rel, "/") >= 48 {
		return diag.New(diag.Limit, "文件夹超过 10,000 项、48 层或路径预算，请分批传输")
	}
	if reparse(info) || !info.IsDir() && !info.Mode().IsRegular() {
		p.skipped++
		return nil
	}
	key := strings.ToUpper(rel)
	if seen[key] {
		return diag.Errorf(diag.Exists, "存在同名或仅大小写不同的路径 · %s", rel)
	}
	seen[key] = true
	if !info.IsDir() {
		if info.Size() < 0 || info.Size() > math.MaxInt64-p.total {
			return diag.New(diag.Limit, "文件夹大小无效")
		}
		p.total += info.Size()
		p.files++
	}
	p.items = append(p.items, itemOf(rel, info))
	return nil
}

func scanFolder(ctx context.Context, src folderSide) (folderPlan, error) {
	var plan folderPlan
	root, err := src.stat(".")
	if err != nil {
		return plan, err
	}
	if !root.IsDir() || reparse(root) {
		return plan, diag.New(diag.FilePath, "请选择普通文件夹，不跟随符号链接或重解析点")
	}
	plan.items = []folderItem{itemOf(".", root)}
	seen := make(map[string]bool)
	for i := 0; i < len(plan.items); i++ {
		it := plan.items[i]
		if !it.dir {
			continue
		}
		err = src.visit(ctx, it, func(info fs.FileInfo) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return plan.add(it.rel, info, seen)
		})
		if err != nil {
			return plan, err
		}
	}
	return plan, nil
}

// Re-read both directory manifests in bounded READDIR batches. A new
// unrecognised entry in staging must not hitch a ride in the final rename.
// The index references the original names, rather than retaining two trees.
func (p *folderPlan) verify(ctx context.Context, src, dst folderSide) error {
	index := make(map[string]int, len(p.items))
	for i, it := range p.items {
		index[it.rel] = i
	}
	for side, d := range []folderSide{src, dst} {
		found := make([]bool, len(p.items))
		count, skipped := 1, 0
		for _, it := range p.items {
			if !it.dir {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if side == 1 {
				info, e := d.stat(it.rel)
				if e != nil {
					return e
				}
				if !info.IsDir() || reparse(info) {
					return errTreeChanged
				}
				it = itemOf(it.rel, info)
			}
			e := d.visit(ctx, it, func(info fs.FileInfo) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if !archiveNameOK(info.Name()) {
					return errTreeChanged
				}
				if reparse(info) || !info.IsDir() && !info.Mode().IsRegular() {
					skipped++
					if side != 0 || skipped > p.skipped {
						return errTreeChanged
					}
					return nil
				}
				i, ok := index[path.Join(it.rel, info.Name())]
				if !ok || found[i] {
					return errTreeChanged
				}
				expected := p.items[i]
				if info.IsDir() != expected.dir || side == 0 && !expected.matches(info) || side == 1 && !expected.stillOurs(info) {
					return errTreeChanged
				}
				found[i] = true
				count++
				return nil
			})
			if e != nil {
				return e
			}
		}
		if count != len(p.items) || side == 0 && skipped != p.skipped {
			return errTreeChanged
		}
	}
	return ctx.Err()
}

func (j *job) copyMember(src, dst folderSide, it *folderItem, buf []byte) (created bool, err error) {
	if err = src.check(j.ctx, *it); err != nil {
		return
	}
	if err = dst.canonical(j.ctx, path.Dir(it.rel)); err != nil {
		return
	}
	if it.dir {
		err = dst.mkdir(it.rel)
		return err == nil, err
	}
	input, err := src.open(it.rel, os.O_RDONLY)
	if err != nil {
		return false, err
	}
	defer input.Close()
	stat, err := input.Stat()
	if err != nil {
		return false, err
	}
	if !it.matches(stat) {
		return false, errTreeChanged
	}

	// As with single-file transfers, hash the original before writing. Reuse
	// a small member directly from the one shared scratch buffer.
	h := sha256.New()
	if err = hashRange(j.ctx, h, input, it.size, buf, nil); err != nil {
		return false, err
	}
	original := digest(h)
	h.Reset()
	out, err := dst.open(it.rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return false, err
	}
	created = true
	open := true
	defer func() {
		if open {
			out.Close()
		}
	}()
	for off := int64(0); off < it.size; {
		if err = j.ctx.Err(); err != nil {
			return
		}
		part := buf[:min(int64(len(buf)), it.size-off)]
		if it.size > int64(len(buf)) {
			if err = exactRead(input, part, off); err != nil {
				return
			}
		}
		var n int
		n, err = out.WriteAt(part, off)
		if err != nil {
			return
		}
		if n != len(part) {
			return true, io.ErrShortWrite
		}
		h.Write(part)
		j.progress(n)
		off += int64(n)
	}
	if f, ok := out.(*os.File); ok {
		if err = f.Sync(); err != nil {
			return
		}
	}
	open = false
	if err = out.Close(); err != nil {
		return
	}
	if digest(h) != original {
		return true, errTreeChanged
	}
	info, err := dst.stat(it.rel)
	if err != nil {
		return true, err
	}
	it.staged = &stagedFile{sum: original, mod: info.ModTime().UnixNano()}
	if reparse(info) || !it.stillOurs(info) {
		it.staged.changed = true
		return true, errTreeChanged
	}
	return true, src.check(j.ctx, *it)
}

// Defer the single read-back to the end of the batch. A file copied early
// must not be published if it changed while the other members were in flight.
func (it folderItem) verifyContent(ctx context.Context, dst folderSide, buf []byte, report func(int)) error {
	if it.dir {
		return nil
	}
	if it.staged == nil {
		return errTreeChanged
	}
	if err := dst.canonical(ctx, it.rel); err != nil {
		return err
	}
	check, err := dst.open(it.rel, os.O_RDONLY)
	if err != nil {
		return err
	}
	info, err := check.Stat()
	h := sha256.New()
	if err == nil && !it.stillOurs(info) {
		it.staged.changed = true
		err = errTreeChanged
	}
	if err == nil {
		err = hashRange(ctx, h, check, it.size, buf, report)
	}
	closeErr := check.Close()
	if err != nil {
		return err
	}
	if digest(h) != it.staged.sum {
		it.staged.changed = true
		return diag.Errorf(diag.Checksum, "文件 SHA-256 校验失败 · %s", it.rel)
	}
	return closeErr
}

// Delete only entries successfully created by this job, in reverse order.
// Never recurse into a replacement or delete a destination, and never send
// RMDIR as a fallback for a failed REMOVE.
func (j *job) clearFolder(dst folderSide, created []folderItem) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if dst.c != nil {
		if err := j.s.ctx.Err(); err != nil {
			return err
		}
		stop := context.AfterFunc(j.s.ctx, cancel)
		defer stop()
		// Cancellation may already have interrupted the transfer stream.
		fc, err := j.s.openFiles(ctx, false)
		if err != nil {
			return err
		}
		defer fc.Close()
		dst.c = fc.Client
	} else {
		st, err := os.Lstat(dst.name)
		if err != nil {
			return err
		}
		if !st.IsDir() || reparse(st) || dst.rootID == nil || !os.SameFile(dst.rootID, st) {
			return errTreeChanged
		}
		root, err := os.OpenRoot(dst.name)
		if err != nil {
			return err
		}
		dst.root = root
		defer root.Close()
		if opened, e := root.Stat("."); e != nil || !os.SameFile(dst.rootID, opened) {
			return errTreeChanged
		}
	}
	for i := len(created) - 1; i >= 0; i-- {
		it := created[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := dst.stat(it.rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if reparse(st) || st.IsDir() != it.dir || (!it.dir && !st.Mode().IsRegular()) || !it.stillOurs(st) {
			return errTreeChanged
		}
		if err = dst.canonical(ctx, it.rel); err != nil {
			return err
		}
		if dst.root != nil {
			if i == 0 {
				dst.root.Close()
				if current, e := os.Lstat(dst.name); e != nil || reparse(current) || !os.SameFile(dst.rootID, current) {
					return errTreeChanged
				}
				return os.Remove(dst.name)
			}
			err = dst.root.Remove(filepath.FromSlash(it.rel))
		} else if it.dir {
			err = dst.c.RemoveDirectory(path.Join(dst.name, it.rel))
		} else {
			err = dst.c.RemoveFileOnly(path.Join(dst.name, it.rel))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (j *job) copyFolder(c *sftp.Client) (err error) {
	if err = verifyCanonicalPath(j.ctx, c, path.Dir(j.Remote)); err != nil {
		return err
	}
	up := j.Direction == "upload"
	var src, dst folderSide
	if up {
		if err = available(c, j.Remote); err != nil {
			return
		}
		info, e := os.Lstat(j.Local)
		if e != nil {
			return e
		}
		if !info.IsDir() || reparse(info) {
			return diag.New(diag.FilePath, "上传须选择普通文件夹，不支持链接或重解析点")
		}
		root, e := os.OpenRoot(j.Local)
		if e != nil {
			return e
		}
		defer root.Close()
		src = folderSide{name: j.Local, root: root}
		dst = folderSide{name: uploadStage(j.Remote, j.ID), c: c}
	} else {
		if _, err = verifyEntry(j.ctx, c, path.Dir(j.Remote), j.source); err != nil {
			return
		}
		if _, e := os.Lstat(j.Local); e == nil {
			return diag.New(diag.Exists, "保存目录中已有同名项目，未覆盖或合并")
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		src = folderSide{name: j.Remote, c: c}
		dst = folderSide{name: j.localPart()}
	}
	j.step("扫描文件夹")
	plan, err := scanFolder(j.ctx, src)
	if err != nil {
		return err
	}
	j.Total = plan.total
	if err = j.ctx.Err(); err != nil {
		return
	}
	if up {
		if err = verifyCanonicalPath(j.ctx, c, path.Dir(dst.name)); err != nil {
			return
		}
		err = c.MkdirMode(dst.name, 0700)
		if err != nil && !definiteSFTPError(err) {
			// A missing acknowledgement is not permission to remove a path.
			j.folderRemainder = dst.name
		}
	} else {
		err = os.Mkdir(dst.name, 0700)
	}
	if err != nil {
		return
	}
	count := 1
	committing := false
	defer func() {
		if dst.root != nil {
			dst.root.Close()
		}
		if count > 0 && !committing {
			if e := j.clearFolder(dst, plan.items[:count]); e != nil {
				j.folderRemainder = dst.name
			}
		}
	}()
	if !up {
		if info, e := os.Lstat(dst.name); e != nil || reparse(info) || !info.IsDir() {
			return errTreeChanged
		}
		dst.root, err = os.OpenRoot(dst.name)
		if err != nil {
			return
		}
		dst.rootID, err = dst.root.Stat(".")
		if err != nil {
			return
		}
	}
	j.step(fmt.Sprintf("传输文件夹 · %d 个文件", plan.files))
	j.startCopy()
	buf := make([]byte, max(1, min(int64(transferBlock), plan.total)))
	for i := 1; i < len(plan.items); i++ {
		created, e := j.copyMember(src, dst, &plan.items[i], buf)
		if created {
			count++
		}
		if e != nil {
			return e
		}
		j.progress(0)
	}
	j.beginCheck("校验文件夹内容", j.Total)
	for _, it := range plan.items {
		if err = it.verifyContent(j.ctx, dst, buf, j.checked); err != nil {
			return
		}
	}
	j.step("核对目录清单")
	if err = plan.verify(j.ctx, src, dst); err != nil {
		return err
	}
	j.step("提交完整文件夹")
	if err = j.ctx.Err(); err != nil {
		return
	}
	if up {
		if err = verifyCanonicalPath(j.ctx, c, dst.name); err != nil {
			return
		}
		if err = available(c, j.Remote); err != nil {
			return
		}
		if err = j.ctx.Err(); err != nil {
			return
		}
		committing = true
		err = renameNew(c, dst.name, j.Remote)
		if err != nil {
			committing = errors.Is(err, ErrOutcomeUnknown)
			if committing {
				j.folderRemainder = dst.name
			}
			return err
		}
	} else {
		atPath, e := os.Lstat(dst.name)
		if e != nil || !atPath.IsDir() || reparse(atPath) {
			committing = true
			j.folderRemainder = dst.name
			return errTreeChanged
		}
		opened, e := dst.root.Stat(".")
		if e != nil || !os.SameFile(atPath, opened) {
			committing = true
			j.folderRemainder = dst.name
			return errTreeChanged
		}
		if err = dst.root.Close(); err != nil {
			return
		}
		dst.root = nil
		if err = j.ctx.Err(); err != nil {
			return
		}
		if err = installNewFolder(dst.name, j.Local); err != nil {
			return diag.Errorf(diag.Transfer, "文件夹保存失败，未覆盖本地目标 · %w", err)
		}
	}
	count = 0
	j.Message = fmt.Sprintf("%d 个文件", plan.files)
	if plan.skipped > 0 {
		j.Message += fmt.Sprintf("，跳过 %d 个链接或特殊项目", plan.skipped)
	}
	return nil
}
