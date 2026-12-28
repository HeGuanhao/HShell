package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	crashDir         = "crashes"
	crashNamePattern = "^crash-[0-9]{8}-[0-9]{6}-[0-9]{10}[.](tmp|log)$"
	crashSignature   = "HShell diagnostic report v1\r\n"
	crashKeep        = 5
	crashInterval    = 15 * time.Second
	crashRows        = 12
	crashRowBytes    = 256
)

// A live file is also the fallback if Windows terminates the process without
// letting Go print a stack. Only promote closed files, never replace a report.
func archiveCrashLogs(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	names := regexp.MustCompile(crashNamePattern)
	var reports []string
	var events map[string]string
	found := false
	for _, e := range entries {
		if !e.Type().IsRegular() || !names.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		var signature [len(crashSignature)]byte
		_, err = io.ReadFull(f, signature[:])
		f.Close()
		if err != nil || string(signature[:]) != crashSignature {
			continue
		}
		if strings.HasSuffix(path, ".tmp") {
			dst := strings.TrimSuffix(path, ".tmp") + ".log"
			if windows.MoveFile(wide(path), wide(dst)) != nil {
				continue // still in use, or a different file already exists
			}
			path, found = dst, true
			if events == nil {
				events = windowsCrashEvents()
			}
			if event := events[filepath.Base(dst)]; event != "" {
				if report, err := os.OpenFile(dst, os.O_WRONLY|os.O_APPEND, 0); err == nil {
					_, _ = report.WriteString("\r\n" + event + "\r\n")
					report.Close()
				}
			}
		}
		reports = append(reports, path)
	}
	// The timestamp in the filename sorts by session start, including runs
	// whose final crash output could not be written.
	slices.Sort(reports)
	for _, path := range reports[:max(0, len(reports)-crashKeep)] {
		_ = os.Remove(path)
	}
	return found, nil
}

type crashLog struct {
	file       *os.File
	stderr     *os.File
	original   windows.Handle
	stop, done chan struct{}
	previous   bool
}

func startCrashLog(root string) (*crashLog, error) {
	dir := filepath.Join(root, crashDir)
	if err := privateDirectory(dir); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := checkDataDir(dir); err != nil {
		return nil, err
	}
	previous, err := archiveCrashLogs(dir)
	if err != nil {
		return nil, err
	}
	// Apply a private ACL even if the parent already existed on a shared drive.
	sa, err := privateAttributes()
	if err != nil {
		return nil, err
	}
	now := processStartTime()
	path := filepath.Join(dir, crashBaseName(now, uint32(os.Getpid()))+".tmp")
	h, err := windows.CreateFile(wide(path), windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	log := &crashLog{file: f, previous: previous, stop: make(chan struct{}), done: make(chan struct{})}
	header := crashHeader(now)
	if _, err = f.WriteString(header); err == nil {
		err = log.recordSamples(int64(len(header)))
	}
	if err != nil {
		f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return log, nil
}

func crashHeader(now time.Time) string {
	var b strings.Builder
	v := windows.RtlGetVersion()
	fmt.Fprintf(&b, "%sHShell %s | %s windows/%s | Windows %d.%d.%d | pid=%d | started=%s\r\n",
		crashSignature, version, runtime.Version(), runtime.GOARCH, v.MajorVersion, v.MinorVersion, v.BuildNumber, os.Getpid(), now.Format(time.RFC3339))
	limit := debug.SetMemoryLimit(-1) // query only
	if limit == math.MaxInt64 {
		b.WriteString("Go soft memory limit: unlimited\r\n")
	} else {
		fmt.Fprintf(&b, "Go soft memory limit: %d bytes\r\n", limit)
	}
	var job windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&job)), uint32(unsafe.Sizeof(job)), nil) == nil {
		flags := job.BasicLimitInformation.LimitFlags
		fmt.Fprintf(&b, "Windows job flags=%#x", flags)
		if flags&windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY != 0 {
			fmt.Fprintf(&b, " process_limit=%d bytes", job.ProcessMemoryLimit)
		}
		if flags&windows.JOB_OBJECT_LIMIT_JOB_MEMORY != 0 {
			fmt.Fprintf(&b, " job_limit=%d bytes", job.JobMemoryLimit)
		}
		b.WriteString("\r\n")
	}
	b.WriteString("Local samples, newest first (MiB). Review runtime output for sensitive data before sharing.\r\n")
	return b.String()
}

func (log *crashLog) recordSamples(offset int64) error {
	// Separate file positions: a sample can never seek or overwrite the Go
	// runtime's output, even if a background goroutine crashes during WriteAt.
	blank := strings.Repeat(" ", crashRowBytes-2) + "\r\n"
	rows := []byte(strings.Repeat(blank, crashRows))
	sample := func() error {
		copy(rows[crashRowBytes:], rows)
		copy(rows, blank)
		copy(rows[:crashRowBytes-2], crashSample())
		_, err := log.file.WriteAt(rows, offset)
		return err
	}
	if err := sample(); err != nil {
		return err
	}
	if err := log.captureRuntime(); err != nil {
		return err
	}
	go func() {
		defer close(log.done)
		ticker := time.NewTicker(crashInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				_ = sample()
			case <-log.stop:
				return
			}
		}
	}()
	return nil
}

func (log *crashLog) captureRuntime() error {
	out, err := os.OpenFile(log.file.Name(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := out.WriteString("Go runtime output (may be empty after abrupt termination)\r\n"); err != nil {
		out.Close()
		return err
	}
	// In a GUI launch stderr is normally absent. Go prints the initial
	// "fatal error" and allocation diagnostics before SetCrashOutput starts
	// mirroring the traceback. Give the runtime a real stderr in that case.
	// Preserve an existing console/pipe when launched from a developer shell.
	log.original, _ = windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if (log.original == 0 || log.original == windows.InvalidHandle) &&
		windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(out.Fd())) == nil {
		log.stderr = out
		return nil
	}
	defer out.Close()
	return debug.SetCrashOutput(out, debug.CrashOptions{})
}

// Call only after an ordinary return. A deferred cleanup during panic
// unwinding would delete the report before Go writes its traceback.
func (log *crashLog) finish(unexpected string) {
	if log == nil {
		return
	}
	close(log.stop)
	<-log.done
	if log.stderr != nil {
		_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, log.original)
		log.stderr.Close()
	} else {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	}
	if unexpected != "" {
		// Keep a silent exit from the message loop distinguishable from a
		// forced termination. Only local reason strings and codes belong here.
		if _, err := log.file.Seek(0, io.SeekEnd); err == nil {
			fmt.Fprintf(log.file, "%s %s\r\n", time.Now().Format(time.RFC3339), unexpected)
		}
	} else {
		// A reader may deny deletion. Don't flag a clean exit next time.
		_ = log.file.Truncate(0)
	}
	log.file.Close()
	if unexpected == "" {
		_ = os.Remove(log.file.Name())
	}
}

var (
	crashKernel     = windows.NewLazySystemDLL("kernel32.dll")
	processMemory   = crashKernel.NewProc("K32GetProcessMemoryInfo")
	performanceInfo = crashKernel.NewProc("K32GetPerformanceInfo")
	processHandles  = crashKernel.NewProc("GetProcessHandleCount")
	guiResources    = user.NewProc("GetGuiResources")
)

type processCounters struct {
	private, ws, peakCommit uintptr
	gdi, objects, handles   uint32
}

func readProcessCounters(h windows.Handle) processCounters {
	proc := uintptr(h)
	g, _, _ := guiResources.Call(proc, 0)
	u, _, _ := guiResources.Call(proc, 1)
	var handles uint32
	processHandles.Call(proc, uintptr(unsafe.Pointer(&handles)))
	// PROCESS_MEMORY_COUNTERS_EX
	pm := struct {
		size, faults                                                              uint32
		peak, ws, peakPaged, paged, peakNon, non, pageFile, peakPageFile, private uintptr
	}{}
	pm.size = uint32(unsafe.Sizeof(pm))
	processMemory.Call(proc, uintptr(unsafe.Pointer(&pm)), uintptr(pm.size))
	return processCounters{pm.private, pm.ws, pm.peakPageFile, uint32(g), uint32(u), handles}
}

func crashSample() string {
	// PERFORMANCE_INFORMATION reports the system commit charge/limit in pages.
	sys := struct {
		size                                                                               uint32
		commit, limit, peak, physical, available, cache, kernel, paged, nonpaged, pageSize uintptr
		handles, processes, threads                                                        uint32
	}{}
	sys.size = uint32(unsafe.Sizeof(sys))
	performanceInfo.Call(uintptr(unsafe.Pointer(&sys)), uintptr(sys.size))
	p := readProcessCounters(windows.CurrentProcess())
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(heap)
	return fmt.Sprintf("%s system_commit=%d/%d available_ram=%d private=%d peak_commit=%d working_set=%d go_heap=%d goroutines=%d handles=%d GDI=%d USER=%d",
		time.Now().Format(time.RFC3339), sys.commit*sys.pageSize>>20, sys.limit*sys.pageSize>>20, sys.available*sys.pageSize>>20,
		p.private>>20, p.peakCommit>>20, p.ws>>20, heap[0].Value.Uint64()>>20, runtime.NumGoroutine(), p.handles, p.gdi, p.objects)
}
