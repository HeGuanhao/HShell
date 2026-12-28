package main

import (
	"encoding/xml"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func processStartTime() time.Time {
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &created, &exit, &kernel, &user) != nil {
		return time.Now()
	}
	return time.Unix(0, created.Nanoseconds())
}

func crashBaseName(start time.Time, pid uint32) string {
	return fmt.Sprintf("crash-%s-%010d", start.Local().Format("20060102-150405"), pid)
}

// A native exception may bypass the Go runtime completely. Look up only
// Application Error 1000 records for this executable, on the next launch.
// Never store the full XML, which also contains account and machine details.
func windowsCrashEvents() map[string]string {
	reports := make(map[string]string)
	dll := windows.NewLazySystemDLL("wevtapi.dll")
	query, next := dll.NewProc("EvtQuery"), dll.NewProc("EvtNext")
	render, closeEvent := dll.NewProc("EvtRender"), dll.NewProc("EvtClose")
	if query.Find() != nil || next.Find() != nil || render.Find() != nil || closeEvent.Find() != nil {
		return reports
	}
	const filter = "*[System[Provider[@Name='Application Error'] and EventID=1000 and TimeCreated[timediff(@SystemTime) <= 604800000]] and EventData[Data='HShell.exe']]"
	const channelReverse, eventXML = 0x201, 1
	runtime.LockOSThread() // EvtQuery handles are bound to the calling thread.
	defer runtime.UnlockOSThread()
	result, _, _ := query.Call(0, uintptr(unsafe.Pointer(wide("Application"))), uintptr(unsafe.Pointer(wide(filter))), channelReverse)
	if result == 0 {
		return reports
	}
	defer closeEvent.Call(result)
	var buf [8192]uint16
	for range 16 {
		var event uintptr
		var count, used, properties uint32
		ok, _, _ := next.Call(result, 1, uintptr(unsafe.Pointer(&event)), 0, 0, uintptr(unsafe.Pointer(&count)))
		if ok == 0 || count == 0 {
			break
		}
		ok, _, _ = render.Call(0, event, eventXML, unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&properties)))
		closeEvent.Call(event)
		if ok != 0 {
			if name, summary := parseCrashEvent(readWide(buf[:])); name != "" {
				reports[name] = summary
			}
		}
	}
	return reports
}

func parseCrashEvent(s string) (string, string) {
	var event struct {
		Created struct {
			Time time.Time `xml:"SystemTime,attr"`
		} `xml:"System>TimeCreated"`
		Data []string `xml:"EventData>Data"`
	}
	if xml.Unmarshal([]byte(s), &event) != nil || event.Created.Time.IsZero() {
		return "", ""
	}
	// The first ten insertion strings have the same order in the unnamed
	// Windows 10 event and the named fields on newer versions.
	d := event.Data
	if len(d) < 10 || !strings.EqualFold(d[0], appName+".exe") ||
		len(d[3]) == 0 || len(d[3]) > 128 || strings.ContainsAny(d[3], "/\\:\r\n\t") {
		return "", ""
	}
	hex := func(s string, bits int) (uint64, error) {
		return strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, bits)
	}
	code, e1 := hex(d[6], 32)
	offset, e2 := hex(d[7], 64)
	pid, e3 := hex(d[8], 32)
	start, e4 := hex(d[9], 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || pid == 0 || start == 0 {
		return "", ""
	}
	ft := windows.Filetime{LowDateTime: uint32(start), HighDateTime: uint32(start >> 32)}
	name := crashBaseName(time.Unix(0, ft.Nanoseconds()), uint32(pid)) + ".log"
	return name, fmt.Sprintf("Windows Application Error 1000 | %s | exception=0x%08X module=%s offset=0x%X",
		event.Created.Time.Local().Format(time.RFC3339), code, d[3], offset)
}
