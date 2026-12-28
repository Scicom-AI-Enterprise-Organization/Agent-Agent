package main

// What Claude Code and Codex leave on this Mac's disk, and clearing the part nobody needs.
//
// The big one is Codex: each time it compacts a conversation it writes the whole history into the
// log again, sound clips and pictures included, so a session that listens to audio fills tens of
// GB. The copies are taken out of conversations that are closed: the first copy of each clip, all
// text and the newest history stay, so the conversation opens as before. Codex keeps positions
// in the log in an index of its own; the entries of a rewritten log are dropped and it builds
// them again.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type storeItem struct {
	ID    string `json:"id"`
	Of    string `json:"of"` // Claude | Codex
	Name  string `json:"name"`
	What  string `json:"what"`            // what it is, and what clearing it costs
	Bytes int64  `json:"bytes"`           // what can be cleared now (for the logs: at most)
	UpTo  bool   `json:"up_to"`           // Bytes is the most it can be
	Held  int64  `json:"held,omitempty"`  // in use, so not now
	Why   string `json:"why,omitempty"`   // why that is
	Alone bool   `json:"alone,omitempty"` // may hold something of the user's: only when asked for by itself, never with "all"
	paths []string
}

type storage struct {
	tokens tokenWatch // how far we read each live transcript
	mu     sync.Mutex
	at     time.Time
	items  []storeItem
	other  []storeItem // big, but not for us to clear
	free   int64
	busy   string // what is being cleared
	last   string // how the last clearing went
	bad    bool
	sizing bool
}

const (
	slimFrom = 200 << 20 // logs smaller than this are left alone
	bigBlob  = 20000     // a string this long inside a sound or picture is the clip itself
	tempIdle = 3 * 24 * time.Hour
)

// ---------------- what there is ----------------

func diskFree(dir string) int64 {
	out, err := exec.Command("df", "-k", dir).Output()
	l := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(l) < 2 {
		return 0
	}
	f := strings.Fields(l[len(l)-1])
	if len(f) < 4 {
		return 0
	}
	n, _ := strconv.ParseInt(f[3], 10, 64)
	return n << 10
}

// du: the space these paths take, in bytes.
func du(paths ...string) int64 {
	if len(paths) == 0 {
		return 0
	}
	out, _ := exec.Command("du", append([]string{"-xsk"}, paths...)...).Output() // an unreadable folder is an error, with the rest counted
	var n int64
	for _, l := range strings.Split(string(out), "\n") {
		k, _ := strconv.ParseInt(strings.SplitN(l, "\t", 2)[0], 10, 64)
		n += k << 10
	}
	return n
}

// openFiles: every file a process of this user has open, programs it runs included.
func openFiles() (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-u", strconv.Itoa(os.Getuid()), "-Fn").Output()
	if len(out) == 0 {
		return nil, fmt.Errorf("could not see which files are in use: %v", err)
	}
	m := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n/") {
			m[l[1:]] = true
		}
	}
	return m, nil
}

// openBy: the files one process has open.
func openBy(pid int) map[string]bool {
	out, _ := exec.Command("lsof", "-nP", "-p", strconv.Itoa(pid), "-Fn").Output()
	m := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n/") {
			m[l[1:]] = true
		}
	}
	return m
}

func anyUnder(open map[string]bool, dir string) bool {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	for p := range open {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

// oldVersions: the releases in dir that are neither the current one nor running.
func oldVersions(dir, current string, open map[string]bool) []string {
	cur, err := filepath.EvalSymlinks(current)
	if err != nil {
		return nil // without knowing which one is current, none is old
	}
	list, _ := os.ReadDir(dir)
	var out []string
	for _, e := range list {
		p := filepath.Join(dir, e.Name())
		if r, err := filepath.EvalSymlinks(p); err != nil || r == cur || strings.HasPrefix(cur, r+"/") || anyUnder(open, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// codexLogs: the big conversation logs not rewritten yet, closed ones and open ones.
func codexLogs(dir string, open map[string]bool) (closed, held []string) {
	done := slimmed(dir)
	m, _ := filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*.jsonl"))
	for _, p := range m {
		st, err := os.Stat(p)
		if err != nil || st.Size() < slimFrom || st.Size()-done[p] < slimFrom {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); open[p] || (err == nil && open[r]) || time.Since(st.ModTime()) < 2*time.Minute {
			held = append(held, p)
		} else {
			closed = append(closed, p)
		}
	}
	return closed, held
}

// slimmed: the logs already rewritten and how big they were then.
func slimmed(dir string) map[string]int64 {
	m := map[string]int64{}
	b, _ := os.ReadFile(filepath.Join(dir, "slimmed.json"))
	_ = json.Unmarshal(b, &m)
	return m
}

var tempID = regexp.MustCompile(`/s/(\d{12})\b`)

// oldTemp: the temporary folders of Claude Code sessions that nothing touched for days, that no
// program has open and that no running session has written about.
func (s *Server) oldTemp(ctx context.Context, open map[string]bool) []string {
	root := os.Getenv("AA_CLAUDE_TMP") // the tests must never see the real one
	if root == "" {
		root = fmt.Sprintf("/private/tmp/claude-%d/s", os.Getuid())
	}
	list, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	live, err := s.st.Sessions(ctx, false)
	if err != nil {
		return nil
	}
	used := map[string]bool{}
	for _, x := range live {
		if x.Agent == "codex" || !s.mine(x) {
			continue
		}
		p := s.transcriptOf(ctx, x)
		if p == "" {
			continue
		}
		if err := tempIDs(p, used); err != nil && !errors.Is(err, os.ErrNotExist) { // a new session has none yet
			return nil // better none than one that is needed
		}
	}
	var out []string
	for _, e := range list {
		p := filepath.Join(root, e.Name())
		if !e.IsDir() || used[e.Name()] || anyUnder(open, p) || !untouched(p, tempIdle) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// tempIDs adds the temporary folders a transcript mentions to used.
func tempIDs(path string, used map[string]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf, kept := make([]byte, 1<<20), 0
	for {
		n, err := f.Read(buf[kept:])
		b := buf[:kept+n]
		for _, m := range tempID.FindAllSubmatch(b, -1) {
			used[string(m[1])] = true
		}
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		kept = copy(buf, b[max(0, len(b)-20):]) // a mention may lie across two reads
	}
}

func untouched(dir string, d time.Duration) bool {
	ok := true
	err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if i, err := e.Info(); err != nil || (!e.IsDir() && time.Since(i.ModTime()) < d) {
			ok = false
			return filepath.SkipAll
		}
		return nil
	})
	return ok && err == nil
}

func existing(paths ...string) []string {
	var out []string
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) storageItems(ctx context.Context) (items, other []storeItem, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	open, err := openFiles()
	if err != nil {
		return nil, nil, err
	}
	add := func(x storeItem) {
		if x.Bytes == 0 {
			x.Bytes = du(x.paths...)
		}
		if x.Bytes+x.Held > 1<<20 {
			items = append(items, x)
		}
	}
	size := func(ps []string) (n int64) {
		for _, p := range ps {
			if st, err := os.Stat(p); err == nil {
				n += st.Size()
			}
		}
		return n
	}
	closed, held := codexLogs(s.c().Home, open)
	x := storeItem{ID: "codex-copies", Of: "Codex", Name: "Repeated sound and pictures", UpTo: true, paths: closed, Bytes: size(closed), Held: size(held),
		What: "Each time Codex compacts a conversation it saves the whole history again, every sound clip and picture included. This takes the repeats out of closed conversations. All text and the first copy of each clip stay, and they open as before. It takes about 15 seconds per 10 GB."}
	if len(held) > 0 {
		x.Why = fmt.Sprintf("in %d conversation(s) Codex has open: quit every Codex terminal, then clear again", len(held))
	}
	add(x)
	pk := filepath.Join(codexHome(), "packages")
	add(storeItem{ID: "codex-versions", Of: "Codex", Name: "Old versions of Codex", What: "Versions it updated from. The current one and those still running stay.",
		paths: append(oldVersions(filepath.Join(pk, "standalone", "releases"), filepath.Join(pk, "standalone", "current"), open),
			oldVersions(filepath.Join(pk, "app-server-daemon", "releases"), filepath.Join(pk, "app-server-daemon", "current"), open)...)})
	bin := filepath.Join(home, ".local", "bin", "claude")
	add(storeItem{ID: "claude-versions", Of: "Claude", Name: "Old versions of Claude Code", What: "Versions it updated from. The current one and those still running stay.",
		paths: oldVersions(filepath.Join(home, ".local", "share", "claude", "versions"), bin, open)})
	add(storeItem{ID: "claude-temp", Of: "Claude", Name: "Temporary files of old sessions", What: "Scratch folders in /private/tmp that nothing has touched for three days and that no running session mentions.",
		paths: s.oldTemp(ctx, open)})
	desk := filepath.Join(home, "Library", "Application Support", "Claude")
	cache := storeItem{ID: "claude-cache", Of: "Claude", Name: "Cache of the Claude app", What: "The desktop app loads it again when it needs it.",
		paths: existing(filepath.Join(desk, "Cache"), filepath.Join(desk, "Code Cache"), filepath.Join(desk, "GPUCache"))}
	vm := storeItem{ID: "claude-vm", Of: "Claude", Name: "Virtual machine of the Claude app", Alone: true, paths: existing(filepath.Join(desk, "vm_bundles")),
		What: "Cowork runs in it. Any files of its sessions that you did not save elsewhere go with it, so it is not part of Clear all. If you don't use Cowork you lose nothing; the app downloads it again when it needs it."}
	for _, x := range []storeItem{cache, vm} {
		if anyUnder(open, desk) {
			x.Held, x.Why, x.paths = du(x.paths...), "the Claude app is running: quit it first", nil
		}
		add(x)
	}

	note := func(of, name, what string, paths ...string) {
		if n := du(existing(paths...)...); n > 1<<30 {
			other = append(other, storeItem{Of: of, Name: name, What: what, Bytes: n})
		}
	}
	note("Claude", "Conversations", "What Claude Code needs to resume a session. It deletes them by itself after a while.", filepath.Join(home, ".claude", "projects"))
	sort.SliceStable(items, func(i, j int) bool { return items[i].Bytes+items[i].Held > items[j].Bytes+items[j].Held })
	return items, other, nil
}

// storageView is what the Settings page shows. Measuring takes a while, so it happens behind it.
func (s *Server) storageView(ctx context.Context, again bool) map[string]any {
	g := &s.store
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.sizing && g.busy == "" && (again || time.Since(g.at) > 10*time.Minute) {
		g.sizing = true
		go s.storageMeasure(context.WithoutCancel(ctx))
	}
	return map[string]any{"items": orEmpty(g.items), "other": orEmpty(g.other), "free": g.free, "busy": g.busy, "last": g.last, "failed": g.bad, "measuring": g.sizing, "known": !g.at.IsZero()}
}

func orEmpty(x []storeItem) []storeItem {
	if x == nil {
		return []storeItem{}
	}
	return x
}

func (s *Server) storageMeasure(ctx context.Context) {
	items, other, err := s.storageItems(ctx)
	home, _ := os.UserHomeDir()
	free := diskFree(home)
	g := &s.store
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sizing, g.at = false, time.Now()
	if err != nil {
		g.last, g.bad = err.Error(), true
		return
	}
	g.items, g.other, g.free = items, other, free
}

// ---------------- clearing ----------------

// storageClear clears one item, or everything nobody needs ("all"), in the background.
func (s *Server) storageClear(ctx context.Context, id string) (string, error) {
	g := &s.store
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy != "" {
		return "", errors.New("still clearing: " + g.busy)
	}
	known := id == "all"
	for _, x := range g.items {
		known = known || x.ID == id
	}
	if !known {
		return "", fmt.Errorf("there is nothing called %q to clear", id)
	}
	g.busy, g.last, g.bad = "looking at what is in use", "", false
	go func() {
		ctx := context.WithoutCancel(ctx)
		n, err := s.storageRun(ctx, id)
		s.storageMeasure(ctx)
		g.mu.Lock()
		defer g.mu.Unlock()
		g.busy, g.bad = "", err != nil
		g.last = "Freed " + bytesText(n) + "."
		if err != nil {
			g.last += " Not everything: " + err.Error()
		}
		s.st.Event(ctx, "", "storage", g.last)
	}()
	return "Clearing. The page shows how it goes.", nil
}

func (s *Server) storageRun(ctx context.Context, id string) (int64, error) {
	if id == "codex-copies" || id == "all" {
		stopIdleCodex(ctx)
	}
	items, _, err := s.storageItems(ctx) // again: what was free to clear a while ago may be in use now
	if err != nil {
		return 0, err
	}
	var freed int64
	var errs []string
	for _, x := range items {
		if x.ID != id && (id != "all" || x.Alone) {
			continue
		}
		for i, p := range x.paths {
			s.store.mu.Lock()
			s.store.busy = fmt.Sprintf("%s, %d of %d", strings.ToLower(x.Name[:1])+x.Name[1:], i+1, len(x.paths))
			s.store.mu.Unlock()
			if x.ID == "codex-copies" {
				n, err := slimLog(ctx, p, s.c().Home)
				if freed += n; err != nil {
					errs = append(errs, filepath.Base(p)+": "+err.Error())
				}
				continue
			}
			n := du(p)
			if err := os.RemoveAll(p); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			freed += n
		}
	}
	if len(errs) > 0 {
		return freed, errors.New(head(strings.Join(errs, "; "), 400))
	}
	return freed, nil
}

// stopIdleCodex stops Codex's shared server when no Codex terminal is left: it keeps the logs of
// closed conversations open. It starts again with the next Codex.
func stopIdleCodex(ctx context.Context) {
	out, _ := exec.Command("pgrep", "-x", "codex").Output()
	server := false
	for _, f := range strings.Fields(string(out)) {
		pid, _ := strconv.Atoi(f)
		p, ok := psInfo(pid)
		if !ok {
			continue
		}
		switch codexKind(pid, p) {
		case "server":
			server = true
		case "tui", "other":
			return
		}
	}
	if server {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, codexBin(), "app-server", "daemon", "stop").Run()
		time.Sleep(time.Second)
	}
}

func bytesText(n int64) string {
	if n >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	}
	return fmt.Sprintf("%.0f MB", float64(n)/1e6)
}

// ---------------- rewriting a Codex log ----------------

const slimNote = `{"type":"input_text","text":"[a copy of a sound clip or picture from earlier in this conversation, removed to save disk space]"}`

var lineCompacted = []byte(`"type":"compacted"`)

func isCompacted(l []byte) bool { return bytes.Contains(l[:min(len(l), 300)], lineCompacted) }

// eachLine reads a log whose lines run to 100 MB.
func eachLine(f io.Reader, fn func([]byte) error) error {
	r := bufio.NewReaderSize(f, 4<<20)
	var buf []byte
	for {
		part, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			buf = append(buf, part...)
			continue
		}
		line := part
		if len(buf) > 0 {
			buf = append(buf, part...)
			line = buf
		}
		if len(line) > 0 {
			if e := fn(line); e != nil {
				return e
			}
		}
		buf = buf[:0]
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// slimLog takes the repeated clips out of one closed conversation and returns what that freed.
// The new file replaces the old one only when it is complete and nothing used the old one meanwhile.
func slimLog(ctx context.Context, path, dir string) (int64, error) {
	thread := threadOf(path)
	if thread == "" {
		return 0, errors.New("not a conversation log")
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return 0, err
	}
	last, n := -1, 0 // the newest compaction is what the conversation goes on from: it stays as it is
	if err := eachLine(f, func(l []byte) error {
		if isCompacted(l) {
			last = n
		}
		n++
		return ctx.Err()
	}); err != nil {
		return 0, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	tmp := path + ".agent-agent-tmp" // not a name Codex looks for
	o, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, before.Mode().Perm())
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp)
	defer o.Close()
	w, i := bufio.NewWriterSize(o, 4<<20), 0
	if err := eachLine(f, func(l []byte) error {
		if isCompacted(l) && i != last {
			s, err := slimLine(l)
			if err != nil {
				return fmt.Errorf("line %d: %w", i+1, err)
			}
			l = s
		}
		i++
		_, err := w.Write(l)
		return err
	}); err != nil {
		return 0, err
	}
	if i != n {
		return 0, errors.New("it changed while it was read")
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	if err := o.Sync(); err != nil {
		return 0, err
	}
	after, err := o.Stat()
	if err != nil {
		return 0, err
	}
	if after.Size() < before.Size() {
		if now, err := os.Stat(path); err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) || !onlyUs(path) {
			return 0, errors.New("it is in use again")
		}
		if err := dropIndex(ctx, thread); err != nil {
			return 0, err
		}
		_ = os.Chtimes(tmp, time.Now(), before.ModTime())
		if err := os.Rename(tmp, path); err != nil {
			return 0, err
		}
	}
	done := slimmed(dir)
	done[path] = min(after.Size(), before.Size())
	b, _ := json.Marshal(done)
	_ = os.WriteFile(filepath.Join(dir, "slimmed.json"), b, 0o600)
	return max(0, before.Size()-after.Size()), nil
}

// onlyUs: nobody but this process, which is reading the log, has it open. A look that does not
// even find this process went wrong, and counts as a no.
func onlyUs(path string) bool {
	out, _ := exec.Command("lsof", "-t", "--", path).Output()
	return strings.TrimSpace(string(out)) == strconv.Itoa(os.Getpid())
}

var threadRe = regexp.MustCompile(`([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl$`)

func threadOf(path string) string {
	m := threadRe.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1]
}

// dropIndex removes what Codex's index has on a conversation. Codex reads the log again when it
// is opened next. An index laid out otherwise than we know is left alone, and so is the log.
func dropIndex(ctx context.Context, thread string) error {
	dbs, _ := filepath.Glob(filepath.Join(codexHome(), "thread_history_*.sqlite"))
	if len(dbs) == 0 {
		return nil
	}
	if len(dbs) > 1 || filepath.Base(dbs[0]) != "thread_history_1.sqlite" {
		return errors.New("this version of Codex keeps another index, so the log was left as it is")
	}
	q := fmt.Sprintf(`PRAGMA busy_timeout=10000; BEGIN IMMEDIATE;
		DELETE FROM thread_items WHERE thread_id='%[1]s'; DELETE FROM thread_turns WHERE thread_id='%[1]s';
		DELETE FROM thread_history_projection_state WHERE thread_id='%[1]s'; COMMIT;`, thread)
	if out, err := exec.CommandContext(ctx, "sqlite3", "-bail", dbs[0], q).CombinedOutput(); err != nil {
		return fmt.Errorf("Codex's index: %s", head(strings.TrimSpace(string(out))+" "+err.Error(), 200))
	}
	return nil
}

// slimLine replaces every sound clip and picture in one line of JSON by a short note. It works on
// the text itself, so everything else stays exactly as Codex wrote it.
func slimLine(l []byte) ([]byte, error) {
	type obj struct {
		start int  // where the object began, in out
		clip  bool // its type is a sound or a picture
		big   bool // and the clip is in it
		key   string
	}
	out := make([]byte, 0, len(l)/8+1024)
	var stack []obj
	for i := 0; i < len(l); {
		switch c := l[i]; c {
		case '{':
			stack = append(stack, obj{start: len(out)})
			out = append(out, c)
			i++
		case '}':
			if len(stack) == 0 {
				return nil, errors.New("not JSON")
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			out = append(out, c)
			i++
			if o.big && o.clip {
				out = append(out[:o.start], slimNote...)
			} else if o.big && len(stack) > 0 {
				stack[len(stack)-1].big = true // {"type":"input_audio","input_audio":{"data":…}}
			}
		case '"':
			j := i + 1
			for j < len(l) && l[j] != '"' {
				if l[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(l) {
				return nil, errors.New("not JSON")
			}
			s := l[i : j+1]
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				k := j + 1
				for k < len(l) && (l[k] == ' ' || l[k] == '\t') {
					k++
				}
				if k < len(l) && l[k] == ':' {
					top.key = string(s[1:min(len(s)-1, 40)])
				} else {
					if top.key == "type" {
						t := string(s[1 : len(s)-1])
						top.clip = t == "input_audio" || t == "input_image"
					}
					if len(s) > bigBlob {
						top.big = true
					}
				}
			}
			out = append(out, s...)
			i = j + 1
		default:
			out = append(out, c)
			i++
		}
	}
	if len(stack) != 0 || !json.Valid(out) {
		return nil, errors.New("not JSON")
	}
	return out, nil
}
