package main

// Telegram: the supervisor tells you when a session needs you, and your reply goes back
// into that session. Off until a bot token is set; talks to one paired chat only.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type tgUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		MessageID int64  `json:"message_id"`
		Text      string `json:"text"`
		Caption   string `json:"caption"`
		Chat      struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		From struct {
			FirstName string `json:"first_name"`
		} `json:"from"`
		ReplyTo *struct {
			MessageID int64  `json:"message_id"`
			Text      string `json:"text"`
		} `json:"reply_to_message"`
	} `json:"message"`
	Tap *struct { // a tap on a button
		ID      string `json:"id"`
		Data    string `json:"data"`
		Message *struct {
			MessageID int64 `json:"message_id"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

// tgCall makes one Bot API call. The token is part of the URL, so errors never echo it.
func tgCall(ctx context.Context, cfg Config, method string, params map[string]any, timeout time.Duration, out any) error {
	body, _ := json.Marshal(params)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(cfg.TGAPI, "/")+"/bot"+cfg.TGToken+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram %s: bad request", method)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("telegram %s: cannot reach the API", method)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("telegram %s: unexpected answer (HTTP %d)", method, resp.StatusCode)
	}
	if !env.OK {
		return fmt.Errorf("telegram %s: %s", method, env.Description)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// tgSend sends plain text (no markup, so nothing in a session's words can break it).
func tgSend(ctx context.Context, cfg Config, chat, text string, replyTo int64) (int64, error) {
	return tgSendWith(ctx, cfg, chat, text, replyTo, nil)
}

func tgSendWith(ctx context.Context, cfg Config, chat, text string, replyTo int64, markup map[string]any) (int64, error) {
	if len([]rune(text)) > 3900 { // Telegram's limit is 4096
		text = string([]rune(text)[:3900]) + "…"
	}
	p := map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}
	if markup != nil {
		p["reply_markup"] = markup
	}
	if replyTo > 0 {
		p["reply_to_message_id"] = replyTo
		p["allow_sending_without_reply"] = true
	}
	var msg struct {
		MessageID int64 `json:"message_id"`
	}
	err := tgCall(ctx, cfg, "sendMessage", p, 15*time.Second, &msg)
	return msg.MessageID, err
}

// tgButton: one button, given as its text, a line break and what a tap sends back; nil for "".
func tgButton(b string) map[string]any {
	text, data, ok := strings.Cut(b, "\n")
	if !ok || len(data) > 64 { // Telegram's limit
		return nil
	}
	return map[string]any{"inline_keyboard": [][]map[string]string{{{"text": text, "callback_data": data}}}}
}

func pairCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	n := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) % 900000
	return strconv.Itoa(int(n) + 100000)
}

// tgStatus is what the settings page shows.
func (s *Server) tgStatus() map[string]any {
	cfg := s.c()
	out := map[string]any{"configured": cfg.TGToken != "", "paired": cfg.TGChat != "", "bot": s.tgBot, "error": s.tgErr}
	if cfg.TGToken != "" && cfg.TGChat == "" {
		out["pair_code"] = s.tgPair
	}
	return out
}

// telegram runs for the life of the daemon: it waits for a token, then polls for messages.
func (s *Server) telegram(ctx context.Context) {
	s.tgPair = pairCode()
	go s.tgOutbox(ctx)
	go s.tgReader(ctx)
	var offset int64
	token := ""
	for ctx.Err() == nil {
		cfg := s.c()
		if cfg.TGToken == "" {
			token, s.tgBot, s.tgErr = "", "", ""
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		if cfg.TGToken != token { // new token: who are we?
			var me struct {
				Username string `json:"username"`
			}
			if err := tgCall(ctx, cfg, "getMe", nil, 15*time.Second, &me); err != nil {
				s.tgErr = strings.TrimPrefix(err.Error(), "telegram getMe: ")
				sleepCtx(ctx, 15*time.Second)
				continue
			}
			token, s.tgBot, s.tgErr, offset = cfg.TGToken, me.Username, "", 0
			log.Printf("telegram: connected as @%s", me.Username)
			_ = tgCall(ctx, cfg, "setMyCommands", map[string]any{"commands": tgCommands}, 15*time.Second, nil) // the menu by the text box
		}
		var updates []tgUpdate
		err := tgCall(ctx, cfg, "getUpdates", map[string]any{"offset": offset, "timeout": 25,
			"allowed_updates": []string{"message", "callback_query"}}, 40*time.Second, &updates)
		if err != nil {
			if ctx.Err() == nil {
				s.tgErr = strings.TrimPrefix(err.Error(), "telegram getUpdates: ")
				sleepCtx(ctx, 10*time.Second)
			}
			continue
		}
		s.tgErr = ""
		for _, u := range updates {
			offset = u.UpdateID + 1
			if t := u.Tap; t != nil && t.Message != nil {
				if c := s.c(); c.TGChat != "" && strconv.FormatInt(t.Message.Chat.ID, 10) == c.TGChat {
					s.tgTap(ctx, c, t.ID, t.Data, t.Message.MessageID)
				}
			}
			if u.Message == nil {
				continue
			}
			if strings.TrimSpace(u.Message.Text) == "" {
				u.Message.Text = u.Message.Caption
			}
			if strings.TrimSpace(u.Message.Text) != "" {
				s.tgHandle(ctx, u)
			} else if c := s.c(); c.TGChat != "" && strconv.FormatInt(u.Message.Chat.ID, 10) == c.TGChat {
				_, _ = tgSend(ctx, c, c.TGChat, "I can only pass on text, not voice notes, pictures or files.", 0)
			}
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

var tgCommands = []map[string]string{
	{"command": "ls", "description": "Sessions: what they do, tap one to talk to it"},
	{"command": "stop", "description": "Talk to me again, not to the chosen session"},
	{"command": "board", "description": "Shared facts and claimed resources"},
	{"command": "rules", "description": "The rules every agent follows"},
	{"command": "digest", "description": "The last 24 hours"},
	{"command": "help", "description": "How to use this chat"},
}

const tgHelp = `Agent-Agent

Just talk. I know what every agent is doing, and I remember this chat.
what should I look at first?
how did the last training of tiny tts go?
tell it to try the smaller model       passed on, its answer comes here
open a codex in Shop on high to review the cart page
give #5 the goal "all tests pass"

To say yourself who it is for:
#5 add streaming mode            by number
for tiny tts, add streaming      by a few words of its name
#5                               alone: what you write next goes to #5
all: stop using node 3           every session

A session's answer comes back here. Reply to any message about a session and your reply goes to it.

/ls                      sessions and what they are doing
/goal <session> <text>   give a session a goal (add " | check: <command>" to verify it)
/send <session|all> <text>
/stop                    stop talking to the session you chose
/wake <session>          nudge it now
/pause <session>         put its goal on hold: no checks, pushes or wake-ups
/resume <session>        take it off hold
/done <session>          mark its goal done
/drop <session>          drop its goal
/board                   shared facts and claimed resources
/rules                   the rules every agent follows
/rule <text>             add one
/digest                  what happened in the last 24 hours`

func (s *Server) tgHandle(ctx context.Context, u tgUpdate) {
	cfg := s.c()
	m := u.Message
	chat := strconv.FormatInt(m.Chat.ID, 10)
	text := strings.TrimSpace(m.Text)
	say := func(t string) { _, _ = tgSend(ctx, cfg, chat, t, 0) }

	// pairing: the first chat that sends the code from the settings page becomes the chat
	if cfg.TGChat == "" {
		if strings.Contains(text, s.tgPair) {
			if err := saveSettings(cfg.Home, map[string]string{"AA_TELEGRAM_CHAT": chat}); err != nil {
				say("Could not save the pairing: " + err.Error())
				return
			}
			s.reload()
			s.tgPair = pairCode()
			// nothing that was waiting in the chat before carries over to this one
			_ = s.st.Exec(ctx, `DELETE FROM tg_links`)
			_ = s.st.Exec(ctx, `UPDATE notifications SET tg_message_id=0 WHERE tg_message_id>0`)
			s.st.SetKV(ctx, "tg_talk", "")
			s.st.SetKV(ctx, "tg_last", "")
			s.st.Event(ctx, "", "telegram", "paired with a chat")
			say("Paired with " + s.st.Machine + ". I will tell you when a session needs you.\n\n" + tgHelp)
		} else {
			say("Send me the pairing code shown on the Agent-Agent settings page.")
		}
		return
	}
	if chat != cfg.TGChat {
		return // not our chat: say nothing
	}
	human := func(op string, args map[string]string) string {
		out, err := s.op(ctx, opReq{Op: op, Args: args})
		if err != nil {
			return "✗ " + err.Error()
		}
		return out
	}

	// a reply to one of our messages goes to the session that message was about
	replyTo, asked := "", int64(0)
	if m.ReplyTo != nil && !strings.HasPrefix(text, "/") {
		_ = s.st.db.QueryRow(ctx, `SELECT COALESCE(session_id,'') FROM notifications WHERE tg_message_id=$1
			ORDER BY id DESC LIMIT 1`, m.ReplyTo.MessageID).Scan(&replyTo)
		if replyTo == "" {
			var kept string
			_ = s.st.db.QueryRow(ctx, `SELECT session_id, CASE WHEN done THEN '' ELSE text END FROM tg_links WHERE message_id=$1`, m.ReplyTo.MessageID).Scan(&replyTo, &kept)
			if kept != "" {
				asked = m.ReplyTo.MessageID
			}
		}
	}
	// every message that comes in is in the event log, under the session it is for when there is one
	got := func(target string) {
		sid := ""
		if target != "" && target != "all" && target != "*" {
			if ss, _ := s.st.Resolve(ctx, target); len(ss) > 0 {
				sid = ss[0].ID
			}
		}
		s.st.Event(ctx, sid, "telegram_received", head(oneLine(text), 160))
	}
	if replyTo != "" {
		x, err := s.st.Session(ctx, replyTo)
		if err != nil || x == nil || x.Status == "ended" || x.Status == "dead" {
			got(replyTo)
			say("That session is not running any more, so it cannot read this.")
			return
		}
		row, err := s.tgPut(ctx, x.ID, tgIn{text: text, from: m.MessageID}, 2)
		if err != nil {
			say("✗ I could not write that down, so I did not pass it on. Send it again in a moment.")
			return
		}
		if row == 0 {
			return
		}
		ctx = context.WithoutCancel(ctx)
		out, _ := s.tgDeliver(ctx, x, text, m.MessageID)
		id, _ := tgSend(ctx, cfg, chat, out, 0)
		s.tgLink(ctx, id, x.ID, "")
		s.tgFinished(ctx, row)
		return
	}

	if strings.HasPrefix(text, "/") && !reTGStop.MatchString(text) {
		cmd, rest, _ := strings.Cut(text, " ")
		cmd = strings.ToLower(strings.SplitN(cmd, "@", 2)[0]) // "/ls@my_bot"
		rest = strings.TrimSpace(rest)
		first, more, _ := strings.Cut(rest, " ")
		more = strings.TrimSpace(more)
		switch cmd {
		case "/send": // logged when it is delivered
		case "/goal", "/wake", "/done", "/drop", "/pause", "/resume":
			got(first)
		default:
			got("")
		}
		need := func(usage string, ok bool) bool {
			if !ok {
				say("Usage: " + usage)
			}
			return ok
		}
		switch cmd {
		case "/start", "/help":
			say(tgHelp)
		case "/ls":
			live, _ := s.st.Sessions(ctx, false)
			_, _ = tgSendWith(ctx, cfg, chat, s.tgSessions(ctx)+"\nTap one to talk to it.", 0, tgButtons("talk", likely("", live, nil, s.st.KV(ctx, "tg_last")), 8))
		case "/goal":
			if need("/goal <session> <text>", first != "" && more != "") {
				goal, check := splitCheck(more)
				say(human("goal_set", map[string]string{"session": first, "goal": goal, "check": check}))
			}
		case "/send":
			if need("/send <session|all> <text>", first != "" && more != "") {
				if ss, err := s.st.Resolve(ctx, first); err == nil && len(ss) == 1 && first != "all" {
					out, _ := s.tgDeliver(ctx, ss[0], more, m.MessageID)
					id, _ := tgSend(ctx, cfg, chat, out, 0)
					s.tgLink(ctx, id, ss[0].ID, "")
				} else {
					got("")
					say(human("send", map[string]string{"to": first, "message": more}))
				}
			}
		case "/wake":
			if need("/wake <session>", first != "") {
				say(human("wake", map[string]string{"to": first, "text": more}))
			}
		case "/pause":
			if need("/pause <session>", first != "") {
				say(human("goal_pause", map[string]string{"session": first, "reason": "paused from Telegram"}))
			}
		case "/resume":
			if need("/resume <session>", first != "") {
				say(human("goal_resume", map[string]string{"session": first, "reason": "resumed from Telegram"}))
			}
		case "/done":
			if need("/done <session>", first != "") {
				say(human("goal_done", map[string]string{"session": first, "evidence": "marked done from Telegram"}))
			}
		case "/drop":
			if need("/drop <session>", first != "") {
				say(human("goal_cancel", map[string]string{"session": first, "reason": "dropped from Telegram"}))
			}
		case "/board":
			say(human("board_get", nil))
		case "/rules":
			say(human("rules", nil) + "\n\nAdd one with /rule <text>. Change or remove them on the Rules page.")
		case "/rule":
			say(human("rule_add", map[string]string{"text": rest}))
		case "/digest":
			d, err := s.buildDigest(ctx, time.Now().Add(-24*time.Hour), time.Now())
			if err != nil {
				say("✗ " + err.Error())
			} else {
				say(d.Text)
			}
		default:
			say("I don't know " + cmd + ".\n\n" + tgHelp)
		}
		return
	}

	if reTGStop.MatchString(text) {
		text = "/stop"
	}
	in := tgIn{text: text, from: m.MessageID, asked: asked}
	if m.ReplyTo != nil {
		in.quote = m.ReplyTo.Text
	}
	if _, err := s.tgPut(ctx, "", in, 1); err != nil {
		say("✗ I could not write that down, so I will not act on it. Send it again in a moment.")
		return
	}
	select {
	case s.tgWoke <- struct{}{}:
	default:
	}
}

// tgSessions is /ls: one line per live session.
func (s *Server) tgSessions(ctx context.Context) string {
	live, err := s.st.Sessions(ctx, false)
	if err != nil {
		return "✗ " + err.Error()
	}
	if len(live) == 0 {
		return "No Claude Code sessions are running."
	}
	var b strings.Builder
	for _, x := range live {
		dot := map[string]string{"busy": "🟢", "idle": "🔵", "waiting": "🟠", "restoring": "🟣"}[x.Status]
		line := dot + " " + x.Tag()
		if g, _ := s.st.ActiveGoal(ctx, x.ID); g != nil {
			state := fmt.Sprintf("goal %d/%d", g.Nudges, g.MaxNudges)
			if g.RecheckAt != nil {
				state = "waiting on a job, next check " + g.RecheckAt.Local().Format("15:04")
			}
			line += " · " + state + ": " + head(g.Text, 70)
		} else if g, _ := s.st.LastGoal(ctx, x.ID); g != nil && g.Status == "blocked" {
			line = "✋ " + x.Name + " · waiting on you: " + head(lastLine(g.Note), 90)
		} else if g != nil && g.Status == "paused" {
			line += " · goal paused: " + head(g.Text, 70)
		} else if x.Status == "waiting" {
			line += " · at a permission prompt"
		}
		if x.LimitedUntil != nil {
			line += " · " + x.limitName() + " until " + x.LimitedUntil.Local().Format("15:04")
		}
		if n := s.st.ForMe(ctx, x.ID); n > 0 {
			line += fmt.Sprintf(" · %d unread", n)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

var tgIcon = map[string]string{"blocked": "✋", "stalled": "⚠️", "done": "✅", "permission": "🟠", "limited": "⏳", "swap": "🔄", "memory": "🧠", "dead": "💀", "digest": "📋", "test": "🔔", "reply": "💬"}

// tgOutbox delivers notifications, wherever they were raised. Only the supervisor that has
// the token does this, so with several machines there is still one voice.
func (s *Server) tgOutbox(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	var failed int64 // the notification whose failure is already in the event log
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cfg := s.c()
		if cfg.TGToken == "" || cfg.TGChat == "" {
			continue
		}
		rows, err := s.st.db.Query(ctx, `SELECT id, COALESCE(session_id,''), kind, title, body, button FROM notifications
			WHERE tg_sent_at IS NULL AND created_at > now() - interval '6 hours' ORDER BY id LIMIT 10`)
		if err != nil {
			continue
		}
		type note struct {
			id                     int64
			sid, kind, title, body string
			button                 string
		}
		var list []note
		for rows.Next() {
			var n note
			if rows.Scan(&n.id, &n.sid, &n.kind, &n.title, &n.body, &n.button) == nil {
				list = append(list, n)
			}
		}
		rows.Close()
		wanted := "," + strings.ReplaceAll(cfg.TGNotify, " ", "") + ","
		for _, n := range list {
			if n.kind != "test" && n.kind != "reply" && !strings.Contains(wanted, ","+n.kind+",") {
				_ = s.st.Exec(ctx, `UPDATE notifications SET tg_sent_at=now() WHERE id=$1`, n.id)
				continue
			}
			text := n.body
			if n.kind != "digest" {
				text = strings.TrimSpace(tgIcon[n.kind] + " " + n.title + "\n\n" + n.body)
				if n.kind == "blocked" {
					text += "\n\nReply to this message to answer it."
				}
			}
			parts := []string{text}
			if n.kind == "reply" {
				parts = tgParts(text, 3)
			}
			var id int64
			var err error
			for i, p := range parts {
				var one int64
				if one, err = tgSendWith(ctx, cfg, cfg.TGChat, p, 0, tgButton(n.button)); err != nil {
					if i > 0 {
						err = nil // better cut short than sent twice
					}
					break
				}
				if id = one; n.sid != "" {
					s.tgLink(ctx, one, n.sid, "")
				}
			}
			if err != nil {
				s.tgErr = err.Error()
				if n.id != failed { // once per notification, not once per retry
					failed = n.id
					s.st.Event(ctx, n.sid, "telegram_failed", n.kind+": "+head(n.title, 120)+" ("+err.Error()+")")
				}
				break // try again on the next tick
			}
			_ = s.st.Exec(ctx, `UPDATE notifications SET tg_sent_at=now(), tg_message_id=$2 WHERE id=$1`, n.id, id)
			s.st.Event(ctx, n.sid, "telegram_sent", n.kind+": "+head(n.title, 160))
		}
	}
}
