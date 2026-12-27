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

// No user-supplied values enter this command. One SSH exec channel per
// sample, no resident daemon, root privileges or remote scratch files.
const probe = `export LC_ALL=C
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
printf '@hs:net\n'
cat /proc/net/dev
printf '@hs:disk\n'
(df -Pkl 2>/dev/null || df -Pk 2>/dev/null) | head -n 100
printf '@hs:ps\n'
ps -eo pcpu=,pmem=,comm= --sort=-pcpu 2>/dev/null | head -n 5
printf '@hs:end\n'`

type Volume struct {
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Free  int64  `json:"free"`
}

type Process struct {
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
}

type Stats struct {
	OS        string    `json:"os"`
	Uptime    int64     `json:"uptime"`
	Load      string    `json:"load"`
	CPU       float64   `json:"cpu"`
	Memory    int64     `json:"memory"`
	Available int64     `json:"available"`
	Swap      int64     `json:"swap"`
	SwapFree  int64     `json:"swapFree"`
	RX        int64     `json:"rx"`
	TX        int64     `json:"tx"`
	Latency   int64     `json:"latency"`
	Volumes   []Volume  `json:"volumes"`
	Processes []Process `json:"processes"`
}

type rawSample struct {
	time                time.Time
	total, idle, rx, tx int64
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

func parseSample(out string, now time.Time, prev *rawSample) (Stats, *rawSample, error) {
	st := Stats{CPU: -1, Volumes: []Volume{}, Processes: []Process{}}
	raw := &rawSample{time: now}
	mem := map[string]int64{}
	var section string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "@hs:") {
			section = strings.TrimPrefix(line, "@hs:")
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch section {
		case "os":
			st.OS = line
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
		case "mem":
			if len(f) >= 2 {
				mem[strings.TrimSuffix(f[0], ":")] = number(f[1]) * 1024
			}
		case "up":
			st.Uptime = int64(decimal(f[0]))
		case "load":
			if len(f) >= 3 {
				st.Load = strings.Join(f[:3], "  ")
			}
		case "net":
			name, stats, ok := strings.Cut(line, ":")
			if !ok || name == "lo" {
				continue
			}
			parts := strings.Fields(stats)
			if len(parts) >= 9 {
				raw.rx += number(parts[0])
				raw.tx += number(parts[8])
			}
		case "disk":
			if len(f) < 6 || number(f[1]) == 0 {
				continue
			}
			mount := strings.Join(f[5:], " ")
			if !strings.HasPrefix(mount, "/") || strings.HasPrefix(mount, "/snap/") || strings.Contains(mount, "/overlay2/") || (mount != "/" && !strings.HasPrefix(f[0], "/")) {
				continue
			}
			st.Volumes = append(st.Volumes, Volume{mount, number(f[1]) * 1024, number(f[3]) * 1024})
		case "ps":
			if len(f) >= 3 && len(st.Processes) < 5 {
				st.Processes = append(st.Processes, Process{strings.Join(f[2:], " "), decimal(f[0]), decimal(f[1])})
			}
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
	if prev != nil {
		if ticks := raw.total - prev.total; ticks > 0 && raw.idle >= prev.idle {
			st.CPU = 100 * (1 - min(1, float64(raw.idle-prev.idle)/float64(ticks)))
		}
		if sec := now.Sub(prev.time).Seconds(); sec > 0 {
			st.RX = int64(float64(max(0, raw.rx-prev.rx)) / sec)
			st.TX = int64(float64(max(0, raw.tx-prev.tx)) / sec)
		}
	}
	return st, raw, nil
}

func (m *Manager) Sample(id string) (Stats, error) {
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
		if err = shell.Run(probe); err != nil {
			r = result{err: diag.New(diag.Monitor, "监控需要 Linux /proc 和 SSH 命令权限")}
			return
		}
		st, raw, err := parseSample(out.String(), time.Now(), s.previous)
		if err == nil {
			s.previous = raw
		}
		st.Latency = latency
		r = result{st, err}
	}()
	select {
	case <-ctx.Done():
		return Stats{}, diag.New(diag.Monitor, "监控采样超时或连接已断开")
	case r := <-ch:
		return r.stats, r.err
	}
}
