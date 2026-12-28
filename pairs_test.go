package main

import (
	"strings"
	"testing"
	"time"
)

func TestPairLog(t *testing.T) {
	ms := []said{{ID: 1, By: "codex", Body: "a\nb"}, {ID: 2, By: "claude", Body: strings.Repeat("x", pairBody*2)}}
	s, n := pairLog(ms)
	if n != 2 || !strings.Contains(s, " CODEX: a b\n") || !strings.Contains(s, "#2 ") || len(s) > pairBody+200 {
		t.Errorf("%d messages, %d bytes: %.80q", n, len(s), s)
	}
	for i := 0; i < 100; i++ {
		ms = append(ms, said{ID: int64(i + 3), By: "claude", Body: strings.Repeat("y", pairBody)})
	}
	if s, n = pairLog(ms); n < 20 || n >= len(ms) || len(s) > pairChunk {
		t.Errorf("a long talk goes in parts: %d messages, %d bytes", n, len(s))
	}
}

// What the model says is held against the messages: who wrote them, and who answered.
func TestSift(t *testing.T) {
	at := time.Now()
	ms := []said{{1, at, "codex", ""}, {2, at, "claude", ""}, {3, at, "codex", ""}}
	var r reading
	add := func(by, what, outcome string, msg, reply int64) {
		r.New = append(r.New, struct {
			By      string `json:"by"`
			Kind    string `json:"kind"`
			What    string `json:"what"`
			Outcome string `json:"outcome"`
			Checked bool   `json:"checked"`
			Changed string `json:"changed"`
			Effect  string `json:"effect"`
			Msg     int64  `json:"msg"`
			Reply   int64  `json:"reply"`
		}{by, "odd", what, outcome, true, "x", "y", msg, reply})
	}
	add("codex", "answered", "right", 1, 2)
	add("codex", "answered", "right", 1, 2)         // twice the same
	add("codex", "own word", "right", 1, 3)         // it says itself that it is right
	add("codex", "taken back", "wrong", 1, 3)       // that it can say
	add("codex", "answer before it", "right", 3, 2) //
	add("codex", "no answer named", "right", 1, 0)  //
	add("claude", "someone else's message", "right", 1, 2)
	add("claude", "no such message", "right", 9, 2)
	add("claude", "odd outcome", "maybe", 2, 3)
	open := []point{{ID: 7, By: "claude", Msg: 0, Outcome: "open"}, {ID: 8, By: "codex", Msg: 0, Outcome: "open"}}
	for _, id := range []int64{7, 8, 99} {
		r.Settled = append(r.Settled, struct {
			ID      int64  `json:"id"`
			Outcome string `json:"outcome"`
			Checked bool   `json:"checked"`
			Changed string `json:"changed"`
			Effect  string `json:"effect"`
			Reply   int64  `json:"reply"`
		}{id, "partly", false, "z", "", 3})
	}
	for _, x := range [][4]int64{{3, 4, 2, 0}, {5, 4, 2, 0}, {3, 4, 1, 0}} { // sound, more than all, its own
		r.Tests = append(r.Tests, struct {
			Who    string `json:"who"`
			Passed int    `json:"passed"`
			Total  int    `json:"total"`
			Msg    int64  `json:"msg"`
		}{"codex", int(x[0]), int(x[1]), x[2]})
	}
	fresh, settled, tests := r.sift(pair{Claude: "c", Codex: "x"}, ms, open)
	got := []string{}
	for _, p := range fresh {
		got = append(got, p.What+"="+p.Outcome)
	}
	want := "answered=right, own word=open, taken back=wrong, answer before it=open, no answer named=open, odd outcome=open"
	if strings.Join(got, ", ") != want {
		t.Errorf("points: %s", strings.Join(got, ", "))
	}
	if fresh[0].Changed != "x" || fresh[0].Kind != "idea" || fresh[2].Changed != "" || fresh[1].Checked {
		t.Errorf("details: %+v", fresh[:3])
	}
	if len(settled) != 1 || settled[0].ID != 7 || settled[0].Outcome != "partly" {
		t.Errorf("settled: %+v", settled)
	}
	if len(tests) != 1 || tests[0].Passed != 3 {
		t.Errorf("tests: %+v", tests)
	}
}
