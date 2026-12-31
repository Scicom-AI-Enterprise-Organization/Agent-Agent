package main

// Asking for a go-ahead that is already given. "Always do what you recommend, no need to ask" is
// read when a session starts; hours later it still ends a turn with "should I?" and waits. So
// when a session stops with such a question, a small model reads it against the rules, and if one
// of them answers it the session is told so and carries on. Once per prompt: what it asks again
// after that is the user's to answer. It never answers a permission prompt.
//
// The same wait has a quieter form that asks nothing: "I haven't started on the fixes yet, they
// come first". A session without a goal then sits there until somebody types "so?". Those
// messages are read too; one with a goal is judged on its goal anyway.

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
)

// asksRe finds the messages worth reading: most end without asking for anything.
var asksRe = regexp.MustCompile(`(?i)\b(should|shall|can|may) (i|we)\b|\b(do|would) you (want|like|prefer|agree|approve)\b|\bwant me to\b|\bif you(['’]d| would)? (agree|want|like|approve|say|prefer|confirm)\b|` +
	`\b(say|tell me|reply|answer|type) (the word|yes|go|ok|["“'` + "`" + `*])|\blet me know\b|\b(your|a) (call|decision|go-ahead|approval|ok|okay|permission|confirmation)\b|\bwaiting (for|on) you\b|\b(ok|okay|good) to (go|proceed)\b|\bi(['’]d| would)? (recommend|suggest)\b`)

func asksSomething(msg string) bool {
	if len(msg) > 2500 { // a question is at the end
		msg = msg[len(msg)-2500:]
	}
	return asksRe.MatchString(msg)
}

// plansRe finds the ones that name a next step instead of asking.
var plansRe = regexp.MustCompile(`(?i)\bnext( steps?| up)?( is| are)?\W{0,4}(:|\bi\b)|\bi(['’]d| would|['’]ll| will) (start|begin|do|try|run|go|use|take|fix|build|test|add|make|move|put)\b|` +
	`\b(haven['’]t|have not|not) (yet )?(started|begun)\b|\bnot (done|built|run|tested|fixed) yet\b|\b(is|are|comes?|goes) (still )?(first|next)\b|\bstill to do\b`)

func plansSomething(msg string) bool {
	if len(msg) > 2500 {
		msg = msg[len(msg)-2500:]
	}
	return plansRe.MatchString(msg)
}

const asksPrompt = `A person runs AI coding agents and wrote standing rules for them. ONE AGENT STOPPED, and you decide whether it stopped in front of work that one of the rules already tells it to do: it asks for a go-ahead, or it names its own next step, not started, and just ends there.

THEIR RULES:
%s

THE AGENT'S LAST MESSAGE:
"""
%s
"""

Reply with ONLY one JSON object, no prose:
{"go":true|false,"rule":<rule number>,"what":"<what it left undone, at most 20 words, starting with a verb>"}

go is true only when ALL of these hold:
- the message leaves something undone, and either asks the person to allow, confirm or choose it, or says it comes next or has not been started without giving anything it waits for;
- it is what the agent itself recommends or plans, so there is nothing left to choose;
- one of the rules says to do such a thing without asking;
- the agent can do it now by itself. Something only the person has or can do (a login, a recording, a payment, a preference between options it does not rank) is not that;
- it can be undone, and is not risky: not deleting data, not stopping or changing production or other people's work, not spending money, not making something private public, not writing to other people.
go is false for everything else: a report with nothing left to do, an optional extra offered at the end ("if you like, I can also ..."), work the person paused or put off, and an agent that waits. It waits when the next step comes after something that is still going on or not there yet: a run, a download, a test, a reply, a free GPU, a time of day ("when it finishes I'll ...", "next: the scores, around 22:00"). When you are not sure, it is false.`

// ruleAnswers returns what to tell a session that stopped in front of work a rule already tells it to do.
func (s *Server) ruleAnswers(ctx context.Context, sess *Session, in hookIn) string {
	cfg := s.judgeCfg(sess)
	if cfg.Judge != "claude" {
		return ""
	}
	if _, told := s.ruleGo.Load(sess.ID); told {
		return ""
	}
	last := in.LastAssistant
	if last == "" {
		last = lastAssistantText(s.transcriptOf(ctx, sess))
	}
	if !asksSomething(last) {
		if !plansSomething(last) {
			return ""
		}
		if g, err := s.st.ActiveGoal(ctx, sess.ID); err != nil || g != nil {
			return ""
		}
	}
	rs, err := s.st.RulesOf(ctx, sess)
	if err != nil || len(rs) == 0 {
		return ""
	}
	var v struct {
		Go   bool   `json:"go"`
		Rule int64  `json:"rule"`
		What string `json:"what"`
	}
	if err := askClaude(ctx, cfg.JudgeModel, fmt.Sprintf(asksPrompt, rulesList(rs), tail(last, 5000)), 45*time.Second, &v); err != nil {
		log.Printf("rules, question of %s: %v", sess.Name, err) // it stays asked, as before
		return ""
	}
	if !v.Go {
		return ""
	}
	for _, r := range rs {
		if r.ID != v.Rule {
			continue
		}
		s.ruleGo.Store(sess.ID, true)
		what := strings.TrimRight(head(oneLine(v.What), 200), ".")
		s.st.Event(ctx, sess.ID, "rule_go", fmt.Sprintf("rule %d answers its question: %s", r.ID, what))
		return fmt.Sprintf("%s You stopped with this still to do: %s. Their rule %d answers it: \"%s\". So do it now, without waiting for a go-ahead or another prompt, and say in your reply what you did. "+
			"If it waits for a job, or the user paused it, say so in one line and stop. "+
			"If a part of it cannot be undone, touches other people's work or production, or needs something only the user has, leave that part, say so and stop.", fromAA, what, r.ID, r.Text)
	}
	return ""
}
