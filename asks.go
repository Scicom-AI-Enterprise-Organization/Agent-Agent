package main

// Asking for a go-ahead that is already given. "Always do what you recommend, no need to ask" is
// read when a session starts; hours later it still ends a turn with "should I?" and waits. So
// when a session stops with such a question, a small model reads it against the rules, and if one
// of them answers it the session is told so and carries on. Once per prompt: what it asks again
// after that is the user's to answer. It never answers a permission prompt.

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

const asksPrompt = `A person runs AI coding agents and wrote standing rules for them. ONE AGENT STOPPED, and you decide whether it stopped to ask for a go-ahead that one of the rules already gives.

THEIR RULES:
%s

THE AGENT'S LAST MESSAGE:
"""
%s
"""

Reply with ONLY one JSON object, no prose:
{"go":true|false,"rule":<rule number>,"what":"<what it asked to do, at most 20 words, starting with a verb>"}

go is true only when ALL of these hold:
- the message leaves something undone and asks the person to allow, confirm or choose it;
- it is what the agent itself recommends or plans, so there is nothing left to choose;
- one of the rules says to do such a thing without asking;
- the agent can do it now by itself. Something only the person has or can do (a login, a recording, a payment, a preference between options it does not rank) is not that;
- it can be undone, and is not risky: not deleting data, not stopping or changing production or other people's work, not spending money, not making something private public, not writing to other people.
go is false for everything else: a report that asks nothing, an optional extra offered at the end ("if you like, I can also ..."), an agent that waits for a job. When you are not sure, it is false.`

// ruleAnswers returns what to tell a session that stopped to ask what a rule already answers.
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
		return ""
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
		return fmt.Sprintf("%s You stopped to ask the user about this: %s. Their rule %d answers it: \"%s\". So do it now, and say in your reply what you did. "+
			"If a part of it cannot be undone, touches other people's work or production, or needs something only the user has, leave that part, say so and stop.", fromAA, what, r.ID, r.Text)
	}
	return ""
}
