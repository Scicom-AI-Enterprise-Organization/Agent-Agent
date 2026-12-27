package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSlimLine(t *testing.T) {
	clip := strings.Repeat("QUJD", 6000)
	in := `{"timestamp":"t","type":"compacted","payload":{"message":"","replacement_history":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"say \"hi\" \\"},{"type":"input_audio","audio_url":"data:audio/wav;base64,` + clip + `"}]},` +
		`{"type":"function_call_output","output":[{"image_url":"data:image/png;base64,` + clip + `","type":"input_image","detail":"high"}]},` +
		`{"type":"message","content":[{"type":"input_audio","input_audio":{"data":"` + clip + `","format":"wav"}},{"type":"input_audio","audio_url":"short"}]},` +
		`{"type":"compaction","encrypted_content":"` + clip + `"},{"type":"custom","description":"input_audio ` + clip + `"}],"n":1.50}}` + "\n"
	out, err := slimLine([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := in
	for _, s := range []string{
		`{"type":"input_audio","audio_url":"data:audio/wav;base64,` + clip + `"}`,
		`{"image_url":"data:image/png;base64,` + clip + `","type":"input_image","detail":"high"}`,
		`{"type":"input_audio","input_audio":{"data":"` + clip + `","format":"wav"}}`,
	} {
		if strings.Count(want, s) != 1 {
			t.Fatal("the test itself is wrong")
		}
		want = strings.Replace(want, s, slimNote, 1)
	}
	if string(out) != want { // text, encrypted parts, numbers and escapes stay byte for byte
		t.Fatalf("got %.600s", out)
	}
	for _, bad := range []string{`{"a":"b`, `{"a":{}`, `}`} {
		if _, err := slimLine([]byte(bad)); err == nil {
			t.Errorf("%s passed", bad)
		}
	}
}

func TestSlimLog(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	clip := strings.Repeat("QUJD", 60000)
	msg := `{"type":"input_audio","audio_url":"` + clip + `"}`
	first := `{"type":"response_item","payload":` + msg + `}` + "\n"
	comp := `{"type":"compacted","payload":{"replacement_history":[` + msg + `]}}` + "\n"
	p := filepath.Join(home, "rollout-2026-01-02T03-04-05-01a00000-0000-7000-8000-000000000001.jsonl")
	last := `{"type":"event_msg"}` // no newline at the end
	if err := os.WriteFile(p, []byte(first+comp+comp+comp+last), 0o640); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	_ = os.Chtimes(p, old, old)
	n, err := slimLog(context.Background(), p, dir)
	if err != nil {
		t.Fatal(err)
	}
	small := `{"type":"compacted","payload":{"replacement_history":[` + slimNote + `]}}` + "\n"
	b, _ := os.ReadFile(p)
	if string(b) != first+small+small+comp+last {
		t.Fatalf("wrong log: %d bytes", len(b))
	}
	if n != int64(2*(len(comp)-len(small))) {
		t.Errorf("freed %d", n)
	}
	st, _ := os.Stat(p)
	if !st.ModTime().Equal(old) || st.Mode().Perm() != 0o640 {
		t.Errorf("time %v mode %v", st.ModTime(), st.Mode())
	}
	if slimmed(dir)[p] != st.Size() {
		t.Error("not remembered")
	}
	if l, _ := filepath.Glob(filepath.Join(home, "*tmp*")); len(l) > 0 {
		t.Error("left behind", l)
	}

	// somebody has it open: it stays
	_ = os.WriteFile(p, []byte(first+comp+comp), 0o640)
	hold := tailProcess(t, p)
	defer hold()
	if _, err := slimLog(context.Background(), p, dir); err == nil {
		t.Error("a log in use was rewritten")
	}
	if b, _ := os.ReadFile(p); string(b) != first+comp+comp {
		t.Error("a log in use changed")
	}
	hold()

	// an index we do not know: the log stays too
	_ = os.WriteFile(filepath.Join(home, "thread_history_2.sqlite"), nil, 0o600)
	if _, err := slimLog(context.Background(), p, dir); err == nil {
		t.Error("rewritten although the index is another one")
	}
}

func TestOldVersions(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	v := filepath.Join(d, "releases")
	for _, n := range []string{"1", "2", "3"} {
		_ = os.MkdirAll(filepath.Join(v, n, "bin"), 0o755)
	}
	cur := filepath.Join(d, "current")
	open := map[string]bool{filepath.Join(v, "2", "bin", "codex"): true}
	if got := oldVersions(v, cur, open); got != nil {
		t.Errorf("no current one, yet %v is old", got)
	}
	_ = os.Symlink(filepath.Join(v, "3"), cur)
	if got := oldVersions(v, cur, open); !reflect.DeepEqual(got, []string{filepath.Join(v, "1")}) {
		t.Errorf("got %v", got)
	}
	_ = os.Remove(cur)
	_ = os.Symlink(filepath.Join(v, "3", "bin"), cur) // pointing inside the release
	if got := oldVersions(v, cur, open); len(got) != 1 {
		t.Errorf("got %v", got)
	}
}

func TestTempFolders(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "t.jsonl")
	// a mention lying across two reads is still seen
	pad := strings.Repeat("x", 1<<20-8)
	_ = os.WriteFile(p, []byte(pad+"/tmp/s/123456789012/scratchpad and /s/99999999999 "+pad+` "/s/210987654321"`), 0o600)
	used := map[string]bool{}
	if err := tempIDs(p, used); err != nil || len(used) != 2 || !used["123456789012"] || !used["210987654321"] {
		t.Errorf("%v %v", used, err)
	}
	f := filepath.Join(d, "a", "b")
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	_ = os.WriteFile(f, nil, 0o600)
	if untouched(filepath.Join(d, "a"), time.Hour) {
		t.Error("just written, yet untouched")
	}
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(f, old, old)
	if !untouched(filepath.Join(d, "a"), time.Hour) {
		t.Error("old, yet touched")
	}
}

// TestSlimReal rewrites a copy of a real log: SLIM_COPY=<file> SLIM_DIR=<dir> go test -run SlimReal
func TestSlimReal(t *testing.T) {
	p := os.Getenv("SLIM_COPY")
	if p == "" {
		t.Skip("no SLIM_COPY")
	}
	t.Setenv("CODEX_HOME", os.Getenv("SLIM_DIR"))
	t0 := time.Now()
	n, err := slimLog(context.Background(), p, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"freed": bytesText(n), "took": time.Since(t0).String()})
	fmt.Println(string(b))
}

// tailProcess has another process keep a file open until the returned function is called.
func tailProcess(t *testing.T, path string) func() {
	t.Helper()
	c := exec.Command("tail", "-f", path)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	return func() { _ = c.Process.Kill(); _ = c.Wait() }
}
