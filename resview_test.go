package main

import (
	"testing"
	"time"
)

func TestResUses(t *testing.T) {
	day := func(h, m int) time.Time { return time.Date(2026, 12, 22, h, m, 0, 0, time.Local) }
	now := day(12, 0)
	ev := func(at time.Time, sid, kind, detail string) resEvent {
		return resEvent{sid: sid, holder: sid, kind: kind, detail: detail, at: at}
	}
	got := resUses([]resEvent{
		ev(day(1, 0), "a", "claimed", "gpu-1:0-3 until 12-22 03:00"),
		ev(day(2, 0), "a", "claimed", "gpu-1:0-3 until 12-22 06:00"), // extended
		ev(day(5, 0), "a", "released", "gpu-1:0-3: by a"),
		ev(day(5, 0), "b", "claimed", "youtube (shared) until 12-22 07:00"), // never released: ran out
		ev(day(6, 0), "c", "released", "gpu-1:0-3: stopped waiting"),
		ev(day(8, 0), "c", "claimed", "gpu-1:4 until 12-22 20:00 (after waiting 5m)"),
		ev(day(9, 0), "d", "claimed", "gpu-2 until 01-01 09:00"), // gone from the locks without a release
		ev(day(10, 0), "a", "claimed", "node-3:cpu-pad until 12-22 11:00"),
		ev(day(10, 30), "a", "released", "node-3:cpu-pad: its holder exited"),
	}, []Lock{{Resource: "gpu-1:4", SessionID: "c", Holder: "c2", ClaimedAt: day(8, 0), ExpiresAt: day(20, 0)}}, now)
	want := []resUse{
		{Resource: "gpu-1:0-3", SessionID: "a", Holder: "a", From: day(1, 0), To: day(5, 0)},
		{Resource: "youtube", SessionID: "b", Holder: "b", Shared: true, From: day(5, 0), To: day(7, 0)},
		{Resource: "gpu-1:4", SessionID: "c", Holder: "c2", From: day(8, 0), To: day(20, 0), Open: true},
		{Resource: "gpu-2", SessionID: "d", Holder: "d", From: day(9, 0), To: now},
		{Resource: "node-3:cpu-pad", SessionID: "a", Holder: "a", From: day(10, 0), To: day(10, 30)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d uses, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Resource != w.Resource || g.SessionID != w.SessionID || g.Holder != w.Holder || g.Shared != w.Shared || g.Open != w.Open || !g.From.Equal(w.From) || !g.To.Equal(w.To) {
			t.Errorf("use %d:\n got %+v\nwant %+v", i, g, w)
		}
	}
}
