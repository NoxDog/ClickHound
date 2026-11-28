//go:build windows

// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procSetCursorPos     = user32.NewProc("SetCursorPos")
	procSendInput        = user32.NewProc("SendInput")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procRegisterHotKey   = user32.NewProc("RegisterHotKey")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procSetWindowsHookEx = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHk  = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx   = user32.NewProc("CallNextHookEx")
	procPostThreadMsg    = user32.NewProc("PostThreadMessageW")
	procWindowFromPoint  = user32.NewProc("WindowFromPoint")
	procGetAncestor      = user32.NewProc("GetAncestor")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGetCurThreadId   = kernel32.NewProc("GetCurrentThreadId")
	procGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	dwmapi               = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetWindowAttr = dwmapi.NewProc("DwmSetWindowAttribute")
)

type winPlatform struct{}

var ownHwnd uintptr // ClickHound's main window, set at startup

type point struct{ X, Y int32 }

func (winPlatform) Cursor() (int, int) {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

func (winPlatform) SetCursor(x, y int) { procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y))) }

// INPUT{type=MOUSE, MOUSEINPUT}; 40 bytes on amd64.
type mouseInput struct {
	typ       uint32
	_         uint32 // the INPUT union is 8-byte aligned on amd64
	dx, dy    int32
	mouseData uint32
	flags     uint32
	time      uint32
	extra     uintptr
}

func init() {
	if unsafe.Sizeof(mouseInput{}) != 40 || unsafe.Offsetof(mouseInput{}.dx) != 8 {
		panic("INPUT layout mismatch")
	}
}

func (winPlatform) Click(button string, double bool) {
	down, up := uint32(0x0002), uint32(0x0004) // left
	switch button {
	case "right":
		down, up = 0x0008, 0x0010
	case "middle":
		down, up = 0x0020, 0x0040
	}
	n := 1
	if double {
		n = 2
	}
	in := make([]mouseInput, 0, 4)
	for i := 0; i < n; i++ {
		in = append(in, mouseInput{flags: down}, mouseInput{flags: up})
	}
	procSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
}

func (winPlatform) Button(button string, down bool) {
	var f uint32
	switch button {
	case "r":
		f = 0x0008
	case "m":
		f = 0x0020
	default:
		f = 0x0002
	}
	if !down {
		f <<= 1 // each *UP flag is the DOWN flag shifted left once
	}
	in := mouseInput{flags: f}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func (winPlatform) Wheel(delta int) {
	in := mouseInput{flags: 0x0800, mouseData: uint32(int32(delta))}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func (winPlatform) OwnWindowAt(x, y int) bool {
	if ownHwnd == 0 {
		return false
	}
	// WindowFromPoint takes a POINT by value: packed into one register on amd64.
	pt := uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32
	h, _, _ := procWindowFromPoint.Call(pt)
	if h == 0 {
		return false
	}
	root, _, _ := procGetAncestor.Call(h, 2) // GA_ROOT
	return root == ownHwnd
}

// ---- recording: WH_MOUSE_LL hook on its own thread with a message loop ----

type msllHook struct {
	pt        point
	mouseData uint32
	flags     uint32
	time      uint32
	extra     uintptr
}

var (
	hookMu     sync.Mutex
	hookCB     func(MEvent)
	hookThread uintptr
	hookCh     = make(chan MEvent, 8192)
	hookDone   chan struct{}
	hookProc   = syscall.NewCallback(llMouseProc) // created once; callbacks are a finite resource
)

func llMouseProc(nCode int32, wParam, lParam uintptr) uintptr {
	if nCode >= 0 {
		h := (*msllHook)(unsafe.Pointer(lParam))
		if h.flags&0x1 == 0 { // ignore injected input (our own playback/clicks)
			ev := MEvent{X: int(h.pt.X), Y: int(h.pt.Y)}
			ok := true
			switch wParam {
			case 0x0200:
				ev.K = "m"
			case 0x0201, 0x0202:
				ev.K, ev.B = map[uintptr]string{0x201: "d", 0x202: "u"}[wParam], "l"
			case 0x0204, 0x0205:
				ev.K, ev.B = map[uintptr]string{0x204: "d", 0x205: "u"}[wParam], "r"
			case 0x0207, 0x0208:
				ev.K, ev.B = map[uintptr]string{0x207: "d", 0x208: "u"}[wParam], "m"
			case 0x020A:
				ev.K, ev.D = "w", int(int16(h.mouseData>>16))
			default:
				ok = false
			}
			if ok {
				select { // hand off in order; never block the hook (Windows drops slow hooks)
				case hookCh <- ev:
				default:
				}
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return r
}

func (winPlatform) StartRecorder(cb func(MEvent)) error {
	hookMu.Lock()
	if hookThread != 0 {
		hookMu.Unlock()
		return nil
	}
	hookCB = cb
	hookMu.Unlock()
	for len(hookCh) > 0 { // drop anything left over from a previous session
		<-hookCh
	}
	done := make(chan struct{})
	go func() { // single consumer keeps events in order
		for {
			select {
			case ev := <-hookCh:
				cb(ev)
			case <-done:
				for len(hookCh) > 0 {
					cb(<-hookCh)
				}
				return
			}
		}
	}()
	hookMu.Lock()
	hookDone = done
	hookMu.Unlock()
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		mod, _, _ := procGetModuleHandle.Call(0)
		hk, _, err := procSetWindowsHookEx.Call(14, hookProc, mod, 0) // WH_MOUSE_LL
		if hk == 0 {
			hookMu.Lock()
			if hookDone != nil {
				close(hookDone)
				hookDone = nil
			}
			hookMu.Unlock()
			errc <- err
			return
		}
		tid, _, _ := procGetCurThreadId.Call()
		hookMu.Lock()
		hookThread = tid
		hookMu.Unlock()
		errc <- nil
		var m [48]byte
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m[0])), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
		}
		procUnhookWindowsHk.Call(hk)
	}()
	return <-errc
}

func (winPlatform) StopRecorder() {
	hookMu.Lock()
	tid, done := hookThread, hookDone
	hookThread, hookDone, hookCB = 0, nil, nil
	hookMu.Unlock()
	if tid != 0 {
		procPostThreadMsg.Call(tid, 0x0012, 0, 0) // WM_QUIT
	}
	if done != nil {
		close(done)
	}
}

func (winPlatform) Screen() (int, int, int, int) {
	m := func(i int) int { r, _, _ := procGetSystemMetrics.Call(uintptr(i)); return int(int32(r)) }
	return m(76), m(77), m(78), m(79) // SM_X/YVIRTUALSCREEN, SM_CX/CYVIRTUALSCREEN
}

// startHotkeys registers system-wide F6 (start/stop) and F8 (capture spot)
// on a dedicated OS thread with its own message loop.
func startHotkeys(onToggle, onCapture, onRecord func()) error {
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		const modNoRepeat = 0x4000
		var failed []string
		if r, _, _ := procRegisterHotKey.Call(0, 1, modNoRepeat, 0x75); r == 0 {
			failed = append(failed, "F6")
		}
		if r, _, _ := procRegisterHotKey.Call(0, 2, modNoRepeat, 0x77); r == 0 {
			failed = append(failed, "F8")
		}
		if r, _, _ := procRegisterHotKey.Call(0, 3, modNoRepeat, 0x78); r == 0 {
			failed = append(failed, "F9")
		}
		if len(failed) > 0 {
			errc <- fmt.Errorf("%v already used by another program", failed)
		} else {
			errc <- nil
		}
		type msg struct {
			hwnd    uintptr
			message uint32
			wParam  uintptr
			lParam  uintptr
			time    uint32
			pt      point
			private uint32
		}
		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			if m.message == 0x0312 { // WM_HOTKEY
				switch m.wParam {
				case 1:
					go onToggle()
				case 2:
					go onCapture()
				case 3:
					go onRecord()
				}
			}
		}
	}()
	return <-errc
}

func setTopmost(hwnd uintptr, on bool) {
	after := ^uintptr(1) // HWND_NOTOPMOST (-2)
	if on {
		after = ^uintptr(0) // HWND_TOPMOST (-1)
	}
	procSetWindowPos.Call(hwnd, after, 0, 0, 0, 0, 0x0001|0x0002|0x0010) // NOSIZE|NOMOVE|NOACTIVATE
}

func styleTitleBar(hwnd uintptr) {
	if procDwmSetWindowAttr.Find() != nil {
		return
	}
	on := int32(1)
	procDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4)
	caption := uint32(0x00201409)
	procDwmSetWindowAttr.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	text := uint32(0x00F0E6C8)
	procDwmSetWindowAttr.Call(hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)
}

func fatal(msg string) {
	t, _ := syscall.UTF16PtrFromString(appName)
	m, _ := syscall.UTF16PtrFromString(msg)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
	os.Exit(1)
}

func dataDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, appName)
}
