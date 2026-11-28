// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// ClickHound engine: settings, the click loop, and live telemetry for the UI.
// OS access goes through the Platform interface so the loop is testable.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const appName = "ClickHound"
const appVersion = "1.1.0"

type Platform interface {
	Cursor() (x, y int)
	SetCursor(x, y int)
	Click(button string, double bool)
	Screen() (x, y, w, h int)        // virtual desktop bounds (all monitors)
	Button(button string, down bool) // b: l | r | m
	Wheel(delta int)
	StartRecorder(cb func(MEvent)) error
	StopRecorder()
	OwnWindowAt(x, y int) bool // is this point on ClickHound's window?
}

type Settings struct {
	IntervalMs   int    `json:"intervalMs"`
	JitterPct    int    `json:"jitterPct"`    // ± random variation of the interval
	Button       string `json:"button"`       // left | right | middle
	Double       bool   `json:"double"`       // double-click each time
	Mode         string `json:"mode"`         // cursor | fixed
	X            int    `json:"x"`            // fixed position
	Y            int    `json:"y"`            //
	ReturnCursor bool   `json:"returnCursor"` // fixed mode: put the cursor back after clicking
	Limit        int    `json:"limit"`        // 0 = until stopped
	StartDelayS  int    `json:"startDelayS"`  // countdown when started from the window
	FailSafe     bool   `json:"failSafe"`     // stop when cursor hits the top-left corner
	OnTop        bool   `json:"onTop"`
}

const minIntervalMs = 10

func defaultSettings() Settings {
	return Settings{IntervalMs: 1000, Button: "left", Mode: "cursor", StartDelayS: 3, FailSafe: true}
}

func (s *Settings) sanitize() {
	if s.IntervalMs < minIntervalMs {
		s.IntervalMs = minIntervalMs
	}
	if s.IntervalMs > 24*3600*1000 {
		s.IntervalMs = 24 * 3600 * 1000
	}
	s.JitterPct = max(0, min(50, s.JitterPct))
	if s.Button != "right" && s.Button != "middle" {
		s.Button = "left"
	}
	if s.Mode != "fixed" {
		s.Mode = "cursor"
	}
	s.Limit = max(0, s.Limit)
	s.StartDelayS = max(0, min(30, s.StartDelayS))
}

type Engine struct {
	plat Platform
	dir  string
	emit func(js string)

	mu        sync.Mutex
	set       Settings
	running   bool
	countdown int // seconds left before clicking starts (0 = none)
	count     int
	startedAt time.Time
	stopCh    chan struct{}
	lastStop  string
	hotkeyErr string
	onTop     func(bool)

	kind         string // clicker | macro
	label        string
	run, runs    int
	progress     float64
	waitingUntil time.Time
	armed        string // what F6 starts: "" clicker, or macro id
	lastNote     string
	rec          recorder
	macros       *macroStore
}

func NewEngine(plat Platform, dir string, emit func(string)) *Engine {
	e := &Engine{plat: plat, dir: dir, emit: emit, set: defaultSettings(), macros: newMacroStore(dir)}
	if b, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		_ = json.Unmarshal(b, &e.set)
	}
	e.set.sanitize()
	return e
}

func (e *Engine) saveLocked() {
	b, _ := json.MarshalIndent(e.set, "", "  ")
	_ = os.MkdirAll(e.dir, 0o700)
	tmp := filepath.Join(e.dir, "settings.json.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(e.dir, "settings.json"))
	}
}

// ---------- bound methods ----------

func (e *Engine) GetState(string) (any, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sx, sy, sw, sh := e.plat.Screen()
	return map[string]any{
		"version": appVersion, "settings": e.set, "hotkeyErr": e.hotkeyErr,
		"screen": map[string]int{"x": sx, "y": sy, "w": sw, "h": sh}, "minIntervalMs": minIntervalMs,
	}, nil
}

func (e *Engine) SaveSettings(js string) (any, error) {
	var s Settings
	if err := json.Unmarshal([]byte(js), &s); err != nil {
		return nil, err
	}
	s.sanitize()
	e.mu.Lock()
	prevTop := e.set.OnTop
	e.set = s
	e.saveLocked()
	cb := e.onTop
	e.mu.Unlock()
	if cb != nil && prevTop != s.OnTop {
		cb(s.OnTop)
	}
	return s, nil
}

func (e *Engine) Start(fromWindow string) (any, error) { return true, e.start(fromWindow == "window") }
func (e *Engine) Stop(string) (any, error)             { e.stop("Stopped"); return true, nil }
func (e *Engine) Toggle(string) (any, error) {
	e.mu.Lock()
	r, armed := e.running, e.armed
	e.mu.Unlock()
	if r {
		e.stop("Stopped (hotkey)")
		return false, nil
	}
	if armed != "" {
		return true, e.playMacro(armed, "")
	}
	return true, e.start(false)
}

// Capture stores the current cursor position as the fixed click spot.
func (e *Engine) Capture(string) (any, error) {
	x, y := e.plat.Cursor()
	e.mu.Lock()
	e.set.X, e.set.Y, e.set.Mode = x, y, "fixed"
	e.saveLocked()
	s := e.set
	e.mu.Unlock()
	e.emit(fmt.Sprintf("CK.onCaptured(%d,%d)", x, y))
	return s, nil
}

func (e *Engine) start(withDelay bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	if e.set.Mode == "fixed" {
		sx, sy, sw, sh := e.plat.Screen()
		if e.set.X < sx || e.set.Y < sy || e.set.X >= sx+sw || e.set.Y >= sy+sh {
			return errors.New("the fixed spot is off-screen — pick it again")
		}
	}
	if e.rec.on {
		return errors.New("finish recording first")
	}
	e.running, e.count, e.lastStop, e.kind, e.label, e.lastNote = true, 0, "", "clicker", "Clicker", ""
	e.stopCh = make(chan struct{})
	e.countdown = 0
	if withDelay {
		e.countdown = e.set.StartDelayS
	}
	go e.loop(e.set, e.stopCh, e.countdown)
	return nil
}

func (e *Engine) stop(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return
	}
	close(e.stopCh)
	e.running = false
	e.countdown = 0
	e.waitingUntil = time.Time{}
	e.lastStop = reason
}

func (e *Engine) inFailSafeCorner(s Settings) bool {
	if !s.FailSafe {
		return false
	}
	sx, sy, _, _ := e.plat.Screen()
	x, y := e.plat.Cursor()
	if s.Mode == "fixed" && s.X <= sx+2 && s.Y <= sy+2 {
		return false // the target itself is in the corner
	}
	return x <= sx+2 && y <= sy+2
}

func (e *Engine) loop(s Settings, stopCh chan struct{}, delay int) {
	wait := func(d time.Duration) bool { // false if stopped
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-stopCh:
			return false
		case <-t.C:
			return true
		}
	}
	for i := delay; i > 0; i-- {
		e.mu.Lock()
		e.countdown = i
		e.mu.Unlock()
		if !wait(time.Second) {
			return
		}
	}
	e.mu.Lock()
	e.countdown = 0
	e.startedAt = time.Now()
	e.mu.Unlock()

	next := time.Now()
	for {
		if e.inFailSafeCorner(s) {
			e.stop("Fail-safe: cursor hit the top-left corner")
			return
		}
		select {
		case <-stopCh:
			return
		default:
		}
		if s.Mode == "fixed" {
			ox, oy := e.plat.Cursor()
			e.plat.SetCursor(s.X, s.Y)
			e.plat.Click(s.Button, s.Double)
			if s.ReturnCursor {
				e.plat.SetCursor(ox, oy)
			}
		} else {
			e.plat.Click(s.Button, s.Double)
		}
		e.mu.Lock()
		e.count++
		done := s.Limit > 0 && e.count >= s.Limit
		e.mu.Unlock()
		if done {
			e.stop(fmt.Sprintf("Done — %d clicks", s.Limit))
			return
		}
		iv := time.Duration(s.IntervalMs) * time.Millisecond
		if s.JitterPct > 0 {
			j := float64(iv) * float64(s.JitterPct) / 100
			iv += time.Duration((rand.Float64()*2 - 1) * j)
		}
		// Schedule against the previous deadline so timing doesn't drift,
		// but never try to "catch up" after a long stall.
		next = next.Add(iv)
		d := time.Until(next)
		if d < 0 {
			next = time.Now()
			d = 0
		}
		if !wait(d) {
			return
		}
	}
}

// Telemetry pushes cursor position and run status to the UI when they change.
func (e *Engine) Telemetry(stop <-chan struct{}) {
	t := time.NewTicker(33 * time.Millisecond)
	defer t.Stop()
	last := ""
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		x, y := e.plat.Cursor()
		e.mu.Lock()
		el := int64(0)
		if e.running && e.countdown == 0 && !e.startedAt.IsZero() {
			el = time.Since(e.startedAt).Milliseconds() / 100 * 100
		}
		wait := int64(0)
		if !e.waitingUntil.IsZero() {
			wait = time.Until(e.waitingUntil).Milliseconds()/100*100 + 100
		}
		recMs := int64(0)
		if e.rec.on {
			recMs = time.Since(e.rec.start).Milliseconds() / 100 * 100
		}
		recClicks := 0
		for _, ev := range e.rec.events {
			if ev.K == "d" && !ev.own {
				recClicks++
			}
		}
		st := map[string]any{"x": x, "y": y, "running": e.running, "count": e.count, "countdown": e.countdown, "elapsedMs": el, "lastStop": e.lastStop,
			"kind": e.kind, "label": e.label, "run": e.run, "runs": e.runs, "progress": math.Round(e.progress*100) / 100, "waitMs": wait,
			"rec": e.rec.on, "recMs": recMs, "recEvents": len(e.rec.events), "recClicks": recClicks, "note": e.lastNote}
		e.mu.Unlock()
		if n, at := e.soonest(time.Now()); at > 0 {
			st["nextName"], st["nextAt"] = n, at/1000*1000
		}
		b, _ := json.Marshal(st)
		if s := string(b); s != last {
			last = s
			e.emit("CK.onTick(" + s + ")")
		}
	}
}

func (e *Engine) Methods() map[string]func(string) (any, error) {
	return map[string]func(string) (any, error){
		"GetState": e.GetState, "SaveSettings": e.SaveSettings, "Start": e.Start,
		"Stop": e.Stop, "Toggle": e.Toggle, "Capture": e.Capture,
		"RecordStart": e.RecordStart, "RecordStop": e.RecordStop, "SaveRecording": e.SaveRecording,
		"DiscardRecording": e.DiscardRecording, "ListMacros": e.ListMacros, "UpdateMacro": e.UpdateMacro,
		"DeleteMacro": e.DeleteMacro, "Play": e.Play, "Arm": e.Arm, "RecordToggle": e.RecordToggle,
	}
}

func jsq(s string) string { b, _ := json.Marshal(s); return string(b) }

func (e *Engine) Call(name, arg, id string) {
	fn := e.Methods()[name]
	var res any
	var err error
	if fn == nil {
		err = fmt.Errorf("unknown method %s", name)
	} else {
		res, err = fn(arg)
	}
	if err != nil {
		e.emit(fmt.Sprintf("CK.reject(%s,%s)", jsq(id), jsq(err.Error())))
		return
	}
	b, _ := json.Marshal(res)
	e.emit(fmt.Sprintf("CK.resolve(%s,%s)", jsq(id), b))
}

// RecordToggle is the F9 hotkey: start recording, or stop and leave the
// result pending so the window can ask for a name.
func (e *Engine) RecordToggle(string) (any, error) {
	e.mu.Lock()
	on := e.rec.on
	e.mu.Unlock()
	if on {
		sum, err := e.RecordStop("")
		if err == nil {
			b, _ := json.Marshal(sum)
			e.emit("CK.onRecorded(" + string(b) + ")")
		}
		return sum, err
	}
	r, err := e.RecordStart("")
	if err != nil {
		e.emit("CK.onError(" + jsq(err.Error()) + ")")
	}
	return r, err
}
