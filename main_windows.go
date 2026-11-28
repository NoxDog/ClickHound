//go:build windows

// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	_ "embed"
	"os"
	"path/filepath"

	webview2 "github.com/jchv/go-webview2"
)

//go:embed ui/index.html
var indexHTML string

func main() {
	dir := dataDir()
	_ = os.MkdirAll(dir, 0o700)

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(dir, "webview"),
		WindowOptions: webview2.WindowOptions{
			Title: appName, Width: 560, Height: 860, IconId: 1, Center: true,
		},
	})
	if w == nil {
		fatal("ClickHound needs the Microsoft Edge WebView2 Runtime.\n\nIt ships with Windows 10/11; if it's missing, install it from:\nhttps://developer.microsoft.com/microsoft-edge/webview2/")
	}
	defer w.Destroy()
	hwnd := uintptr(w.Window())
	ownHwnd = hwnd
	styleTitleBar(hwnd)
	w.SetSize(460, 600, webview2.HintMin)
	w.SetSize(560, 860, webview2.HintNone)

	eng := NewEngine(winPlatform{}, dir, func(js string) { w.Dispatch(func() { w.Eval(js) }) })
	eng.onTop = func(on bool) { w.Dispatch(func() { setTopmost(hwnd, on) }) }
	if eng.set.OnTop {
		setTopmost(hwnd, true)
	}
	if err := startHotkeys(func() { eng.Toggle("") }, func() { eng.Capture("") }, func() { eng.RecordToggle("") }); err != nil {
		eng.hotkeyErr = err.Error()
	}
	_ = w.Bind("ck_call", func(name, arg, id string) { go eng.Call(name, arg, id) })
	stop := make(chan struct{})
	go eng.Telemetry(stop)
	go eng.Scheduler(stop)
	w.SetHtml(indexHTML)
	w.Run()
	close(stop)
	eng.stop("")
	winPlatform{}.StopRecorder()
}
