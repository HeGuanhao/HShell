package main

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Diagnostic only, in the current test process. Log counts by kernel object
// type, never object names, paths or handles from another process. The NT
// interface is optional; GetProcessHandleCount remains the test assertion.
// https://ntdoc.m417z.com/process_handle_snapshot_information
// https://learn.microsoft.com/windows/win32/api/winternl/nf-winternl-ntqueryobject
func handleHistogram() map[string]int {
	type entry struct {
		handle                             windows.Handle
		refs, pointers                     uintptr
		access, kind, attributes, reserved uint32
	}
	s := new(struct {
		n, reserved uintptr
		rows        [4096]entry
	})
	const processHandleInformation = 51
	if windows.NtQueryInformationProcess(windows.CurrentProcess(), processHandleInformation, unsafe.Pointer(s), uint32(unsafe.Sizeof(*s)), nil) != nil || s.n > uintptr(len(s.rows)) {
		return nil
	}
	nt := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryObject")
	if nt.Find() != nil {
		return nil
	}
	names := map[uint32]string{}
	result := map[string]int{}
	for _, e := range s.rows[:s.n] {
		name := names[e.kind]
		if name == "" {
			const objectTypeInformation = 2
			var info struct {
				name     windows.NTUnicodeString
				reserved [128]uintptr
			}
			status, _, _ := nt.Call(uintptr(e.handle), objectTypeInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
			name = fmt.Sprintf("type-%d", e.kind)
			if status == 0 && info.name.Buffer != nil && info.name.Length <= 256 {
				name = info.name.String()
			}
			runtime.KeepAlive(&info)
			names[e.kind] = name
		}
		result[name]++
	}
	return result
}
