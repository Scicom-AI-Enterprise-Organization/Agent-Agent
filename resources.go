package main

// Shared resources: every GPU, node, port, staging box or rate-limited outside service a session
// uses is claimed first, so every session (and the user) can see who has what. Claims on the same
// box overlap by id (gpu-1024:0-4 and gpu-1024:4 clash), a claim can be shared (others may use
// it too, and can see who does), and a session that finds something taken can wait in line: the
// holder is asked, and it passes over by itself when they let go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Scicom-AI-Enterprise-Organization/Agent-Agent/ping"
)

type Lock struct {
	Resource  string    `json:"resource"`
	SessionID string    `json:"session_id"`
	Holder    string    `json:"holder"`
	Note      string    `json:"note"`
	Rate      string    `json:"rate"` // how much of it the session says it uses: "4 MB/s up"
	Shared    bool      `json:"shared"`
	ClaimedAt time.Time `json:"claimed_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type LockRequest struct {
	ID        int64     `json:"id"`
	Resource  string    `json:"resource"`
	SessionID string    `json:"session_id"`
	Who       string    `json:"who"`
	Minutes   int       `json:"minutes"`
	Note      string    `json:"note"`
	Rate      string    `json:"rate"` // how much of it the session says it uses: "4 MB/s up"
	Shared    bool      `json:"shared"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	defaultClaim = time.Hour
	maxClaim     = 7 * 24 * time.Hour
	requestTTL   = 24 * time.Hour
	aaSender     = "agent-agent"
)

// resParts splits "gpu-1024:0-4,6" into the box and the ids on it. A name with no ":" is the
// whole thing; a part that is not numbers ("node-3:cpu-podcast") only clashes with itself.
func resParts(r string) (box, part string, ids map[int]bool) {
	r = strings.ToLower(strings.TrimSpace(r))
	i := strings.LastIndex(r, ":")
	if i < 0 {
		return canonBox(r), "", nil
	}
	box, part = canonBox(r[:i]), r[i+1:]
	ids = map[int]bool{}
	for _, f := range strings.Split(part, ",") {
		f = strings.TrimSpace(f)
		a, b, rng := strings.Cut(f, "-")
		lo, e1 := strconv.Atoi(a)
		hi := lo
		var e2 error
		if rng {
			hi, e2 = strconv.Atoi(b)
		}
		if e1 != nil || e2 != nil || hi < lo || hi-lo > 4096 {
			return box, part, nil
		}
		for n := lo; n <= hi; n++ {
			ids[n] = true
		}
	}
	return box, part, ids
}

// clash: do two claims cover any of the same thing?
func clash(a, b string) bool {
	ba, pa, ia := resParts(a)
	bb, pb, ib := resParts(b)
	if ba != bb {
		return false
	}
	if pa == "" || pb == "" || pa == pb { // the whole box, or the same part
		return true
	}
	if ia == nil || ib == nil {
		return false
	}
	for n := range ia {
		if ib[n] {
			return true
		}
	}
	return false
}

func (st *Store) Locks(ctx context.Context) ([]Lock, error) {
	st.expireLocks(ctx)
	return st.locks(ctx)
}

func (st *Store) locks(ctx context.Context) ([]Lock, error) {
	rows, err := st.db.Query(ctx, `SELECT l.resource, l.session_id, coalesce(s.name, l.holder), l.note, l.rate, l.shared, l.claimed_at, l.expires_at
		FROM locks l LEFT JOIN sessions s ON s.id=l.session_id ORDER BY l.resource, l.claimed_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lock{}
	for rows.Next() {
		var l Lock
		if err := rows.Scan(&l.Resource, &l.SessionID, &l.Holder, &l.Note, &l.Rate, &l.Shared, &l.ClaimedAt, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (st *Store) LockRequests(ctx context.Context) ([]LockRequest, error) {
	rows, err := st.db.Query(ctx, `SELECT r.id, r.resource, r.session_id, s.name, r.minutes, r.note, r.rate, r.shared, r.created_at
		FROM lock_requests r JOIN sessions s ON s.id=r.session_id ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LockRequest{}
	for rows.Next() {
		var q LockRequest
		if err := rows.Scan(&q.ID, &q.Resource, &q.SessionID, &q.Who, &q.Minutes, &q.Note, &q.Rate, &q.Shared, &q.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// expireLocks drops claims whose time ran out or whose holder exited, and hands what they
// freed to whoever is waiting for it.
func (st *Store) expireLocks(ctx context.Context) {
	rows, err := st.db.Query(ctx, `DELETE FROM locks l USING sessions s WHERE s.id=l.session_id
		AND (l.expires_at < now() OR s.status IN ('dead','ended'))
		RETURNING l.resource, l.session_id, (l.expires_at < now())`)
	if err != nil {
		return
	}
	type gone struct {
		res, sid string
		expired  bool
	}
	var list []gone
	for rows.Next() {
		var g gone
		if rows.Scan(&g.res, &g.sid, &g.expired) == nil {
			list = append(list, g)
		}
	}
	rows.Close()
	for _, g := range list {
		why := "its holder exited"
		if g.expired {
			why = "the claim ran out"
		}
		st.Event(ctx, g.sid, "released", g.res+": "+why)
	}
	st.grantWaiting(ctx)
}

// grantWaiting gives each waiting session what it asked for, in the order they asked, once it is free.
func (st *Store) grantWaiting(ctx context.Context) {
	_ = st.Exec(ctx, `DELETE FROM lock_requests r USING sessions s WHERE s.id=r.session_id
		AND (s.status IN ('dead','ended') OR r.created_at < now() - $1::interval)`, fmt.Sprintf("%d seconds", int(requestTTL.Seconds())))
	reqs, err := st.LockRequests(ctx)
	if err != nil || len(reqs) == 0 {
		return
	}
	for _, q := range reqs {
		sess, err := st.Session(ctx, q.SessionID)
		if err != nil || sess == nil {
			continue
		}
		l, held, err := st.claim(ctx, sess, q.Resource, q.Note, q.Rate, time.Duration(q.Minutes)*time.Minute, q.Shared)
		if err != nil || len(held) > 0 {
			continue
		}
		_ = st.Exec(ctx, `DELETE FROM lock_requests WHERE id=$1`, q.ID)
		st.Event(ctx, sess.ID, "claimed", fmt.Sprintf("%s until %s (after waiting %s)", l.Resource, l.ExpiresAt.Local().Format("01-02 15:04"), ago(q.CreatedAt)))
		_ = st.Send(ctx, aaSender, aaSender, []*Session{sess}, fmt.Sprintf(
			"%s is free now and is yours until %s (you asked for it %s ago). Use it, and release it when you are done.",
			l.Resource, l.ExpiresAt.Local().Format("15:04"), ago(q.CreatedAt)))
	}
}

// claim takes a resource for a session, or extends the session's own claim on it. held lists
// the other sessions' claims in the way; nothing is taken then.
func (st *Store) claim(ctx context.Context, sess *Session, resource, note, rate string, d time.Duration, shared bool) (*Lock, []Lock, error) {
	if d <= 0 {
		d = defaultClaim
	}
	if d > maxClaim {
		d = maxClaim
	}
	tx, err := st.db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('agent-agent locks'))`); err != nil {
		return nil, nil, err
	}
	resource = canonRes(resource)
	box, _, _ := resParts(resource)
	rows, err := tx.Query(ctx, `SELECT l.resource, l.session_id, coalesce(s.name, l.holder), l.note, l.rate, l.shared, l.claimed_at, l.expires_at
		FROM locks l LEFT JOIN sessions s ON s.id=l.session_id
		WHERE l.session_id <> $1 AND l.expires_at > now() AND (lower(l.resource)=$2 OR lower(l.resource) LIKE $2 || ':%')`, sess.ID, box)
	if err != nil {
		return nil, nil, err
	}
	var held []Lock
	for rows.Next() {
		var l Lock
		if rows.Scan(&l.Resource, &l.SessionID, &l.Holder, &l.Note, &l.Rate, &l.Shared, &l.ClaimedAt, &l.ExpiresAt) == nil &&
			clash(l.Resource, resource) && !(shared && l.Shared) {
			held = append(held, l)
		}
	}
	rows.Close()
	if len(held) > 0 {
		return nil, held, nil
	}
	var l Lock
	if err := tx.QueryRow(ctx, `INSERT INTO locks (resource, session_id, holder, note, rate, shared, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6, now() + $7::interval)
		ON CONFLICT (resource, session_id) DO UPDATE SET expires_at=excluded.expires_at, holder=excluded.holder, shared=excluded.shared,
			note=CASE WHEN excluded.note='' THEN locks.note ELSE excluded.note END,
			rate=CASE WHEN excluded.rate='' THEN locks.rate ELSE excluded.rate END
		RETURNING resource, session_id, holder, note, rate, shared, claimed_at, expires_at`,
		resource, sess.ID, sess.Name, note, rate, shared, fmt.Sprintf("%d seconds", int(d.Seconds()))).
		Scan(&l.Resource, &l.SessionID, &l.Holder, &l.Note, &l.Rate, &l.Shared, &l.ClaimedAt, &l.ExpiresAt); err != nil {
		return nil, nil, err
	}
	_, _ = tx.Exec(ctx, `DELETE FROM lock_requests WHERE session_id=$1 AND lower(resource)=lower($2)`, sess.ID, resource)
	return &l, nil, tx.Commit(ctx)
}

func heldText(held []Lock) string {
	var parts []string
	for _, h := range held {
		p := fmt.Sprintf("%s is held by %s until %s", h.Resource, h.Holder, h.ExpiresAt.Local().Format("15:04"))
		if h.Shared {
			p = fmt.Sprintf("%s is in shared use by %s until %s", h.Resource, h.Holder, h.ExpiresAt.Local().Format("15:04"))
		}
		if h.Note != "" {
			p += " (" + head(oneLine(h.Note), 120) + ")"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// lockOp handles claim, release and resources. me is nil when the human is calling.
func (s *Server) lockOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st := s.st
	who := "you"
	if me != nil {
		who = me.Name
	}
	switch op {
	case "claim":
		if me == nil {
			return "", errors.New("only a session can claim a resource")
		}
		res := strings.TrimSpace(a["resource"])
		if res == "" || len(res) > 120 {
			return "", errors.New("name the resource (up to 120 characters), e.g. gpu-1024:4-6, node-3, youtube")
		}
		d := defaultClaim
		if m, err := strconv.Atoi(strings.TrimSpace(a["minutes"])); err == nil && m > 0 {
			d = time.Duration(m) * time.Minute
		}
		res = canonRes(res)
		shared, queue := a["shared"] == "true", a["queue"] == "true"
		note := strings.TrimSpace(a["note"])
		rates, err := parseRates(a["rate"])
		if err != nil {
			return "", err
		}
		rate := ratesText(rates)
		st.expireLocks(ctx)
		had := false // extending its own claim: what runs there is its own
		if mine, err := st.locks(ctx); err == nil {
			for _, x := range mine {
				had = had || (x.SessionID == me.ID && strings.EqualFold(x.Resource, res))
			}
		}
		l, held, err := st.claim(ctx, me, res, note, rate, d, shared)
		if err != nil {
			return "", err
		}
		if len(held) > 0 {
			if !queue {
				return "", fmt.Errorf("%s. Use something else, or claim again with queue=true to wait in line: "+
					"the holder is asked, and it becomes yours by itself when they release it", heldText(held))
			}
			var n int
			_ = st.db.QueryRow(ctx, `SELECT count(*) FROM lock_requests WHERE session_id=$1 AND lower(resource)=lower($2)`, me.ID, res).Scan(&n)
			if n == 0 {
				if err := st.Exec(ctx, `INSERT INTO lock_requests (resource, session_id, minutes, note, rate, shared) VALUES ($1,$2,$3,$4,$5,$6)`,
					res, me.ID, int(d.Minutes()), note, rate, shared); err != nil {
					return "", err
				}
				st.Event(ctx, me.ID, "claim_wait", fmt.Sprintf("%s (held by %s)", res, holders(held)))
				why := ""
				if note != "" {
					why = ": " + head(oneLine(note), 200)
				}
				told := map[string]bool{}
				for _, h := range held {
					if told[h.SessionID] {
						continue
					}
					told[h.SessionID] = true
					if hs, err := st.Session(ctx, h.SessionID); err == nil && hs != nil {
						_ = st.Send(ctx, me.ID, me.Name, []*Session{hs}, fmt.Sprintf(
							"%s is waiting for %s (needs it for about %s%s). You hold %s until %s. When you are done with it, release it: it passes to them by itself. If you still need it for long, tell them with send.",
							me.Name, res, durText(d), why, h.Resource, h.ExpiresAt.Local().Format("15:04")))
					}
				}
			}
			return fmt.Sprintf("%s. You are in line for %s: the holder has been asked, and you get a message when it is yours. Do something else meanwhile.", heldText(held), res), nil
		}
		kind := ""
		if l.Shared {
			kind = " (shared)"
		}
		st.Event(ctx, me.ID, "claimed", fmt.Sprintf("%s%s until %s", res, kind, l.ExpiresAt.Local().Format("01-02 15:04")))
		out := fmt.Sprintf("%s is yours%s until %s. Call claim again to extend it, release when you are done.",
			res, kind, l.ExpiresAt.Local().Format("15:04"))
		var before []Lock // what was claimed besides this: whatever else is busy, nobody has answered for
		if all, err := st.locks(ctx); err == nil {
			for _, x := range all {
				if !strings.EqualFold(x.Resource, l.Resource) || x.SessionID != l.SessionID {
					before = append(before, x)
				}
			}
		}
		if !had {
			if busy := gpuUseText(s.gpuStates(5*time.Second, res), before, res); busy != "" {
				out += " Careful: nvidia-smi shows something running there that no session had claimed: " + strings.TrimSpace(strings.ReplaceAll(busy, "\n", "; ")) +
					". It may be a production service. Unless it is yours, leave it alone, and claim other GPUs if you need them empty."
			}
		}
		return out + s.limitsOn(ctx, me, res), nil

	case "release":
		res := canonRes(a["resource"])
		q, args := `DELETE FROM locks WHERE lower(resource)=lower($1)`, []any{res}
		if me != nil { // a session can only let go of its own
			q, args = q+` AND session_id=$2`, append(args, me.ID)
		} else if h := strings.TrimSpace(a["holder"]); h != "" {
			q, args = q+` AND (holder=$2 OR session_id=$2)`, append(args, h)
		}
		rows, err := st.db.Query(ctx, q+` RETURNING session_id`, args...)
		if err != nil {
			return "", err
		}
		var sids []string
		for rows.Next() {
			var sid string
			if rows.Scan(&sid) == nil {
				sids = append(sids, sid)
			}
		}
		rows.Close()
		if len(sids) == 0 {
			if me != nil {
				// letting go of a place in line
				if tag, err := st.db.Exec(ctx, `DELETE FROM lock_requests WHERE session_id=$1 AND lower(resource)=lower($2)`, me.ID, res); err == nil && tag.RowsAffected() > 0 {
					st.Event(ctx, me.ID, "released", res+": stopped waiting")
					return "You are no longer waiting for " + res + ".", nil
				}
				return "", fmt.Errorf("%s is not claimed by you", res)
			}
			return "", fmt.Errorf("%s is not claimed", res)
		}
		for _, sid := range sids {
			st.Event(ctx, sid, "released", res+": by "+who)
		}
		st.grantWaiting(ctx)
		return res + " released.", nil

	case "cancel_wait": // the human takes a session out of a line
		id, err := strconv.ParseInt(strings.TrimSpace(a["id"]), 10, 64)
		if err != nil {
			return "", errors.New("which request?")
		}
		var res, sid string
		if err := st.db.QueryRow(ctx, `DELETE FROM lock_requests WHERE id=$1 RETURNING resource, session_id`, id).Scan(&res, &sid); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return "", errors.New("that request is gone already")
			}
			return "", err
		}
		st.Event(ctx, sid, "released", res+": taken out of the line by you")
		return "Taken out of the line for " + res + ".", nil

	case "resources":
		locks, err := st.Locks(ctx)
		if err != nil {
			return "", err
		}
		reqs, _ := st.LockRequests(ctx)
		busy := gpuUseText(s.gpuStates(8*time.Second, ""), locks, "")
		limits, _ := st.limits(ctx)
		if len(locks) == 0 && len(reqs) == 0 && len(limits) == 0 && busy == "" {
			return "Nothing is claimed.", nil
		}
		out := locksText(locks)
		if len(locks) == 0 {
			out = "Nothing is claimed.\n"
		}
		if all := shareOut(limits, locks); len(all) > 0 {
			out += "\nSpeed and rate limits:\n"
			for _, l := range all {
				out += l.line() + "\n"
			}
		}
		if len(reqs) > 0 {
			out += "\nWaiting in line:\n"
			for _, q := range reqs {
				out += fmt.Sprintf("%s: %s, for %s, since %s ago", q.Resource, q.Who, durText(time.Duration(q.Minutes)*time.Minute), ago(q.CreatedAt))
				if q.Note != "" {
					out += " (" + head(oneLine(q.Note), 120) + ")"
				}
				out += "\n"
			}
		}
		if busy != "" {
			out += "\nBusy without a claim, from nvidia-smi (production services or somebody outside agent-agent; not free):\n" + busy
		}
		return out, nil
	}
	return "", fmt.Errorf("unknown op %q", op)
}

func holders(held []Lock) string {
	var names []string
	seen := map[string]bool{}
	for _, h := range held {
		if !seen[h.Holder] {
			seen[h.Holder] = true
			names = append(names, h.Holder)
		}
	}
	return strings.Join(names, ", ")
}

func durText(d time.Duration) string {
	m := int(d.Minutes())
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

func locksText(locks []Lock) string {
	var b strings.Builder
	for _, l := range locks {
		how := "held by"
		if l.Shared {
			how = "in shared use by"
		}
		fmt.Fprintf(&b, "%s: %s %s until %s", l.Resource, how, l.Holder, l.ExpiresAt.Local().Format("01-02 15:04"))
		if l.Rate != "" {
			b.WriteString(", using " + l.Rate)
		}
		if l.Note != "" {
			b.WriteString(" (" + l.Note + ")")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// ---- noticing resources used without a claim ----

var (
	reYT     = regexp.MustCompile(`(?i)\b(yt-dlp|yt_dlp|youtube-dl|youtube_dl|pytube)\b`)
	reCUDA   = regexp.MustCompile(`CUDA_VISIBLE_DEVICES=["']?([0-9][0-9,\- ]*)`)
	reGPUJob = regexp.MustCompile(`(?i)\b(torchrun|accelerate launch|deepspeed|vllm serve|sglang\.launch_server|docker run[^\n]*--gpus)\b`)
	reSlurm  = regexp.MustCompile(`\b(sbatch|srun|salloc)\b`)
	reRawSSH = regexp.MustCompile(`(?m)(?:^|[;&|(]|\bdo\b|\bthen\b)[ \t]*(?:(?:nohup|exec|timeout[ \t]+\S+|[A-Z_]+=\S+)[ \t]+)*ssh[ \t]+([^\n]+)`)
	reNotBox = regexp.MustCompile(`^(?:-\S+[ \t]+)*(?:-[VGQO]\b|git@)`)
	reSSH    = regexp.MustCompile(`\bssh\s+(?:-\S+\s+(?:\S+\s+)?)*([A-Za-z0-9_.@-]+)`)
)

// commandOf: the shell command a tool ran (Claude Code's Bash, Codex's shell), or "".
func commandOf(tool string, input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var in struct {
		Command any    `json:"command"`
		Cmd     any    `json:"cmd"`
		Script  string `json:"script"`
	}
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	str := func(v any) string {
		switch c := v.(type) {
		case string:
			return c
		case []any:
			var p []string
			for _, x := range c {
				if s, ok := x.(string); ok {
					p = append(p, s)
				}
			}
			return strings.Join(p, " ")
		}
		return ""
	}
	if tool == "apply_patch" || tool == "Edit" || tool == "Write" || tool == "MultiEdit" {
		return ""
	}
	return strings.TrimSpace(str(in.Command) + " " + str(in.Cmd) + " " + in.Script)
}

// use is a shared resource a command uses: what to tell the session, a name to claim it under,
// and the host and GPU ids when the command names them.
type use struct{ kind, what, name, host, ids string }

// usedResource: machine is where the command runs unless it says ssh; "" when that is not known.
func usedResource(cmd, machine string) use {
	host := machine
	if m := reSSH.FindStringSubmatch(cmd); m != nil {
		host = m[1]
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
	}
	on, box := " on "+host, host
	if host == "" {
		on, box = " on a remote box", "<box>"
	}
	switch {
	case reYT.MatchString(cmd):
		return use{"youtube", "YouTube downloads (rate-limited per IP: sessions downloading at once get each other blocked)", "youtube", "", ""}
	case reCUDA.MatchString(cmd):
		ids := strings.ReplaceAll(strings.TrimSpace(reCUDA.FindStringSubmatch(cmd)[1]), " ", "")
		return use{"gpu:" + host + ":" + ids, "GPU " + ids + on, "gpu-" + box + ":" + ids, host, ids}
	case reGPUJob.MatchString(cmd):
		return use{"gpu:" + host, "GPUs" + on, "gpu-" + box + ":<ids>", host, ""}
	case reSlurm.MatchString(cmd):
		return use{"slurm:" + host, "a Slurm allocation", "<node>:<gpu ids>", "", ""}
	}
	return use{}
}

func ytName(r string) bool {
	r = strings.ToLower(r)
	return strings.Contains(r, "youtube") || strings.Contains(r, "yt")
}

// onHost: is a claim on this host (gpu-1024:0-4 for "1024", "box1024" or "gpu-1024"), and on these ids if given?
func onHost(resource, host, ids string) bool {
	box, _, have := resParts(resource)
	h := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(canonBox(host)), "gpu-"), "box")
	b := strings.TrimPrefix(box, "gpu-")
	if h == "" || !(strings.Contains(b, h) || strings.Contains(h, b)) {
		return false
	}
	if ids == "" || have == nil {
		return true
	}
	_, _, want := resParts("x:" + ids)
	for n := range want {
		if have[n] {
			return true
		}
	}
	return want == nil
}

// boxAt: the name of the box at this address, from boxes.json. A host that is only an address says
// nothing to the other sessions, so it comes back as "".
func (s *Server) boxAt(host, port string) string {
	if host == "" {
		return ""
	}
	if port == "" {
		port = "22"
	}
	s.gpus.mu.Lock()
	defer s.gpus.mu.Unlock()
	for _, b := range s.gpus.boxes {
		if len(b.SSH) == 0 {
			continue
		}
		at, p := b.SSH[len(b.SSH)-1], "22"
		for i, a := range b.SSH[:len(b.SSH)-1] {
			if a == "-p" {
				p = b.SSH[i+1]
			}
		}
		if at[strings.LastIndex(at, "@")+1:] == host && p == port {
			return b.Name
		}
	}
	if net.ParseIP(host) != nil {
		return ""
	}
	return canonBox(host)
}

// pingHowTo: how a session works on a remote box.
const pingHowTo = "`claude-ping exec \"<command>\"` runs a command over one connection that stays open and reconnects by itself; " +
	"`claude-ping run --session <name> \"<command>\"` starts a long job that outlives this computer; " +
	"`claude-ping session --session <name>` or `claude-ping logs 100` looks at it once; " +
	"`claude-ping watch --session <name>`, run in the background, ends when the job does and so tells you. " +
	"The box comes from ./claude-ping.json, from CLAUDE_PING_CONFIG=<file> (look for claude-ping*.json in the project), or from PING_HOST=<address or ~/.ssh/config name> " +
	"with PING_USER, PING_PORT and PING_KEY if needed. Do not use its follow, shell or attach (they never return), nor down " +
	"(other sessions share the connection); its sync deletes remote files that are not in the local folder. `claude-ping help` lists the rest."

// rawSSH: does this command open a plain ssh connection to a box?
func rawSSH(cmd string) bool {
	for _, m := range reRawSSH.FindAllStringSubmatch(cmd, -1) {
		if !reNotBox.MatchString(m[1]) {
			return true
		}
	}
	return false
}

// plainSSH: a reminder for a session that uses ssh by itself. Said once per half hour.
func (s *Server) plainSSH(sess *Session, tool string, input json.RawMessage) string {
	if !rawSSH(commandOf(tool, input)) {
		return ""
	}
	s.folder.mu.Lock()
	s.folder.init()
	first := s.folder.once("ssh:"+sess.ID, 30*time.Minute)
	s.folder.mu.Unlock()
	if !first {
		return ""
	}
	return fromAA + " That was plain ssh. Use claude-ping for remote boxes from now on: " + pingHowTo
}

// unclaimedUse: a reminder for a session that runs something on a shared resource it holds no
// claim on. Said once per resource per half hour.
func (s *Server) unclaimedUse(ctx context.Context, sess *Session, tool string, input json.RawMessage) string {
	cmd := commandOf(tool, input)
	if cmd == "" {
		return ""
	}
	machine := s.st.Machine
	if ping.Used(cmd) {
		machine = s.boxAt(ping.Target(cmd, sess.Cwd))
	}
	u := usedResource(cmd, machine)
	if u.kind == "" {
		return ""
	}
	locks, err := s.st.locks(ctx)
	if err != nil {
		return ""
	}
	var others []string
	for _, l := range locks {
		mine := l.SessionID == sess.ID
		switch {
		case u.kind == "youtube":
			if ytName(l.Resource) {
				if mine {
					return ""
				}
				others = append(others, fmt.Sprintf("%s by %s until %s", l.Resource, l.Holder, l.ExpiresAt.Local().Format("15:04")))
			}
		case u.host != "":
			if onHost(l.Resource, u.host, u.ids) {
				if mine {
					return ""
				}
				others = append(others, fmt.Sprintf("%s by %s until %s", l.Resource, l.Holder, l.ExpiresAt.Local().Format("15:04")))
			}
		default: // a Slurm job, or a box we have no name for: any claim of its own will do
			if mine && !ytName(l.Resource) {
				return ""
			}
		}
	}
	s.folder.mu.Lock()
	s.folder.init()
	first := s.folder.once("claim:"+sess.ID+":"+u.kind, 30*time.Minute)
	s.folder.mu.Unlock()
	if !first {
		return ""
	}
	sort.Strings(others)
	msg := fmt.Sprintf("%s That command uses %s, and you hold no claim on it. Every session claims the shared resources it uses, "+
		"so the others can see who has what: call claim with resource=%q (minutes, and a note saying what for; shared=true if others "+
		"may use it at the same time). If it is taken, claim with queue=true to wait in line. Release it when you are done.",
		fromAA, u.what, u.name)
	if len(others) > 0 {
		msg += " Claimed by others right now: " + strings.Join(others, "; ") + ". If yours overlaps, stop and use something else, or wait in line."
	}
	return msg
}
