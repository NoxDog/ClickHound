//go:build !windows

// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// Development harness: simulated mouse, UI served over HTTP.

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"sync"
	"time"
)

type fakePlatform struct {
	mu      sync.Mutex
	x, y    int
	clicks  int
	t0      time.Time
	recStop chan bool
}

func (f *fakePlatform) Cursor() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := time.Since(f.t0).Seconds()
	return 960 + int(400*math.Sin(t/2)), 540 + int(250*math.Cos(t/3))
}
func (f *fakePlatform) SetCursor(x, y int)           {}
func (f *fakePlatform) Click(string, bool)           { f.mu.Lock(); f.clicks++; f.mu.Unlock() }
func (f *fakePlatform) Screen() (int, int, int, int) { return 0, 0, 2560, 1440 }
func (f *fakePlatform) Button(string, bool)          {}
func (f *fakePlatform) Wheel(int)                    {}
func (f *fakePlatform) OwnWindowAt(x, y int) bool    { return false }
func (f *fakePlatform) StopRecorder() {
	f.mu.Lock()
	if f.recStop != nil {
		close(f.recStop)
		f.recStop = nil
	}
	f.mu.Unlock()
}
func (f *fakePlatform) StartRecorder(cb func(MEvent)) error {
	f.mu.Lock()
	f.recStop = make(chan bool)
	stop := f.recStop
	f.mu.Unlock()
	go func() { // synthetic input: a mouse wandering around, clicking now and then
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
			}
			x, y := f.Cursor()
			cb(MEvent{K: "m", X: x, Y: y})
			if i%60 == 30 {
				cb(MEvent{K: "d", B: "l", X: x, Y: y})
				cb(MEvent{K: "u", B: "l", X: x, Y: y})
			}
		}
	}()
	return nil
}

func dataDir() string { return os.TempDir() + "/" + appName }

func main() {
	var mu sync.Mutex
	clients := map[chan string]bool{}
	emit := func(js string) {
		mu.Lock()
		defer mu.Unlock()
		for c := range clients {
			select {
			case c <- js:
			default:
			}
		}
	}
	dir := dataDir()
	if d := os.Getenv("CH_DIR"); d != "" {
		dir = d
	}
	eng := NewEngine(&fakePlatform{t0: time.Now()}, dir, emit)
	eng.hotkeyErr = os.Getenv("CH_HOTKEY_ERR")
	go eng.Telemetry(make(chan struct{}))
	go eng.Scheduler(make(chan struct{}))
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "ui/index.html") })
	http.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		c := make(chan string, 1024)
		mu.Lock()
		clients[c] = true
		mu.Unlock()
		defer func() { mu.Lock(); delete(clients, c); mu.Unlock() }()
		fl := w.(http.Flusher)
		fmt.Fprint(w, ": hi\n\n")
		fl.Flush()
		for {
			select {
			case js := <-c:
				b, _ := json.Marshal(js)
				fmt.Fprintf(w, "data: %s\n\n", b)
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	http.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Arg, ID string }
		json.NewDecoder(r.Body).Decode(&in)
		go eng.Call(in.Name, in.Arg, in.ID)
		w.WriteHeader(204)
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:8766", nil))
}
