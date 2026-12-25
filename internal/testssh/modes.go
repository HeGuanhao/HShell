package testssh

import (
	"os"
	"path"
	"sync"

	"github.com/pkg/sftp"
)

// InMemHandler normally accepts SETSTAT but ignores permissions. Model the
// permission bits in this loopback-only server so a successful chmod must be
// observable through LIST and LSTAT. No real filesystem is involved.
type modeFS struct {
	sftp.PosixRenameFileCmder
	sftp.LstatFileLister
	mu    sync.Mutex
	modes map[string]os.FileMode
}

func memoryFS() sftp.Handlers {
	h := sftp.InMemHandler()
	fs := &modeFS{PosixRenameFileCmder: h.FileCmd.(sftp.PosixRenameFileCmder), LstatFileLister: h.FileList.(sftp.LstatFileLister), modes: make(map[string]os.FileMode)}
	h.FileCmd, h.FileList = fs, fs
	return h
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

func (f *modeFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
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
