package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// An MSI is a compound document. Never pass a signed raw PE to msiexec.
const msiHeader = "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"

// A copied executable must not quietly update a different installation.
// root is the data directory next to the running HShell.exe.
func registeredInstall(root string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\HeGuanhao\HShell\Installer`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	dir, _, err := k.GetStringValue("InstallDir")
	return err == nil && filepath.IsAbs(dir) && strings.EqualFold(filepath.Join(dir, "data"), filepath.Clean(root))
}

// Stage exclusively with delete-on-close under the installation's data\updates.
// The client never replaces any files managed by Windows Installer.
func newTemp(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, "hshell-"+rand.Text()+".msi")
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
		0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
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

func matches(file *os.File, m Manifest) bool {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != m.Size {
		return false
	}
	var header [8]byte
	if _, err := file.ReadAt(header[:], 0); err != nil || string(header[:]) != msiHeader {
		return false
	}
	hash, n, err := Digest(io.NewSectionReader(file, 0, m.Size))
	return err == nil && n == m.Size && hash == m.SHA256
}

// After closing the staging handle, re-open read-only, deny both writes and
// renames and verify the actual bytes again. The installer inherits this lock.
func pin(name string) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

// The only caller is the explicit choice in About. HSAPPUPDATE restricts
// the MSI to an in-place upgrade and requests a relaunch only on success.
func installerCommand(name string, relaunch bool) (*exec.Cmd, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	mode := "HSAPPUPDATE=exit"
	if relaunch {
		mode = "HSAPPUPDATE=restart"
	}
	cmd := exec.Command(filepath.Join(dir, "msiexec.exe"), "/i", name, "/quiet", "/norestart", mode)
	cmd.Dir = dir
	return cmd, nil
}

func startInstaller(file *os.File, relaunch bool) error {
	cmd, err := installerCommand(file.Name(), relaunch)
	if err != nil {
		return err
	}
	handle := windows.Handle(file.Fd())
	if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		return err
	}
	defer windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0)
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(handle)}}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (p *Pending) Install(relaunch bool) error {
	return p.handoff(func(file *os.File) error { return startInstaller(file, relaunch) })
}

func (p *Pending) handoff(start func(*os.File) error) error {
	if p == nil || p.file == nil {
		return ErrIntegrity
	}
	defer p.Close()
	if p.manifest.verify(p.key) != nil || !matches(p.file, p.manifest) {
		return ErrIntegrity
	}
	name := p.file.Name()
	if err := deleteOnClose(p.file, false); err != nil {
		return ErrDisk
	}
	p.Close()
	locked, err := pin(name)
	if err != nil {
		return ErrBusy
	}
	if !matches(locked, p.manifest) {
		locked.Close()
		return ErrIntegrity
	}
	record := name + ".json"
	out, err := os.OpenFile(record, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		locked.Close()
		os.Remove(name)
		return ErrDisk
	}
	err = json.NewEncoder(out).Encode(p.manifest)
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = start(locked)
	}
	locked.Close()
	if err != nil {
		os.Remove(name)
		os.Remove(record)
		return ErrBusy
	}
	return nil
}

// A silent MSI cannot report errors to the client that just exited. A
// signed handoff for a newer version still present at the next launch
// tells us the application did not upgrade. Never retry it automatically.
func Cleanup(root, current string) string {
	return cleanup(filepath.Join(root, "updates"), releaseKey(), current)
}

// Nothing outside the private staging directory is enumerated. Only delete
// a package that still matches its signed receipt. A busy file waits for a
// later launch, including when the wizard has just launched the application.
func cleanup(dir string, key ed25519.PublicKey, current string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var unfinished string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasPrefix(name, "hshell-") || !strings.HasSuffix(name, ".msi.json") {
			continue
		}
		record := filepath.Join(dir, name)
		f, err := os.Open(record)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, maxMetadata+1))
		f.Close()
		if err != nil {
			continue
		}
		m, err := parse(b, key)
		if err != nil {
			continue
		}
		path := strings.TrimSuffix(record, ".json")
		file, err := pin(path)
		if errors.Is(err, os.ErrNotExist) {
			os.Remove(record)
			continue
		}
		if err != nil {
			continue
		}
		ok := matches(file, m)
		file.Close()
		if ok && os.Remove(path) == nil {
			os.Remove(record)
			if newer, _ := m.newer(current); newer {
				unfinished, current = m.Version, m.Version
			}
		}
	}
	return unfinished
}
