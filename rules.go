package main

// Rules: what the user wants of every session, whatever it works on ("commit and push when it is
// done, no need to ask"). A session gets them when it starts and after its context is compacted,
// and again at its next step when they change. A change never wakes anybody.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Rule struct {
	ID        int64     `json:"id"`
	Text      string    `json:"text"`
	By        string    `json:"by"` // "you", or the session that wrote it down for the user
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	maxRules   = 40 // every session carries them all
	maxRuleLen = 600
)

func (st *Store) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := st.db.Query(ctx, `SELECT id, text, by_name, updated_at FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Text, &r.By, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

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
	rs, err := s.st.Rules(ctx)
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
	rs, err := s.st.Rules(ctx)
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

	text := oneLine(strings.TrimSpace(a["text"]))
	switch {
	case text == "":
		return "", errors.New("what is the rule?")
	case len([]rune(text)) > maxRuleLen:
		return "", fmt.Errorf("too long: every agent carries every rule, so keep it under %d characters", maxRuleLen)
	case old == nil && len(rs) >= maxRules:
		return "", fmt.Errorf("there are %d rules already, and every agent carries them all: remove one first", len(rs))
	}
	for _, r := range rs {
		if strings.EqualFold(r.Text, text) && (old == nil || r.ID != old.ID) {
			return "", fmt.Errorf("rule %d says that already", r.ID)
		}
	}
	if old != nil {
		if err := st.Exec(ctx, `UPDATE rules SET text=$2, by_name=$3, updated_at=now() WHERE id=$1`, old.ID, text, who); err != nil {
			return "", err
		}
		_ = st.Exec(ctx, `DELETE FROM rule_checks WHERE rule_id=$1`, old.ID) // it says something else now
		st.Event(ctx, "", "rule", "changed: "+text)
		return fmt.Sprintf("Changed rule %d.", old.ID) + when, nil
	}
	var id int64
	if err := st.db.QueryRow(ctx, `INSERT INTO rules (text, by_name) VALUES ($1,$2) RETURNING id`, text, who).Scan(&id); err != nil {
		return "", err
	}
	st.Event(ctx, sid, "rule", "added: "+text)
	if me != nil { // it speaks for the user to everybody: they should know
		notify(me.Name+" added a rule for all agents", text, "http://"+dialAddr(s.c().Addr)+"/rules.html")
	}
	return fmt.Sprintf("Added rule %d.", id) + when, nil
}
