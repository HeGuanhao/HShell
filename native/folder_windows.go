package main

import (
	"syscall"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// These are prefixes of IFileDialog and IShellItem in shobjidl_core.h.
// Use the OS folder picker without shipping a second window toolkit.
type folderDialog struct {
	v *struct {
		win.IUnknownVtbl
		show                                          uintptr
		types                                         [5]uintptr
		setOptions, getOptions                        uintptr
		names                                         [6]uintptr
		setTitle, setOKLabel, setNameLabel, getResult uintptr
	}
}
type folderItem struct {
	v *struct {
		win.IUnknownVtbl
		bind, parent, displayName uintptr
	}
}

func pickerError(hr uint32) error {
	return diag.Errorf(diag.External, "无法打开保存目录选择器或读取结果（0x%08X）", hr)
}

func newFolderDialog(title string) (*folderDialog, error) {
	clsid := win.CLSID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iid := win.IID{Data1: 0x42f85136, Data2: 0xdb7e, Data3: 0x439c, Data4: [8]byte{0x85, 0xf1, 0xe4, 0x07, 0x5d, 0x13, 0x5f, 0xc8}}
	var obj unsafe.Pointer
	if hr := win.CoCreateInstance(&clsid, nil, win.CLSCTX_INPROC_SERVER, &iid, &obj); int32(hr) < 0 || obj == nil {
		return nil, pickerError(uint32(hr))
	}
	d := (*folderDialog)(obj)
	var options uint32
	hr, _, _ := syscall.SyscallN(d.v.getOptions, uintptr(obj), uintptr(unsafe.Pointer(&options)))
	if int32(hr) >= 0 {
		// NOCHANGEDIR | PICKFOLDERS | FORCEFILESYSTEM | PATHMUSTEXIST | DONTADDTORECENT
		options |= 0x8 | 0x20 | 0x40 | 0x800 | 0x02000000
		hr, _, _ = syscall.SyscallN(d.v.setOptions, uintptr(obj), uintptr(options))
	}
	if int32(hr) >= 0 {
		hr, _, _ = syscall.SyscallN(d.v.setTitle, uintptr(obj), uintptr(unsafe.Pointer(wide(title))))
	}
	if int32(hr) < 0 {
		d.release()
		return nil, pickerError(uint32(hr))
	}
	return d, nil
}

func (d *folderDialog) release() { syscall.SyscallN(d.v.Release, uintptr(unsafe.Pointer(d))) }

func (d *folderDialog) choose(hwnd win.HWND) (string, error) {
	hr, _, _ := syscall.SyscallN(d.v.show, uintptr(unsafe.Pointer(d)), uintptr(hwnd))
	if uint32(hr) == 0x800704c7 {
		return "", nil
	} // ERROR_CANCELLED
	if int32(hr) < 0 {
		return "", pickerError(uint32(hr))
	}
	var folder *folderItem
	hr, _, _ = syscall.SyscallN(d.v.getResult, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&folder)))
	if int32(hr) < 0 || folder == nil {
		return "", pickerError(uint32(hr))
	}
	defer syscall.SyscallN(folder.v.Release, uintptr(unsafe.Pointer(folder)))
	var name *uint16
	const fileSystemPath = 0x80058000
	hr, _, _ = syscall.SyscallN(folder.v.displayName, uintptr(unsafe.Pointer(folder)), fileSystemPath, uintptr(unsafe.Pointer(&name)))
	if int32(hr) < 0 || name == nil {
		return "", pickerError(uint32(hr))
	}
	defer win.CoTaskMemFree(uintptr(unsafe.Pointer(name)))
	return windows.UTF16PtrToString(name), nil
}

func (a *desktop) chooseFolder(title string) string {
	defer a.nativeLoop()()
	if hr := win.OleInitialize(); int32(hr) < 0 {
		a.warn(pickerError(uint32(hr)))
		return ""
	}
	defer win.OleUninitialize()
	d, err := newFolderDialog(title)
	if err != nil {
		a.warn(err)
		return ""
	}
	defer d.release()
	dest, err := d.choose(a.hwnd)
	if err != nil {
		a.warn(err)
		return ""
	}
	return dest
}
