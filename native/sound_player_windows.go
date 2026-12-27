package main

import (
	"encoding/binary"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The player only receives an event ID and a gain. It has no access to SSH
// output, file names or clipboard text. PlaySound holds the PCM buffer for
// just one synchronous call on a worker, never on the message thread.
type soundRequest struct {
	cue     soundCue
	volume  int
	preview bool
}

type soundPlayer struct {
	play    func(soundRequest)
	mu      sync.Mutex
	running bool
	next    soundRequest
}

// Keep at most one pending sound. A flurry of clicks or terminal bells
// must not bury a transfer result, nor leave a backlog after mute.
func (p *soundPlayer) submit(r soundRequest) {
	if p.play == nil || r.volume <= 0 || r.cue == noSound {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.preview || (!p.next.preview && r.cue.priority() >= p.next.cue.priority()) {
		p.next = r
	}
	if !p.running {
		p.running = true
		go p.drain()
	}
}

func (p *soundPlayer) clear() {
	p.mu.Lock()
	p.next = soundRequest{}
	p.mu.Unlock()
}

func (p *soundPlayer) drain() {
	for {
		p.mu.Lock()
		r := p.next
		p.next = soundRequest{}
		if r.cue == noSound {
			p.running = false
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		p.play(r)
	}
}

var playSoundW = windows.NewLazySystemDLL("winmm.dll").NewProc("PlaySoundW")

func playWave(wav []byte) bool {
	if len(wav) < 46 || playSoundW.Find() != nil {
		return false
	}
	const sndMemory, sndNoDefault, sndSync = 0x4, 0x2, 0
	ok, _, _ := playSoundW.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndNoDefault|sndSync)
	runtime.KeepAlive(wav)
	return ok != 0
}

// Short, original UI tones. The rounded attack and the fade to zero at both
// ends prevent clicks. Gain is applied to samples, never to a Windows device.
type chime struct {
	startMS, lengthMS int
	hz, gain          float64
}

var chimes = [...][]chime{
	soundDone:     {{0, 156, 587, .78}, {111, 216, 880, .72}},
	soundProblem:  {{0, 155, 494, .78}, {129, 194, 349, .82}},
	soundLost:     {{0, 278, 330, .87}},
	soundOnline:   {{0, 168, 740, .60}},
	soundRestored: {{0, 102, 554, .55}, {83, 162, 740, .60}},
	soundCopy:     {{0, 49, 1050, .33}},
	soundBell:     {{0, 212, 784, .62}},
	soundWait:     {{0, 124, 660, .56}, {84, 160, 988, .48}},
}

const waveRate = 22050

func (r soundRequest) wave() []byte {
	tones := chimes[r.cue]
	n := 0
	for _, t := range tones {
		n = max(n, (t.startMS+t.lengthMS)*waveRate/1000)
	}
	w := make([]byte, 44+2*n)
	copy(w, "RIFF")
	binary.LittleEndian.PutUint32(w[4:], uint32(len(w)-8))
	copy(w[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(w[16:], 16)
	binary.LittleEndian.PutUint16(w[20:], 1) // PCM
	binary.LittleEndian.PutUint16(w[22:], 1) // mono
	binary.LittleEndian.PutUint32(w[24:], waveRate)
	binary.LittleEndian.PutUint32(w[28:], waveRate*2)
	binary.LittleEndian.PutUint16(w[32:], 2)
	binary.LittleEndian.PutUint16(w[34:], 16)
	copy(w[36:], "data")
	binary.LittleEndian.PutUint32(w[40:], uint32(2*n))
	for _, t := range tones {
		start := t.startMS * waveRate / 1000
		count := (t.startMS+t.lengthMS)*waveRate/1000 - start
		scale := float64(clamp(r.volume, 0, 100)) * 248 * t.gain
		step := 2 * math.Pi * t.hz / waveRate
		for i := range count {
			pos := float64(i) / float64(count-1)
			attack := min(1.0, float64(i)/(waveRate*.006))
			env := attack * (2 - attack) * (1 - pos) * (1 - pos) * (1 - pos)
			s, c := math.Sincos(float64(i) * step)
			sample := scale * env * s * (1 + .32*c*(1-pos))
			at := w[44+2*(start+i):]
			prev := int16(binary.LittleEndian.Uint16(at))
			binary.LittleEndian.PutUint16(at, uint16(int16(clamp(int(prev)+int(sample), -32768, 32767))))
		}
	}
	return w
}
