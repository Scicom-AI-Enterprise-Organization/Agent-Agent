package main

// A daily copy of the database in one file. It is made with pg_dump, read back to see that it is whole,
// and kept in ~/.agent-agent/backups. A second copy goes to a folder the user picks, usually one that
// iCloud, Google Drive or Dropbox keeps in the cloud. That one may be slow, full or not allowed, so it
// comes after the local copy and never holds anything up.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const backupSub = "Agent-Agent backups" // the folder we make in a cloud drive

type backupState struct {
	mu    sync.Mutex // one at a time, and none during a restore
	tried time.Time

	look   sync.Mutex // the cloud drives: one look at a time, a drive can hang
	seenMu sync.Mutex
	seen   backupSeen
}

// backupLast is how the last one went, kept in the database.
type backupLast struct {
	At      time.Time `json:"at"` // the last good one
	File    string    `json:"file"`
	Bytes   int64     `json:"bytes"`
	Err     string    `json:"err,omitempty"` // of the last try
	CopyAt  time.Time `json:"copy_at"`       // the last second copy
	CopyTo  string    `json:"copy_to,omitempty"`
	CopyErr string    `json:"copy_err,omitempty"`
}

type backupPlace struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

type backupSeen struct {
	places []backupPlace
	files  []backupFile
}

var backupName = regexp.MustCompile(`^agent-agent-\d{4}-\d{2}-\d{2}-\d{6}\.dump$`)

func (s *Server) backupHome() string { return filepath.Join(s.c().Home, "backups") }

// localDB: is the database on this computer? Only the supervisor beside it makes the copies.
func localDB(dsn string) bool {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		return !strings.Contains(dsn, "host=") || strings.Contains(dsn, "host=/") || strings.Contains(dsn, "host=localhost") || strings.Contains(dsn, "host=127.0.0.1")
	}
	h := u.Hostname()
	if h == "" {
		h = u.Query().Get("host")
	}
	return h == "" || strings.HasPrefix(h, "/") || h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// pgTool finds pg_dump or pg_restore. The newest: one older than the server refuses to work.
func pgTool(name string) (string, error) {
	var all []string
	for _, p := range []string{"/opt/homebrew/opt/postgresql@*/bin/", "/usr/local/opt/postgresql@*/bin/", "/usr/lib/postgresql/*/bin/",
		"/Applications/Postgres.app/Contents/Versions/*/bin/"} {
		got, _ := filepath.Glob(p + name)
		all = append(all, got...)
	}
	ver := func(p string) float64 {
		for _, part := range strings.Split(p, "/") {
			if f, err := strconv.ParseFloat(strings.TrimPrefix(part, "postgresql@"), 64); err == nil {
				return f
			}
		}
		return 0
	}
	sort.Slice(all, func(i, j int) bool { return ver(all[i]) > ver(all[j]) })
	if len(all) > 0 {
		return all[0], nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s was not found: install the Postgres command line tools", name)
}

// pgTo says which database, for the command line tools. A password goes into their environment: other
// people on the computer can read a command line.
func pgTo(dsn string) (args, env []string, err error) {
	c, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, nil, errors.New("the database address (AA_DSN) cannot be read")
	}
	args = []string{"--host=" + c.Host, "--port=" + strconv.Itoa(int(c.Port)), "--username=" + c.User, "--dbname=" + c.Database, "--no-password"}
	env = os.Environ()
	if c.Password != "" {
		env = append(env, "PGPASSWORD="+c.Password)
	}
	return args, env, nil
}

// newFile makes an empty file only this user can read, and never touches one that is there.
func newFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

// dumpTo writes the whole database to path.
func dumpTo(ctx context.Context, dsn, path string) error {
	dump, err := pgTool("pg_dump")
	if err != nil {
		return err
	}
	restore, err := pgTool("pg_restore")
	if err != nil {
		return err
	}
	to, env, err := pgTo(dsn)
	if err != nil {
		return err
	}
	f, err := newFile(path)
	if err != nil {
		return err
	}
	_ = f.Close()
	cmd := exec.CommandContext(ctx, dump, append(to, "--format=custom", "--no-owner", "--file="+path)...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pg_dump: %s", head(oneLine(string(out))+" "+err.Error(), 300))
	}
	// read it back: every byte, without a database
	if out, err := exec.CommandContext(ctx, restore, "--file=/dev/null", path).CombinedOutput(); err != nil {
		return fmt.Errorf("the copy cannot be read back: %s", head(oneLine(string(out))+" "+err.Error(), 300))
	}
	return isBackup(ctx, path)
}

// keepNewest removes our own oldest files beyond n, and touches nothing else in the folder. The one just
// made stays, also when the clock was wrong once and older ones carry a later date. n = 0 removes none.
func keepNewest(dir string, n int, made string) {
	if n < 1 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var ours []string
	for _, e := range entries {
		if e.Type().IsRegular() && backupName.MatchString(e.Name()) && e.Name() != filepath.Base(made) {
			ours = append(ours, e.Name())
		}
	}
	sort.Strings(ours) // the name is the date
	for i := 0; i < len(ours)-(n-1); i++ {
		_ = os.Remove(filepath.Join(dir, ours[i]))
	}
}

func copyBackup(src, dir string, keep int) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	dst := filepath.Join(dir, filepath.Base(src))
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s is already there", dst)
	}
	out, err := newFile(dst + ".part")
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(dst+".part", dst)
	}
	if err != nil {
		_ = os.Remove(dst + ".part")
		return err
	}
	keepNewest(dir, keep, dst)
	return nil
}

func (s *Server) lastBackup(ctx context.Context) backupLast {
	var l backupLast
	_ = json.Unmarshal([]byte(s.st.KV(ctx, "backup")), &l)
	return l
}

// freeName is the file for a backup made at t. Never one that is there: two in the same second get two names.
func freeName(dir string, t time.Time) string {
	for ; ; t = t.Add(time.Second) {
		p := filepath.Join(dir, "agent-agent-"+t.Format("2006-01-02-150405")+".dump")
		if _, err := os.Lstat(p); err != nil { // not there, or not to be read, which the dump then reports
			return p
		}
	}
}

// backup makes one now.
func (s *Server) backup(ctx context.Context) (backupLast, error) {
	if !s.backups.mu.TryLock() {
		return backupLast{}, errors.New("a backup is being made right now")
	}
	defer s.backups.mu.Unlock()
	return s.backupHeld(ctx, s.c().BackupKeep)
}

// backupHeld is backup for who holds the lock.
func (s *Server) backupHeld(ctx context.Context, keep int) (backupLast, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cfg, l, now := s.c(), s.lastBackup(ctx), time.Now()
	s.backups.tried = now
	save := func() {
		b, _ := json.Marshal(l)
		s.st.SetKV(context.WithoutCancel(ctx), "backup", string(b))
	}
	dir := s.backupHome()
	path := freeName(dir, now)
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		if err = dumpTo(ctx, cfg.DSN, path+".part"); err == nil {
			err = os.Rename(path+".part", path)
		}
	}
	if err != nil {
		_ = os.Remove(path + ".part")
		l.Err = err.Error()
		save()
		return l, err
	}
	st, _ := os.Stat(path)
	l.At, l.File, l.Bytes, l.Err = now, path, st.Size(), ""
	keepNewest(dir, keep, path)
	if to := cfg.BackupDir; to == "" {
		l.CopyTo, l.CopyErr, l.CopyAt = "", "", time.Time{}
	} else {
		if l.CopyTo != to {
			l.CopyAt = time.Time{}
		}
		l.CopyTo = to
		done := make(chan error, 1)
		go func() { done <- copyBackup(path, to, keep) }()
		select { // macOS may hold it until the user has allowed the folder
		case err = <-done:
		case <-time.After(time.Minute):
			err = errors.New("the folder did not answer in a minute. macOS may be asking whether agent-agent may use it: click Allow, then back up again")
		}
		l.CopyErr = ""
		if err != nil {
			l.CopyErr = err.Error()
		} else {
			l.CopyAt = now
		}
	}
	save()
	s.st.Event(ctx, "", "backup", fmt.Sprintf("%s, %.1f MB", filepath.Base(path), float64(l.Bytes)/1e6))
	return l, nil
}

// backupWanted: the last good one is from before the latest time it was due. A computer that slept
// through the hour makes up for it when it wakes.
func backupWanted(at string, last, now time.Time) bool {
	clock, err := time.ParseInLocation("15:04", strings.TrimSpace(at), now.Location())
	if err != nil {
		return false
	}
	due := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
	if now.Before(due) {
		due = due.AddDate(0, 0, -1)
	}
	return last.Before(due)
}

func (s *Server) backupDue(ctx context.Context) {
	cfg := s.c()
	if cfg.BackupAt == "" || !localDB(cfg.DSN) || !backupWanted(cfg.BackupAt, s.lastBackup(ctx).At, time.Now()) {
		return
	}
	if !s.backups.mu.TryLock() {
		return
	}
	soon := time.Since(s.backups.tried) < time.Hour // one that failed is tried again after an hour
	s.backups.mu.Unlock()
	if soon {
		return
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		l, err := s.backup(ctx)
		what := ""
		switch {
		case err != nil && time.Since(l.At) > 36*time.Hour:
			what = "The database was not backed up: " + err.Error()
		case err == nil && l.CopyErr != "":
			what = "The backup is on this computer, but its second copy failed: " + l.CopyErr
		}
		if day := time.Now().Format("2006-01-02"); what != "" && s.st.KV(ctx, "backup:told") != day {
			s.st.SetKV(ctx, "backup:told", day)
			s.st.Notify(ctx, "", "backup", "Backup needs a look", what)
		}
	}()
}

// backupPlaces are the cloud drives that have a folder on this computer.
func backupPlaces() []backupPlace {
	h, err := homeDir()
	if err != nil {
		return nil
	}
	out := []backupPlace{}
	add := func(name, dir string) {
		if dirExists(dir) {
			out = append(out, backupPlace{name, filepath.Join(dir, backupSub)})
		}
	}
	add("iCloud Drive", filepath.Join(h, "Library/Mobile Documents/com~apple~CloudDocs"))
	drives, _ := os.ReadDir(filepath.Join(h, "Library/CloudStorage"))
	for _, d := range drives {
		kind, _, _ := strings.Cut(d.Name(), "-")
		p := filepath.Join(h, "Library/CloudStorage", d.Name())
		if kind == "GoogleDrive" {
			add("Google Drive", filepath.Join(p, "My Drive"))
		} else {
			add(kind, p)
		}
	}
	add("Dropbox", filepath.Join(h, "Dropbox"))
	return out
}

func backupDirOK(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	if strings.HasPrefix(v, "~/") {
		h, _ := homeDir()
		v = filepath.Join(h, v[2:])
	}
	if !filepath.IsAbs(v) || strings.ContainsAny(v, "\n\r") {
		return "", errors.New("backup folder: give the whole path, like ~/Google Drive/backups")
	}
	v = filepath.Clean(v)
	there := make(chan bool, 1)
	go func() { there <- dirExists(v) || dirExists(filepath.Dir(v)) }()
	select {
	case ok := <-there:
		if !ok {
			return "", fmt.Errorf("there is no folder %s", filepath.Dir(v))
		}
	case <-time.After(5 * time.Second):
		return "", fmt.Errorf("%s does not answer", v)
	}
	return v, nil
}

// backupLook is what the cloud drives hold. A drive that hangs must not take the page with it, nor may
// every visit to the page leave another look hanging: then it is what was seen last, or nothing yet.
func (s *Server) backupLook() backupSeen {
	done := make(chan backupSeen, 1)
	go func() {
		if !s.backups.look.TryLock() {
			return
		}
		defer s.backups.look.Unlock()
		p := backupPlaces()
		got := backupSeen{p, s.backupFiles(p)}
		s.backups.seenMu.Lock()
		s.backups.seen = got
		s.backups.seenMu.Unlock()
		done <- got
	}()
	select {
	case got := <-done:
		return got
	case <-time.After(3 * time.Second):
	}
	s.backups.seenMu.Lock()
	defer s.backups.seenMu.Unlock()
	return s.backups.seen
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	found, here := s.backupLook(), s.backupFiles(nil)
	if found.places == nil {
		found = backupSeen{[]backupPlace{}, here}
	}
	busy := !s.backups.mu.TryLock()
	if !busy {
		s.backups.mu.Unlock()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"last": s.lastBackup(r.Context()), "local": localDB(s.c().DSN), "dir": s.backupHome(), "files": found.files, "places": found.places, "busy": busy})
}

// ---- putting one back ----

type backupFile struct {
	Path  string    `json:"path"`
	Where string    `json:"where"` // This computer, iCloud Drive, …
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

// backupFiles lists the copies on this computer, in the chosen folder and in the cloud drives: on a new
// computer the last two are all there is. Newest first; a copy that is in two places is listed twice.
func (s *Server) backupFiles(places []backupPlace) []backupFile {
	out, seen := []backupFile{}, map[string]bool{}
	look := func(where, dir string) {
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !backupName.MatchString(e.Name()) {
				continue
			}
			at, err := time.ParseInLocation("2006-01-02-150405", strings.TrimSuffix(strings.TrimPrefix(e.Name(), "agent-agent-"), ".dump"), time.Local)
			if i, e2 := e.Info(); err == nil && e2 == nil {
				out = append(out, backupFile{filepath.Join(dir, e.Name()), where, at, i.Size()})
			}
		}
	}
	look("This computer", s.backupHome())
	if places == nil {
		return out // only here: another folder may be slow to answer
	}
	for _, p := range places {
		look(p.Name, p.Dir)
	}
	look(filepath.Base(s.c().BackupDir), s.c().BackupDir)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// Around the restored rows, in the same transaction. What is open right now stays as it is: rows from the
// day of the backup would otherwise be taken for sessions a restart closed, and be opened again. Messages
// and notices from then are not delivered a second time.
const restoreBefore = `SET lock_timeout='20s';
SET client_min_messages='warning';
DO $$ DECLARE t text; BEGIN
	FOR t IN SELECT format('%I', tablename) FROM pg_tables WHERE schemaname='public' ORDER BY 1 LOOP
		EXECUTE 'LOCK TABLE public.' || t || ' IN ACCESS EXCLUSIVE MODE';
	END LOOP;
END $$;
-- of now, not of then: a phone that was signed out stays out, and claims say who uses what at this moment
CREATE TEMP TABLE aa_devices AS SELECT to_jsonb(d) AS j FROM public.devices d;
CREATE TEMP TABLE aa_locks AS SELECT to_jsonb(l) AS j FROM public.locks l;
CREATE TEMP TABLE aa_open AS SELECT id, status, pid, tmux_pane, host, boot, gone_since, last_seen, idle_since, machine
	FROM public.sessions WHERE status NOT IN ('ended','dead');
DO $$ DECLARE t text; BEGIN
	FOR t IN SELECT format('%I', tablename) FROM pg_tables WHERE schemaname='public' LOOP
		EXECUTE 'DROP TABLE public.' || t || ' CASCADE';
	END LOOP;
	FOR t IN SELECT format('%I', sequencename) FROM pg_sequences WHERE schemaname='public' LOOP -- of no table: the agents' numbers
		EXECUTE 'DROP SEQUENCE public.' || t || ' CASCADE';
	END LOOP;
	FOR t IN SELECT p.oid::regprocedure::text FROM pg_proc p WHERE p.pronamespace='public'::regnamespace AND p.prokind IN ('f','p')
		AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid=p.oid AND d.deptype='e') LOOP -- not those of an extension
		EXECUTE 'DROP ROUTINE ' || t || ' CASCADE';
	END LOOP;
END $$;
`

const restoreAfter = `
UPDATE public.sessions SET status='ended', pid=0 WHERE status NOT IN ('ended','dead');
UPDATE public.sessions s SET status=o.status, pid=o.pid, tmux_pane=o.tmux_pane, host=o.host, boot=o.boot, gone_since=o.gone_since,
	last_seen=o.last_seen, idle_since=o.idle_since, machine=o.machine FROM aa_open o WHERE o.id=s.id;
UPDATE public.messages SET delivered_at=coalesce(delivered_at, now()), wait_until=least(wait_until, now()), tg=CASE WHEN tg IN (1,2) THEN 3 ELSE tg END
	WHERE delivered_at IS NULL OR wait_until > now() OR tg IN (1,2);
UPDATE public.tg_links SET done=true WHERE NOT done;
DELETE FROM public.devices;
INSERT INTO public.devices SELECT r.* FROM aa_devices, jsonb_populate_record(NULL::public.devices, j) r;
SELECT setval('public.devices_id_seq', greatest((SELECT max(id) FROM public.devices), (SELECT last_value FROM public.devices_id_seq)));
DELETE FROM public.locks;
INSERT INTO public.locks SELECT r.* FROM aa_locks, jsonb_populate_record(NULL::public.locks, j) r WHERE EXISTS (SELECT 1 FROM public.sessions s WHERE s.id=r.session_id);
UPDATE public.notifications SET tg_sent_at=now() WHERE tg_sent_at IS NULL;
DELETE FROM public.commands WHERE done_at IS NULL;
DROP TABLE aa_open, aa_devices, aa_locks;
`

func isBackup(ctx context.Context, path string) error {
	restore, err := pgTool("pg_restore")
	if err != nil {
		return err
	}
	list, err := exec.CommandContext(ctx, restore, "--list", path).CombinedOutput()
	for _, t := range []string{"sessions", "goals", "messages", "events", "board", "kv"} {
		if err != nil || !strings.Contains(string(list), "TABLE DATA public "+t+" ") {
			return errors.New("this file is not a backup of agent-agent, or it is damaged")
		}
	}
	return nil
}

// restoreFrom replaces the whole database with a backup: all of it, or on any error nothing.
func restoreFrom(ctx context.Context, dsn, path string) error {
	restore, err := pgTool("pg_restore")
	if err != nil {
		return err
	}
	psql, err := pgTool("psql")
	if err != nil {
		return err
	}
	if err := isBackup(ctx, path); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "aa-restore") // only this user can read it
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for name, text := range map[string]string{"1.sql": restoreBefore,
		// the tables of this version, for a backup from an older one: in the same transaction
		"3.sql": "SET search_path=public;\n" + strings.Join([]string{schema, schema2, pairSchema, directSchema}, "\n;\n") + restoreAfter} {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	if out, err := exec.CommandContext(ctx, restore, "--no-owner", "--no-privileges", "--file="+filepath.Join(tmp, "2.sql"), path).CombinedOutput(); err != nil {
		return fmt.Errorf("the backup cannot be read: %s", head(oneLine(string(out)), 300))
	}
	to, env, err := pgTo(dsn)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, psql, append(to, "-X", "-q", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-o", os.DevNull,
		"-f", filepath.Join(tmp, "1.sql"), "-f", filepath.Join(tmp, "2.sql"), "-f", filepath.Join(tmp, "3.sql"))...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		why := string(out)
		if _, after, ok := strings.Cut(why, "ERROR:"); ok {
			why = after
		}
		return fmt.Errorf("nothing was changed: %s", head(oneLine(strings.ReplaceAll(why, tmp, "")), 300))
	}
	return nil
}

// restoreBackup puts a backup back, after making one of how things are now.
func (s *Server) restoreBackup(ctx context.Context, path string) (string, error) {
	if !localDB(s.c().DSN) {
		return "", errors.New("the database is on another computer: restore it from that one's dashboard")
	}
	if !filepath.IsAbs(path) || !strings.HasSuffix(path, ".dump") {
		return "", errors.New("give the whole path of a .dump file")
	}
	// read it first, to a place of our own: making today's copy may remove the oldest one, and a cloud
	// drive may have to fetch it
	tmp, err := os.MkdirTemp("", "aa-restore")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	got := make(chan error, 1)
	go func() { got <- copyBackup(path, tmp, 0) }()
	select {
	case err = <-got:
	case <-time.After(2 * time.Minute):
		err = errors.New("the file did not come in two minutes: open its folder in Finder once, and allow agent-agent to use it if macOS asks")
	}
	if err != nil {
		return "", fmt.Errorf("the backup could not be read: %w", err)
	}
	if err := isBackup(ctx, filepath.Join(tmp, filepath.Base(path))); err != nil {
		return "", err
	}
	if !s.backups.mu.TryLock() {
		return "", errors.New("a backup or a restore is running right now")
	}
	defer s.backups.mu.Unlock()
	was, err := s.backupHeld(ctx, 0) // none is removed for it: the next daily one does that
	if err != nil {
		return "", fmt.Errorf("nothing was changed, because the copy of how things are now could not be made: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	for try := 0; ; try++ {
		if err = restoreFrom(ctx, s.c().DSN, filepath.Join(tmp, filepath.Base(path))); err == nil || try == 2 ||
			!strings.Contains(err.Error(), "deadlock") && !strings.Contains(err.Error(), "lock timeout") {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return "", err
	}
	s.st.db.Reset() // its connections remember the tables that are gone
	b, _ := json.Marshal(was)
	s.st.SetKV(ctx, "backup", string(b))
	s.st.Event(ctx, "", "backup", "restored "+filepath.Base(path)+"; the state before is in "+filepath.Base(was.File))
	return fmt.Sprintf("Restored %s. How things were before is kept in %s.", filepath.Base(path), was.File), nil
}
