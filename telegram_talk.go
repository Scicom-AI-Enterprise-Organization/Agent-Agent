package main

// Talking to the supervisor from Telegram. What names no session goes to Claude with the chat so
// far and what every session works on. It answers, looks something up first when it has to, passes
// work on, opens sessions, sets goals. It is one prompt with no tools: it can only ask for what is
// in tgLook and tgDo, and the supervisor does that. What sessions wrote is in that prompt too, and
// must not be able to give orders: whatever it wants done is held against the person's own words
// alone first (tgAsked), and needs a tap when they do not say it.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	tgLooks   = 2                // times it may look something up for one message
	tgFresh   = 15 * time.Minute // a message that waited longer than this, over a restart, is not acted on any more
	tgChatFor = 48 * time.Hour   // how far back the chat is remembered
)

// one reads a list that may come as a single object, or not at all.
func one[T any](b json.RawMessage) []T {
	var l []T
	var x *T
	if json.Unmarshal(b, &l) == nil {
		return l
	}
	if json.Unmarshal(b, &x) == nil && x != nil {
		return []T{*x}
	}
	return nil
}

type tgNew struct {
	Agent  string `json:"agent"`
	Folder string `json:"folder"`
	Name   string `json:"name"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Task   string `json:"task,omitempty"`
	Go     bool   `json:"go,omitempty"`
	// what it became, while it is waited for
	Opening string `json:"opening,omitempty"`
	ID      string `json:"id,omitempty"`
	Fresh   bool   `json:"fresh,omitempty"`
}

type tgAct struct {
	Act    string `json:"act"`
	Num    int    `json:"num"`
	ID     int64  `json:"id"`
	Text   string `json:"text"`
	Note   string `json:"note"`
	Status string `json:"status"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type tgSee struct {
	What string `json:"what"`
	Num  int    `json:"num"`
}

// ---- the messages that wait to be read ----

// tgIn is a message on its way to being read.
type tgIn struct {
	row, from, asked int64 // from is its id in Telegram; asked the message of ours it replies to, when that waits for a name
	text, quote      string
}

// tgPut writes down what the person wrote. state 1: Claude still has to read it, also after a restart.
// 2: it is carried out at once, and tgFinished follows. 0 comes back when it was written down before:
// Telegram gives the last messages again after a sudden stop.
func (s *Server) tgPut(ctx context.Context, sid string, in tgIn, state int) (row int64, err error) {
	err = s.st.db.QueryRow(ctx, `INSERT INTO tg_chat (chat, who, session_id, text, msg, asked, quote, state) SELECT $7,'you',$1,$2,$3,$4,$5,$6
		WHERE NOT EXISTS (SELECT 1 FROM tg_chat WHERE chat=$7 AND who='you' AND msg=$3 AND $3>0 AND text=$2 AND at > now()-interval '1 day') RETURNING id`,
		sid, in.text, in.from, in.asked, in.quote, state, s.c().TGChat).Scan(&row)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		log.Printf("telegram, chat: %v", err)
	}
	return row, err
}

// tgSaid writes down what the chat said or did, so that it knows later.
func (s *Server) tgSaid(ctx context.Context, sid, text string) {
	if strings.TrimSpace(text) != "" {
		_ = s.st.Exec(ctx, `INSERT INTO tg_chat (chat, who, session_id, text) VALUES ($3,'me',$1,$2)`, sid, text, s.c().TGChat)
	}
}

// tgTaken: from here on things happen for it, and must not happen twice. It gives back the context to
// do them with, which a stop of the supervisor does not cut.
// False when that could not be written down: then nothing may be done.
func (s *Server) tgTaken(ctx context.Context, cfg Config, row int64) (context.Context, bool) {
	ctx = context.WithoutCancel(ctx)
	if s.c().TGChat != cfg.TGChat { // another chat was paired while this was read
		return ctx, false
	}
	tag, err := s.st.db.Exec(ctx, `UPDATE tg_chat SET state=2 WHERE id=$1 AND state>0`, row)
	if err != nil || tag.RowsAffected() != 1 {
		log.Printf("telegram, message %d not taken up: %v", row, err)
		_, _ = tgSend(ctx, cfg, cfg.TGChat, "✗ I could not write down what I was about to do, so I did not do it. Send it again in a moment.", 0)
		return ctx, false
	}
	return ctx, true
}

func (s *Server) tgFinished(ctx context.Context, row int64) {
	_ = s.st.Exec(ctx, `UPDATE tg_chat SET state=0 WHERE id=$1`, row)
}

// tgCutOff tells about messages a stop came in the middle of, and waits on for sessions that were opening.
func (s *Server) tgCutOff(ctx context.Context, cfg Config) {
	rows, err := s.st.db.Query(ctx, `UPDATE tg_chat SET state=0 WHERE state=2 AND chat=$1 RETURNING text, at > now()-interval '1 hour'`, cfg.TGChat)
	if err != nil {
		return
	}
	var cut []string
	for rows.Next() {
		var t string
		var fresh bool
		if rows.Scan(&t, &fresh) == nil && fresh {
			cut = append(cut, t)
		}
	}
	rows.Close()
	for _, t := range cut {
		say := "I was stopped in the middle of “" + head(oneLine(t), 200) + "”. Look whether it was done before you send it again."
		_, _ = tgSend(ctx, cfg, cfg.TGChat, say, 0)
		s.tgSaid(ctx, "", say)
	}
	type wait struct {
		msg         int64
		text, start string
		at          time.Time
	}
	var list []wait
	if rows, err = s.st.db.Query(ctx, `SELECT message_id, text, start, at FROM tg_links WHERE done AND session_id='' AND start LIKE '%"opening":"%' AND at > now()-interval '10 minutes'`); err != nil {
		return
	}
	for rows.Next() {
		var w wait
		if rows.Scan(&w.msg, &w.text, &w.start, &w.at) == nil {
			list = append(list, w)
		}
	}
	rows.Close()
	for _, w := range list {
		var n tgNew
		if json.Unmarshal([]byte(w.start), &n) == nil {
			s.tgNames.Store(n.Opening, true)
			go s.awaitStart(context.WithoutCancel(ctx), startWant{Agent: n.Agent, Model: n.Model, Effort: n.Effort, Name: n.Opening}, n.ID, w.at)
			go s.tgArrive(ctx, cfg, w.msg, w.text, n)
		}
	}
}

// tgReader answers messages one after the other, apart from the loop that receives them: buttons
// and commands work while it thinks.
func (s *Server) tgReader(ctx context.Context) {
	looked := false
	for ctx.Err() == nil {
		var in tgIn
		if cfg := s.c(); cfg.TGToken != "" && cfg.TGChat != "" {
			if !looked {
				looked = true
				s.tgCutOff(ctx, cfg)
			}
			_ = s.st.db.QueryRow(ctx, `SELECT id, msg, asked, text, quote FROM tg_chat WHERE state=1 AND chat=$2 AND at > now()-$1::interval ORDER BY id LIMIT 1`,
				fmt.Sprintf("%d seconds", int(tgFresh.Seconds())), cfg.TGChat).Scan(&in.row, &in.from, &in.asked, &in.text, &in.quote)
			if in.row > 0 {
				s.tgText(ctx, cfg, in)
				// stopped before anything was done: it is read again at the next start
				_ = s.st.Exec(context.WithoutCancel(ctx), `UPDATE tg_chat SET state=0 WHERE id=$1 AND (state=2 OR $2)`, in.row, ctx.Err() == nil)
				continue
			}
		}
		select {
		case <-ctx.Done():
		case <-s.tgWoke:
		case <-time.After(5 * time.Second):
		}
	}
}

// tgTyping shows "typing…" until the returned function is called.
func tgTyping(ctx context.Context, cfg Config) func() {
	ctx, stop := context.WithCancel(ctx)
	go func() {
		for ctx.Err() == nil {
			_ = tgCall(ctx, cfg, "sendChatAction", map[string]any{"chat_id": cfg.TGChat, "action": "typing"}, 5*time.Second, nil)
			sleepCtx(ctx, 4*time.Second) // Telegram shows it for five
		}
	}()
	return stop
}

// tgHistory is the chat so far, oldest first: what the person wrote, what was answered and done, and
// what sessions said here.
func (s *Server) tgHistory(ctx context.Context) []string {
	rows, err := s.st.db.Query(ctx, `SELECT at, line FROM (
		SELECT c.at, CASE WHEN c.who='you' THEN 'The person' || CASE WHEN x.num IS NULL THEN '' ELSE ' to #' || x.num END ELSE 'You' END || ': ' || left(c.text, 1800) AS line
			FROM tg_chat c LEFT JOIN sessions x ON x.id=c.session_id WHERE c.state=0 AND c.chat=$2 AND c.at > now()-$1::interval
		UNION ALL SELECT n.tg_sent_at, '#' || x.num || ' ' || x.name || ' (' || n.kind || '): ' || left(n.body, CASE WHEN n.kind='reply' THEN 1200 ELSE 350 END)
			FROM notifications n JOIN sessions x ON x.id=n.session_id WHERE n.tg_message_id > 0 AND n.tg_sent_at > now()-$1::interval
		) c ORDER BY at DESC LIMIT 30`, fmt.Sprintf("%d seconds", int(tgChatFor.Seconds())), s.c().TGChat)
	if err != nil {
		log.Printf("telegram, chat: %v", err)
		return nil
	}
	defer rows.Close()
	var out []string
	size := 0
	for rows.Next() {
		var at time.Time
		var line string
		if rows.Scan(&at, &line) != nil {
			continue
		}
		if size += len(line); size > 16000 {
			break
		}
		out = append([]string{at.Local().Format("Mon 15:04") + " " + oneLine(line)}, out...)
	}
	return out
}

// ---- what it may look up ----

// talkOf is the end of what was said in a session, by both sides.
func talkOf(path string, max int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const window = 3 << 20
	if st, err := f.Stat(); err == nil && st.Size() > window {
		_, _ = f.Seek(st.Size()-window, io.SeekStart)
	}
	var said []string
	add := func(who, t string, n int) {
		if t = strings.TrimSpace(t); t != "" && !strings.HasPrefix(t, "<") {
			said = append(said, who+": "+head(t, n))
		}
	}
	codex := isCodexRollout(path)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		if codex {
			var l rolloutLine
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "response_item" && l.Payload.Type == "message" {
				if l.Payload.Role == "assistant" {
					add("IT SAID", l.text(), 3000)
				} else if l.Payload.Role == "user" {
					add("IT WAS TOLD", l.text(), 900)
				}
			}
			continue
		}
		var e struct {
			Type      string `json:"type"`
			IsMeta    bool   `json:"isMeta"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.IsMeta || e.Sidechain {
			continue
		}
		if e.Type == "assistant" {
			add("IT SAID", promptText(e.Message.Content), 3000)
		} else if e.Type == "user" {
			add("IT WAS TOLD", promptText(e.Message.Content), 900)
		}
	}
	return tail(strings.Join(said, "\n"), max)
}

func (s *Server) tgLook(ctx context.Context, want []tgSee, live []*Session) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ops := map[string]string{"resources": "resources", "quota": "quota", "board": "board_get", "cards": "task_list", "day": "digest", "rules": "rules"}
	var b strings.Builder
	for i, w := range want {
		if i == 4 {
			break
		}
		if w.What == "agent" {
			fmt.Fprintf(&b, "\n--- agent #%d ---\n", w.Num)
			found := false
			for _, x := range live {
				if x.Num == w.Num {
					found = true
					model, effort := s.runOf(x)
					fmt.Fprintf(&b, "%s, runs on %s %s, last active %s ago. The end of its conversation:\n%s\n", x.Status, orText(model, "its default model"), effort, ago(x.LastSeen), orNone(talkOf(s.transcriptOf(ctx, x), 9000)))
				}
			}
			if !found {
				b.WriteString("not open\n")
			}
			continue
		}
		op, ok := ops[w.What]
		if !ok {
			fmt.Fprintf(&b, "\n--- %s ---\nthat cannot be looked up\n", head(w.What, 40))
			continue
		}
		out, err := s.op(ctx, opReq{Op: op})
		if err != nil {
			out = "could not be read: " + err.Error()
		}
		fmt.Fprintf(&b, "\n--- %s ---\n%s\n", w.What, head(out, 7000))
	}
	return b.String()
}

// closedLately: sessions that can be opened again.
func (s *Server) closedLately(ctx context.Context) map[int]*Session {
	out := map[int]*Session{}
	rows, err := s.st.db.Query(ctx, `SELECT num FROM sessions WHERE machine=$1 AND status IN ('ended','dead') AND last_seen > now()-interval '5 days'
		AND transcript<>'' AND id NOT IN (SELECT session_id FROM partners WHERE session_id IS NOT NULL) ORDER BY last_seen DESC LIMIT 15`, s.st.Machine)
	if err != nil {
		log.Printf("telegram, closed: %v", err)
		return out
	}
	var nums []int
	for rows.Next() {
		var n int
		if rows.Scan(&n) == nil {
			nums = append(nums, n)
		}
	}
	rows.Close()
	for _, n := range nums {
		if l, err := s.st.Resolve(ctx, fmt.Sprintf("#%d", n)); err == nil && len(l) == 1 {
			out[n] = l[0]
		}
	}
	return out
}

func kindOf(agent string) string {
	if agent == "codex" {
		return "Codex"
	}
	return "Claude Code"
}

func closedLines(closed map[int]*Session) string {
	var l []*Session
	for _, x := range closed {
		l = append(l, x)
	}
	sort.Slice(l, func(a, b int) bool { return l[a].LastSeen.After(l[b].LastSeen) })
	var out []string
	for _, x := range l {
		out = append(out, fmt.Sprintf("#%d %s (%s), folder %s, %s ago", x.Num, x.Name, kindOf(x.Agent), home(x.Cwd), ago(x.LastSeen)))
	}
	return strings.Join(out, "\n")
}

func modelLines() string {
	out := "claude: " + strings.Join(judgeModels, ", ") + "; effort " + strings.Join(efforts, ", ")
	for _, m := range codexModels() {
		out += "\ncodex: " + m.Slug + "; effort " + strings.Join(m.Efforts, ", ")
	}
	return out
}

// ---- where a new session may start ----

// beside lists the folders that lie next to those sessions worked in, by parent.
func beside(folders []string) []string {
	var out []string
	seen := map[string]bool{"~": true, "/": true}
	for _, f := range folders {
		p := filepath.Dir(f)
		if seen[p] || !strings.HasPrefix(p, "~/") {
			continue
		}
		seen[p] = true
		l, _ := os.ReadDir(unhome(p))
		var names []string
		for _, e := range l {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && len(names) < 250 {
				names = append(names, e.Name())
			}
		}
		if len(names) > 0 {
			out = append(out, p+"/: "+strings.Join(names, ", "))
		}
	}
	return out
}

func unhome(p string) string {
	if h, err := homeDir(); err == nil && (p == "~" || strings.HasPrefix(p, "~/")) {
		return h + p[1:]
	}
	return p
}

// startFolder: may a session asked for in the chat start here? A folder sessions worked in, one below
// or beside those, or a new one there. fresh: it does not exist yet. A link counts as where it leads.
func startFolder(f string, known []string) (path string, fresh bool, err error) {
	path = filepath.Clean(unhome(strings.TrimSpace(f)))
	if !filepath.IsAbs(path) {
		return "", false, fmt.Errorf("%q is not the whole path of a folder", f)
	}
	top, _ := homeDir()
	realTop, _ := filepath.EvalSymlinks(top)
	below := func(path string) string { // the part under the home folder, "" when it is not below it
		for _, t := range []string{top, realTop} {
			if rel, err := filepath.Rel(t, path); t != "" && err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
				return rel
			}
		}
		return ""
	}
	near := func(path string, known []string) bool {
		for _, part := range strings.Split(below(path), "/") {
			if strings.HasPrefix(part, ".") {
				return false
			}
		}
		for _, k := range known {
			rel, err := filepath.Rel(k, path)
			p := filepath.Dir(k)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, "../") || filepath.Dir(path) == p && below(p) != "" {
				return true
			}
		}
		return false
	}
	var as, real []string
	for _, k := range known {
		k = unhome(k)
		as = append(as, k)
		if r, err := filepath.EvalSymlinks(k); err == nil {
			real = append(real, r)
		}
	}
	far := fmt.Errorf("%s is not near a folder your agents worked in: open it from the dashboard", home(path))
	if !near(path, as) {
		return "", false, far
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		up, err := filepath.EvalSymlinks(filepath.Dir(path))
		if fi, err2 := os.Stat(up); err != nil || err2 != nil || !fi.IsDir() {
			return "", false, fmt.Errorf("there is no folder %s", home(filepath.Dir(path)))
		}
		if !near(filepath.Join(up, filepath.Base(path)), append(real, as...)) {
			return "", false, far
		}
		return path, true, nil
	}
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false, fmt.Errorf("%s leads nowhere", home(path))
	}
	if !near(r, append(real, as...)) {
		return "", false, far
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return "", false, fmt.Errorf("%s is a file", home(path))
	}
	return path, false, nil
}

// ---- what it may do ----

// tgDo carries out one action the person asked for, and says what came of it.
func (s *Server) tgDo(ctx context.Context, a tgAct, live []*Session, closed map[int]*Session) string {
	out, err := s.tgDoOp(ctx, a, live, closed)
	if err != nil {
		return "✗ " + err.Error()
	}
	return "✓ " + head(strings.TrimSpace(out), 400)
}

func (s *Server) tgDoOp(ctx context.Context, a tgAct, live []*Session, closed map[int]*Session) (string, error) {
	var x *Session
	for _, l := range live {
		if l.Num == a.Num {
			x = l
		}
	}
	if a.Act == "reopen" {
		if x = closed[a.Num]; x == nil {
			return "", fmt.Errorf("#%d is not one that closed in the last days", a.Num)
		}
	}
	args := map[string]string{}
	if x != nil {
		args["session"] = x.ID
	}
	op := ""
	switch a.Act {
	case "tell":
		if x == nil {
			break
		}
		out, ok := s.tgDeliver(ctx, x, a.Text, 0)
		if !ok {
			return "", errors.New(strings.TrimPrefix(out, "✗ "))
		}
		return out, nil
	case "everyone":
		op, args = "send", map[string]string{"to": "all", "message": a.Text}
	case "goal":
		if _, check := splitCheck(a.Text); check != "" { // it would run as a command on this computer
			return "", errors.New("a goal with a check command is set by you: /goal <session> <text> | check: <command>")
		}
		op, args["goal"] = "goal_set", a.Text
	case "goal_pause", "goal_resume", "goal_done", "goal_drop":
		op, args["reason"] = a.Act, "asked from Telegram"
		if a.Act == "goal_drop" {
			op = "goal_cancel"
		}
	case "model":
		op, args["model"], args["effort"] = "run_set", a.Model, a.Effort
	case "compact":
		op, args["compact"], args["focus"] = "run_set", "true", a.Text
	case "rename":
		op, args["name"] = "rename", a.Text
	case "reopen":
		op = "resume"
	case "card":
		op, args = "task_add", map[string]string{"title": a.Text, "note": a.Note, "status": a.Status}
		if x != nil {
			args["assign"] = x.ID
		}
	case "card_move":
		op, args = "task_update", map[string]string{"id": fmt.Sprint(a.ID), "status": a.Status}
	case "rule":
		op, args = "rule_add", map[string]string{"text": a.Text}
	default:
		return "", fmt.Errorf("I cannot do %q from here", head(a.Act, 40))
	}
	if x == nil && !strings.HasPrefix(a.Act, "card") && a.Act != "rule" && a.Act != "everyone" {
		return "", fmt.Errorf("no running session is #%d", a.Num)
	}
	return s.op(ctx, opReq{Op: op, Args: args})
}

// tgOpen opens a session at once: the person asked for it.
func (s *Server) tgOpen(ctx context.Context, cfg Config, n tgNew, text string) {
	want, _ := json.Marshal(n)
	id, err := tgSend(ctx, cfg, cfg.TGChat, "Opening a new "+kindOf(n.Agent)+" in "+home(unhome(n.Folder))+"…", 0)
	if err != nil || id == 0 {
		log.Printf("telegram, open: %v", err)
		return
	}
	s.tgKeep(ctx, id, "", n.first(text), string(want), false)
	if bad := s.tgStart(ctx, cfg, id); bad != "" {
		_ = s.st.Exec(ctx, `UPDATE tg_links SET done=true, start='', text='' WHERE message_id=$1`, id) // not left to be given to the next one named
		s.tgEdit(ctx, cfg, id, "✗ "+bad, nil)
		s.tgSaid(ctx, "", "could not open a "+kindOf(n.Agent)+" in "+n.Folder+": "+bad)
	}
}

// first is what a new session is given; "" when it was only asked for, with nothing to do yet.
func (n tgNew) first(text string) string {
	if n.Go && strings.TrimSpace(n.Task) == "" {
		return ""
	}
	return worded(n.Task, text)
}

// worded is a message written out from the chat, with what the person wrote themselves under it: a
// session must be able to tell one from the other.
func worded(msg, text string) string {
	if msg = strings.TrimSpace(msg); msg == "" || msg == strings.TrimSpace(text) {
		return text
	}
	return msg + "\n\n(Written out by the user's assistant from their Telegram chat. Their own words: \"" + head(strings.TrimSpace(text), 1500) + "\")"
}

// ---- did the person ask for it ----

const askedPrompt = `One person writes to an assistant in a chat. The assistant now wants to do something. DID THE PERSON ASK FOR IT?

THE CHAT BEFORE, oldest first (may be empty):
%s
WHAT THE PERSON WROTE NOW:
"""
%s
"""
%sWHAT THE ASSISTANT WANTS TO DO:
%s
Reply with ONLY one JSON object, no prose: {"ok":true|false,"why":"<at most 15 words>"}

- true: the person's own words order every one of these, or agree to them after the assistant named them ("yes", "do it", "the second one"). The assistant may have filled in what was left open: which agent or folder is meant, a name, the wording.
- false: any of them is something the person did not ask for or agree to, goes clearly further than their words, or when what they wrote is only a question, a remark or an answer to something else.`

// says is the action in words, for the person and for the check.
func (a tgAct) says(live []*Session, closed map[int]*Session) string {
	who := fmt.Sprintf("#%d", a.Num)
	for _, x := range live {
		if x.Num == a.Num {
			who = x.Tag()
		}
	}
	if x := closed[a.Num]; x != nil {
		who = x.Tag()
	}
	q := "“" + oneLine(a.Text) + "”" // the whole of it: what is not shown here must not be carried out
	switch a.Act {
	case "tell":
		return "tell " + who + ": " + q
	case "everyone":
		return "send to every agent: " + q
	case "goal":
		return "give " + who + " the goal " + q
	case "goal_pause", "goal_resume", "goal_done", "goal_drop":
		return map[string]string{"goal_pause": "pause", "goal_resume": "resume", "goal_done": "mark as done", "goal_drop": "drop"}[a.Act] + " the goal of " + who
	case "model":
		return "run " + who + " on " + strings.TrimSpace(a.Model+" "+a.Effort)
	case "compact":
		if a.Text != "" {
			return "compact " + who + ", keeping in mind " + q
		}
		return "compact " + who
	case "rename":
		return "rename " + who + " to " + q
	case "reopen":
		return "open " + who + " again"
	case "card":
		if a.Note != "" {
			q += " with the note “" + oneLine(a.Note) + "”"
		}
		if a.Status != "" {
			q += " in the column " + a.Status
		}
		if a.Num > 0 {
			return "put a card on the board for " + who + ": " + q
		}
		return "put a card on the board: " + q
	case "card_move":
		return fmt.Sprintf("move card #%d to %s", a.ID, a.Status)
	case "rule":
		return "add a rule for every agent: " + q
	}
	return a.Act
}

// tgAsked holds what is about to happen against what the person wrote, and nothing else: no words of a
// session are in this prompt. Not sure, or not answered: it is not done without a tap.
func (s *Server) tgAsked(ctx context.Context, cfg Config, in tgIn, acts []tgAct, opens []tgNew, live []*Session, closed map[int]*Session) bool {
	var want, chat []string
	for _, a := range acts {
		want = append(want, "- "+a.says(live, closed))
	}
	for _, n := range opens {
		want = append(want, fmt.Sprintf("- open a new %s in %s (%s) with the work: %s", kindOf(n.Agent), n.Folder, strings.TrimSpace(n.Model+" "+n.Effort), orText(oneLine(n.Task), "nothing yet")))
	}
	rows, err := s.st.db.Query(ctx, `SELECT who, text FROM (SELECT id, who, text FROM tg_chat WHERE chat=$1 AND state=0 AND at > now()-interval '12 hours' ORDER BY id DESC LIMIT 10) c ORDER BY id`, cfg.TGChat)
	if err != nil {
		return false
	}
	for rows.Next() {
		var who, text string
		if rows.Scan(&who, &text) == nil {
			chat = append(chat, map[string]string{"you": "The person: ", "me": "The assistant: "}[who]+head(oneLine(text), 1200))
		}
	}
	rows.Close()
	quote := ""
	if in.quote != "" {
		quote = "It answers this earlier message: \"" + head(oneLine(in.quote), 800) + "\"\n"
	}
	var v struct {
		OK  bool   `json:"ok"`
		Why string `json:"why"`
	}
	if err := askClaude(ctx, cfg.TGModel, fmt.Sprintf(askedPrompt, orNone(strings.Join(chat, "\n")), head(in.text, 3000), quote, strings.Join(want, "\n")), 60*time.Second, &v); err != nil {
		log.Printf("telegram, was it asked for: %v", err)
		return false
	}
	if !v.OK {
		log.Printf("telegram, not done without a tap: %s", v.Why)
	}
	return v.OK
}

// tgHeld is what waits for a tap.
type tgHeld struct {
	Do []tgAct `json:"do"`
}

// tgHold asks before it does what the person did not clearly ask for.
func (s *Server) tgHold(ctx context.Context, cfg Config, acts []tgAct, live []*Session, closed map[int]*Session) {
	say := "Shall I do this?"
	for _, a := range acts {
		say += "\n• " + a.says(live, closed)
	}
	if len([]rune(say)) > 3800 { // it would be cut, and the rest done unseen
		_, _ = tgSend(ctx, cfg, cfg.TGChat, "That is too much to show you in one message, so I did none of it. Ask for it in smaller pieces.", 0)
		return
	}
	id, _ := tgSendWith(ctx, cfg, cfg.TGChat, say, 0, tgRows([2]string{"Yes, do it", "do:go"}))
	b, _ := json.Marshal(tgHeld{acts})
	s.tgKeep(ctx, id, "", "", string(b), false)
	s.tgSaid(ctx, "", say+" (with a button, not done)")
}

// tgHeldGo does it after the tap.
func (s *Server) tgHeldGo(ctx context.Context, cfg Config, msg int64, live []*Session) (toast string) {
	var start string
	_ = s.st.db.QueryRow(ctx, `UPDATE tg_links SET done=true WHERE message_id=$1 AND NOT done AND start LIKE '{"do"%' AND at > now()-$2::interval RETURNING start`,
		msg, fmt.Sprintf("%d seconds", int(tgAskFor.Seconds()))).Scan(&start)
	var h tgHeld
	if start == "" || json.Unmarshal([]byte(start), &h) != nil {
		return "That was done already, or is too old. Write it again."
	}
	ctx = context.WithoutCancel(ctx)
	closed := s.closedLately(ctx)
	var did, all []string
	for _, a := range h.Do {
		all = append(all, a.says(live, closed))
	}
	row, err := s.tgPut(ctx, "", tgIn{text: "Yes, do it: " + strings.Join(all, "; ")}, 2)
	if err != nil {
		_ = s.st.Exec(ctx, `UPDATE tg_links SET done=false WHERE message_id=$1`, msg)
		return "That could not be written down, so it was not done. Tap again in a moment."
	}
	defer s.tgFinished(ctx, row)
	for _, a := range h.Do {
		did = append(did, s.tgDo(ctx, a, live, closed))
	}
	out := strings.Join(did, "\n")
	s.tgEdit(ctx, cfg, msg, out, nil)
	s.tgSaid(ctx, "", out)
	return ""
}

// makeFolder makes the folder of a new project: this one, and not one that came there meanwhile.
func makeFolder(path string) error {
	if err := os.Mkdir(path, 0o755); err != nil {
		return fmt.Errorf("could not make %s", home(path))
	}
	return nil
}
