package main

// Rules: what the user wants of every session, whatever it works on ("commit and push when it is
// done, no need to ask"). A session gets them when it starts and after its context is compacted,
// and again at its next step when they change. A change never wakes anybody.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Rule struct {
	ID        int64     `json:"id"`
	Text      string    `json:"text"`
	Agent     string    `json:"agent"` // "" for every agent; claude or codex, only those ever get it
	By        string    `json:"by"`    // "you", or the session that wrote it down for the user
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	maxRules   = 40 // every session carries them all
	maxRuleLen = 600
)

func (st *Store) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := st.db.Query(ctx, `SELECT id, text, agent, by_name, updated_at FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Text, &r.Agent, &r.By, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// rulesFor leaves out the rules that are not for this kind of agent. It is never shown those, so
// it cannot act on them by mistake.
func rulesFor(rs []Rule, agent string) []Rule {
	if agent == "" {
		agent = "claude"
	}
	out := []Rule{}
	for _, r := range rs {
		if r.Agent == "" || r.Agent == agent {
			out = append(out, r)
		}
	}
	return out
}

// RulesOf returns the rules a session has to follow.
func (st *Store) RulesOf(ctx context.Context, sess *Session) ([]Rule, error) {
	rs, err := st.Rules(ctx)
	return rulesFor(rs, sess.Agent), err
}

var agentNames = map[string]string{"claude": "Claude Code", "codex": "Codex"}

func rulesList(rs []Rule) string {
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d. %s", r.ID, r.Text)
		if r.By != "you" {
			fmt.Fprintf(&b, " (written down by %s)", r.By)
		}
	}
	return b.String()
}

// rulesMark tells one version of the rules from another; "" is no rules.
func rulesMark(rs []Rule) string {
	if len(rs) == 0 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(rulesList(rs))))[:16]
}

const rulesHow = "They hold for all your work until the user changes them. What the user tells you directly in this session comes first, " +
	"and so do the instructions and notes of the project you work in where they are about that project (for example a repository where the user wants to commit by hand). " +
	"A rule does not make a risky step safe: never commit secrets, never overwrite other people's work."

// rulesIntro is the part of the start-up text with the rules.
func (s *Server) rulesIntro(ctx context.Context, sess *Session) string {
	rs, err := s.st.RulesOf(ctx, sess)
	if err != nil {
		return ""
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET rules=$2 WHERE id=$1`, sess.ID, rulesMark(rs))
	if len(rs) == 0 {
		return ""
	}
	return "\nThe user's rules for every agent. " + rulesHow + "\n" + rulesList(rs)
}

// rulesNews gives a session the rules when they changed since it last read them.
func (s *Server) rulesNews(ctx context.Context, sess *Session) string {
	rs, err := s.st.RulesOf(ctx, sess)
	if err != nil {
		return ""
	}
	// in one step, so that tools running side by side do not each bring them
	tag, err := s.st.db.Exec(ctx, `UPDATE sessions SET rules=$2 WHERE id=$1 AND rules<>$2`, sess.ID, rulesMark(rs))
	if err != nil || tag.RowsAffected() == 0 {
		return ""
	}
	if len(rs) == 0 {
		return fromAA + " The user removed the rules for every agent: none hold any more."
	}
	return fromAA + " The user's rules for every agent changed. This is the whole list now; follow it from here on, and carry on with what you were doing. " +
		rulesHow + "\n" + rulesList(rs)
}

// ruleOp lists and changes the rules. me is nil when the human is calling. A session may write
// down a rule the user gave it; changing and removing them is the user's alone.
func (s *Server) ruleOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st := s.st
	rs, err := st.Rules(ctx)
	if err != nil {
		return "", err
	}
	if op == "rules" {
		if len(rs) == 0 {
			return "No rules yet.", nil
		}
		if me != nil {
			return rulesList(rulesFor(rs, me.Agent)), nil
		}
		for i := range rs {
			if n := agentNames[rs[i].Agent]; n != "" {
				rs[i].Text = "[" + n + " only] " + rs[i].Text
			}
		}
		return rulesList(rs), nil
	}
	who, sid := "you", ""
	if me != nil {
		if who, sid = me.Name, me.ID; op != "rule_add" {
			return "", errors.New("only the user changes or removes a rule: ask them to do it on the Rules page")
		}
	}

	var old *Rule
	if op != "rule_add" {
		id, _ := strconv.ParseInt(strings.TrimLeft(strings.TrimSpace(a["id"]), "#"), 10, 64)
		for i := range rs {
			if rs[i].ID == id {
				old = &rs[i]
			}
		}
		if old == nil {
			return "", fmt.Errorf("there is no rule %s", strings.TrimSpace(a["id"]))
		}
	}
	const when = " Agents at work read it at their next step, the others when they next do something."
	if op == "rule_remove" {
		if err := st.Exec(ctx, `DELETE FROM rules WHERE id=$1`, old.ID); err != nil {
			return "", err
		}
		st.Event(ctx, "", "rule", "removed: "+old.Text)
		return fmt.Sprintf("Removed rule %d.", old.ID) + when, nil
	}

	text, agent := ruleAgent(oneLine(a["text"]))
	if v, given := a["agent"]; given {
		agent = strings.ToLower(strings.TrimSpace(v))
		if agent == "all" {
			agent = ""
		}
	} else if agent == "" && old != nil {
		agent = old.Agent
	}
	if text == "" && old != nil { // only who it is for changes
		text = old.Text
	}
	switch {
	case agent != "" && agentNames[agent] == "":
		return "", fmt.Errorf("a rule is for all, claude or codex, not %q", agent)
	case text == "":
		return "", errors.New("what is the rule?")
	case len([]rune(text)) > maxRuleLen:
		return "", fmt.Errorf("too long: every agent carries every rule, so keep it under %d characters", maxRuleLen)
	case old == nil && len(rs) >= maxRules:
		return "", fmt.Errorf("there are %d rules already, and every agent carries them all: remove one first", len(rs))
	}
	for _, r := range rs {
		if strings.EqualFold(r.Text, text) && (r.Agent == "" || agent == "" || r.Agent == agent) && (old == nil || r.ID != old.ID) {
			return "", fmt.Errorf("rule %d says that already", r.ID)
		}
	}
	const others = `DELETE FROM rule_checks c USING sessions s WHERE c.rule_id=$1 AND s.id=c.session_id AND s.agent<>$2`
	if old != nil && old.Text == text && old.Agent == "" && agent != "" { // for fewer: what it says, and how those follow it, stays
		if err := st.Exec(ctx, `UPDATE rules SET agent=$2 WHERE id=$1`, old.ID, agent); err != nil {
			return "", err
		}
		_ = st.Exec(ctx, others, old.ID, agent)
		st.Event(ctx, "", "rule", "only for "+agentNames[agent]+" now: "+text)
		return fmt.Sprintf("Rule %d is only for %s now. The others drop it at their next step.", old.ID, agentNames[agent]), nil
	}
	if old != nil {
		if err := st.Exec(ctx, `UPDATE rules SET text=$2, by_name=$3, agent=$4, updated_at=now() WHERE id=$1`, old.ID, text, who, agent); err != nil {
			return "", err
		}
		_ = st.Exec(ctx, `DELETE FROM rule_checks WHERE rule_id=$1`, old.ID) // it says something else now
		st.Event(ctx, "", "rule", "changed: "+text)
		return fmt.Sprintf("Changed rule %d.", old.ID) + when, nil
	}
	var id int64
	if err := st.db.QueryRow(ctx, `INSERT INTO rules (text, by_name, agent) VALUES ($1,$2,$3) RETURNING id`, text, who, agent).Scan(&id); err != nil {
		return "", err
	}
	st.Event(ctx, sid, "rule", "added: "+text)
	if me != nil { // it speaks for the user to everybody: they should know
		notify(me.Name+" added a rule for "+cmp.Or(agentNames[agent], "all")+" agents", text, "http://"+dialAddr(s.c().Addr)+"/rules.html")
	}
	if agent != "" {
		return fmt.Sprintf("Added rule %d, only for %s.", id, agentNames[agent]) + when, nil
	}
	return fmt.Sprintf("Added rule %d.", id) + when, nil
}

var ruleAgentRe = regexp.MustCompile(`(?i)^(claude(?: code)?|codex)(?: only)?\s*:\s*`)

// ruleAgent takes "codex: ..." off a rule: who it is for, where there is only text to say it in
// (Telegram, the command line).
func ruleAgent(text string) (string, string) {
	m := ruleAgentRe.FindStringSubmatch(text)
	if m == nil {
		return text, ""
	}
	return text[len(m[0]):], strings.ToLower(strings.Fields(m[1])[0])
}
