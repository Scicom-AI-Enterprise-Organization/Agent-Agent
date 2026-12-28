package main

// The kanban on the board: pieces of work in four columns (to do, in progress, blocked, done),
// who is on each and the project folder it belongs to. Sessions add and move cards with the
// task_* tools; the dashboard shows them next to every session's goal.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Task struct {
	ID        int64      `json:"id"`
	Title     string     `json:"title"`
	Note      string     `json:"note"`
	Status    string     `json:"status"` // todo | doing | blocked | done
	SessionID *string    `json:"session_id"`
	Owner     string     `json:"owner"` // the session on it ("" = nobody yet)
	OwnerUp   bool       `json:"owner_up"`
	Folder    string     `json:"folder"`
	By        string     `json:"by"`
	BySession *string    `json:"by_session"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	Since     time.Time  `json:"since"`
	DoneAt    *time.Time `json:"done_at"`
}

var taskCols = map[string]string{"todo": "To do", "doing": "In progress", "blocked": "Blocked", "done": "Done"}
var taskOrder = []string{"todo", "doing", "blocked", "done"}

// taskStatus reads the column a session or the human asked for, in the words they are likely to use.
func taskStatus(s string) (string, error) {
	k := strings.Join(strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(s))), " ")
	switch k {
	case "todo", "to do", "backlog", "open", "new", "queued":
		return "todo", nil
	case "doing", "in progress", "progress", "started", "wip", "working", "active":
		return "doing", nil
	case "blocked", "waiting", "stuck", "on hold":
		return "blocked", nil
	case "done", "complete", "completed", "finished", "closed":
		return "done", nil
	}
	return "", fmt.Errorf("unknown status %q: use todo, doing, blocked or done", s)
}

const taskSelect = `SELECT t.id, t.title, t.note, t.status, t.session_id, coalesce(s.name, ''),
	coalesce(s.status NOT IN ('dead','ended'), false), t.folder, t.by_name, t.by_session, t.created_at, t.updated_at, t.done_at,
	coalesce((SELECT max(at) FROM task_moves WHERE task_id=t.id), t.updated_at)
	FROM tasks t LEFT JOIN sessions s ON s.id=t.session_id`

func scanTask(r pgx.Row) (*Task, error) {
	var t Task
	err := r.Scan(&t.ID, &t.Title, &t.Note, &t.Status, &t.SessionID, &t.Owner, &t.OwnerUp, &t.Folder, &t.By, &t.BySession,
		&t.CreatedAt, &t.UpdatedAt, &t.DoneAt, &t.Since)
	return &t, err
}

// Tasks: every open card, and the ones finished in the last two weeks.
func (st *Store) Tasks(ctx context.Context) ([]*Task, error) {
	rows, err := st.db.Query(ctx, taskSelect+` WHERE t.status <> 'done' OR t.done_at > now() - interval '14 days'
		ORDER BY (t.status = 'done'), t.id DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, rows.Err()
}

func (st *Store) Task(ctx context.Context, id int64) (*Task, error) {
	t, err := scanTask(st.db.QueryRow(ctx, taskSelect+` WHERE t.id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("there is no task #%d", id)
	}
	return t, err
}

func taskID(s string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(s), "#"), 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("give the task's number, e.g. 12 (task_list shows them)")
	}
	return n, nil
}

// assignee reads who a task is for: "me", "nobody", "codex" or "claude", or a session's name. ok=false means leave it as it is.
func (s *Server) assignee(ctx context.Context, spec string, me *Session) (sess *Session, ok bool, err error) {
	spec = strings.TrimSpace(spec)
	switch strings.ToLower(spec) {
	case "":
		return nil, false, nil
	case "nobody", "none", "-", "unassigned":
		return nil, true, nil
	case "me", "myself", "self":
		if me == nil {
			return nil, false, errors.New(`"me" only works from a session: name the session instead`)
		}
		return me, true, nil
	}
	if me == nil {
		// from the dashboard or the command line "codex" could be in any folder: a session is named there
	} else if kind := askKind(spec, me); kind != "" { // the one of that kind with the least to do
		if o := s.pick(ctx, me, kind); o != nil {
			return o, true, nil
		}
		return nil, false, fmt.Errorf("no %s session is open in your folder to take a card. ask to=%s has one started in the background and gives you its answer", kind, kind)
	}
	if spec == "all" || spec == "*" {
		return nil, false, errors.New("a task is for one session: add one per session")
	}
	list, err := s.st.Resolve(ctx, spec)
	if err != nil {
		return nil, false, err
	}
	return list[0], true, nil
}

func taskLine(t *Task) string {
	who := "nobody yet"
	if t.Owner != "" {
		who = t.Owner
		if !t.OwnerUp {
			who += " (not running)"
		}
	}
	line := fmt.Sprintf("#%d %s  [%s, %s ago", t.ID, t.Title, who, ago(t.UpdatedAt))
	if t.Folder != "" {
		line += ", " + filepath.Base(t.Folder)
	}
	line += "]"
	if n := strings.TrimSpace(t.Note); n != "" {
		line += "\n     " + head(oneLine(n), 300)
	}
	return line
}

// taskOp handles the kanban. me is nil when the human is calling (dashboard or CLI).
func (s *Server) taskOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st := s.st
	who, sid := "you", ""
	if me != nil {
		who, sid = me.Name, me.ID
	}
	// tell a session about a card someone else put in its hands, or finished for it
	tell := func(to *Session, body string) {
		if to == nil || to.ID == sid || a["tell"] == "false" {
			return
		}
		from, fromName := "user", "user"
		if me != nil {
			from, fromName = me.ID, me.Name
		}
		if st.Send(ctx, from, fromName, []*Session{to}, body) == nil {
			st.Event(ctx, to.ID, "message", "from "+fromName+": "+head(body, 120))
		}
	}
	if me != nil && (op == "task_add" || op == "task_update") && askKind(a["assign"], me) != "" {
		s.teams.mu.Lock() // two at once must not both see the same one as free
		defer s.teams.mu.Unlock()
	}
	switch op {
	case "task_add":
		title := strings.TrimSpace(a["title"])
		if title == "" {
			return "", errors.New("give the task a title")
		}
		note := strings.TrimSpace(a["note"])
		if len([]rune(title)) > 200 || len([]rune(note)) > 4000 {
			return "", errors.New("too long: titles up to 200 characters, notes up to 4000")
		}
		status := "todo"
		if a["status"] != "" {
			var err error
			if status, err = taskStatus(a["status"]); err != nil {
				return "", err
			}
		}
		owner, set, err := s.assignee(ctx, a["assign"], me)
		if err != nil {
			return "", err
		}
		if !set && me != nil && status != "todo" {
			owner = me // started, or stuck, by the one adding it
		}
		folder := strings.TrimSpace(a["folder"])
		if folder == "" && me != nil {
			folder = me.Cwd
		} else if folder == "" && owner != nil {
			folder = owner.Cwd
		}
		var oid, bySess *string
		if owner != nil {
			oid = &owner.ID
		}
		if me != nil {
			bySess = &me.ID
		}
		var id int64
		if err := st.db.QueryRow(ctx, `WITH added AS (
			INSERT INTO tasks (title, note, status, session_id, folder, by_name, by_session, done_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7, CASE WHEN $3='done' THEN now() END)
			RETURNING id, status, by_name, title, folder
		)
		INSERT INTO task_moves (task_id, from_status, to_status, by_name, title, folder)
		SELECT id, '', status, by_name, title, folder FROM added RETURNING task_id`,
			title, note, status, oid, folder, who, bySess).Scan(&id); err != nil {
			return "", err
		}
		evSid := sid
		if owner != nil {
			evSid = owner.ID
		}
		st.Event(ctx, evSid, "task", fmt.Sprintf("#%d %s: added to %s", id, head(title, 120), strings.ToLower(taskCols[status])))
		out := fmt.Sprintf("Task #%d added to %s", id, taskCols[status])
		if owner != nil {
			out += " for " + owner.Name
			if status != "done" {
				tell(owner, fmt.Sprintf("%s put a task on the board for you: #%d %s%s\nMove it with task_update: doing when you start, done with a note of the result, or blocked with the reason. "+
					"The one who added it is told then, so send no message about it.",
					who, id, title, map[bool]string{true: "\n" + note, false: ""}[note != ""]))
			}
		}
		return out + ".", nil

	case "task_update":
		id, err := taskID(a["id"])
		if err != nil {
			return "", err
		}
		t, err := st.Task(ctx, id)
		if err != nil {
			return "", err
		}
		status, title, note := t.Status, t.Title, t.Note
		if a["status"] != "" {
			if status, err = taskStatus(a["status"]); err != nil {
				return "", err
			}
		}
		if v := strings.TrimSpace(a["title"]); v != "" {
			title = v
		}
		if v, ok := a["note"]; ok {
			note = strings.TrimSpace(v)
		}
		if len([]rune(title)) > 200 || len([]rune(note)) > 4000 {
			return "", errors.New("too long: titles up to 200 characters, notes up to 4000")
		}
		owner, set, err := s.assignee(ctx, a["assign"], me)
		if err != nil {
			return "", err
		}
		oid := t.SessionID
		if set {
			oid = nil
			if owner != nil {
				oid = &owner.ID
			}
		} else if me != nil && (status == "doing" || (status == "done" && oid == nil)) && status != t.Status && (oid == nil || !t.OwnerUp) {
			oid, owner = &me.ID, me // whoever starts it (or finishes an unowned one) is on it
		}
		// A concurrent edit could otherwise record the wrong starting column.
		tag, err := st.db.Exec(ctx, `WITH moved AS (
			UPDATE tasks SET title=$2, note=$3, status=$4, session_id=$5, updated_at=now(),
				done_at = CASE WHEN $4='done' THEN coalesce(done_at, now()) END
			WHERE id=$1 AND updated_at=$6 RETURNING id, status, title, folder
		), recorded AS (
			INSERT INTO task_moves (task_id, from_status, to_status, by_name, title, folder)
			SELECT id, $7, status, $8, title, folder FROM moved WHERE status <> $7
		)
		SELECT id FROM moved`, id, title, note, status, oid, t.UpdatedAt, t.Status, who)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", fmt.Errorf("task #%d changed or was removed, read the board again", id)
		}
		var changes []string
		if status != t.Status {
			changes = append(changes, strings.ToLower(taskCols[t.Status])+" → "+strings.ToLower(taskCols[status]))
		}
		newOwner := oid != nil && (t.SessionID == nil || *t.SessionID != *oid)
		if newOwner && owner != nil {
			changes = append(changes, "now "+owner.Name+"'s")
		} else if oid == nil && t.SessionID != nil {
			changes = append(changes, "nobody's now")
		}
		if title != t.Title {
			changes = append(changes, "renamed")
		}
		if note != t.Note && note != "" {
			changes = append(changes, "note: "+head(oneLine(note), 120))
		}
		if len(changes) == 0 {
			return fmt.Sprintf("Task #%d is unchanged (%s).", id, taskCols[status]), nil
		}
		evSid := sid
		if oid != nil {
			evSid = *oid
		}
		st.Event(ctx, evSid, "task", fmt.Sprintf("#%d %s: %s", id, head(title, 120), strings.Join(changes, ", ")))
		if newOwner && owner != nil && status != "done" {
			tell(owner, fmt.Sprintf("%s gave you task #%d on the board: %s%s\nMove it with task_update: doing when you start, done with a note of the result, or blocked with the reason. "+
				"The one who added it is told then, so send no message about it.",
				who, id, title, map[bool]string{true: "\n" + note, false: ""}[note != ""]))
		}
		if (status == "done" || status == "blocked") && status != t.Status && t.BySession != nil && *t.BySession != sid && (oid == nil || *oid != *t.BySession) {
			by, err := st.Session(ctx, *t.BySession)
			open := func(o *Session) bool { return o != nil && o.Status != "dead" && o.Status != "ended" } // one whose terminal just went may be back
			if err == nil && !open(by) && me != nil {
				by = leadOf(s.team(ctx, me)) // it has closed: whoever leads now
			}
			if err == nil && open(by) {
				did := map[string]string{"done": "finished", "blocked": "cannot go on with"}[status]
				tell(by, fmt.Sprintf("%s %s task #%d you put on the board: %s%s", who, did, id, title,
					map[bool]string{true: "\n" + note, false: ""}[note != ""]))
			}
		}
		return fmt.Sprintf("Task #%d: %s.", id, strings.Join(changes, ", ")), nil

	case "task_delete":
		id, err := taskID(a["id"])
		if err != nil {
			return "", err
		}
		t, err := st.Task(ctx, id)
		if err != nil {
			return "", err
		}
		if err := st.Exec(ctx, `WITH removed AS (
			DELETE FROM tasks WHERE id=$1 RETURNING id, status, title, folder
		)
		INSERT INTO task_moves (task_id, from_status, to_status, by_name, title, folder)
		SELECT id, status, 'removed', $2, title, folder FROM removed`, id, who); err != nil {
			return "", err
		}
		evSid := sid
		if t.SessionID != nil {
			evSid = *t.SessionID
		}
		st.Event(ctx, evSid, "task", fmt.Sprintf("#%d %s: removed by %s", id, head(t.Title, 120), who))
		return fmt.Sprintf("Task #%d removed.", id), nil

	case "task_list":
		list, err := st.Tasks(ctx)
		if err != nil {
			return "", err
		}
		all := a["all"] == "true" || me == nil
		want := ""
		if a["status"] != "" {
			if want, err = taskStatus(a["status"]); err != nil {
				return "", err
			}
		}
		by := map[string][]*Task{}
		n := 0
		for _, t := range list {
			mine := me != nil && ((t.SessionID != nil && *t.SessionID == me.ID) || (t.BySession != nil && *t.BySession == me.ID) || sameDir(t.Folder, me.Cwd))
			if (!all && !mine) || (want != "" && t.Status != want) {
				continue
			}
			if t.Status == "done" && want == "" && t.DoneAt != nil && time.Since(*t.DoneAt) > 24*time.Hour {
				continue // the last day's are enough here; the dashboard has the rest
			}
			by[t.Status] = append(by[t.Status], t)
			n++
		}
		if n == 0 {
			if all {
				return "The task board is empty. Add one with task_add.", nil
			}
			return "No tasks for this folder or for you. Pass all=true to see every project's.", nil
		}
		var b strings.Builder
		if !all {
			b.WriteString("Tasks in this folder, or yours (all=true for every project):\n")
		}
		for _, k := range taskOrder {
			if len(by[k]) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\n%s (%d)\n", taskCols[k], len(by[k]))
			for _, t := range by[k] {
				b.WriteString("  " + taskLine(t) + "\n")
			}
		}
		return strings.TrimLeft(b.String(), "\n"), nil
	}
	return "", fmt.Errorf("unknown op %q", op)
}

// myTasks: the cards a session is on, for whoami.
func (st *Store) myTasks(ctx context.Context, sid string) []*Task {
	rows, err := st.db.Query(ctx, taskSelect+` WHERE t.session_id=$1 AND t.status IN ('doing','blocked','todo')
		ORDER BY array_position(ARRAY['doing','blocked','todo'], t.status), t.id LIMIT 20`, sid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		if t, err := scanTask(rows); err == nil {
			out = append(out, t)
		}
	}
	return out
}
