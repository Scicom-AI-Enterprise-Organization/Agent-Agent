package main

// The shared board: facts any session may need ("TTS staging is on :8091"), and claims on
// things only one session should use at a time (a GPU, a port, a staging box).

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Fact struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	By        string    `json:"by"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Lock struct {
	Resource  string    `json:"resource"`
	SessionID string    `json:"session_id"`
	Holder    string    `json:"holder"`
	Note      string    `json:"note"`
	ClaimedAt time.Time `json:"claimed_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

const (
	defaultClaim = time.Hour
	maxClaim     = 7 * 24 * time.Hour
)

func (st *Store) Facts(ctx context.Context) ([]Fact, error) {
	rows, err := st.db.Query(ctx, `SELECT key, value, by_name, updated_at FROM board ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Fact{}
	for rows.Next() {
		var f Fact
		if err := rows.Scan(&f.Key, &f.Value, &f.By, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Locks returns the claims still in force. Expired ones, and ones whose holder has exited,
// are dropped first.
func (st *Store) Locks(ctx context.Context) ([]Lock, error) {
	st.expireLocks(ctx)
	rows, err := st.db.Query(ctx, `SELECT resource, session_id, holder, note, claimed_at, expires_at
		FROM locks ORDER BY resource`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lock{}
	for rows.Next() {
		var l Lock
		if err := rows.Scan(&l.Resource, &l.SessionID, &l.Holder, &l.Note, &l.ClaimedAt, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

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
}

// Claim takes a resource for a session, or extends the session's own claim. If someone
// else holds it, the error says who and until when.
func (st *Store) Claim(ctx context.Context, sess *Session, resource, note string, d time.Duration) (*Lock, error) {
	st.expireLocks(ctx)
	if d <= 0 {
		d = defaultClaim
	}
	if d > maxClaim {
		d = maxClaim
	}
	var l Lock
	err := st.db.QueryRow(ctx, `INSERT INTO locks (resource, session_id, holder, note, expires_at)
		VALUES ($1,$2,$3,$4, now() + $5::interval)
		ON CONFLICT (resource) DO UPDATE SET expires_at=excluded.expires_at, holder=excluded.holder,
			note=CASE WHEN excluded.note='' THEN locks.note ELSE excluded.note END
		WHERE locks.session_id=excluded.session_id
		RETURNING resource, session_id, holder, note, claimed_at, expires_at`,
		resource, sess.ID, sess.Name, note, fmt.Sprintf("%d seconds", int(d.Seconds()))).
		Scan(&l.Resource, &l.SessionID, &l.Holder, &l.Note, &l.ClaimedAt, &l.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) { // held by another session
		var h Lock
		if e := st.db.QueryRow(ctx, `SELECT holder, note, expires_at FROM locks WHERE resource=$1`, resource).
			Scan(&h.Holder, &h.Note, &h.ExpiresAt); e != nil {
			return nil, e
		}
		msg := fmt.Sprintf("%s is held by %s until %s", resource, h.Holder, h.ExpiresAt.Local().Format("15:04"))
		if h.Note != "" {
			msg += " (" + h.Note + ")"
		}
		return nil, errors.New(msg + ". Use something else, wait, or ask them with send.")
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// boardOp handles the board and lock operations. me is nil when the human is calling.
func (s *Server) boardOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st := s.st
	who, sid := "you", ""
	if me != nil {
		who, sid = me.Name, me.ID
	}
	switch op {
	case "board_set":
		key, val := strings.TrimSpace(a["key"]), strings.TrimSpace(a["value"])
		if key == "" || val == "" {
			return "", errors.New("key and value are both needed")
		}
		if len(key) > 120 || len(val) > 4000 {
			return "", errors.New("too long: keys up to 120 characters, values up to 4000")
		}
		if err := st.Exec(ctx, `INSERT INTO board (key, value, by_name) VALUES ($1,$2,$3)
			ON CONFLICT (key) DO UPDATE SET value=excluded.value, by_name=excluded.by_name, updated_at=now()`,
			key, val, who); err != nil {
			return "", err
		}
		st.Event(ctx, sid, "board", key+" = "+head(val, 160))
		return "Posted " + key + " to the board. Every session can read it with board_get.", nil

	case "board_get":
		facts, err := st.Facts(ctx)
		if err != nil {
			return "", err
		}
		if key := strings.TrimSpace(a["key"]); key != "" {
			for _, f := range facts {
				if f.Key == key {
					return fmt.Sprintf("%s = %s\n(posted by %s, %s ago)", f.Key, f.Value, f.By, ago(f.UpdatedAt)), nil
				}
			}
			return "", fmt.Errorf("nothing on the board under %q", key)
		}
		var b strings.Builder
		if len(facts) == 0 {
			b.WriteString("The board is empty.\n")
		}
		for _, f := range facts {
			fmt.Fprintf(&b, "%s = %s   (%s, %s ago)\n", f.Key, f.Value, f.By, ago(f.UpdatedAt))
		}
		locks, _ := st.Locks(ctx)
		if len(locks) > 0 {
			b.WriteString("\nClaimed resources:\n")
			b.WriteString(locksText(locks))
		}
		return b.String(), nil

	case "board_delete":
		key := strings.TrimSpace(a["key"])
		tag, err := st.db.Exec(ctx, `DELETE FROM board WHERE key=$1`, key)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", fmt.Errorf("nothing on the board under %q", key)
		}
		st.Event(ctx, sid, "board", key+" removed")
		return "Removed " + key + ".", nil

	case "claim":
		if me == nil {
			return "", errors.New("only a session can claim a resource")
		}
		res := strings.TrimSpace(a["resource"])
		if res == "" || len(res) > 120 {
			return "", errors.New("name the resource (up to 120 characters), e.g. gpu-1023:4")
		}
		d := defaultClaim
		if m, err := strconv.Atoi(strings.TrimSpace(a["minutes"])); err == nil && m > 0 {
			d = time.Duration(m) * time.Minute
		}
		l, err := st.Claim(ctx, me, res, strings.TrimSpace(a["note"]), d)
		if err != nil {
			return "", err
		}
		st.Event(ctx, me.ID, "claimed", fmt.Sprintf("%s until %s", res, l.ExpiresAt.Local().Format("01-02 15:04")))
		return fmt.Sprintf("%s is yours until %s. Call claim again to extend it, release when you are done.",
			res, l.ExpiresAt.Local().Format("15:04")), nil

	case "release":
		res := strings.TrimSpace(a["resource"])
		q, args := `DELETE FROM locks WHERE resource=$1`, []any{res}
		if me != nil { // a session can only let go of its own
			q, args = q+` AND session_id=$2`, append(args, me.ID)
		}
		var holder string
		if err := st.db.QueryRow(ctx, q+` RETURNING session_id`, args...).Scan(&holder); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return "", fmt.Errorf("%s is not claimed by you", res)
			}
			return "", err
		}
		st.Event(ctx, holder, "released", res+": by "+who)
		return res + " released.", nil

	case "resources":
		locks, err := st.Locks(ctx)
		if err != nil {
			return "", err
		}
		if len(locks) == 0 {
			return "Nothing is claimed.", nil
		}
		return locksText(locks), nil
	}
	return "", fmt.Errorf("unknown op %q", op)
}

func locksText(locks []Lock) string {
	var b strings.Builder
	for _, l := range locks {
		fmt.Fprintf(&b, "%s: held by %s until %s", l.Resource, l.Holder, l.ExpiresAt.Local().Format("01-02 15:04"))
		if l.Note != "" {
			b.WriteString(" (" + l.Note + ")")
		}
		b.WriteString("\n")
	}
	return b.String()
}
