package remote

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Cap the per-interface snapshot (two header lines, 256 devices and
// one overflow sentinel in the probe). No packet capture or DNS lookup.
const maxInterfaces = 256

type NetworkDevice struct {
	Name                                                       string
	Ready                                                      bool
	RX, TX                                                     int64
	RXPackets, TXPackets, RXErrors, TXErrors, RXDrops, TXDrops float64
}

type netCounters [8]uint64
type networkSample struct {
	order   []string
	devices map[string]netCounters
	limited bool
}

func (s *networkSample) add(line string) {
	cut := strings.LastIndexByte(line, ':')
	if cut <= 0 || cut > 128 {
		return
	}
	if len(s.devices) >= maxInterfaces {
		s.limited = true
		return
	}
	var fields [12]string
	if readColumns(line[cut+1:], fields[:]) < len(fields) {
		return
	}
	var counters netCounters
	for i, idx := range [...]int{0, 8, 1, 9, 2, 10, 3, 11} {
		n, err := strconv.ParseUint(fields[idx], 10, 64)
		if err != nil {
			return
		}
		counters[i] = n
	}
	if s.devices == nil {
		s.devices = make(map[string]netCounters)
	}
	name := strings.Clone(line[:cut])
	if _, ok := s.devices[name]; ok {
		return
	}
	s.devices[name] = counters
	s.order = append(s.order, name)
}

func (s networkSample) rates(st *Stats, now time.Time, prev *rawSample) {
	if len(s.devices) == 0 {
		return
	}
	var seconds float64
	if prev != nil {
		seconds = now.Sub(prev.time).Seconds()
	}
	st.NetworkLimited = s.limited
	st.Interfaces = make([]NetworkDevice, 0, len(s.devices))
	for _, name := range s.order {
		counters := s.devices[name]
		dev := NetworkDevice{Name: name}
		if seconds > 0 {
			if old, ok := prev.network.devices[name]; ok {
				dev.measure(counters, old, seconds)
			}
		}
		// Preserve the original non-loopback total. Compare individual NICs
		// first so adding/removing a NIC cannot spike other devices' rates.
		if name != "lo" && dev.Ready && dev.RX <= math.MaxInt64-st.RX && dev.TX <= math.MaxInt64-st.TX {
			st.NetworkReady = true
			st.RX += dev.RX
			st.TX += dev.TX
		}
		st.Interfaces = append(st.Interfaces, dev)
	}
}

func (d *NetworkDevice) measure(now, old netCounters, seconds float64) {
	var rates [8]float64
	for i, v := range now {
		if v < old[i] {
			return
		}
		rates[i] = float64(v-old[i]) / seconds
		if rates[i] >= math.MaxInt64 {
			return
		}
	}
	d.Ready = true
	d.RX, d.TX = int64(rates[0]), int64(rates[1])
	d.RXPackets, d.TXPackets = rates[2], rates[3]
	d.RXErrors, d.TXErrors = rates[4], rates[5]
	d.RXDrops, d.TXDrops = rates[6], rates[7]
}
