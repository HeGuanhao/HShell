package remote

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
)

// No user-supplied strings enter this command. One SSH exec channel per
// sample, no resident daemon, root privileges or remote scratch files.
const probeBase = `export LC_ALL=C
test -r /proc/stat && test -r /proc/meminfo || exit 41
printf '\n@hs:os\n'
uname -sr
printf '@hs:cpu\n'
head -n 1 /proc/stat
printf '@hs:mem\n'
cat /proc/meminfo
printf '@hs:up\n'
cat /proc/uptime
printf '@hs:load\n'
cat /proc/loadavg
`
const networkProbe = `printf '@hs:net\n'
head -n 259 /proc/net/dev
`
const spaceProbe = `printf '@hs:disk\n'
(df -Pkl 2>/dev/null || df -Pk 2>/dev/null) | head -n 100
`

const ProcessesPerPage = 10

type ProcessOrder uint8

const (
	CPUHighest ProcessOrder = iota
	CPULowest
	MemoryHighest
	MemoryLowest
	ProcessUnsorted
)

type ProcessQuery struct {
	Page  int
	Order ProcessOrder
}

type MonitorRequest struct {
	ProcessQuery
	SkipNetwork, SkipIO, SkipSpace, SkipProcesses bool
}

func (m MonitorRequest) command() string {
	var out strings.Builder
	out.Grow(len(probeBase) + len(diskProbe) + 512)
	out.WriteString(probeBase)
	if !m.SkipNetwork {
		out.WriteString(networkProbe)
	}
	if !m.SkipIO {
		out.WriteString(diskProbe)
	}
	if !m.SkipSpace {
		out.WriteString(spaceProbe)
	}
	if !m.SkipProcesses {
		out.WriteString(m.ProcessQuery.probe())
	}
	out.WriteString(`printf '@hs:end\n'`)
	return out.String()
}

// The only substitutions are bounded integers and fixed ps sort keys.
// Do not transmit arguments, environment variables or other pages.
func (q ProcessQuery) probe() string {
	order := ""
	switch q.Order {
	case CPUHighest:
		order = " --sort=-pcpu,pid"
	case CPULowest:
		order = " --sort=+pcpu,pid"
	case MemoryHighest:
		order = " --sort=-pmem,pid"
	case MemoryLowest:
		order = " --sort=+pmem,pid"
	}
	offset := min(1_000_000, max(0, q.Page)) * ProcessesPerPage
	return "printf '@hs:ps\\n'\nps -eo pcpu=,pmem=,pid=,comm=" + order + " 2>/dev/null | " +
		"awk -v skip=" + strconv.Itoa(offset) + " -v count=" + strconv.Itoa(ProcessesPerPage) +
		` 'NR > skip && NR <= skip+count {print} END {print "@hs:processes"; print NR}'
`
}

type Volume struct {
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Free  int64  `json:"free"`
}

type Process struct {
	PID    int64   `json:"pid"`
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
}

type Stats struct {
	NetworkReady   bool            `json:"networkReady"`
	OS             string          `json:"os"`
	Uptime         int64           `json:"uptime"`
	Load           string          `json:"load"`
	CPU            float64         `json:"cpu"`
	Memory         int64           `json:"memory"`
	Available      int64           `json:"available"`
	Swap           int64           `json:"swap"`
	SwapFree       int64           `json:"swapFree"`
	RX             int64           `json:"rx"`
	TX             int64           `json:"tx"`
	Latency        int64           `json:"latency"`
	DiskIO         DiskRates       `json:"diskIO"`
	Disks          []DiskDevice    `json:"disks"`
	Interfaces     []NetworkDevice `json:"interfaces"`
	DiskLimited    bool            `json:"diskLimited"`
	NetworkLimited bool            `json:"networkLimited"`
	Volumes        []Volume        `json:"volumes"`
	Processes      []Process       `json:"processes"`
	ProcessTotal   int             `json:"processTotal"`
	ProcessQuery   ProcessQuery    `json:"-"`
}

type rawSample struct {
	time        time.Time
	total, idle int64
	network     networkSample
	disks       diskSample
}

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := (128 << 10) - b.Len(); left > 0 {
		b.Buffer.Write(p[:min(n, left)])
	}
	return n, nil
}

// Hide bytes.Buffer.ReadFrom so io.Copy cannot bypass the output cap.
func (b *limitedOutput) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}

func number(s string) int64 {
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n < 0 {
		return 0
	}
	return n
}

func decimal(s string) float64 {
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || !(n >= 0 && n < 1e12) {
		return 0
	}
	return n
}

// Parse only the columns needed by a counter. Device-heavy hosts can return
// hundreds of rows; reuse stack storage instead of allocating per row.
func readColumns(line string, dst []string) int {
	n := 0
	for v := range strings.FieldsSeq(line) {
		dst[n] = v
		n++
		if n == len(dst) {
			break
		}
	}
	return n
}

// Join returns the original substring for a single field. Do not retain
// an entire SSH response through one process name or mount point.
func displayName(fields []string) string {
	if len(fields) == 1 {
		return strings.Clone(fields[0])
	}
	return strings.Join(fields, " ")
}

func parseSample(out string, now time.Time, prev *rawSample) (Stats, *rawSample, error) {
	st := Stats{CPU: -1, Volumes: []Volume{}, Processes: []Process{}}
	raw := &rawSample{time: now}
	mem := map[string]int64{}
	var section string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "@hs:") {
			section = strings.TrimPrefix(line, "@hs:")
			continue
		}
		switch section {
		case "net":
			raw.network.add(line)
			continue
		case "io":
			// Ten columns plus one sentinel to reject unexpected fields.
			var cols [11]string
			n := readColumns(line, cols[:])
			raw.disks.add(cols[:n])
			continue
		case "mem":
			var cols [2]string
			if readColumns(line, cols[:]) == 2 {
				key := strings.TrimSuffix(cols[0], ":")
				switch key {
				case "MemTotal", "MemAvailable", "MemFree", "Buffers", "Cached", "SwapTotal", "SwapFree":
					mem[key] = number(cols[1]) * 1024
				}
			}
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch section {
		case "os":
			st.OS = strings.Clone(line)
		case "cpu":
			if len(f) < 5 || f[0] != "cpu" {
				continue
			}
			for i, v := range f[1:min(9, len(f))] {
				c := number(v)
				raw.total += c
				if i == 3 || i == 4 {
					raw.idle += c
				}
			}
		case "up":
			st.Uptime = int64(decimal(f[0]))
		case "load":
			if len(f) >= 3 {
				st.Load = strings.Join(f[:3], "  ")
			}
		case "disk":
			if len(f) < 6 || number(f[1]) == 0 {
				continue
			}
			mount := displayName(f[5:])
			if !strings.HasPrefix(mount, "/") || strings.HasPrefix(mount, "/snap/") || strings.Contains(mount, "/overlay2/") || (mount != "/" && !strings.HasPrefix(f[0], "/")) {
				continue
			}
			st.Volumes = append(st.Volumes, Volume{mount, number(f[1]) * 1024, number(f[3]) * 1024})
		case "ps":
			if len(f) >= 4 && len(st.Processes) < ProcessesPerPage && number(f[2]) > 0 {
				st.Processes = append(st.Processes, Process{PID: number(f[2]), Name: displayName(f[3:]), CPU: decimal(f[0]), Memory: decimal(f[1])})
			}
		case "processes":
			st.ProcessTotal = int(min(10_000_000, number(f[0])))
		}
	}
	st.Memory = mem["MemTotal"]
	st.Available = mem["MemAvailable"]
	if _, ok := mem["MemAvailable"]; !ok {
		st.Available = mem["MemFree"] + mem["Buffers"] + mem["Cached"]
	}
	st.Swap = mem["SwapTotal"]
	st.SwapFree = mem["SwapFree"]
	if raw.total <= 0 || st.Memory <= 0 {
		return st, nil, diag.New(diag.Monitor, "服务器未返回有效的 Linux 系统数据")
	}
	st.DiskIO, st.Disks = raw.disks.rates(now, prev)
	st.DiskLimited = raw.disks.limited
	raw.network.rates(&st, now, prev)
	st.ProcessTotal = max(st.ProcessTotal, len(st.Processes))
	if prev != nil {
		if ticks := raw.total - prev.total; ticks > 0 && raw.idle >= prev.idle {
			st.CPU = 100 * (1 - min(1, float64(raw.idle-prev.idle)/float64(ticks)))
		}
	}
	return st, raw, nil
}

func (m *Manager) Sample(id string) (Stats, error) {
	return m.SampleWith(id, MonitorRequest{})
}

func (m *Manager) SampleWith(id string, query MonitorRequest) (Stats, error) {
	s, err := m.ready(id)
	if err != nil {
		return Stats{}, err
	}
	if !s.monitoring.CompareAndSwap(false, true) {
		return Stats{}, diag.New(diag.Monitor, "正在采样，请稍后重试")
	}
	type result struct {
		stats Stats
		err   error
	}
	ch := make(chan result, 1)
	ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
	defer cancel()
	go func() {
		var r result
		defer func() {
			if recover() != nil {
				r = result{err: diag.New(diag.Monitor, "无法解析系统数据")}
			}
			s.monitoring.Store(false)
			ch <- r
		}()
		start := time.Now()
		shell, err := s.client.NewSession()
		if err != nil {
			r = result{err: diag.Errorf(diag.Monitor, "监控通道不可用: %w", err)}
			return
		}
		latency := time.Since(start).Milliseconds()
		defer shell.Close()
		stop := context.AfterFunc(ctx, func() { shell.Close() })
		defer stop()
		var out limitedOutput
		shell.Stdout = &out
		if err = shell.Run(query.command()); err != nil {
			r = result{err: diag.New(diag.Monitor, "监控需要 Linux /proc 和 SSH 命令权限")}
			return
		}
		if out.Len() >= 128<<10 && !bytes.HasSuffix(bytes.TrimSpace(out.Bytes()), []byte("@hs:end")) {
			r.err = diag.New(diag.Monitor, "监控响应过大，请在自定义监控项目中减少采集项")
			return
		}
		st, raw, err := parseSample(out.String(), time.Now(), s.previous)
		if err == nil {
			s.previous = raw
		}
		st.Latency = latency
		st.ProcessQuery = query.ProcessQuery
		r = result{st, err}
	}()
	select {
	case <-ctx.Done():
		return Stats{}, diag.New(diag.Monitor, "监控采样超时或连接已断开")
	case r := <-ch:
		return r.stats, r.err
	}
}
