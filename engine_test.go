// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type tp struct {
	mu     sync.Mutex
	x, y   int
	clicks []string
	sets   [][2]int
	rec    func(MEvent)
}

func (p *tp) Cursor() (int, int)           { p.mu.Lock(); defer p.mu.Unlock(); return p.x, p.y }
func (p *tp) SetCursor(x, y int)           { p.mu.Lock(); p.sets = append(p.sets, [2]int{x, y}); p.mu.Unlock() }
func (p *tp) Screen() (int, int, int, int) { return 0, 0, 1920, 1080 }
func (p *tp) Click(b string, d bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d {
		b += "x2"
	}
	p.clicks = append(p.clicks, b)
}
func (p *tp) Button(b string, d bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := "u"
	if d {
		k = "d"
	}
	p.clicks = append(p.clicks, k+b)
}
func (p *tp) Wheel(d int)                         { p.mu.Lock(); p.clicks = append(p.clicks, "w"); p.mu.Unlock() }
func (p *tp) OwnWindowAt(x, y int) bool           { return x >= 1500 && y >= 900 } // pretend our window lives there
func (p *tp) StartRecorder(cb func(MEvent)) error { p.mu.Lock(); p.rec = cb; p.mu.Unlock(); return nil }
func (p *tp) StopRecorder()                       { p.mu.Lock(); p.rec = nil; p.mu.Unlock() }
func (p *tp) feed(ev MEvent) {
	p.mu.Lock()
	cb := p.rec
	p.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}
func (p *tp) n() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.clicks) }

func eng(t *testing.T, p *tp, js string) *Engine {
	e := NewEngine(p, t.TempDir(), func(string) {})
	if _, err := e.SaveSettings(js); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestLimitAndTiming(t *testing.T) {
	p := &tp{x: 500, y: 500}
	e := eng(t, p, `{"intervalMs":20,"button":"right","limit":10}`)
	t0 := time.Now()
	e.Start("")
	for i := 0; i < 200 && e.running; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	el := time.Since(t0)
	if p.n() != 10 || p.clicks[0] != "right" {
		t.Fatalf("clicks=%v", p.clicks)
	}
	if el < 170*time.Millisecond || el > 400*time.Millisecond {
		t.Fatalf("10 clicks @20ms took %v", el)
	}
	if !strings.Contains(e.lastStop, "Done") {
		t.Fatal(e.lastStop)
	}
}

func TestStopAndToggle(t *testing.T) {
	p := &tp{x: 500, y: 500}
	e := eng(t, p, `{"intervalMs":10,"double":true}`)
	e.Toggle("")
	time.Sleep(60 * time.Millisecond)
	e.Toggle("")
	n := p.n()
	time.Sleep(50 * time.Millisecond)
	if n == 0 || p.n() != n || p.clicks[0] != "leftx2" {
		t.Fatalf("n=%d after=%d %v", n, p.n(), p.clicks)
	}
}

func TestFailSafeAndFixed(t *testing.T) {
	p := &tp{x: 800, y: 600}
	e := eng(t, p, `{"intervalMs":10,"mode":"fixed","x":100,"y":200,"returnCursor":true,"failSafe":true}`)
	e.Start("")
	time.Sleep(40 * time.Millisecond)
	p.mu.Lock()
	if len(p.sets) < 2 || p.sets[0] != [2]int{100, 200} || p.sets[1] != [2]int{800, 600} {
		t.Fatalf("sets %v", p.sets)
	}
	p.x, p.y = 0, 0
	p.mu.Unlock()
	time.Sleep(40 * time.Millisecond)
	if e.running || !strings.Contains(e.lastStop, "Fail-safe") {
		t.Fatalf("running=%v %s", e.running, e.lastStop)
	}
	// off-screen fixed spot is rejected
	e2 := eng(t, p, `{"mode":"fixed","x":5000,"y":10}`)
	if _, err := e2.Start(""); err == nil {
		t.Fatal("expected off-screen error")
	}
}

func TestSanitizeAndDelay(t *testing.T) {
	p := &tp{x: 9, y: 9}
	e := eng(t, p, `{"intervalMs":1,"jitterPct":99,"button":"bogus","startDelayS":1}`)
	if e.set.IntervalMs != minIntervalMs || e.set.JitterPct != 50 || e.set.Button != "left" {
		t.Fatalf("%+v", e.set)
	}
	e.Start("window")
	time.Sleep(300 * time.Millisecond)
	if p.n() != 0 || e.countdown != 1 {
		t.Fatalf("clicked during countdown: %d cd=%d", p.n(), e.countdown)
	}
	e.Stop("")
}
