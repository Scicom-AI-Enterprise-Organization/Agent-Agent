package main

// Several supervisors can share one Postgres: the laptop, a GPU box, another laptop. Each
// one looks after the sessions on its own machine. Goals, messages, the board and the
// dashboard span all of them, because they live in the database.
//
// What only the owning machine can do (type into a terminal, reopen a session) is passed
// to it as a row in `commands`.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"time"
)

func (s *Server) mine(sess *Session) bool {
	return sess.Machine == "" || sess.Machine == s.st.Machine
}

// heartbeat tells the others this supervisor is alive.
func (s *Server) heartbeat(ctx context.Context) {
	_ = s.st.Exec(ctx, `INSERT INTO machines (name, os, version, seen_at) VALUES ($1,$2,$3,now())
		ON CONFLICT (name) DO UPDATE SET os=excluded.os, version=excluded.version, seen_at=now()`,
		s.st.Machine, runtime.GOOS, version)
}

// remote queues something for the supervisor on the session's machine.
func (s *Server) remote(ctx context.Context, sess *Session, kind, text string) (string, error) {
	var seen time.Time
	err := s.st.db.QueryRow(ctx, `SELECT seen_at FROM machines WHERE name=$1`, sess.Machine).Scan(&seen)
	if err != nil || time.Since(seen) > 2*time.Minute {
		return "", fmt.Errorf("the supervisor on %s is not running, so %s cannot be reached", sess.Machine, sess.Name)
	}
	if err := s.st.Exec(ctx, `INSERT INTO commands (machine, session_id, kind, text) VALUES ($1,$2,$3,$4)`,
		sess.Machine, sess.ID, kind, text); err != nil {
		return "", err
	}
	return fmt.Sprintf("Passed to the supervisor on %s.", sess.Machine), nil
}

// commands runs what other supervisors (or a dashboard on another machine) asked of us.
func (s *Server) commands(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		rows, err := s.st.db.Query(ctx, `UPDATE commands SET done_at=now() WHERE machine=$1 AND done_at IS NULL
			AND created_at > now() - interval '10 minutes' RETURNING id, session_id, kind, text`, s.st.Machine)
		if err != nil {
			continue
		}
		type cmd struct {
			id              int64
			sid, kind, text string
		}
		var list []cmd
		for rows.Next() {
			var c cmd
			if rows.Scan(&c.id, &c.sid, &c.kind, &c.text) == nil {
				list = append(list, c)
			}
		}
		rows.Close()
		for _, c := range list {
			sess, err := s.st.Session(ctx, c.sid)
			if err != nil || sess == nil {
				continue
			}
			result := "ok"
			switch c.kind {
			case "wake":
				if err := s.typeIn(sess, c.text); err != nil {
					result = err.Error()
					s.st.Event(ctx, sess.ID, "wake_failed", "remote: "+err.Error())
				} else {
					_ = s.st.Exec(ctx, `UPDATE sessions SET last_wake=now() WHERE id=$1`, sess.ID)
					s.st.Event(ctx, sess.ID, "wake", "asked from another machine")
				}
			case "resume":
				if err := s.reopen(ctx, sess, false, "reopened by you"); err != nil {
					result = err.Error()
				}
			case "runset":
				var w runWant
				if err := json.Unmarshal([]byte(c.text), &w); err != nil {
					result = err.Error()
				} else if _, err := s.setRun(ctx, sess, w); err != nil {
					result = err.Error()
				}
			case "title":
				if err := titleTerminal(sess, c.text); err != nil {
					result = err.Error()
				}
			default:
				result = "unknown command " + c.kind
			}
			if result != "ok" {
				log.Printf("command %s for %s: %s", c.kind, sess.Name, result)
			}
			_ = s.st.Exec(ctx, `UPDATE commands SET result=$2 WHERE id=$1`, c.id, result)
		}
	}
}

// titleTerm names a session's terminal tab after it, wherever it runs.
func (s *Server) titleTerm(ctx context.Context, sess *Session) (string, error) {
	if !s.mine(sess) {
		return s.remote(ctx, sess, "title", sess.Name)
	}
	if err := titleTerminal(sess, sess.Name); err != nil {
		return "", err
	}
	return "Named " + sess.Name + "'s terminal.", nil
}

// typeInto types into a session wherever it runs: directly when it is ours, through the
// owning supervisor when it is not.
func (s *Server) typeInto(ctx context.Context, sess *Session, text string) (string, error) {
	if !s.mine(sess) {
		return s.remote(ctx, sess, "wake", text)
	}
	if err := s.typeIn(sess, text); err != nil {
		return "", err
	}
	_ = s.st.Exec(ctx, `UPDATE sessions SET last_wake=now() WHERE id=$1`, sess.ID)
	return "Typed into " + sess.Name + ".", nil
}

// sample records what each of our live sessions is doing, once a minute. The metrics page
// is drawn from these rows.
func (s *Server) sample(ctx context.Context, alive []*Session) {
	for _, sess := range alive {
		status := sess.Status
		if sess.LimitedUntil != nil {
			status = "limited"
		}
		_ = s.st.Exec(ctx, `INSERT INTO samples (at, session_id, machine, status, has_goal)
			VALUES (date_trunc('minute', now()), $1, $2, $3,
				EXISTS(SELECT 1 FROM goals WHERE session_id=$1 AND status='active'))`,
			sess.ID, s.st.Machine, status)
	}
}

// prune drops what nobody will read again. Run once a day.
func (s *Server) prune(ctx context.Context) {
	_ = s.st.Exec(ctx, `DELETE FROM token_samples WHERE at < now() - interval '40 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM gpu_samples WHERE at < now() - interval '40 days'`)
	// A card's first move stays: it says when the card was added, however old the card is.
	_ = s.st.Exec(ctx, `DELETE FROM task_moves WHERE at < now() - interval '400 days' AND from_status <> ''`)
	_ = s.st.Exec(ctx, `DELETE FROM rule_verdicts WHERE at < now() - interval '400 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM samples WHERE at < now() - interval '40 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM commands WHERE created_at < now() - interval '2 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM notifications WHERE created_at < now() - interval '30 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM tg_chat WHERE at < now() - interval '30 days'`)
	_ = s.st.Exec(ctx, `DELETE FROM events WHERE created_at < now() - interval '90 days'`)
}
