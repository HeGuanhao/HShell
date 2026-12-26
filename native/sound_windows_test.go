package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"golang.org/x/sys/windows"
)

func TestSoundSettings(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "settings.json")
	// The old encrypted document did not have a Sound key.
	old := map[string]any{"Font": 19, "Theme": 3, "Scrollback": 2000, "Interval": 10}
	if err := profiles.WriteConfig(file, old); err != nil {
		t.Fatal(err)
	}
	p, err := readPrefs(root)
	if err != nil || p.Sound != defaultSounds() || p.Font != 19 || p.Theme != 3 || p.Scrollback != 2000 || p.Interval != 10 {
		t.Fatal("missing old preferences", p, err)
	}
	p.Sound = soundPrefs{Muted: true, Volume: 70, MinSeconds: 30, Copy: true}
	if err = profiles.WriteConfig(file, p); err != nil {
		t.Fatal(err)
	}
	if got, err := readPrefs(root); err != nil || got != p {
		t.Fatal("lost sound choices", got, err)
	}
	raw, err := os.ReadFile(file)
	if err != nil || bytes.Contains(raw, []byte("Muted")) || bytes.Contains(raw, []byte("MinSeconds")) {
		t.Fatal("plain preferences", err)
	}
	p.Sound.Volume, p.Sound.MinSeconds = -1, 86400
	p.Sound.normalize()
	if p.Sound.Volume != 35 || p.Sound.MinSeconds != 0 || !p.Sound.Muted || !p.Sound.Copy {
		t.Fatal("invalid sound normalization", p.Sound)
	}
}

func TestSoundWaves(t *testing.T) {
	dir := os.Getenv("HSHELL_SOUND_DIR")
	if dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for c := soundDone; c < cueCount; c++ {
		var lastPeak int
		for _, v := range []int{0, 10, 35, 100} {
			w := soundRequest{cue: c, volume: v}.wave()
			le := binary.LittleEndian
			if len(w) < 1000 || len(w) > 16<<10 || string(w[:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " || string(w[36:40]) != "data" ||
				int(le.Uint32(w[4:])) != len(w)-8 || le.Uint32(w[16:]) != 16 || le.Uint16(w[20:]) != 1 || le.Uint16(w[22:]) != 1 || le.Uint32(w[24:]) != waveRate || le.Uint32(w[28:]) != waveRate*2 ||
				le.Uint16(w[32:]) != 2 || le.Uint16(w[34:]) != 16 || int(le.Uint32(w[40:])) != len(w)-44 {
				t.Fatalf("cue %v: malformed WAVE", c)
			}
			peak := 0
			for i := 44; i < len(w); i += 2 {
				val := abs(int(int16(le.Uint16(w[i:]))))
				peak = max(peak, val)
				if (i == 44 || i == len(w)-2) && val != 0 {
					t.Fatal("audible edge", c, val)
				}
			}
			if peak >= 32767 || (v == 0 && peak != 0) || (v != 0 && peak <= lastPeak) {
				t.Fatal("invalid gain", c, v, peak)
			}
			lastPeak = peak
			if v == 35 {
				t.Logf("%s: %.0f ms, %d B, peak %.1f%%", soundLabels[c].id, float64(len(w)-44)*500/waveRate, len(w), float64(peak)*100/32767)
				if dir != "" {
					if err := os.WriteFile(filepath.Join(dir, soundLabels[c].id+".wav"), w, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
}

func TestSoundBatch(t *testing.T) {
	start := time.Now()
	for _, tt := range []struct {
		end  string
		want soundCue
	}{
		{"done", soundDone}, {"unknown", soundProblem}, {"failed", soundProblem}, {"cleanup", soundProblem}, {"paused", noSound}, {"cancelled", noSound},
	} {
		var b soundBatch
		b.record("queued", true, start)
		b.record("queued", true, start.Add(time.Millisecond))
		b.record("running", true, start)
		b.record(tt.end, true, start.Add(2*time.Second))
		if b.result(0) != noSound || !b.due.IsZero() {
			t.Fatal("announced before queue drained", tt)
		}
		b.record("done", false, start.Add(2999*time.Millisecond))
		if b.result(0) != tt.want {
			t.Fatal("wrong batch result", tt)
		}
		if b.result(3) == soundDone {
			t.Fatal("quiet interval counted as transfer time")
		}
		if tt.want == soundProblem && b.result(300) != soundProblem {
			t.Fatal("threshold hid a failure")
		}
		b.record("queued", false, start.Add(3*time.Second))
		if b.result(0) != noSound {
			t.Fatal("previous timer was not disarmed")
		}
		b.record("done", false, start.Add(3*time.Second))
		if b.result(3) != tt.want {
			t.Fatal("threshold boundary", tt)
		}
	}
	var recovered soundBatch
	recovered.record("done", false, start)
	if recovered.result(0) != noSound {
		t.Fatal("stale result")
	}
}

func TestSoundLimits(t *testing.T) {
	var s notificationSounds
	start := time.Now()
	for _, tt := range []struct {
		cue soundCue
		gap time.Duration
	}{
		{soundCopy, 250 * time.Millisecond}, {soundBell, 3 * time.Second}, {soundLost, 2 * time.Second}, {soundOnline, 2 * time.Second}, {soundRestored, 2 * time.Second},
	} {
		if s.throttled(tt.cue, start) || !s.throttled(tt.cue, start.Add(tt.gap-1)) || s.throttled(tt.cue, start.Add(tt.gap)) {
			t.Fatal(tt)
		}
	}
	d := desktop{prefs: defaultPrefs()}
	d.prefs.Sound.Muted = true
	d.sounds.player.play = func(soundRequest) { t.Error("muted playback") }
	if n := testing.AllocsPerRun(1000, func() { d.notify(soundDone); d.notify(soundBell); d.transferSound("running") }); n != 0 {
		t.Fatal("muted notifications allocate", n)
	}
	if d.sounds.last != [cueCount]time.Time{} {
		t.Fatal("muted sound used throttle budget")
	}
}

func waitAudio(t *testing.T, p *soundPlayer) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		idle := !p.running && p.next.cue == noSound
		p.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(until) {
			t.Fatal("audio worker did not exit")
		}
		runtime.Gosched()
	}
}

func TestSoundPlayerBounded(t *testing.T) {
	for _, mute := range []bool{false, true} {
		started, release := make(chan struct{}), make(chan struct{})
		var got []soundCue
		p := soundPlayer{play: func(r soundRequest) {
			got = append(got, r.cue)
			if len(got) == 1 {
				close(started)
				<-release
			}
		}}
		p.submit(soundRequest{cue: soundCopy, volume: 35})
		<-started
		p.submit(soundRequest{cue: soundProblem, volume: 35})
		for range 100000 {
			p.submit(soundRequest{cue: soundBell, volume: 35})
		}
		if mute {
			p.clear()
		}
		close(release)
		waitAudio(t, &p)
		if (mute && len(got) != 1) || (!mute && (len(got) != 2 || got[1] != soundProblem)) {
			t.Fatal("pending alerts", got)
		}
	}
}

func TestSoundSilentWinMM(t *testing.T) {
	if os.Getenv("HSHELL_SILENT_AUDIO_TEST") != "1" {
		t.Skip("opt in to silent audio device test")
	}
	silent := soundRequest{cue: soundCopy}.wave()
	if !playWave(silent) {
		t.Skip("no accessible WinMM output device")
	}
	// Exercise the normal worker and renderer, replacing only the final
	// sample data with silence before it reaches the actual device.
	played := make(chan bool, 1)
	p := soundPlayer{play: func(r soundRequest) {
		w := r.wave()
		clear(w[44:])
		played <- playWave(w)
	}}
	once := func(c soundCue) {
		t.Helper()
		p.submit(soundRequest{cue: c, volume: 35})
		select {
		case ok := <-played:
			if !ok {
				t.Fatal("silent PlaySoundW failed", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("audio timeout", c)
		}
		waitAudio(t, &p)
	}
	once(soundDone)
	runtime.GC()
	before := readFootprint()
	start := time.Now()
	cpu := processCPU(t, windows.CurrentProcess())
	for i := range 40 {
		once(soundDone + soundCue(i%int(cueCount-1)))
	}
	used := processCPU(t, windows.CurrentProcess()) - cpu
	elapsed := time.Since(start)
	runtime.GC()
	after := readFootprint()
	t.Logf("40 silent PlaySound calls, cpu=%v elapsed=%v: before %s after %s", used, elapsed, before, after)
	if after.goroutines > before.goroutines+1 {
		t.Fatal("worker still running")
	}
	if after.handles > before.handles+12 || after.gdi > before.gdi+2 || after.objects > before.objects+2 {
		t.Fatal("audio resources grew")
	}
}

func BenchmarkSoundWave(b *testing.B) {
	r := soundRequest{cue: soundDone, volume: 35}
	b.ReportAllocs()
	for b.Loop() {
		_ = r.wave()
	}
}

func BenchmarkSoundMuted(b *testing.B) {
	d := desktop{prefs: defaultPrefs()}
	d.prefs.Sound.Muted = true
	b.ReportAllocs()
	for b.Loop() {
		d.notify(soundDone)
	}
}
