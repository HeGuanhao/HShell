package main

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/lxn/win"
)

// A cross-thread send can run a Go callback inside PeekMessageW, before
// USER32 copies the posted message into the caller's buffer.
func TestReentrantPeekMessage(t *testing.T) {
	z := newStudio(t)
	const probe = win.WM_KEYDOWN
	const marker = 0x190f
	var called bool
	z.post(func() {
		growMessageStack(64)
		called = true
		win.PostMessage(z.hwnd, probe, marker, 0)
	})
	hwnd := z.hwnd
	sent := make(chan uintptr, 1)
	go func() {
		ok, _, _ := user.NewProc("SendNotifyMessageW").Call(uintptr(hwnd), wmWork, 0, 0)
		sent <- ok
	}()
	if <-sent == 0 {
		t.Fatal("cross-thread notification failed")
	}
	var local byte
	before := uintptr(unsafe.Pointer(&local))
	msg := &z.message
	// Force the priority keyboard peek even though one work item is pending.
	msg.Message = wmWork
	if ok := z.nextMessage(); !called || ok != 1 {
		t.Fatalf("missing callback or message: %t %d", called, ok)
	}
	t.Logf("stack moved during callback: %t", before != uintptr(unsafe.Pointer(&local)))
	if msg.Message != probe || msg.WParam != marker || msg.HWnd != z.hwnd {
		t.Fatalf("message lost after callback: id=%d wParam=%d", msg.Message, msg.WParam)
	}
}

func growMessageStack(depth int) {
	var page [4096]byte
	page[depth] = byte(depth)
	if depth > 0 {
		growMessageStack(depth - 1)
	}
	runtime.KeepAlive(&page)
}

func TestPostedMessageDuringContinuousWork(t *testing.T) {
	z := newStudio(t)
	// A busy SSH stream keeps queuing continuations, while timers or paints
	// remain available. A posted command (e.g. tray or close) must get a turn.
	const command = wmWork + 90
	if win.PostMessage(z.hwnd, command, 0, 0) == 0 {
		t.Fatal("post command")
	}
	for range 40 {
		if len(z.work) == 0 {
			z.post(func() {})
		}
		if win.PostMessage(z.hwnd, win.WM_TIMER, drawTimer, 0) == 0 || z.nextMessage() <= 0 {
			t.Fatal("message loop stopped")
		}
		if z.message.Message == command {
			return
		}
		if z.message.Message == wmWork {
			win.DispatchMessage(&z.message)
		}
	}
	t.Fatal("posted command starved by priority messages")
}
