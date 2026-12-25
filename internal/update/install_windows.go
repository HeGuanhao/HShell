package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Staging is exclusive and delete-pending even if the app crashes or the
// user exits during a network request. A ready update only holds a file
// handle, not an in-memory copy of the executable.
func newTemp(target string) (*os.File, error) {
	name := target + "." + rand.Text() + ".tmp"
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), name)
	if err = deleteOnClose(f, true); err != nil {
		f.Close()
		os.Remove(name)
		return nil, err
	}
	return f, nil
}

func deleteOnClose(f *os.File, enable bool) error {
	var flag [4]byte
	if enable {
		flag[0] = 1
	}
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &flag[0], 4)
}

type Pending struct {
	original string
	target   string
	file     *os.File
	manifest Manifest
	key      ed25519.PublicKey
}

func (p *Pending) Version() string { return p.manifest.Version }
func (p *Pending) Close() {
	if p != nil && p.file != nil {
		p.file.Close()
		p.file = nil
	}
}

const (
	prevSuffix    = ".hshell.previous"
	receiptSuffix = ".hshell.receipt"
)

type receipt struct {
	Previous string
	Current  Manifest
}

func hashFile(file string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", ErrDisk
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash, _, err := Digest(f)
	return hash, err
}

func move(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// No REPLACE_EXISTING: never overwrite a competing or unrelated file.
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}

// Install consumes a signed download during a normal shutdown, while the
// single-instance mutex is still held. No helper interpreter or configurable
// target path is exposed by the executable.
func (p *Pending) Install() error {
	if p == nil || p.file == nil {
		return ErrIntegrity
	}
	defer p.Close()
	if p.manifest.verify(p.key) != nil {
		return ErrIntegrity
	}
	if _, err := p.file.Seek(0, io.SeekStart); err != nil {
		return ErrDisk
	}
	hash, n, err := Digest(p.file)
	if err != nil || hash != p.manifest.SHA256 || n != p.manifest.Size {
		return ErrIntegrity
	}
	old, err := hashFile(p.target)
	if err != nil || old != p.original {
		return ErrBusy
	}
	prev, record := p.target+prevSuffix, p.target+receiptSuffix
	if _, err = os.Lstat(prev); !errors.Is(err, os.ErrNotExist) {
		return ErrBusy
	}
	metadata, err := os.OpenFile(record, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrBusy
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(record)
		}
	}()
	if err = json.NewEncoder(metadata).Encode(receipt{Previous: old, Current: p.manifest}); err == nil {
		err = metadata.Sync()
	}
	if e := metadata.Close(); err != nil || e != nil {
		return ErrDisk
	}
	stage := p.file.Name()
	if err = deleteOnClose(p.file, false); err != nil {
		return ErrDisk
	}
	p.Close()
	defer os.Remove(stage)
	if err = move(p.target, prev); err != nil {
		return ErrBusy
	}
	if err = move(stage, p.target); err != nil {
		if move(prev, p.target) != nil {
			ok = true
			return fmt.Errorf("无法恢复程序，请将 %s 改回原文件名", prev)
		}
		return ErrBusy
	}
	ok = true
	return nil
}

// Cleanup runs only after the new UI has started. It never traverses other
// directories or trusts paths from a downloaded file. Both the running
// release and the single named backup must match the local receipt.
func Cleanup() {
	target, err := os.Executable()
	if err != nil {
		return
	}
	if _, e := os.Lstat(target + receiptSuffix); e != nil {
		return
	}
	go cleanup(target, releaseKey())
}

func cleanup(target string, key ed25519.PublicKey) {
	prev, record := target+prevSuffix, target+receiptSuffix
	if i, err := os.Lstat(record); err != nil || !i.Mode().IsRegular() || i.Size() > maxMetadata {
		return
	}
	b, err := os.ReadFile(record)
	var meta receipt
	if err != nil || json.Unmarshal(b, &meta) != nil || meta.Current.verify(key) != nil {
		return
	}
	if hash, err := hashFile(target); err != nil || hash != meta.Current.SHA256 {
		return
	}
	if hash, err := hashFile(prev); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			os.Remove(record)
		}
		return
	} else if hash != meta.Previous {
		return
	}
	for range 8 {
		if err := os.Remove(prev); err == nil || errors.Is(err, os.ErrNotExist) {
			os.Remove(record)
			return
		}
		time.Sleep(350 * time.Millisecond)
	}
}
