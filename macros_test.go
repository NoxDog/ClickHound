// ClickHound — auto clicker & mouse recorder for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRecordCleanSaveAndPlay(t *testing.T) {
	p := &tp{x: 100, y: 100}
	e := eng(t, p, `{"intervalMs":1000,"failSafe":true}`)
	if _, err := e.RecordStart(""); err != nil {
		t.Fatal(err)
	}
	// press on our own window (the Record button) — release lands during recording
	p.feed(MEvent{K: "u", B: "l", X: 1600, Y: 1000})
	p.feed(MEvent{K: "m", X: 1600, Y: 1000}) // leading own-window move: trimmed
	time.Sleep(15 * time.Millisecond)
	p.feed(MEvent{K: "m", X: 300, Y: 300})
	time.Sleep(15 * time.Millisecond)
	p.feed(MEvent{K: "d", B: "l", X: 300, Y: 300})
	time.Sleep(15 * time.Millisecond)
	p.feed(MEvent{K: "m", X: 400, Y: 350}) // drag
	time.Sleep(15 * time.Millisecond)
	p.feed(MEvent{K: "u", B: "l", X: 400, Y: 350})
	p.feed(MEvent{K: "w", D: -120, X: 400, Y: 350})
	time.Sleep(15 * time.Millisecond)
	p.feed(MEvent{K: "m", X: 1700, Y: 1000})         // heading back to Stop: trimmed
	p.feed(MEvent{K: "d", B: "l", X: 1700, Y: 1000}) // click on Stop: dropped
	sum, _ := e.RecordStop("")
	s := sum.(map[string]any)
	if s["clicks"] != 1 || s["events"] != 5 {
		t.Fatalf("summary %v pending %+v", s, e.rec.pending)
	}
	m, err := e.SaveRecording(`{"name":"  Farm loop  "}`)
	if err != nil {
		t.Fatal(err)
	}
	meta := m.(MacroMeta)
	if meta.Name != "Farm loop" || meta.Count != 5 {
		t.Fatalf("%+v", meta)
	}
	b, _ := json.Marshal(meta)
	if strings.Contains(string(b), `"k":`) {
		t.Fatal("meta leaks events")
	}
	// reload from disk
	e2 := NewEngine(p, e.dir, func(string) {})
	list, _ := e2.ListMacros("")
	if len(list.([]MacroMeta)) != 1 {
		t.Fatal("not persisted")
	}
	// play twice at 4x with a short gap
	up, _ := json.Marshal(map[string]any{"id": meta.ID, "name": "Farm loop", "runs": 2, "gapMs": 20, "speed": 4, "stopOnMove": false})
	if _, err := e2.UpdateMacro(string(up)); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.clicks = nil
	p.mu.Unlock()
	if _, err := e2.Play(meta.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && e2.running; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	got := strings.Join(p.clicks, ",")
	if got != "dl,ul,w,dl,ul,w" || !strings.Contains(e2.lastStop, "Finished") {
		t.Fatalf("got %q stop=%q", got, e2.lastStop)
	}
}

func TestStopReleasesHeldButtonAndStopOnMove(t *testing.T) {
	p := &tp{x: 10, y: 10}
	e := eng(t, p, `{}`)
	m := &Macro{ID: "abc", Name: "drag", Runs: 1, Speed: 1, StopOnMove: true, Events: []MEvent{
		{T: 0, K: "d", B: "r", X: 500, Y: 500}, {T: 300, K: "m", X: 600, Y: 500}, {T: 600, K: "u", B: "r", X: 600, Y: 500}}}
	m.sanitize()
	e.macros.m[m.ID] = m
	e.Play("abc")
	time.Sleep(50 * time.Millisecond)
	p.mu.Lock()
	p.x, p.y = 900, 900 // the user grabs the mouse
	p.mu.Unlock()
	time.Sleep(350 * time.Millisecond)
	if e.running || !strings.Contains(e.lastStop, "moved the mouse") {
		t.Fatalf("running=%v %q", e.running, e.lastStop)
	}
	if got := strings.Join(p.clicks, ","); got != "dr,ur" {
		t.Fatalf("held button not released: %q", got)
	}
}

func TestNextRun(t *testing.T) {
	loc := time.Local
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, loc) // a Friday
	all := []bool{true, true, true, true, true, true, true}
	m := &Macro{Sched: Schedule{Mode: "daily", At: "09:30", Days: all}}
	if got := nextRun(m, now); got != time.Date(2026, 11, 28, 9, 30, 0, 0, loc) {
		t.Fatalf("daily past today's slot → tomorrow, got %v", got)
	}
	m.Sched.At = "10:15"
	if got := nextRun(m, now); got != time.Date(2026, 11, 27, 10, 15, 0, 0, loc) {
		t.Fatalf("daily later today, got %v", got)
	}
	m.Sched.Days = []bool{false, true, false, false, false, false, false} // Mondays only
	if got := nextRun(m, now); got.Weekday() != time.Monday {
		t.Fatalf("mondays → %v", got)
	}
	m.Sched.At = "09:59" // within grace, not yet run → due now
	m.Sched.Days = all
	if got := nextRun(m, now); !got.Equal(time.Date(2026, 11, 27, 9, 59, 0, 0, loc)) {
		t.Fatalf("grace %v", got)
	}
	m.LastRun = time.Date(2026, 11, 27, 9, 59, 1, 0, loc).UnixMilli()
	if got := nextRun(m, now); got.Day() != 28 {
		t.Fatalf("already ran today → tomorrow, got %v", got)
	}
	ev := &Macro{Sched: Schedule{Mode: "every", EveryMin: 15, Since: now.UnixMilli()}}
	if got := nextRun(ev, now); !got.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("every %v", got)
	}
	once := &Macro{Sched: Schedule{Mode: "once", At: "2026-11-27T09:00"}}
	if !nextRun(once, now).IsZero() {
		t.Fatal("missed one-off should not run hours late")
	}
}

func TestSchedulerFires(t *testing.T) {
	p := &tp{x: 10, y: 10}
	e := eng(t, p, `{}`)
	m := &Macro{ID: "s1", Name: "sched", Runs: 1, Speed: 1, Events: []MEvent{{T: 0, K: "d", B: "l", X: 50, Y: 50}, {T: 1, K: "u", B: "l", X: 50, Y: 50}},
		Sched: Schedule{Mode: "every", EveryMin: 1, Since: time.Now().Add(-61 * time.Second).UnixMilli()}}
	m.sanitize()
	e.macros.m[m.ID] = m
	e.checkSchedules(time.Now())
	for i := 0; i < 100 && e.running; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if p.n() != 2 || !strings.Contains(e.lastNote, "schedule") {
		t.Fatalf("clicks=%v note=%q", p.clicks, e.lastNote)
	}
	if nr := nextRun(m, time.Now()); time.Until(nr) < 55*time.Second {
		t.Fatalf("next run not pushed out: %v", nr)
	}
}
