package main

// Several sessions of each kind in one folder. A pair (two sessions) talks directly. From three on
// somebody has to split the work, so one of them leads: the one the user chose, else the Claude Code
// session that is there longest. "codex" and "claude" as a recipient mean the one with the least to
// do, for a question (ask) and for a card on the board (task_add assign=codex) alike.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const teamFrom = 3 // sessions in one folder: from here on one of them leads

// load is what a session has on its plate.
type load struct {
	cards int  // open cards on the board, blocked ones aside
	mail  int  // messages it has not read, and questions somebody waits for
	mine  bool // one of those questions is the asker's own: a second one would be refused
	last  time.Time
}

// weight orders sessions by how soon they could start on something new.
func (l load) weight(o *Session) int {
	w := 2 * (l.cards + l.mail)
	if l.mine {
		w += 50
	}
	switch o.Status {
	case "busy":
		w++
	case "waiting": // at a permission prompt: nothing moves until the user answers
		w += 20
	}
	if o.LimitedUntil != nil && time.Until(*o.LimitedUntil) > 0 {
		w += 100
	}
	return w
}

// loads reads the plates of these sessions; last is when me wrote to each.
func (st *Store) loads(ctx context.Context, me string, list []*Session) map[string]load {
	out := map[string]load{}
	ids := []string{}
	for _, o := range list {
		ids = append(ids, o.ID)
	}
	rows, err := st.db.Query(ctx, `SELECT s.id,
		(SELECT count(*) FROM tasks t WHERE t.session_id=s.id AND t.status IN ('todo','doing')),
		(SELECT count(*) FROM messages m WHERE m.to_session=s.id AND NOT m.fyi AND (m.delivered_at IS NULL
			OR (m.asked AND m.wait_until > now() AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.answers=m.id AND a.answers > 0)))),
		EXISTS (SELECT 1 FROM messages m WHERE m.from_session=$1 AND m.to_session=s.id AND m.asked AND m.wait_until > now()
			AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.answers=m.id AND a.answers > 0)),
		coalesce((SELECT max(m.created_at) FROM messages m WHERE m.from_session=$1 AND m.to_session=s.id), 'epoch')
		FROM sessions s WHERE s.id = ANY($2)`, me, ids)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var l load
		if rows.Scan(&id, &l.cards, &l.mail, &l.mine, &l.last) == nil {
			out[id] = l
		}
	}
	return out
}

// leastBusy is the session that can start soonest. Between equals it is the one written to last:
// it knows what this is about.
func leastBusy(list []*Session, loads map[string]load) *Session {
	if len(list) == 0 {
		return nil
	}
	by := append([]*Session{}, list...)
	sort.SliceStable(by, func(i, j int) bool {
		a, b := loads[by[i].ID], loads[by[j].ID]
		if x, y := a.weight(by[i]), b.weight(by[j]); x != y {
			return x < y
		}
		if !a.last.Equal(b.last) {
			return a.last.After(b.last)
		}
		return by[i].Num < by[j].Num
	})
	return by[0]
}

// colleagues are the other open sessions in this folder that have a terminal.
func (s *Server) colleagues(ctx context.Context, me *Session) []*Session {
	var out []*Session
	for _, o := range s.mates(ctx, me) {
		if live(o) && !s.st.isPartner(ctx, o.ID) && !s.partnerStart(ctx, o) {
			out = append(out, o)
		}
	}
	return out
}

// pick is the session "codex" or "claude" means for me: nil when none is open in the folder.
func (s *Server) pick(ctx context.Context, me *Session, kind string) *Session {
	var of []*Session
	for _, o := range s.colleagues(ctx, me) {
		if o.Agent == kind {
			of = append(of, o)
		}
	}
	if len(of) < 2 {
		return leastBusy(of, nil)
	}
	return leastBusy(of, s.st.loads(ctx, me.ID, of))
}

// leadOf is who leads these sessions of one folder: nil for a pair, unless the user chose one.
func leadOf(team []*Session) *Session {
	var first, claude *Session
	for _, o := range team {
		if o.Lead {
			return o
		}
		if first == nil || o.CreatedAt.Before(first.CreatedAt) {
			first = o
		}
		if o.Agent != "codex" && (claude == nil || o.CreatedAt.Before(claude.CreatedAt)) {
			claude = o
		}
	}
	switch {
	case len(team) < teamFrom:
		return nil
	case claude != nil:
		return claude
	}
	return first
}

// team is everybody in me's folder, me included.
func (s *Server) team(ctx context.Context, me *Session) []*Session {
	return append([]*Session{me}, s.colleagues(ctx, me)...)
}

// teamIntro tells a session how the work is shared where it works. "" when nobody leads there.
func (s *Server) teamIntro(ctx context.Context, me *Session) string {
	if s.st.isPartner(ctx, me.ID) || s.partnerStart(ctx, me) {
		return "" // it answers one question and is told what it needs with it
	}
	team := s.team(ctx, me)
	lead := leadOf(team)
	if lead == nil || len(team) < 2 {
		return ""
	}
	loads := s.st.loads(ctx, me.ID, team)
	var lines []string
	for _, o := range team[1:] {
		line := mateLine(ctx, s.st, o)
		if n := loads[o.ID].cards; n > 0 {
			line = fmt.Sprintf("%s, %d open card%s)", strings.TrimSuffix(line, ")"), n, map[bool]string{true: "s"}[n > 1])
		}
		if o.ID == lead.ID {
			line += ", the lead"
		}
		lines = append(lines, line)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are %d sessions in this same folder and share its files. The others: %s. ", len(team), strings.Join(lines, "; "))
	if lead.ID == me.ID {
		b.WriteString("You lead. Work that one session finishes faster alone, do alone. Split the rest into cards with task_add: one per piece that can be done " +
			"without waiting for another, its note saying what done looks like, how to check it and which files it may change. Give each to somebody in the same call: " +
			"assign=codex or assign=claude goes to the one of that kind with the least to do, assign=<name> to one you choose. " +
			"No two open cards may change the same file; a piece that has to gets its own git worktree. Have what one built checked by another, " +
			"best by the other kind (Codex checks Claude Code's work and the other way round). You are told when a card you added is done or blocked, so do not ask how it is going: give the one who is done its next card, if there is one. " +
			"You put the parts together and answer to the user for the whole.")
	} else {
		fmt.Fprintf(&b, "`%s` leads: it splits the work into cards on the board and gives them out. For a card of yours: task_update to doing when you start, to done with a note "+
			"of what you did, where it is and how you checked it, or to blocked with the reason. The one who added the card is told, so send no message about it. "+
			"Change only the files your card names. If it names none, or you need another, ask `%s` before you edit. What the user gives you directly comes first: "+
			"put it on a card of your own, so the others see it. With no card left, stop: you are woken for the next one.", lead.Name, lead.Name)
	}
	b.WriteString(" Questions go straight to the one who knows, not through the lead: ask to=<name>, or ask to=codex / to=claude for whoever of them is free. " +
		"Never undo or overwrite another's changes without asking it first. agent-agent warns you when two of you change the same file.")
	return b.String()
}

// tellTeam gives everybody in me's folder the arrangement again, after why. It wakes nobody.
func (s *Server) tellTeam(ctx context.Context, me *Session, why string, self bool) {
	for _, o := range s.team(ctx, me) {
		if o.ID == me.ID && !self {
			continue
		}
		text := fromAA + " " + why
		if t := s.teamIntro(ctx, o); t != "" {
			text += " " + t
		}
		s.note(o.ID, text)
	}
}

// teamState remembers who was last said to lead in each folder ("" for a pair), and what it would be
// now: said only when two looks in a row agree, because /clear closes a session and opens the next.
type teamState struct {
	mu        sync.Mutex // also held while "codex" or "claude" is turned into a session and given the work
	told, now map[string]string
}

func (s *Server) saidLead(me, lead *Session) {
	s.teams.mu.Lock()
	defer s.teams.mu.Unlock()
	if s.teams.told == nil {
		s.teams.told, s.teams.now = map[string]string{}, map[string]string{}
	}
	id := ""
	if lead != nil {
		id = lead.ID
	}
	s.teams.told[realPath(me.Cwd)] = id
}

// watchTeams tells the sessions of a folder when who leads there has changed, however that came
// about: the lead closed or crashed, or only two of them are left.
func (s *Server) watchTeams(ctx context.Context, open []*Session) {
	dirs := map[string]*Session{}
	for _, o := range open {
		if h, _ := homeDir(); o.Cwd != "" && live(o) && !sameDir(o.Cwd, h) && !s.st.isPartner(ctx, o.ID) && !s.partnerStart(ctx, o) {
			dirs[realPath(o.Cwd)] = o
		}
	}
	for dir, one := range dirs {
		team := s.team(ctx, one)
		lead, id := leadOf(team), ""
		if lead != nil {
			id = lead.ID
		}
		s.teams.mu.Lock()
		if s.teams.told == nil {
			s.teams.told, s.teams.now = map[string]string{}, map[string]string{}
		}
		told, twice := s.teams.told[dir], s.teams.now[dir] == id
		s.teams.now[dir] = id
		s.teams.mu.Unlock()
		if told == id || !twice {
			continue
		}
		if len(team) > 1 {
			if lead == nil {
				s.tellTeam(ctx, one, "You are two in this folder again, so nobody leads: work together directly, with ask and send. Cards you have stay yours.", true)
			} else {
				s.tellTeam(ctx, one, fmt.Sprintf("`%s` leads in this folder now.", lead.Name), true)
			}
		}
		s.saidLead(one, lead)
	}
	s.teams.mu.Lock()
	for dir := range s.teams.told {
		if dirs[dir] == nil { // everybody left
			delete(s.teams.told, dir)
			delete(s.teams.now, dir)
		}
	}
	s.teams.mu.Unlock()
}

// setLead is the user's choice of who leads in a folder; on=false leaves it to agent-agent again.
func (s *Server) setLead(ctx context.Context, sess *Session, on bool) (string, error) {
	if !live(sess) {
		return "", errors.New("this session has closed: choose one that is open")
	}
	if !s.mine(sess) {
		return "", fmt.Errorf("%s runs on %s: choose the lead on that machine's dashboard", sess.Name, sess.Machine)
	}
	team := s.team(ctx, sess)
	if len(team) < 2 {
		return "", fmt.Errorf("%s is alone in its folder: there is nobody to lead", sess.Name)
	}
	was := leadOf(team)
	s.leadMu.Lock() // two choices at once must not leave two leads
	defer s.leadMu.Unlock()
	// closed ones too: a lead of before must not come back as a second one
	rows, err := s.st.db.Query(ctx, `SELECT id, cwd FROM sessions WHERE lead AND machine=$1`, sess.Machine)
	if err != nil {
		return "", err
	}
	before := []string{}
	for rows.Next() {
		var id, cwd string
		if rows.Scan(&id, &cwd) == nil && sameDir(cwd, sess.Cwd) {
			before = append(before, id)
		}
	}
	rows.Close()
	if err := s.st.Exec(ctx, `UPDATE sessions SET lead=($3 AND id=$1) WHERE id=$1 OR id=ANY($2)`, sess.ID, before, on); err != nil {
		return "", err
	}
	for _, o := range team {
		o.Lead = on && o.ID == sess.ID
	}
	now := leadOf(team)
	s.saidLead(sess, now)
	if (was == nil) == (now == nil) && (was == nil || was.ID == now.ID) {
		if now == nil {
			return "Nobody leads there: a pair works together directly.", nil
		}
		return fmt.Sprintf("%s leads in %s.", now.Name, home(sess.Cwd)), nil
	}
	if now == nil {
		s.tellTeam(ctx, sess, "Nobody leads in this folder any more: work together directly, with ask and send.", true)
		return "Nobody leads there now: a pair works together directly. Both are told at their next step.", nil
	}
	s.st.Event(ctx, now.ID, "lead", "leads in "+home(sess.Cwd))
	s.tellTeam(ctx, sess, fmt.Sprintf("`%s` leads in this folder now.", now.Name), true)
	return fmt.Sprintf("%s leads in %s now. The %d sessions there are told at their next step.", now.Name, home(sess.Cwd), len(team)), nil
}

// startCodex types the first message into a Codex terminal that has had none, so that it joins: until
// then Codex runs no hook, and nobody can write to it or give it work. Only when the user asks for it.
func (s *Server) startCodex(ctx context.Context, pid int) (string, error) {
	for _, p := range s.pendingTerms(nil) {
		if p.PID != pid {
			continue
		}
		sess := &Session{PID: p.PID, Cwd: p.Cwd, Host: p.Host, Agent: "codex", Status: "idle", IdleSince: &p.Started, Name: "codex", Machine: s.st.Machine, Boot: bootTime()}
		text := fromAA + " You are connected to the other sessions now. Read what you were told at the start about who works in this folder. Do nothing else until you are given work: say only that you are ready, and stop."
		if err := s.typeIn(sess, text); errors.Is(err, errTyping) {
			return "", errors.New("somebody was typing in that terminal just now: send what is there, and it joins by itself")
		} else if err != nil {
			return "", err
		}
		return "Typed a first message into the Codex terminal in " + home(p.Cwd) + ". It joins in a few seconds.", nil
	}
	return "", errors.New("no Codex terminal with that number is waiting for its first message: it may have joined already")
}

// leads marks who leads in each folder: "you" when the user chose it, "auto" when agent-agent did.
func (s *Server) leads(ctx context.Context, open []*Session) map[string]string {
	partner := map[string]bool{}
	if rows, err := s.st.db.Query(ctx, `SELECT session_id FROM partners`); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				partner[id] = true
			}
		}
		rows.Close()
	}
	homeOf, _ := homeDir() // the home folder is not a project
	dirs := map[string][]*Session{}
	for _, o := range open {
		if _, up := s.partnerUp.Load(o.Agent + "|" + realPath(o.Cwd)); up && time.Since(o.CreatedAt) < time.Minute {
			continue // a partner that is just starting
		}
		if live(o) && !partner[o.ID] && o.Cwd != "" && !sameDir(o.Cwd, homeOf) {
			k := o.Machine + "|" + realPath(o.Cwd)
			dirs[k] = append(dirs[k], o)
		}
	}
	out := map[string]string{}
	for _, team := range dirs {
		if o := leadOf(team); o != nil && len(team) > 1 {
			out[o.ID] = map[bool]string{true: "you", false: "auto"}[o.Lead]
		}
	}
	return out
}
