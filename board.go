package main

// The shared board: facts any session may need ("TTS staging is on :8091"). Claims on GPUs,
// nodes and other shared resources are in resources.go, the task kanban in tasks.go.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Fact struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	By        string    `json:"by"`
	UpdatedAt time.Time `json:"updated_at"`
}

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

// boardOp handles the board and lock operations. me is nil when the human is calling.
func (s *Server) boardOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st := s.st
	who, sid := "you", ""
	if me != nil {
		who, sid = me.Name, me.ID
	}
	switch op {
	case "claim", "release", "resources", "cancel_wait":
		return s.lockOp(ctx, op, me, a)
	case "limit_set", "limit_remove":
		return s.limitOp(ctx, op, me, a)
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
		out := "Posted " + key + " to the board. Every session can read it with board_get."
		if me != nil && len(ratesIn(val)) > 0 {
			out += " If this is a limit on speed or requests that all sessions share, set it with limit_set too: the Resources page then shows it with who uses how much, and everyone who claims that resource is told."
		}
		return out, nil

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
	}
	return "", fmt.Errorf("unknown op %q", op)
}
