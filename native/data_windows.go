package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func (a *desktop) openDataDirectory(sub string) {
	if err := checkDataDir(a.root); err != nil {
		a.warn(err)
		return
	}
	dir := a.root
	if sub != "" {
		dir = filepath.Join(dir, sub)
		if err := checkDataDir(dir); err != nil {
			a.warn(err)
			return
		}
	}
	a.warn(windows.ShellExecute(windows.Handle(a.hwnd), wide("open"), wide(dir), nil, nil, windows.SW_SHOWNORMAL))
}

// Only the real executable location determines the write root. A shortcut's
// working directory, the command line and AppData cannot redirect it.
func installedData() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	legacy := ""
	if base, err := os.UserCacheDir(); err == nil {
		legacy = filepath.Join(base, appName) // read-only import, first launch only
	}
	return prepareData(filepath.Dir(exe), legacy, confirmImport)
}

func checkDataDir(path string) error {
	attrs, err := windows.GetFileAttributes(wide(path))
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return diag.Errorf(diag.DataRoot, "数据目录不能是文件、符号链接或目录联接：%s", path)
	}
	return nil
}

// Do not inherit broad permissions when installing to a shared drive.
func privateDirectory(path string) error {
	sa, err := privateAttributes()
	if err != nil {
		return err
	}
	return windows.CreateDirectory(wide(path), sa)
}

func privateAttributes() (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	var sa windows.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.SecurityDescriptor = descriptor
	return &sa, nil
}

func checkWritable(root string) error {
	if err := checkDataDir(root); err != nil {
		return err
	}
	for _, sub := range []string{"logs", "transfers", "updates"} {
		if err := checkDataDir(filepath.Join(root, sub)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	name := filepath.Join(root, ".hshell-"+rand.Text()+".tmp")
	f, err := windows.CreateFile(wide(name), windows.GENERIC_WRITE|windows.DELETE, 0, nil,
		windows.CREATE_NEW, windows.FILE_FLAG_DELETE_ON_CLOSE|windows.FILE_ATTRIBUTE_TEMPORARY, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(f)
}

const (
	dataMarker     = ".hshell-data"
	markerContents = "HShell:data:v1\n"
)

var errImportCancelled = errors.New("用户已取消导入")

func confirmImport(legacy, root string) int32 {
	message := fmt.Sprintf("发现旧版 HShell 数据。要导入已保存的连接、设置及相关记录吗？\n\n旧版备份（保留原件）\n%s\n\n新版数据目录\n%s\n\n是　导入并校验，原文件不变\n否　使用空白配置，以后不再询问\n取消　退出程序，下次启动再决定", legacy, root)
	return win.MessageBox(0, wide(message), wide("导入旧版数据 · HShell"), win.MB_YESNOCANCEL|win.MB_ICONQUESTION|win.MB_SETFOREGROUND)
}

func legacyPresent(legacy string) (bool, error) {
	if legacy == "" {
		return false, nil
	}
	if err := checkDataDir(legacy); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, name := range []string{"connections.json", "settings.json", "workspace.json", "logs", "transfers"} {
		if _, err := os.Lstat(filepath.Join(legacy, name)); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// A reinstall may find a leftover data directory containing personal files.
// Don't claim a single reserved name without a valid marker, including files
// that would otherwise be purged on a subsequent uninstall.
func checkUnmarkedData(root string) error {
	reserved := diag.New(diag.Marker, "data 中已有未标记的配置或记录，请先将其备份并移出，再启动 HShell")
	for _, name := range []string{"connections.json", "settings.json", "workspace.json"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return reserved
		}
	}
	tmp := regexp.MustCompile("(?i)^[.]hshell-[A-Z2-7]{26}[.]tmp$")
	for _, spec := range []struct{ dir, pattern string }{
		{"", "^$"},
		{crashDir, crashNamePattern},
		{"logs", "^terminal-(0[0-9]|[1-3][0-9]|4[0-7])[.]json$"},
		{"transfers", "^[A-Z2-7]{26}[.]json$"},
		{"updates", "^hshell-[A-Z2-7]{26}[.]msi([.]json)?$"},
	} {
		dir := filepath.Join(root, spec.dir)
		if err := checkDataDir(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		match := regexp.MustCompile("(?i)" + spec.pattern)
		for _, e := range entries {
			if match.MatchString(e.Name()) || spec.dir != "updates" && spec.dir != crashDir && tmp.MatchString(e.Name()) {
				return reserved
			}
		}
	}
	return nil
}

func prepareData(install, legacy string, ask func(string, string) int32) (string, error) {
	root := filepath.Join(install, "data")
	if err := checkDataDir(install); err != nil {
		return "", err
	}
	// A confirmed choice is authoritative even after every connection is
	// deleted. Only an uninstall removes our marker and resets that choice.
	haveRoot := false
	if err := checkDataDir(root); err == nil {
		haveRoot = true
		marker := filepath.Join(root, dataMarker)
		if info, err := os.Lstat(marker); err == nil {
			if !info.Mode().IsRegular() || info.Size() != int64(len(markerContents)) {
				return "", diag.New(diag.Marker, "数据目录标记无效，请先备份并检查 data 文件夹")
			}
			if b, err := os.ReadFile(marker); err != nil || string(b) != markerContents {
				return "", diag.New(diag.Marker, "无法验证 data 文件夹的归属，请检查数据目录标记")
			}
			return writableRoot(root)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		// A previous uninstall can leave unrelated files in data. Never adopt
		// an existing profile or replace any file without our ownership marker.
		if err := checkUnmarkedData(root); err != nil {
			return "", err
		}
		if _, err := writableRoot(root); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	found, err := legacyPresent(legacy)
	if err != nil {
		return "", diag.Errorf(diag.Import, "无法检查旧版数据，原文件未修改。%w", err)
	}
	source := ""
	if found {
		switch ask(legacy, root) {
		case win.IDYES:
			source = legacy
		case win.IDNO:
		default:
			return "", errImportCancelled
		}
	}
	if err := initializeData(install, root, source, haveRoot); err != nil {
		fallback := diag.DataRoot
		if source != "" {
			fallback = diag.Import
		}
		return "", diag.Errorf(diag.Of(err, fallback), "无法初始化 %s。请检查安装目录的写入权限和旧版配置。原文件未修改。\n%w", root, err)
	}
	return writableRoot(root)
}

func writableRoot(root string) (string, error) {
	if err := checkWritable(root); err != nil {
		return "", diag.Errorf(diag.DataRoot, "无法写入 %s。请检查文件夹权限，或将 HShell 安装到可写位置。\n%w", root, err)
	}
	return root, nil
}

// Build the entire import in a private sibling directory, then commit with
// one non-replacing rename. No plaintext staging files are created.
func initializeData(install, root, legacy string, haveRoot bool) error {
	stage := filepath.Join(install, ".hshell-data-"+rand.Text())
	if err := privateDirectory(stage); err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if legacy != "" {
		if err := importLegacy(legacy, stage); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(stage, dataMarker), []byte(markerContents), 0600); err != nil {
		return err
	}
	if !haveRoot {
		return windows.MoveFileEx(wide(stage), wide(root), windows.MOVEFILE_WRITE_THROUGH)
	}
	return commitAlongside(stage, root)
}

// A reinstall can find unrelated files in data. Move only new files, without
// replacement, and publish the marker last. Undo our own changes on failure.
func commitAlongside(stage, root string) (err error) {
	var created []string
	defer func() {
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				_ = os.Remove(created[i])
			}
		}
	}()
	move := func(name string) error {
		dst := filepath.Join(root, name)
		if err := windows.MoveFileEx(wide(filepath.Join(stage, name)), wide(dst), windows.MOVEFILE_WRITE_THROUGH); err != nil {
			return err
		}
		created = append(created, dst)
		return nil
	}
	err = filepath.WalkDir(stage, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == stage {
			return err
		}
		name, err := filepath.Rel(stage, path)
		if err != nil || name == dataMarker {
			return err
		}
		if !d.IsDir() {
			return move(name)
		}
		dst := filepath.Join(root, name)
		if err := privateDirectory(dst); errors.Is(err, os.ErrExist) {
			return checkDataDir(dst)
		} else if err != nil {
			return err
		}
		created = append(created, dst)
		return nil
	})
	if err != nil {
		return err
	}
	return move(dataMarker)
}

func importLegacy(old, stage string) error {
	for _, name := range []string{"connections.json", "settings.json", "workspace.json"} {
		if _, err := os.Lstat(filepath.Join(old, name)); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := migrateConfig(old, stage, name); err != nil {
			return fmt.Errorf("%s：%w", name, err)
		}
	}
	// Import only application-owned metadata, not arbitrary files, key files,
	// previous update packages or partial user downloads.
	for _, spec := range []struct {
		dir, pattern string
		limit        int
	}{
		{"logs", "^terminal-(0[0-9]|[1-3][0-9]|4[0-7])[.]json$", 48},
		{"transfers", "^[A-Z2-7]{26}[.]json$", 256},
	} {
		dir := filepath.Join(old, spec.dir)
		if err := checkDataDir(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		valid := regexp.MustCompile(spec.pattern)
		count := 0
		for _, e := range entries {
			if !valid.MatchString(e.Name()) {
				continue
			}
			count++
			if count > spec.limit {
				return diag.Errorf(diag.Import, "旧版 %s 条目过多", spec.dir)
			}
			name := filepath.Join(spec.dir, e.Name())
			if err := migrateConfig(old, stage, name); err != nil {
				return fmt.Errorf("%s：%w", name, err)
			}
		}
	}
	if _, err := profiles.Load(filepath.Join(stage, "connections.json")); err != nil {
		return err
	}
	if _, err := readPrefs(stage); err != nil {
		return err
	}
	_, err := (&desktop{root: stage}).readLibrary()
	return err
}

func migrateConfig(old, stage, name string) error {
	source := filepath.Join(old, name)
	st, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || (filepath.Dir(name) != "." && st.Size() > 128<<10) {
		return diag.New(diag.Import, "旧版数据不是有效的普通文件")
	}
	var raw json.RawMessage
	legacy, err := profiles.ReadConfig(source, &raw)
	defer clear(raw)
	if err != nil {
		return err
	}
	if legacy {
		switch name {
		case "connections.json": // validated with profiles.Load before committing
		case "settings.json":
			var p preferences
			if json.Unmarshal(raw, &p) != nil || p.Font == 0 || p.Scrollback == 0 || p.Interval == 0 {
				return diag.New(diag.Format, "旧设置格式无效")
			}
		default:
			return diag.New(diag.Format, "旧版工作区、日志和断点必须已加密")
		}
	}
	return profiles.WriteConfig(filepath.Join(stage, name), raw)
}
