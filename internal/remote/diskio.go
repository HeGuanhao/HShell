package remote

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// /sys/block lists whole disks, not their partitions. Keep stacked devices
// (e.g. LVM and md) in details but count each I/O at the leaf only.
// Use one POSIX shell for the entire section, even with a non-POSIX login
// shell. No process per device. A missing sysfs must not break other stats.
const diskProbe = `printf '@hs:io\n'
sh -c '
n=0
for d in /sys/block/*; do
  name=${d##*/}
  case "$name" in loop*|ram*|zram*|fd[0-9]*|sr[0-9]*) continue;; esac
  [ -r "$d/stat" ] && [ -r "$d/slaves" ] && [ -x "$d/slaves" ] || continue
  set -- "$d"/slaves/*
  stacked=0
  [ -e "$1" ] && stacked=1
  seq=-
  if [ -r "$d/diskseq" ]; then read -r seq < "$d/diskseq" || continue; fi
  read -r rd x rs rt wr x ws wt x busy queue rest < "$d/stat" || continue
  printf "%s:%s %s %s %s %s %s %s %s %s %s\n" "$name" "$seq" "$rd" "$rs" "$wr" "$ws" "$rt" "$wt" "$busy" "$queue" "$stacked"
  n=$((n+1))
  if [ "$n" -gt 128 ]; then break; fi
done
' 2>/dev/null || :
`

// The probe sends one extra row when over budget so that a partial sum
// cannot masquerade as host-wide throughput.
const maxDisks = 128

type DiskRates struct {
	Devices int   `json:"devices"`
	Ready   bool  `json:"ready"`
	Read    int64 `json:"readBytesPerSecond"`
	Write   int64 `json:"writeBytesPerSecond"`
	IOPS    int64 `json:"iops"`
}

type DiskDevice struct {
	Name                                                string
	Ready, Timing, Stacked                              bool
	Read, Write                                         int64
	ReadOps, WriteOps, ReadWait, WriteWait, Queue, Busy float64
}

type diskCounters struct {
	readMS, writeMS, busyMS, queueMS         uint64
	timing, stacked                          bool
	reads, readSectors, writes, writeSectors uint64
}

type diskSample struct {
	order            []string
	devices          map[string]diskCounters
	leaves           int
	invalid, limited bool
}

func (s *diskSample) add(fields []string) {
	if len(s.devices) >= maxDisks {
		s.limited = true
		return
	}
	if s.invalid {
		return
	}
	if len(fields) == 10 && fields[9] != "0" && fields[9] != "1" {
		s.invalid = true
		return
	}
	if (len(fields) != 5 && len(fields) != 9 && len(fields) != 10) || len(fields[0]) > 128 {
		s.invalid = true
		return
	}
	if _, duplicate := s.devices[fields[0]]; duplicate {
		s.invalid = true
		return
	}
	var c diskCounters
	if len(fields) == 10 {
		c.stacked = fields[9] == "1"
		fields = fields[:9]
	}
	values := [...]*uint64{&c.reads, &c.readSectors, &c.writes, &c.writeSectors, &c.readMS, &c.writeMS, &c.busyMS, &c.queueMS}
	c.timing = len(fields) == 9
	for i, v := range values[:len(fields)-1] {
		n, err := strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			s.invalid = true
			return
		}
		*v = n
	}
	if s.devices == nil {
		s.devices = make(map[string]diskCounters)
	}
	// Do not keep the full SSH response alive between samples.
	id := strings.Clone(fields[0])
	s.devices[id] = c
	s.order = append(s.order, id)
	if !c.stacked {
		s.leaves++
	}
}

func (s diskSample) rates(now time.Time, prev *rawSample) (DiskRates, []DiskDevice) {
	if s.invalid || len(s.devices) == 0 {
		return DiskRates{}, nil
	}
	var seconds float64
	if prev != nil && !prev.disks.invalid {
		seconds = now.Sub(prev.time).Seconds()
	}
	// A mapping can appear or disappear without changing any of the disks
	// counted in the aggregate. Check only leaves here and match each ID below.
	result := DiskRates{Devices: s.leaves}
	ready := seconds > 0 && prev.disks.leaves == s.leaves
	list := make([]DiskDevice, 0, len(s.devices))
	var read, write, ops float64
	for _, id := range s.order {
		c := s.devices[id]
		name, _, _ := strings.Cut(id, ":")
		item := DiskDevice{Name: name, Stacked: c.stacked}
		if seconds > 0 {
			if p, ok := prev.disks.devices[id]; ok && p.stacked == c.stacked {
				item.measure(c, p, seconds)
			}
		}
		list = append(list, item)
		if c.stacked {
			continue
		}
		ready = ready && item.Ready
		read += float64(item.Read)
		write += float64(item.Write)
		ops += item.ReadOps + item.WriteOps
	}
	if result.Devices > 0 && ready && max(read, write, ops) < math.MaxInt64 {
		result.Ready = true
		result.Read, result.Write, result.IOPS = int64(read), int64(write), int64(math.Round(ops))
	}
	if s.limited || (prev != nil && prev.disks.limited) {
		return DiskRates{}, list
	}
	return result, list
}

func (d *DiskDevice) measure(c, p diskCounters, seconds float64) {
	if c.reads < p.reads || c.writes < p.writes || c.readSectors < p.readSectors || c.writeSectors < p.writeSectors {
		return // device replacement or counter reset
	}
	// Linux uses 512-byte sectors here, even for 4Kn disks.
	read := float64(c.readSectors-p.readSectors) * 512 / seconds
	write := float64(c.writeSectors-p.writeSectors) * 512 / seconds
	if max(read, write) >= math.MaxInt64 {
		return
	}
	d.Ready, d.Read, d.Write = true, int64(read), int64(write)
	reads, writes := c.reads-p.reads, c.writes-p.writes
	d.ReadOps, d.WriteOps = float64(reads)/seconds, float64(writes)/seconds
	if !c.timing || !p.timing || c.readMS < p.readMS || c.writeMS < p.writeMS || c.busyMS < p.busyMS || c.queueMS < p.queueMS {
		return
	}
	d.Timing = true
	if reads > 0 {
		d.ReadWait = float64(c.readMS-p.readMS) / float64(reads)
	}
	if writes > 0 {
		d.WriteWait = float64(c.writeMS-p.writeMS) / float64(writes)
	}
	d.Queue = float64(c.queueMS-p.queueMS) / (seconds * 1000)
	d.Busy = min(100, float64(c.busyMS-p.busyMS)/(seconds*10))
}
