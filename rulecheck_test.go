package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeeds(t *testing.T) {
	c := claudeDeeds([]byte(`{"type":"assistant","timestamp":"2026-01-02T03:04:05Z","message":{"content":[{"type":"text","text":"Done."},{"type":"tool_use","name":"Bash","input":{"command":"git push"}},{"type":"tool_use","name":"Read","input":{"file_path":"/a"}},{"type":"tool_use","name":"Edit","input":{"file_path":"/p/a.py","new_string":"x = 1"}}]}}`))
	if len(c) != 3 || c[0].Kind != "SAID" || c[1].Text != "git push" || c[2].Path != "/p/a.py" {
		t.Errorf("claude: %+v", c)
	}
	if u := claudeDeeds([]byte(`{"type":"user","message":{"content":"<task-notification>x</task-notification>"}}`)); len(u) != 0 {
		t.Errorf("a notice was taken for the user: %+v", u)
	}
	x := codexDeeds([]byte(`{"timestamp":"2026-01-02T03:04:05Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["/bin/bash","-lc","git commit"],"status":"failed","aggregated_output":"no identity"}}}`))
	if len(x) != 2 || x[0].Text != "git commit" || x[1].Kind != "FAILED" {
		t.Errorf("codex: %+v", x)
	}
}

func TestDeedsText(t *testing.T) {
	var ds []deed
	for i := 0; i < 3000; i++ {
		ds = append(ds, deed{At: time.Now(), Kind: "RAN", Text: strings.Repeat("a", 500)})
	}
	ds = append(ds, deed{At: time.Now(), Kind: "RAN", Text: "the newest"})
	s := deedsText(ds, 20000)
	if len(s) > 20100 || !strings.Contains(s, "the newest") || !strings.HasPrefix(s, "(") {
		t.Errorf("%d bytes: %.80s", len(s), s)
	}
}

func TestPapers(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "preprint")
	_ = os.MkdirAll(p, 0o755)
	for f, s := range map[string]string{"main.tex": "WE TRAINED IT", "intro.tex": "THE INTRO", "numbers.tex": strings.Repeat("\\newcommand{\\a}{1}\n", 900)} {
		_ = os.WriteFile(filepath.Join(p, f), []byte(s), 0o644)
	}
	got := papers([]deed{{Kind: "RAN", Text: "cd preprint && sed -i s/a/b/ main.tex"}}, d)
	if !strings.Contains(got, "WE TRAINED IT") || !strings.Contains(got, "THE INTRO") || strings.Count(got, "newcommand") > 200 {
		t.Errorf("%d bytes: %.200s", len(got), got)
	}
	if got := papers([]deed{{Kind: "RAN", Text: "cat README.md"}}, d); got != "" {
		t.Errorf("no paper there: %s", got)
	}
}

func TestInDir(t *testing.T) {
	for _, c := range []struct {
		dir, top string
		want     bool
	}{{"/w/a", "/w/a", true}, {"/w/a/b/c", "/w/a", true}, {"/w/ab", "/w/a", false}, {"/w", "/w/a", false}, {"", "/w", false}} {
		if inDir(c.dir, c.top) != c.want {
			t.Errorf("inDir(%q, %q)", c.dir, c.top)
		}
	}
}
