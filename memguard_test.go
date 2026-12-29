package main

import (
	"reflect"
	"runtime"
	"testing"
)

func TestMemTooBig(t *testing.T) {
	const gb = 1 << 30
	a, b, c := &Session{ID: "a"}, &Session{ID: "b"}, &Session{ID: "c"}
	ps := map[int]memProc{
		10: {pid: 10, ppid: 5, bytes: 7 * gb},   // an agent itself
		11: {pid: 11, ppid: 10, bytes: gb / 10}, // its shell
		12: {pid: 12, ppid: 11, bytes: 14 * gb}, // what the shell runs
		13: {pid: 13, ppid: 11, bytes: 5 * gb},  // under the limit
		14: {pid: 14, ppid: 11, bytes: gb, state: "T+"},
		20: {pid: 20, ppid: 1, bytes: 9 * gb}, // the user's own
		21: {pid: 21, ppid: 20, bytes: 9 * gb},
		22: {pid: 22, ppid: 1, bytes: 18 * gb}, // left running when what started it was ended
		30: {pid: 30, ppid: 1, bytes: gb},      // another agent
		31: {pid: 31, ppid: 30, bytes: 7 * gb},
		32: {pid: 32, ppid: 1, bytes: 7 * gb}, // Codex's shared server
		33: {pid: 33, ppid: 32, bytes: 7 * gb},
	}
	owner := memOwner(ps, map[int]*Session{10: a, 30: b}, func(pid int) bool { return pid == 32 }, func(pid int, left bool) *Session {
		switch {
		case !left:
			return c
		case pid == 22:
			return a
		}
		return nil
	})
	if got, want := memTooBig(ps, owner, 6*gb, 16*gb, true), map[int]*Session{12: a, 22: a, 31: b, 33: c}; !reflect.DeepEqual(got, want) {
		t.Errorf("memory short: %v", got)
	}
	if got, want := memTooBig(ps, owner, 6*gb, 16*gb, false), map[int]*Session{12: a, 22: a}; !reflect.DeepEqual(got, want) {
		t.Errorf("memory left: %v", got)
	}
}

func TestCodexShared(t *testing.T) {
	for args, want := range map[string]bool{
		"/x/bin/codex app-server --listen unix://":        true,
		"/x/bin/codex-code-mode-host --listen grpc+stdio": true,
		"/x/bin/codex app-server":                         false, // one that an agent started
		"codex exec --json -":                             false,
		"python3 codex app-server --listen":               false,
	} {
		if codexShared(args) != want {
			t.Errorf("%s: want %v", args, want)
		}
	}
}

func TestMemSums(t *testing.T) {
	const gb = 1 << 30
	a, b := &Session{ID: "a"}, &Session{ID: "b"}
	ps := map[int]memProc{10: {pid: 10, ppid: 1, bytes: 9 * gb}, 20: {pid: 20, ppid: 1, bytes: gb}, 21: {pid: 21, ppid: 20, bytes: 2 * gb}, 22: {pid: 22, ppid: 20, bytes: 3 * gb}}
	for i := 100; i < 180; i++ { // many small ones
		ps[i] = memProc{pid: i, ppid: 10, bytes: gb / 10}
	}
	owner := memOwner(ps, map[int]*Session{10: a, 20: b}, func(int) bool { return false }, func(int, bool) *Session { return nil })
	if got := memSums(ps, owner, 6*gb); len(got) != 1 || got[a].n != 80 {
		t.Errorf("%v", got)
	}
}

func TestMemSize(t *testing.T) {
	for s, want := range map[string]int64{"1081M": 1081 << 20, "14G+": 14 << 30, "512K-": 512 << 10, "1.5G": 3 << 29, "": 0, "MEM": 0} {
		if got := memSize(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

func TestMemFull(t *testing.T) {
	const gb = 1 << 30
	m := map[int]memProc{1: {bytes: 9 * gb}, 2: {bytes: gb}, 3: {bytes: 8 * gb}, 4: {bytes: gb / 100}}
	memFull(m, "PID MEM\n1 11M\n2 14G+\n9 300M\n")
	// 1 only reads files, 2 is mostly swapped out, 3 is not among the biggest, 4 is small
	for pid, want := range map[int]int64{1: 11 << 20, 2: 14 * gb, 3: 11 << 20, 4: gb / 100} {
		if m[pid].bytes != want {
			t.Errorf("%d: %d, want %d", pid, m[pid].bytes, want)
		}
	}
	m = map[int]memProc{1: {bytes: 9 * gb}}
	if memFull(m, ""); m[1].bytes != 9*gb {
		t.Error("without top, ps counts")
	}
}

func TestMemReadings(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("a Mac's")
	}
	if n := memTotal(); n < 4<<30 || n > 4<<40 {
		t.Errorf("total %d", n)
	}
	if l, f := memPressure(); l < 1 || l > 4 || f < 0 || f > 100 {
		t.Errorf("level %d, free %d", l, f)
	}
}
