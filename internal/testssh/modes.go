package testssh

import (
	"io"
	"os"
	"path"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"
)

// InMemHandler normally accepts SETSTAT but ignores permissions. Model the
// permission bits in this loopback-only server so a successful chmod must be
// observable through LIST and LSTAT. No real filesystem is involved.
type modeFS struct {
	server *Server
	sftp.PosixRenameFileCmder
	sftp.LstatFileLister
	mu    sync.Mutex
	modes map[string]os.FileMode
}

func memoryFS(server *Server) sftp.Handlers {
	h := sftp.InMemHandler()
	fs := &modeFS{server: server, PosixRenameFileCmder: h.FileCmd.(sftp.PosixRenameFileCmder), LstatFileLister: h.FileList.(sftp.LstatFileLister), modes: make(map[string]os.FileMode)}
	h.FileCmd, h.FileList = fs, fs
	// pkg/sftp's example FS poisons an entire inode on TransferError. A
	// disconnected handle should not prevent reopening a durable partial file.
	h.FileGet = perReadHandle{h.FileGet, server}
	h.FilePut = perWriteHandle{h.FilePut, server}
	return h
}

type perReadHandle struct {
	sftp.FileReader
	server *Server
}
type countedRead struct {
	io.ReaderAt
	server *Server
}

func (h countedRead) ReadAt(buf []byte, off int64) (int, error) {
	n, err := h.ReaderAt.ReadAt(buf, off)
	h.server.FileReadBytes.Add(int64(n))
	return n, err
}

func (f perReadHandle) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	h, err := f.FileReader.Fileread(r)
	if err != nil {
		return nil, err
	}
	return countedRead{h, f.server}, nil
}

type perWriteHandle struct {
	sftp.FileWriter
	server *Server
}
type limitedWrite struct {
	io.WriterAt
	server *Server
}

func (h limitedWrite) WriteAt(p []byte, off int64) (int, error) {
	if at := h.server.DropWriteAt.Load(); at > 0 && off >= at {
		h.server.Drop()
		return 0, io.ErrClosedPipe
	}
	if cap := h.server.WriteLimit.Load(); cap > 0 && off+int64(len(p)) > cap {
		return 0, syscall.ENOSPC
	}
	n, err := h.WriterAt.WriteAt(p, off)
	h.server.FileWriteBytes.Add(int64(n))
	return n, err
}

func (f perWriteHandle) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if f.server.DenyWrite.Load() {
		return nil, os.ErrPermission
	}
	h, err := f.FileWriter.Filewrite(r)
	if err != nil {
		return nil, err
	}
	return limitedWrite{h, f.server}, nil
}

func (f *modeFS) Filecmd(r *sftp.Request) error {
	if err := f.PosixRenameFileCmder.Filecmd(r); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case "Setstat":
		if r.AttrFlags().Permissions {
			f.modes[r.Filepath] = os.FileMode(r.Attributes().Mode).Perm()
		}
	case "Rename":
		f.moved(r.Filepath, r.Target)
		f.server.Renames.Add(1)
		if f.server.DropAfterRename.CompareAndSwap(true, false) {
			f.server.Drop()
		}
	case "Rmdir", "Remove":
		delete(f.modes, r.Filepath)
	}
	return nil
}
func (f *modeFS) moved(src, dest string) {
	delete(f.modes, dest)
	if mode, ok := f.modes[src]; ok {
		f.modes[dest] = mode
		delete(f.modes, src)
	}
}
func (f *modeFS) PosixRename(r *sftp.Request) error {
	if err := f.PosixRenameFileCmder.PosixRename(r); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moved(r.Filepath, r.Target)
	return nil
}

type modeList struct {
	sftp.ListerAt
	fs   *modeFS
	file string
	dir  bool
}

// Generate only the requested READDIR block in the loopback fixture. No
// real directory entries are created and the test server holds no copy.
type generatedEntries struct {
	server *Server
	total  int64
}
type generatedEntry int64

func (e generatedEntry) Name() string       { return "归档-" + strconv.FormatInt(int64(e), 10) + ".log" }
func (e generatedEntry) Size() int64        { return int64(e) }
func (generatedEntry) Mode() os.FileMode    { return 0600 }
func (e generatedEntry) ModTime() time.Time { return time.Unix(1700000000+int64(e), 0) }
func (generatedEntry) IsDir() bool          { return false }
func (generatedEntry) Sys() any             { return nil }
func (d generatedEntries) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off >= d.total {
		return 0, io.EOF
	}
	d.server.DirectoryBatches.Add(1)
	n := min(len(dst), int(d.total-off))
	for i := range n {
		dst[i] = generatedEntry(d.total - off - int64(i) - 1)
	}
	return n, nil
}

func (f *modeFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if n := f.server.DirectoryRows.Load(); n > 0 && r.Method == "List" && path.Clean(r.Filepath) == "/tmp" {
		return generatedEntries{f.server, int64(n)}, nil
	}
	if r.Method == "List" && f.server.StallReadDir.Load() {
		f.server.ReadingDir.Add(1)
		defer f.server.ReadingDir.Add(-1)
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(3 * time.Second):
			return nil, os.ErrDeadlineExceeded
		}
	}
	l, err := f.LstatFileLister.Filelist(r)
	if err != nil {
		return nil, err
	}
	return modeList{l, f, r.Filepath, r.Method == "List"}, nil
}
func (f *modeFS) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	l, err := f.LstatFileLister.Lstat(r)
	if err != nil {
		return nil, err
	}
	return modeList{l, f, r.Filepath, false}, nil
}

type modeInfo struct {
	os.FileInfo
	perm os.FileMode
}

func (i modeInfo) Mode() os.FileMode { return i.FileInfo.Mode()&^os.ModePerm | i.perm }
func (l modeList) ListAt(dest []os.FileInfo, off int64) (int, error) {
	n, err := l.ListerAt.ListAt(dest, off)
	l.fs.mu.Lock()
	defer l.fs.mu.Unlock()
	for i, f := range dest[:n] {
		p := l.file
		if l.dir {
			p = path.Join(p, f.Name())
		}
		if mode, ok := l.fs.modes[p]; ok {
			dest[i] = modeInfo{f, mode}
		}
	}
	return n, err
}
