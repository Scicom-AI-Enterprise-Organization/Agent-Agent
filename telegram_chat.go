package main

// Writing to sessions from Telegram the way you write to people: "#5 add streaming mode", "for tiny
// tts, add streaming mode", or just the text, and then a tap on who it is for. What the session says
// when it stops comes back to the chat.

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	tgAskFor  = 24 * time.Hour   // how long a "who is that for?" can be answered with its buttons
	tgAskText = 15 * time.Minute // and by typing just "#5"
	tgTalkFor = 30 * time.Minute // after "#5" alone, what follows goes to #5 for this long
)

var (
	reTGNum   = regexp.MustCompile(`(?is)^(?:(?:for|to|ask|tell)\s+)?[@#]\s*(\d{1,6})\b[\s,:.\-]*(.*)$`)
	reTGNum2  = regexp.MustCompile(`(?s)^(\d{1,6})\s*:\s*(.*)$`)
	reTGFor   = regexp.MustCompile(`(?is)^(for|to|ask|tell)\s+(.+)$`)
	reTGStop  = regexp.MustCompile(`(?i)^/stop(@\S+)?$`)
	reTGWords = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

func words(s string) []string { return reTGWords.FindAllString(strings.ToLower(s), -1) }

// matches: does every word start one of the session's words? 2 when its name has them all, 1 when
// it takes the folder's name too.
func matches(ws []string, x *Session) int {
	all := func(have []string) bool {
		for _, w := range ws {
			hit := false
			for _, h := range have {
				if strings.HasPrefix(h, w) && (len(w) > 1 || h == w) {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		return len(ws) > 0
	}
	name := words(x.Name)
	if all(name) {
		return 2
	}
	if all(append(name, words(x.Cwd[strings.LastIndex(x.Cwd, "/")+1:])...)) {
		return 1
	}
	return 0
}

func best(phrase string, live []*Session) []*Session {
	ws := words(phrase)
	var by [3][]*Session
	for _, x := range live {
		m := matches(ws, x)
		by[m] = append(by[m], x)
	}
	if len(by[2]) > 0 {
		return by[2]
	}
	return by[1]
}

// addressed finds who a message is for. to has one session when that is clear, and several when it
// could be any of them. body is the message without the address, or all of it when the address was
// only words ("for tiny tts, …"). all is set for "all: …".
func addressed(text string, live []*Session) (to []*Session, body string, all bool) {
	text = strings.TrimSpace(text)
	byNum := func(n string) []*Session {
		for _, x := range live {
			if strconv.Itoa(x.Num) == n {
				return []*Session{x}
			}
		}
		return nil
	}
	for _, re := range []*regexp.Regexp{reTGNum, reTGNum2} {
		if m := re.FindStringSubmatch(text); m != nil {
			if to = byNum(m[1]); to != nil {
				return to, strings.TrimSpace(m[2]), false
			}
		}
	}
	rest, for_ := text, false
	if m := reTGFor.FindStringSubmatch(text); m != nil {
		rest, for_ = m[2], true
	}
	at := strings.HasPrefix(rest, "@")
	rest = strings.TrimPrefix(rest, "@")
	low := strings.ToLower(rest)
	if !for_ && strings.HasPrefix(low, "all:") {
		return nil, strings.TrimSpace(rest[4:]), true
	}
	// a full name, now or before
	var hit *Session
	n := 0
	for _, x := range live {
		for i, name := range append([]string{x.Name}, x.Aliases...) {
			l := strings.ToLower(name)
			if len(l) <= n || !strings.HasPrefix(low, l) || (i > 0 && hit != nil && len(l) == n) {
				continue
			}
			next := strings.TrimSpace(low[len(l):])
			sep := next == "" || strings.HasPrefix(next, ":") || strings.HasPrefix(next, ",")
			gap := len(low) > len(l) && (low[len(l)] == ' ' || low[len(l)] == '\n')
			// a one-word name followed by a space is as likely an ordinary word
			if sep || (gap && (for_ || at || strings.Contains(l, "-"))) {
				hit, n = x, len(l)
			}
		}
	}
	if hit != nil {
		return []*Session{hit}, strings.TrimSpace(strings.TrimLeft(rest[n:], " \n:,")), false
	}
	// words that point at one: "for tiny tts, add …", "tiny tts: add …"
	if i := strings.IndexAny(rest, ",:\n"); i > 0 && i <= 40 && (for_ || at || rest[i] == ':') {
		if to = best(rest[:i], live); len(to) > 0 {
			return to, text, false
		}
	}
	if for_ { // "for tiny tts add …": as many words as still point at somebody, and more than one
		fs := strings.Fields(rest)
		for k := min(len(fs), 5); k > 1 || k == len(fs) && k > 0; k-- {
			if to = best(strings.Join(fs[:k], " "), live); len(to) > 0 {
				if k == len(fs) {
					return to, "", false
				}
				return to, text, false
			}
		}
	}
	return nil, text, false
}

// likely orders the sessions by how well a message fits them: words in common, then who was talked
// to last, then who was busy most recently.
func likely(text string, live, first []*Session, last string) []*Session {
	score := map[string]int{}
	ws := words(text)
	for _, x := range live {
		have := map[string]bool{}
		for _, h := range words(x.Name + " " + x.Cwd[strings.LastIndex(x.Cwd, "/")+1:]) {
			have[h] = true
		}
		for _, w := range ws {
			if len(w) > 2 && have[w] {
				score[x.ID] += 10
			}
		}
		if x.ID == last {
			score[x.ID] += 5
		}
	}
	for i, x := range first { // in the order they were given
		score[x.ID] += 1000 * (len(first) - i)
	}
	out := append([]*Session{}, live...)
	sort.SliceStable(out, func(a, b int) bool {
		if score[out[a].ID] != score[out[b].ID] {
			return score[out[a].ID] > score[out[b].ID]
		}
		return out[a].LastSeen.After(out[b].LastSeen)
	})
	return out
}

// buttons: one per session. act is "to" (send the waiting text to it) or "talk".
func tgButtons(act string, list []*Session, max int) map[string]any {
	rows := [][]map[string]string{}
	for i, x := range list {
		if i == max && len(list) > max+1 {
			rows = append(rows, []map[string]string{{"text": fmt.Sprintf("Show all %d", len(list)), "callback_data": act + ":more"}})
			break
		}
		if i == 60 { // Telegram takes up to 100
			break
		}
		rows = append(rows, []map[string]string{{"text": x.Tag(), "callback_data": act + ":" + x.ID}})
	}
	return map[string]any{"inline_keyboard": rows}
}

func (s *Server) tgLink(ctx context.Context, msg int64, sid, text string) {
	if msg > 0 {
		_ = s.st.Exec(ctx, `INSERT INTO tg_links (message_id, session_id, text) VALUES ($1,$2,$3)
			ON CONFLICT (message_id) DO UPDATE SET session_id=excluded.session_id, text=excluded.text, at=now(), done=false`, msg, sid, text)
	}
}

// tgDeliver gives a message to a session as the human's, and says how it went. from is the human's
// own Telegram message, so that a reply to it finds the session too.
func (s *Server) tgDeliver(ctx context.Context, x *Session, text string, from int64) (string, bool) {
	out, id := s.tgDeliverID(ctx, x, text, from)
	return out, id > 0
}

// tgDeliverID also gives the id the message got, 0 when it did not go.
func (s *Server) tgDeliverID(ctx context.Context, x *Session, text string, from int64) (string, int64) {
	args := map[string]string{"to": x.ID, "message": text, "via": "telegram"}
	if _, err := s.op(ctx, opReq{Op: "send", Args: args}); err != nil {
		return "✗ " + err.Error(), 0
	}
	id, _ := strconv.ParseInt(args["id"], 10, 64)
	s.st.Event(ctx, x.ID, "telegram_received", head(oneLine(text), 160))
	s.tgSaid(ctx, x.ID, "gave it to "+x.Tag()+": "+head(text, 160))
	s.st.SetKV(ctx, "tg_last", x.ID)
	s.tgLink(ctx, from, x.ID, "")
	how := "It is working and reads this at its next step."
	switch {
	case x.LimitedUntil != nil && x.LimitedUntil.After(time.Now()):
		how = "It is stopped (" + x.limitName() + ") and reads this after " + x.LimitedUntil.Local().Format("15:04") + "."
	case x.Status == "waiting":
		how = "It is at a permission prompt: answer that at the computer, then it reads this."
	case x.Status != "busy":
		how = "Waking it up."
	}
	return "→ " + x.Tag() + "\n" + how + " Its answer comes here.", max(id, 1)
}

// talking: the session chosen with "#5" alone, while that lasts.
func (s *Server) talking(ctx context.Context, live []*Session) *Session {
	id, at, _ := strings.Cut(s.st.KV(ctx, "tg_talk"), " ")
	if n, err := strconv.ParseInt(at, 10, 64); err != nil || time.Since(time.Unix(n, 0)) > tgTalkFor {
		return nil
	}
	for _, x := range live {
		if x.ID == id {
			return x
		}
	}
	return nil
}

func (s *Server) talkTo(ctx context.Context, x *Session) string {
	s.st.SetKV(ctx, "tg_talk", x.ID+" "+strconv.FormatInt(time.Now().Unix(), 10))
	return "Now talking to " + x.Tag() + ". What you write goes to it, until 30 minutes pass without a message. /stop ends it."
}

// asksMore: a message that names a session, and also wants something the chat does itself.
var asksMore = regexp.MustCompile(`(?i)\b(open|start|create|spawn|launch|make|new|buka)\b.{0,40}\b(agents?|codex|claude|sessions?)\b`)

// tgText handles a message that is not a command and not a reply to something about a session.
func (s *Server) tgText(ctx context.Context, cfg Config, in tgIn) {
	st, text, from, asked := s.st, in.text, in.from, in.asked
	send := func(t string, sid string, markup map[string]any) int64 {
		id, _ := tgSendWith(ctx, cfg, cfg.TGChat, t, 0, markup)
		if sid != "" {
			s.tgLink(ctx, id, sid, "")
		}
		return id
	}
	live, err := st.Sessions(ctx, false)
	if err != nil {
		send("✗ "+err.Error(), "", nil)
		return
	}
	if text == "/stop" { // in line with the messages, so that it ends what they began
		st.SetKV(ctx, "tg_talk", "")
		send("Done. I read your next message again myself.", "", nil)
		return
	}
	to, body, all := addressed(text, live)
	if len(to) > 0 && !reTGNum.MatchString(text) && cfg.Judge == "claude" && asksMore.MatchString(text) {
		to, body = nil, text
	}
	if m := reTGNum.FindStringSubmatch(text); m != nil && len(to) == 0 {
		send("No running session is #"+m[1]+". /ls lists them.", "", nil)
		return
	}
	if asked > 0 && len(to) == 0 && !all { // an answer to "who is that for?" is a name, however short
		to, body = best(text, live), ""
	}
	if all && body != "" {
		var ok bool
		if ctx, ok = s.tgTaken(ctx, cfg, in.row); !ok {
			return
		}
		out, err := s.op(ctx, opReq{Op: "send", Args: map[string]string{"to": "all", "message": body}})
		if err != nil {
			out = "✗ " + err.Error()
		}
		st.Event(ctx, "", "telegram_received", head(oneLine(text), 160))
		send(out, "", nil)
		return
	}
	talk := s.talking(ctx, live)
	if len(to) == 1 || len(to) == 0 && talk != nil { // from here on nothing waits for a model
		var ok bool
		if ctx, ok = s.tgTaken(ctx, cfg, in.row); !ok {
			return
		}
	}
	if len(to) == 1 && body == "" { // only who: for the text that is waiting for that, or for what comes next
		var q int64
		var kept string
		_ = st.db.QueryRow(ctx, `UPDATE tg_links SET done=true WHERE message_id=(SELECT message_id FROM tg_links
			WHERE text<>'' AND NOT done AND (message_id=$1 OR ($1=0 AND at > now()-$2::interval)) ORDER BY at DESC, message_id DESC LIMIT 1) AND NOT done
			RETURNING message_id, text`, asked, fmt.Sprintf("%d seconds", int(tgAskText.Seconds()))).Scan(&q, &kept)
		if kept == "" {
			st.Event(ctx, to[0].ID, "telegram_received", head(oneLine(text), 160))
			send(s.talkTo(ctx, to[0]), to[0].ID, nil)
			return
		}
		out, _ := s.tgDeliver(ctx, to[0], kept, from)
		s.tgEdit(ctx, cfg, q, "“"+head(oneLine(kept), 200)+"” went to "+to[0].Tag()+".", nil)
		_ = st.Exec(ctx, `UPDATE tg_links SET session_id=$2 WHERE message_id=$1`, q, to[0].ID)
		send(out, to[0].ID, nil)
		return
	}
	if len(to) == 0 && talk != nil {
		_ = s.talkTo(ctx, talk) // it lasts from the latest message
		to, body = []*Session{talk}, text
	}
	routed, ask := false, ""
	if len(to) != 1 { // it names nobody, or a few words that fit several: Claude reads who it is for
		in.text = orText(body, text)
		first, q, read, done := s.tgRouted(ctx, cfg, in, live)
		if done || ctx.Err() != nil { // stopped while it was read: it is read again at the next start
			return
		}
		var ok bool
		if ctx, ok = s.tgTaken(ctx, cfg, in.row); !ok {
			return
		}
		ask = q
		if len(live) == 0 {
			send(orText(ask, "No session is running, so nobody can read that."), "", nil)
			return
		}
		if routed = read; len(first) > 0 {
			to = first
		}
	}
	if len(to) == 0 && !routed { // it could not be asked: fine when exactly one session is waiting on you, and no other is named
		var waiting []*Session
		for _, x := range live {
			if g, _ := st.LastGoal(ctx, x.ID); g != nil && g.Status == "blocked" {
				waiting = append(waiting, x)
			}
		}
		if len(waiting) == 1 && likely(text, live, nil, waiting[0].ID)[0] == waiting[0] {
			to = waiting
		}
	}
	if len(to) == 1 && !routed {
		out, _ := s.tgDeliver(ctx, to[0], body, from)
		send(out, to[0].ID, nil)
		return
	}
	st.Event(ctx, "", "telegram_received", head(oneLine(text), 160))
	if body == "" {
		body = text
	}
	ask = strings.TrimSpace(ask + "\nWho is that for? Tap one, or answer with its number, like #5.")
	s.tgSaid(ctx, "", ask)
	id := send(ask, "", tgButtons("to", likely(text, live, to, st.KV(ctx, "tg_last")), 6))
	s.tgLink(ctx, id, "", body)
}

// tgTap handles a tap on a button.
func (s *Server) tgTap(ctx context.Context, cfg Config, tapID, data string, msg int64) {
	st := s.st
	toast := ""
	defer func() {
		_ = tgCall(ctx, cfg, "answerCallbackQuery", map[string]any{"callback_query_id": tapID, "text": toast}, 15*time.Second, nil)
	}()
	act, id, _ := strings.Cut(data, ":")
	if act == "swap" || act == "swap!" {
		toast = s.tgSwap(ctx, cfg, msg, data)
		return
	}
	live, _ := st.Sessions(ctx, false)
	var x *Session
	for _, l := range live {
		if l.ID == id {
			x = l
		}
	}
	if act == "do" {
		toast = s.tgHeldGo(ctx, cfg, msg, live)
		return
	}
	if act == "new" {
		toast = s.tgStart(ctx, cfg, msg)
		return
	}
	if id == "more" {
		var text string
		_ = st.db.QueryRow(ctx, `SELECT text FROM tg_links WHERE message_id=$1`, msg).Scan(&text)
		_ = tgCall(ctx, cfg, "editMessageReplyMarkup", map[string]any{"chat_id": cfg.TGChat, "message_id": msg,
			"reply_markup": tgButtons(act, likely(text, live, nil, st.KV(ctx, "tg_last")), 60)}, 15*time.Second, nil)
		return
	}
	if x == nil {
		toast = "That session is not running any more."
		return
	}
	switch act {
	case "mv":
		toast = s.tgMove(ctx, cfg, msg, x)
	case "talk":
		st.Event(ctx, x.ID, "telegram_received", "talk to "+x.Tag())
		out := s.talkTo(ctx, x)
		id, _ := tgSend(ctx, cfg, cfg.TGChat, out, 0)
		s.tgLink(ctx, id, x.ID, "")
	case "to":
		var text string
		_ = st.db.QueryRow(ctx, `UPDATE tg_links SET done=true WHERE message_id=$1 AND NOT done AND text<>'' AND at > now()-$2::interval RETURNING text`,
			msg, fmt.Sprintf("%d seconds", int(tgAskFor.Seconds()))).Scan(&text)
		if text == "" {
			toast = "That message was sent already, or is too old. Write it again."
			return
		}
		out, ok := s.tgDeliver(ctx, x, text, 0)
		if !ok { // it can be tapped again
			_ = st.Exec(ctx, `UPDATE tg_links SET done=false WHERE message_id=$1`, msg)
			toast = head(out, 190)
			return
		}
		s.tgEdit(ctx, cfg, msg, "“"+head(oneLine(text), 200)+"”\n"+out, nil)
		_ = st.Exec(ctx, `UPDATE tg_links SET session_id=$2 WHERE message_id=$1`, msg, x.ID)
	}
}

// tgEdit replaces one of our messages, and its buttons.
func (s *Server) tgEdit(ctx context.Context, cfg Config, msg int64, text string, markup map[string]any) {
	p := map[string]any{"chat_id": cfg.TGChat, "message_id": msg, "text": text, "disable_web_page_preview": true}
	if markup != nil {
		p["reply_markup"] = markup
	}
	_ = tgCall(ctx, cfg, "editMessageText", p, 15*time.Second, nil)
}

// tgAnswer sends what a session said back to Telegram, when it stops after reading a message from there.
func (s *Server) tgAnswer(ctx context.Context, sess *Session, last string) {
	if strings.TrimSpace(last) == "" {
		return
	}
	tag, err := s.st.db.Exec(ctx, `UPDATE messages SET tg=2 WHERE to_session=$1 AND tg=1 AND delivered_at IS NOT NULL`, sess.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	s.st.Notify(ctx, sess.ID, "reply", sess.Tag(), strings.ReplaceAll(strings.TrimSpace(last), "**", ""))
}

// parts cuts a long text at line ends into messages Telegram takes, at most n of them.
func tgParts(text string, n int) []string {
	const size = 3800
	var out []string
	r := []rune(text)
	for len(r) > size && len(out) < n-1 {
		cut := size
		for i := size; i > size/2; i-- {
			if r[i] == '\n' {
				cut = i
				break
			}
		}
		out = append(out, string(r[:cut]))
		r = []rune(strings.TrimLeft(string(r[cut:]), "\n"))
	}
	return append(out, string(r)) // tgSend shortens the last one if it is still too long
}
