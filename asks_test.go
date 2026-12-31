package main

import "testing"

func TestAsksSomething(t *testing.T) {
	for msg, want := range map[string]bool{
		"I recommend moving main to v2. If you agree, just say \"push v2\".": true,
		"**Your decision:** should I move them out?":                         true,
		"I've stopped there. Say \"go\" and I'll check its answers.":         true,
		"Want me to delete the old one?":                                     true,
		"Done. Everything is committed and pushed.":                          false,
		"The run ends about 14:00. I will read the scores then.":             false,
		"": false,
	} {
		if asksSomething(msg) != want {
			t.Errorf("%q: want %v", msg, want)
		}
	}
}

func TestPlansSomething(t *testing.T) {
	for msg, want := range map[string]bool{
		"I haven't started on the fixes yet. Held vowels are still first.":  true,
		"**Next:** I'd start with the held vowels.":                         true,
		"Two are left. I’ll fix the parser after that.":                     true,
		"Done. Everything is committed and pushed.":                         false,
		"The run ends about 14:00, and the scores are read by the watcher.": false,
		"": false,
	} {
		if plansSomething(msg) != want {
			t.Errorf("%q: want %v", msg, want)
		}
	}
}

func TestRuleAgent(t *testing.T) {
	for in, want := range map[string][2]string{
		"codex: read the diff":            {"read the diff", "codex"},
		"Claude Code only: push":          {"push", "claude"},
		"if you are a codex, read it":     {"if you are a codex, read it", ""},
		"codex must not push":             {"codex must not push", ""},
		"Always push: no need to ask me.": {"Always push: no need to ask me.", ""},
	} {
		if text, agent := ruleAgent(in); text != want[0] || agent != want[1] {
			t.Errorf("%q: %q %q", in, text, agent)
		}
	}
	rs := []Rule{{ID: 1}, {ID: 2, Agent: "codex"}, {ID: 3, Agent: "claude"}}
	if c, x := rulesFor(rs, ""), rulesFor(rs, "codex"); len(c) != 2 || c[1].ID != 3 || len(x) != 2 || x[1].ID != 2 {
		t.Errorf("claude %v, codex %v", c, x)
	}
	if rulesMark(rulesFor(rs[:1], "codex")) != rulesMark(rs[:1]) {
		t.Error("a rule for all reads the same to both")
	}
}
