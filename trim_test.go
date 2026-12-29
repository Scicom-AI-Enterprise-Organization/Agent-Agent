package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrimLog(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	clip := strings.Repeat("QUJD", 200000)
	msg := `{"type":"input_audio","audio_url":"` + clip + `"}`
	first := `{"type":"response_item","payload":` + msg + `}` + "\n"
	comp := func(n string) string {
		return `{"type":"compacted","payload":{"n":` + n + `,"replacement_history":[` + msg + `]}}` + "\n"
	}
	note := func(n string) string {
		return `{"type":"compacted","payload":{"n":` + n + `,"replacement_history":[` + slimNote + `]}}` + "\n"
	}
	p := filepath.Join(home, "sessions", "2026", "01", "02", "rollout-2026-01-02T03-04-05-01a00000-0000-7000-8000-000000000001.jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	open := `{"type":"compacted","payload":{` // being written: no end yet
	if err := os.WriteFile(p, []byte(first+comp("1")+first+comp("2")+comp("3")+comp("4")+open), 0o640); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	_ = os.Chtimes(p, old, old)
	codex, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0) // Codex has it open all along
	if err != nil {
		t.Fatal(err)
	}
	defer codex.Close()
	st0, _ := os.Stat(p)
	state, n, err := trimLog(context.Background(), p, trimmed{})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Size() != st0.Size() || !st.ModTime().Equal(old) || st.Mode().Perm() != 0o640 {
		t.Errorf("size %d, was %d; time %v; mode %v", st.Size(), st0.Size(), st.ModTime(), st.Mode())
	}
	if n < 1500<<10 || onDisk(st0)-onDisk(st) < 1500<<10 {
		t.Errorf("freed %d; on disk %d, was %d", n, onDisk(st), onDisk(st0))
	}
	// lines: every one but the trimmed as before, at the place where it was; those as a note and zeros
	read := func() (lines []string) {
		b, _ := os.ReadFile(p)
		for _, l := range bytes.SplitAfter(b, []byte("\n")) {
			if len(bytes.Trim(l, "\x00\n")) > 0 {
				lines = append(lines, string(l))
			} else if len(l) > 0 && l[len(l)-1] != '\n' {
				t.Error("zeros without an end")
			}
		}
		return lines
	}
	same := func(want ...string) {
		t.Helper()
		got := read()
		if strings.Join(got, "") != strings.Join(want, "") {
			t.Fatalf("%d lines, want %d", len(got), len(want))
		}
	}
	same(first, note("1"), first, note("2"), comp("3"), comp("4"), open)
	b, _ := os.ReadFile(p)
	if at := len(first + comp("1") + first + comp("2")); !bytes.HasPrefix(b[at:], []byte(comp("3"))) {
		t.Error("a later line moved")
	}

	// Codex goes on writing through the file it opened before, and only what is new is read
	end := `"n":5,"replacement_history":[` + msg + `]}}` + "\n"
	if _, err := codex.WriteString(end + first); err != nil {
		t.Fatal(err)
	}
	if len(state.Whole) != 2 || state.Read != st0.Size()-int64(len(open)) {
		t.Errorf("state %+v", state)
	}
	if state, _, err = trimLog(context.Background(), p, state); err != nil {
		t.Fatal(err)
	}
	same(first, note("1"), first, note("2"), note("3"), comp("4"), open+end, first)

	// nothing new: nothing done, and a file put in its place is read from the start
	if _, n, err = trimLog(context.Background(), p, state); n != 0 || err != nil {
		t.Errorf("again: %d %v", n, err)
	}
	_ = os.Rename(p, p+".old")
	_ = os.WriteFile(p, []byte(comp("1")+comp("2")+comp("3")), 0o600)
	if _, _, err = trimLog(context.Background(), p, state); err != nil {
		t.Fatal(err)
	}
	same(note("1"), comp("2"), comp("3"))

	if err := saveTrim(dir, map[string]trimmed{p: state, p + ".gone": state}); err != nil || len(trimState(dir)) != 1 {
		t.Errorf("saved %v %v", trimState(dir), err)
	}
	// a line that is not what we took it for stays as it is
	f, _ := os.OpenFile(p, os.O_RDWR, 0)
	defer f.Close()
	if trimAt(f, span{5, 900000}) == nil {
		t.Error("a wrong place was trimmed")
	}
	same(note("1"), comp("2"), comp("3"))
}

func TestTrimPastBadLine(t *testing.T) {
	clip := strings.Repeat("QUJD", 200000)
	comp := func(end string) string {
		return `{"type":"compacted","payload":{"replacement_history":[{"type":"input_audio","audio_url":"` + clip + `"}]}` + end + "\n"
	}
	p := filepath.Join(t.TempDir(), "rollout-x.jsonl")
	broken := comp("") // no JSON
	if err := os.WriteFile(p, []byte(broken+comp("}")+comp("}")+comp("}")), 0o600); err != nil {
		t.Fatal(err)
	}
	next, n, err := trimLog(context.Background(), p, trimmed{})
	if err == nil || n < 700<<10 || len(next.Whole) != trimKeep {
		t.Errorf("freed %d, %d left whole, %v", n, len(next.Whole), err)
	}
	b, _ := os.ReadFile(p)
	if !bytes.HasPrefix(b, []byte(broken)) {
		t.Error("the line that could not be read was changed")
	}
}

func TestThreadOf(t *testing.T) {
	const id = "01a00000-0000-7000-8000-000000000001"
	for p, want := range map[string]string{
		"/x/rollout-2026-01-02T03-04-05-" + id + ".jsonl":     id,
		"/x/rollout-2026-01-02T03-04-05-" + id + ".jsonl.zst": id,
		"/x/rollout-2026-01-02T03-04-05-" + id + ".jsonl.tmp": "",
		"/x/" + id + ".jsonl":                                 "",
	} {
		if got := threadOf(p); got != want {
			t.Errorf("%s: %q", p, got)
		}
	}
}

// TestTrimReal trims a copy of a real log: TRIM_COPY=<file> go test -run TrimReal -v
func TestTrimReal(t *testing.T) {
	p := os.Getenv("TRIM_COPY")
	if p == "" {
		t.Skip("no TRIM_COPY")
	}
	t0 := time.Now()
	state, n, err := trimLog(context.Background(), p, trimmed{})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	b, _ := json.Marshal(map[string]any{"freed": bytesText(n), "on_disk": bytesText(onDisk(st)), "took": time.Since(t0).String(), "whole": len(state.Whole)})
	t.Log(string(b))
}
