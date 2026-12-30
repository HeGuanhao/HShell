package remote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/testssh"
)

// Exercise the full set of counters without a server or a network clock.
func monitorFixture(disks, interfaces int, n int64) string {
	var out strings.Builder
	base, _, _ := strings.Cut(testssh.Sample(n), "@hs:net")
	out.WriteString(base)
	out.WriteString("@hs:net\n")
	for i := range interfaces {
		fmt.Fprintf(&out, " en%d: %d 11 1 2 0 0 0 0 %d 13 3 4 0 0 0 0\n", i, n*65536, n*32768)
	}
	out.WriteString("@hs:io\n")
	for i := range disks {
		fmt.Fprintf(&out, "rbd%d:1 %d %d %d %d %d %d %d %d 0\n", i, n, 10*n, n, 20*n, n, 3*n, 4*n, 5*n)
	}
	out.WriteString("@hs:end\n")
	return out.String()
}

func TestMonitorDeviceBounds(t *testing.T) {
	now := time.Now()
	for _, extra := range []int{0, 1, 16} {
		_, prev, err := parseSample(monitorFixture(maxDisks+extra, maxInterfaces+extra, 1), now, nil)
		if err != nil {
			t.Fatal(err)
		}
		st, _, err := parseSample(monitorFixture(maxDisks+extra, maxInterfaces+extra, 2), now.Add(time.Second), prev)
		if err != nil || len(st.Disks) != maxDisks || len(st.Interfaces) != maxInterfaces || st.NetworkLimited != (extra > 0) || st.DiskLimited != (extra > 0) || st.DiskIO.Ready != (extra == 0) || st.TX != 32768*maxInterfaces {
			t.Fatalf("oversize counters +%d: disks=%d interfaces=%d limited=%v/%v TX=%d error=%v", extra, len(st.Disks), len(st.Interfaces), st.DiskLimited, st.NetworkLimited, st.TX, err)
		}
	}
}

func BenchmarkMonitorCounters(b *testing.B) {
	for _, n := range []int{2, 32, maxDisks} {
		b.Run(fmt.Sprintf("disks%d-net%d", n, 2*n), func(b *testing.B) {
			now := time.Now()
			_, base, err := parseSample(monitorFixture(n, 2*n, 1), now, nil)
			if err != nil {
				b.Fatal(err)
			}
			next := monitorFixture(n, 2*n, 2)
			b.ReportAllocs()
			for b.Loop() {
				st, _, err := parseSample(next, now.Add(4*time.Second), base)
				if err != nil || !st.DiskIO.Ready || !st.NetworkReady {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestDiskRates(t *testing.T) {
	now := time.Now()
	sample := func(rows string, at time.Time, prev *rawSample) (DiskRates, *rawSample) {
		t.Helper()
		before, after, _ := strings.Cut(testssh.Sample(1), "@hs:io\n")
		_, after, _ = strings.Cut(after, "@hs:disk\n")
		data := before + "@hs:io\n" + rows + "\n@hs:disk\n" + after
		stats, raw, err := parseSample(data, at, prev)
		if err != nil || len(stats.Volumes) != 2 || len(stats.Processes) != 3 {
			t.Fatal("optional I/O must not affect other sections", stats, err)
		}
		return stats.DiskIO, raw
	}
	const first = "sda:- 2 100 7 200\nnvme0n1:17 10 200 20 500"
	const next = "nvme0n1:17 15 280 21 510\nsda:- 4 120 9 230"
	initial, prev := sample(first, now, nil)
	if initial.Ready || initial.Devices != 2 {
		t.Fatal("missing baseline must not look idle", initial)
	}
	later := now.Add(2500 * time.Millisecond)
	if rates, _ := sample(next, later, prev); rates != (DiskRates{2, true, 20480, 8192, 4}) {
		t.Fatal("wrong sector size or IOPS", rates)
	}
	if rates, _ := sample(first, later, prev); rates != (DiskRates{2, true, 0, 0, 0}) {
		t.Fatal("idle disks", rates)
	}
	for _, invalid := range []string{"", "sda:- 2 100 7 200", next + "\nsda:- 4 120 9 230",
		strings.Replace(next, ":17", ":18", 1), strings.Replace(next, "120", "99", 1),
		strings.Replace(next, "280", "-1", 1), strings.Replace(next, "280", "nan", 1),
		strings.Replace(next, "280", "18446744073709551615", 1)} {
		if rates, _ := sample(invalid, later, prev); rates.Ready {
			t.Fatalf("spurious I/O on change or corrupt sample: %q: %+v", invalid, rates)
		}
	}
	if rates, _ := sample(next, now, prev); rates.Ready {
		t.Fatal("zero time interval", rates)
	}
	_, changed := sample("sda:- 1 1 1 1", later, prev)
	if rates, _ := sample("sda:- 2 4 3 2", later.Add(time.Second), changed); !rates.Ready || rates.Read != 1536 {
		t.Fatal("did not recover after disk set changed", rates)
	}
	var big strings.Builder
	for i := 0; i <= maxDisks; i++ {
		fmt.Fprintf(&big, "vd%d:- 0 0 0 0\n", i)
	}
	if rates, raw := sample(big.String(), later, prev); rates.Devices != 0 || len(raw.disks.devices) > maxDisks {
		t.Fatal("partial or unbounded device list", rates)
	}
}

func TestDiskMappingChanges(t *testing.T) {
	now := time.Now()
	var prev *rawSample
	for i, extra := range []string{"", "", "dm-0:2 1 2 3 4 5 6 7 8 1\n", "", "vdb:9 1 2 3 4 5 6 7 8 0\n", ""} {
		n := int64(i + 1)
		out := strings.Replace(testssh.Sample(n), "@hs:io\n", "@hs:io\n"+extra, 1)
		// Include a long, perfectly valid interval between two identical devices.
		st, raw, err := parseSample(out, now.Add(time.Duration(n)*time.Minute), prev)
		if err != nil {
			t.Fatal(err)
		}
		prev = raw
		if i == 0 {
			continue
		}
		if !st.NetworkReady || len(st.Disks) == 0 || !st.Disks[len(st.Disks)-1].Ready {
			t.Fatal("stable devices lost their baseline")
		}
		// Adding or removing a mapping does not change the set of disks counted.
		if st.DiskIO.Ready != (i <= 3) {
			t.Errorf("sample %d: network ready=%v disk=%+v", i, st.NetworkReady, st.DiskIO)
		}
	}
}

func TestDeviceCounters(t *testing.T) {
	now := time.Now()
	_, prev, err := parseSample(testssh.Sample(1), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(testssh.Sample(2), " eth0: 2097152 2 0 0 0 0 0 0 524288 2 0 0", " eth0: 2097152 8 2 6 0 0 0 0 524288 6 4 8", 1)
	next = strings.Replace(next, "@hs:io", " enp2s0: 993381113 2 0 0 0 0 0 0 3333333 2 0 0\n@hs:io", 1)
	st, _, err := parseSample(next, now.Add(2*time.Second), prev)
	if err != nil || len(st.Disks) != 1 || len(st.Interfaces) != 3 || st.RX != 524288 || st.TX != 131072 {
		t.Fatal(err, st.Interfaces, st.Disks)
	}
	if d := st.Disks[0]; d.Name != "vda" || !d.Timing || d.ReadOps != 10 || d.WriteOps != 5 || d.ReadWait != 2.25 || d.WriteWait != 1.6 || d.Busy != 4 || d.Queue != .048 {
		t.Fatal("disk timing units", d)
	}
	if d := st.Interfaces[1]; !d.Ready || d.Name != "eth0" || d.RXPackets != 3 || d.TXPackets != 2 || d.RXErrors != 1 || d.TXErrors != 2 || d.RXDrops != 3 || d.TXDrops != 4 || st.Interfaces[2].Ready || st.Interfaces[0].Name != "lo" || !st.NetworkReady {
		t.Fatal("new NIC must not skew throughput", d)
	}
}

func TestDiskProbeShell(t *testing.T) {
	sh := os.Getenv("HSHELL_TEST_SH")
	if sh == "" {
		if runtime.GOOS == "windows" {
			t.Skip("set HSHELL_TEST_SH to a POSIX shell such as Git Bash")
		}
		sh = "/bin/sh"
	}
	root := t.TempDir()
	for _, name := range []string{"vda", "nvme0n1", "ram0", "loop0", "zram1", "sr0", "md0", "dm-2", "empty"} {
		d := filepath.Join(root, "block", name)
		if err := os.MkdirAll(filepath.Join(d, "slaves"), 0700); err != nil {
			t.Fatal(err)
		}
		if name == "empty" {
			continue
		}
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte("  3 1 4096 5 6 2 512 6 0 2 7 0 0 0 0 0 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if name == "md0" || name == "dm-2" {
			if err := os.Mkdir(filepath.Join(d, "slaves", "vda1"), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(root, "block", "nvme0n1", "diskseq"), []byte("32\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(diskProbe, "/sys/block/", "./block/")
	cmd := exec.Command(sh, "-c", script)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "LC_ALL=C", "PATH="+filepath.Dir(sh))
	out, err := cmd.CombinedOutput()
	if err != nil || strings.ReplaceAll(string(out), "\r\n", "\n") != "@hs:io\ndm-2:- 3 4096 6 512 5 6 2 7 1\nmd0:- 3 4096 6 512 5 6 2 7 1\nnvme0n1:32 3 4096 6 512 5 6 2 7 0\nvda:- 3 4096 6 512 5 6 2 7 0\n" {
		t.Fatalf("unexpected probe response %q (%v)", out, err)
	}
}

func TestProcessPagingAndSorting(t *testing.T) {
	for order, key := range map[ProcessOrder]string{
		CPUHighest: "-pcpu", CPULowest: "+pcpu", MemoryHighest: "-pmem", MemoryLowest: "+pmem", ProcessUnsorted: "",
	} {
		query := ProcessQuery{Page: 1, Order: order}
		cmd := query.probe()
		if key == "" && strings.Contains(cmd, "--sort") || key != "" && !strings.Contains(cmd, "--sort="+key+",pid") ||
			!strings.Contains(cmd, "awk -v skip=10 -v count=10") {
			t.Fatal("unexpected process query", order)
		}
	}
	sh := os.Getenv("HSHELL_TEST_SH")
	if sh == "" {
		if runtime.GOOS == "windows" {
			t.Skip("HSHELL_TEST_SH is unset")
		}
		sh = "/bin/sh"
	}
	// Exercise the actual paging stage with more rows than fit in two pages.
	cmd := (ProcessQuery{Page: 1, Order: MemoryHighest}).probe()
	_, stage, ok := strings.Cut(cmd, "| awk ")
	if !ok {
		t.Fatal("missing paging stage")
	}
	script := "i=0; while [ $i -lt 24 ]; do i=$((i+1)); echo \"1.2 2.3 $i sample process\"; done | awk " + stage
	out, err := exec.Command(sh, "-c", script).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	data, _, _ := strings.Cut(testssh.Sample(1), "@hs:ps")
	stats, _, err := parseSample(data+"@hs:ps\n"+string(out), time.Now(), nil)
	if err != nil || stats.ProcessTotal != 24 || len(stats.Processes) != ProcessesPerPage ||
		stats.Processes[0].PID != 11 || stats.Processes[9].PID != 20 || stats.Processes[0].Name != "sample process" {
		t.Fatal("wrong process page or count", stats.ProcessTotal, stats.Processes, err)
	}
}

func TestStackedDiskAndDisabledProbes(t *testing.T) {
	now := time.Now()
	parse := func(n int64, p *rawSample) (Stats, *rawSample) {
		add := fmt.Sprintf("dm-0:72 %d %d %d %d %d %d %d %d 1\n", 10*n, 100*n, 30*n, 800*n, 20*n, 30*n, 50*n, 120*n)
		v := strings.Replace(testssh.Sample(n), "@hs:io\n", "@hs:io\n"+add, 1)
		d, r, e := parseSample(v, now.Add(time.Duration(n)*time.Second), p)
		if e != nil {
			t.Fatal(e)
		}
		return d, r
	}
	_, raw := parse(1, nil)
	st, _ := parse(2, raw)
	if len(st.Disks) != 2 || st.Disks[0].Name != "dm-0" || !st.Disks[0].Stacked || !st.Disks[0].Timing ||
		st.DiskIO.Devices != 1 || st.DiskIO.Read != st.Disks[1].Read || st.DiskIO.Write != st.Disks[1].Write || st.DiskIO.IOPS != 30 {
		t.Fatal("duplicate accounting", st)
	}
	cmd := MonitorRequest{SkipNetwork: true, SkipIO: true, SkipSpace: true, SkipProcesses: true}.command()
	for _, probe := range []string{"/sys/block/", "/proc/net/dev", "ps -e", "df -P"} {
		if strings.Contains(cmd, probe) {
			t.Fatal("hidden probe still active", probe)
		}
	}
	if !strings.Contains(cmd, "@hs:end") || !strings.Contains(cmd, "@hs:cpu") {
		t.Fatal(cmd)
	}
}
