// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// Recorded mouse macros: recording, named library on disk, playback with
// repeat options, and a scheduler (once / daily / every N minutes).

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// MEvent is one recorded input. T is ms from the start of the recording.
// K: m=move d=button down u=button up w=wheel. B: l r m.
type MEvent struct {
	T   int64  `json:"t"`
	K   string `json:"k"`
	X   int    `json:"x"`
	Y   int    `json:"y"`
	B   string `json:"b,omitempty"`
	D   int    `json:"d,omitempty"`
	own bool   // landed on ClickHound's own window (trimmed, not saved)
}

type Schedule struct {
	Mode     string `json:"mode"`     // off | once | daily | every
	At       string `json:"at"`       // once: "2006-01-02T15:04"; daily: "15:04"
	Days     []bool `json:"days"`     // daily: Sun..Sat
	EveryMin int    `json:"everyMin"` // every: minutes between runs
	Since    int64  `json:"since"`    // every: when the schedule was (re)armed, unix ms
}

type Macro struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Created    int64    `json:"created"`
	DurationMs int64    `json:"durationMs"`
	Clicks     int      `json:"clicks"`
	Runs       int      `json:"runs"`  // 0 = until stopped
	GapMs      int      `json:"gapMs"` // wait between plays
	Speed      float64  `json:"speed"`
	StopOnMove bool     `json:"stopOnMove"`
	Sched      Schedule `json:"sched"`
	LastRun    int64    `json:"lastRun"`
	Events     []MEvent `json:"events,omitempty"`
}

// MacroMeta is what the UI sees (no event list).
type MacroMeta struct {
	Macro
	NextRun int64  `json:"nextRun"` // unix ms, 0 = none
	Events  []bool `json:"events,omitempty"`
	Count   int    `json:"eventCount"`
}

type macroStore struct {
	dir string
	mu  sync.Mutex
	m   map[string]*Macro
}

var macroIDRe = regexp.MustCompile(`^[a-z0-9]{1,40}$`)

func newMacroStore(dir string) *macroStore {
	s := &macroStore{dir: filepath.Join(dir, "macros"), m: map[string]*Macro{}}
	_ = os.MkdirAll(s.dir, 0o700)
	ents, _ := os.ReadDir(s.dir)
	for _, en := range ents {
		if !strings.HasSuffix(en.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, en.Name()))
		if err != nil {
			continue
		}
		var mc Macro
		if json.Unmarshal(b, &mc) == nil && macroIDRe.MatchString(mc.ID) {
			mc.sanitize()
			s.m[mc.ID] = &mc
		}
	}
	return s
}

func (m *Macro) sanitize() {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		m.Name = "Untitled recording"
	}
	if len([]rune(m.Name)) > 60 {
		m.Name = string([]rune(m.Name)[:60])
	}
	m.Runs = max(0, min(100000, m.Runs))
	m.GapMs = max(0, min(24*3600*1000, m.GapMs))
	if m.Speed <= 0 {
		m.Speed = 1
	}
	m.Speed = math.Max(0.25, math.Min(8, m.Speed))
	switch m.Sched.Mode {
	case "once", "daily", "every":
	default:
		m.Sched.Mode = "off"
	}
	if len(m.Sched.Days) != 7 {
		m.Sched.Days = []bool{true, true, true, true, true, true, true}
	}
	m.Sched.EveryMin = max(1, min(7*24*60, m.Sched.EveryMin))
}

func (s *macroStore) save(m *Macro) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p := filepath.Join(s.dir, m.ID+".json")
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func (s *macroStore) get(id string) (*Macro, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.m[id]
	return m, ok
}

// ---------- recording ----------

type recorder struct {
	on       bool
	start    time.Time
	events   []MEvent
	lastMove time.Time
	pending  []MEvent // finished recording waiting for a name
}

func (e *Engine) RecordStart(string) (any, error) {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil, errors.New("stop the clicker / playback before recording")
	}
	if e.rec.on {
		e.mu.Unlock()
		return true, nil
	}
	e.rec = recorder{on: true, start: time.Now()}
	e.mu.Unlock()
	err := e.plat.StartRecorder(e.onRecEvent)
	if err != nil {
		e.mu.Lock()
		e.rec.on = false
		e.mu.Unlock()
		return nil, fmt.Errorf("could not start recording: %w", err)
	}
	return true, nil
}

// onRecEvent receives raw input from the platform hook (any goroutine).
func (e *Engine) onRecEvent(ev MEvent) {
	own := e.plat.OwnWindowAt(ev.X, ev.Y)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.rec.on {
		return
	}
	now := time.Now()
	if ev.K == "m" {
		if now.Sub(e.rec.lastMove) < 12*time.Millisecond { // ~80 Hz is plenty
			return
		}
		e.rec.lastMove = now
	}
	ev.T = now.Sub(e.rec.start).Milliseconds()
	ev.own = own
	e.rec.events = append(e.rec.events, ev)
}

func (e *Engine) RecordStop(string) (any, error) {
	e.mu.Lock()
	if !e.rec.on {
		e.mu.Unlock()
		return nil, nil
	}
	e.rec.on = false
	e.mu.Unlock()
	e.plat.StopRecorder()

	e.mu.Lock()
	defer e.mu.Unlock()
	evs := cleanRecording(e.rec.events)
	e.rec.pending = evs
	e.rec.events = nil
	return recSummary(evs), nil
}

// cleanRecording drops clicks made on ClickHound itself (e.g. the Record/Stop
// buttons), trims the moves leading to/from its window, unpairs orphan
// button-ups, and rebases time so playback starts with the first action.
func cleanRecording(in []MEvent) []MEvent {
	out := make([]MEvent, 0, len(in))
	down := map[string]bool{}
	for _, ev := range in {
		switch ev.K {
		case "d":
			if ev.own {
				continue
			}
			down[ev.B] = true
		case "u":
			if !down[ev.B] {
				continue // its press happened on our own window or before recording
			}
			down[ev.B] = false
		case "w":
			if ev.own {
				continue
			}
		}
		out = append(out, ev)
	}
	for len(out) > 0 && out[0].K == "m" && out[0].own {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1].K == "m" && out[len(out)-1].own {
		out = out[:len(out)-1]
	}
	// release anything still held at the end
	last := int64(0)
	if len(out) > 0 {
		last = out[len(out)-1].T
	}
	for _, b := range []string{"l", "r", "m"} {
		if down[b] && len(out) > 0 {
			lx, ly := out[len(out)-1].X, out[len(out)-1].Y
			out = append(out, MEvent{T: last, K: "u", B: b, X: lx, Y: ly})
		}
	}
	if len(out) > 0 {
		t0 := out[0].T
		for i := range out {
			out[i].T -= t0
		}
	}
	return out
}

func recSummary(evs []MEvent) map[string]any {
	clicks := 0
	for _, ev := range evs {
		if ev.K == "d" {
			clicks++
		}
	}
	dur := int64(0)
	if len(evs) > 0 {
		dur = evs[len(evs)-1].T
	}
	return map[string]any{"events": len(evs), "clicks": clicks, "durationMs": dur}
}

func newID() string {
	return strings.ToLower(fmt.Sprintf("%x%04x", time.Now().UnixNano(), time.Now().Nanosecond()%65536))
}

func (e *Engine) SaveRecording(js string) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal([]byte(js), &in)
	e.mu.Lock()
	evs := e.rec.pending
	e.rec.pending = nil
	e.mu.Unlock()
	if len(evs) == 0 {
		return nil, errors.New("nothing was recorded")
	}
	sum := recSummary(evs)
	m := &Macro{ID: newID(), Name: in.Name, Created: time.Now().UnixMilli(), Events: evs, Runs: 1, Speed: 1, StopOnMove: true,
		DurationMs: sum["durationMs"].(int64), Clicks: sum["clicks"].(int)}
	m.sanitize()
	if err := e.macros.save(m); err != nil {
		return nil, err
	}
	e.macros.mu.Lock()
	e.macros.m[m.ID] = m
	e.macros.mu.Unlock()
	return e.meta(m, time.Now()), nil
}

func (e *Engine) DiscardRecording(string) (any, error) {
	e.mu.Lock()
	e.rec.pending = nil
	e.mu.Unlock()
	return true, nil
}

// ---------- library ----------

func (e *Engine) meta(m *Macro, now time.Time) MacroMeta {
	c := *m
	c.Events = nil
	nr := nextRun(m, now)
	r := int64(0)
	if !nr.IsZero() {
		r = nr.UnixMilli()
	}
	return MacroMeta{Macro: c, NextRun: r, Count: len(m.Events)}
}

func (e *Engine) ListMacros(string) (any, error) {
	e.macros.mu.Lock()
	defer e.macros.mu.Unlock()
	now := time.Now()
	out := []MacroMeta{}
	for _, m := range e.macros.m {
		out = append(out, e.meta(m, now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out, nil
}

// UpdateMacro changes name / repeat / schedule settings (never the events).
func (e *Engine) UpdateMacro(js string) (any, error) {
	var in Macro
	if err := json.Unmarshal([]byte(js), &in); err != nil {
		return nil, err
	}
	e.macros.mu.Lock()
	defer e.macros.mu.Unlock()
	m, ok := e.macros.m[in.ID]
	if !ok {
		return nil, errors.New("recording not found")
	}
	oldSched := m.Sched
	m.Name, m.Runs, m.GapMs, m.Speed, m.StopOnMove, m.Sched = in.Name, in.Runs, in.GapMs, in.Speed, in.StopOnMove, in.Sched
	m.sanitize()
	if m.Sched.Mode == "every" && (oldSched.Mode != "every" || oldSched.EveryMin != m.Sched.EveryMin || m.Sched.Since == 0) {
		m.Sched.Since = time.Now().UnixMilli()
	}
	if m.Sched.Mode == "once" {
		if t, err := time.ParseInLocation("2006-01-02T15:04", m.Sched.At, time.Local); err != nil {
			return nil, errors.New("pick a date and time for the one-off run")
		} else if !t.After(time.Now()) && oldSched.At != m.Sched.At {
			return nil, errors.New("that date/time is in the past")
		}
	}
	if m.Sched.Mode == "daily" {
		if _, err := time.Parse("15:04", m.Sched.At); err != nil {
			return nil, errors.New("pick a time of day")
		}
	}
	if err := e.macros.save(m); err != nil {
		return nil, err
	}
	return e.meta(m, time.Now()), nil
}

func (e *Engine) DeleteMacro(id string) (any, error) {
	e.macros.mu.Lock()
	defer e.macros.mu.Unlock()
	if _, ok := e.macros.m[id]; !ok || !macroIDRe.MatchString(id) {
		return nil, errors.New("recording not found")
	}
	delete(e.macros.m, id)
	e.mu.Lock()
	if e.armed == id {
		e.armed = ""
	}
	e.mu.Unlock()
	return true, os.Remove(filepath.Join(e.macros.dir, id+".json"))
}

// Arm chooses what F6 starts: "" = the clicker, or a macro id.
func (e *Engine) Arm(id string) (any, error) {
	e.mu.Lock()
	e.armed = id
	e.mu.Unlock()
	return true, nil
}

func (e *Engine) Play(id string) (any, error) { return true, e.playMacro(id, "") }

// ---------- playback ----------

func (e *Engine) playMacro(id, why string) error {
	m0, ok := e.macros.get(id)
	if !ok {
		return errors.New("recording not found")
	}
	e.macros.mu.Lock()
	m := *m0 // snapshot; events slice is never mutated after save
	m0.LastRun = time.Now().UnixMilli()
	if m0.Sched.Mode == "once" && why == "schedule" {
		m0.Sched.Mode = "off"
	}
	_ = e.macros.save(m0)
	e.macros.mu.Unlock()
	if len(m.Events) == 0 {
		return errors.New("this recording is empty")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return errors.New("something is already running")
	}
	if e.rec.on {
		return errors.New("finish recording first")
	}
	e.running, e.kind, e.label, e.count, e.lastStop = true, "macro", m.Name, 0, ""
	e.run, e.runs, e.progress, e.countdown = 1, m.Runs, 0, 0
	e.startedAt = time.Now()
	e.stopCh = make(chan struct{})
	if why != "" {
		e.lastNote = fmt.Sprintf("%s started by %s at %s", m.Name, why, time.Now().Format("3:04 PM"))
	}
	go e.playLoop(m, e.stopCh)
	return nil
}

func (e *Engine) playLoop(m Macro, stopCh chan struct{}) {
	held := map[string]bool{}
	defer func() { // never leave a button stuck down
		for b, h := range held {
			if h {
				e.plat.Button(b, false)
			}
		}
	}()
	waitUntil := func(t time.Time) bool {
		d := time.Until(t)
		if d <= 0 {
			select {
			case <-stopCh:
				return false
			default:
				return true
			}
		}
		tm := time.NewTimer(d)
		defer tm.Stop()
		select {
		case <-stopCh:
			return false
		case <-tm.C:
			return true
		}
	}
	sx, sy, _, _ := e.plat.Screen()
	for run := 1; m.Runs == 0 || run <= m.Runs; run++ {
		e.mu.Lock()
		e.run, e.progress = run, 0
		e.mu.Unlock()
		start := time.Now()
		lx, ly, haveLast := 0, 0, false
		n := len(m.Events)
		for i, ev := range m.Events {
			due := start.Add(time.Duration(float64(ev.T)/m.Speed) * time.Millisecond)
			if ev.K == "m" && time.Since(due) > 40*time.Millisecond && i < n-1 {
				continue // running late: drop intermediate moves, never clicks
			}
			if !waitUntil(due) {
				return
			}
			cx, cy := e.plat.Cursor()
			e.mu.Lock()
			fs := e.set.FailSafe
			e.mu.Unlock()
			if fs && cx <= sx+2 && cy <= sy+2 && !(haveLast && lx <= sx+2 && ly <= sy+2) {
				e.stop("Fail-safe: cursor hit the top-left corner")
				return
			}
			if m.StopOnMove && haveLast && math.Hypot(float64(cx-lx), float64(cy-ly)) > 40 {
				e.stop("Stopped — you moved the mouse")
				return
			}
			e.plat.SetCursor(ev.X, ev.Y)
			switch ev.K {
			case "d":
				e.plat.Button(ev.B, true)
				held[ev.B] = true
				e.mu.Lock()
				e.count++
				e.mu.Unlock()
			case "u":
				e.plat.Button(ev.B, false)
				held[ev.B] = false
			case "w":
				e.plat.Wheel(ev.D)
			}
			lx, ly, haveLast = ev.X, ev.Y, true
			if i%8 == 0 || i == n-1 {
				e.mu.Lock()
				e.progress = float64(i+1) / float64(n)
				e.mu.Unlock()
			}
		}
		if m.Runs != 0 && run >= m.Runs {
			break
		}
		if m.GapMs > 0 {
			e.mu.Lock()
			e.waitingUntil = time.Now().Add(time.Duration(m.GapMs) * time.Millisecond)
			e.mu.Unlock()
			ok := waitUntil(time.Now().Add(time.Duration(m.GapMs) * time.Millisecond))
			e.mu.Lock()
			e.waitingUntil = time.Time{}
			e.mu.Unlock()
			if !ok {
				return
			}
		}
	}
	plays := "1 play"
	if m.Runs != 1 {
		plays = fmt.Sprintf("%d plays", m.Runs)
	}
	e.stop(fmt.Sprintf("Finished %s — %s", m.Name, plays))
}

// ---------- scheduling ----------

const schedGrace = 90 * time.Second // how late a missed slot may still start

func parseHM(s string) (int, int, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

// nextRun is the next time this macro will start on its own (zero = never).
func nextRun(m *Macro, now time.Time) time.Time {
	switch m.Sched.Mode {
	case "once":
		t, err := time.ParseInLocation("2006-01-02T15:04", m.Sched.At, time.Local)
		if err != nil || now.Sub(t) > schedGrace || m.LastRun >= t.UnixMilli() {
			return time.Time{}
		}
		return t
	case "daily":
		h, mi, ok := parseHM(m.Sched.At)
		if !ok {
			return time.Time{}
		}
		for d := 0; d <= 7; d++ {
			day := now.AddDate(0, 0, d)
			t := time.Date(day.Year(), day.Month(), day.Day(), h, mi, 0, 0, time.Local)
			if !m.Sched.Days[int(t.Weekday())] || m.LastRun >= t.UnixMilli() || now.Sub(t) > schedGrace {
				continue
			}
			return t
		}
	case "every":
		base := max(m.Sched.Since, m.LastRun)
		return time.UnixMilli(base).Add(time.Duration(m.Sched.EveryMin) * time.Minute)
	}
	return time.Time{}
}

// Scheduler starts due macros. Only one thing runs at a time; a slot that
// comes due while busy waits (up to the grace period for clock-time slots).
func (e *Engine) Scheduler(stop <-chan struct{}) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		e.checkSchedules(time.Now())
	}
}

func (e *Engine) checkSchedules(now time.Time) {
	e.mu.Lock()
	busy := e.running || e.rec.on
	e.mu.Unlock()
	if busy {
		return
	}
	e.macros.mu.Lock()
	var due []*Macro
	for _, m := range e.macros.m {
		if nr := nextRun(m, now); !nr.IsZero() && !now.Before(nr) {
			due = append(due, m)
		}
	}
	e.macros.mu.Unlock()
	sort.Slice(due, func(i, j int) bool { return nextRun(due[i], now).Before(nextRun(due[j], now)) })
	if len(due) > 0 {
		_ = e.playMacro(due[0].ID, "schedule")
	}
}

// soonest returns the next scheduled run across all macros, for the status bar.
func (e *Engine) soonest(now time.Time) (string, int64) {
	e.macros.mu.Lock()
	defer e.macros.mu.Unlock()
	name, best := "", time.Time{}
	for _, m := range e.macros.m {
		if nr := nextRun(m, now); !nr.IsZero() && (best.IsZero() || nr.Before(best)) {
			name, best = m.Name, nr
		}
	}
	if best.IsZero() {
		return "", 0
	}
	return name, best.UnixMilli()
}
