package main

// GPU boxes: what each one is called, and what its GPUs are really doing. Claims say who means to
// use a GPU; a production service or somebody outside agent-agent claims nothing, so for the boxes
// listed in ~/.agent-agent/boxes.json nvidia-smi is asked as well. Listing a box also gives it one
// name: sessions write the same machine as node-4, b300-node4 or gpu-b300-node4.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type gpuBox struct {
	Name string   `json:"name"`
	Aka  []string `json:"aka"` // other names it goes by
	SSH  []string `json:"ssh"` // arguments for ssh; empty: its GPUs are not looked at
}

type gpuApp struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	User string `json:"user"`
	MiB  int    `json:"mib"`
	Secs int    `json:"secs"` // how long it has been running
}

type gpuState struct {
	ID    int      `json:"id"`
	Used  int      `json:"used"` // MiB
	Total int      `json:"total"`
	Util  int      `json:"util"`
	Busy  bool     `json:"busy"`
	Apps  []gpuApp `json:"apps"`
}

type boxState struct {
	Box  string     `json:"box"`
	At   time.Time  `json:"at"` // when its GPUs were last read; zero: never
	Err  string     `json:"err"`
	GPUs []gpuState `json:"gpus"`
	Wait bool       `json:"pending"` // the first reading is still on its way

	tried time.Time // when it was last asked, answered or not
}

const (
	gpuFresh  = time.Minute      // asked again when older than this, and only when somebody looks
	gpuOld    = 15 * time.Minute // too old to say anything about now
	gpuBusyMB = 1024             // a GPU with less than this in use, and no load, counts as idle
)

// ---- one name per box ----

var boxNames atomic.Pointer[map[string]string] // any name, lower case -> the box's name

func setBoxes(list []gpuBox) {
	m := map[string]string{}
	for _, b := range list {
		for _, n := range append([]string{b.Name}, b.Aka...) {
			if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
				m[n] = b.Name
			}
		}
	}
	boxNames.Store(&m)
}

// canonBox: the box's own name, for any name it goes by, with or without "gpu-" in front.
func canonBox(box string) string {
	m := boxNames.Load()
	if m == nil {
		return box
	}
	l := strings.ToLower(strings.TrimSpace(box))
	if n, ok := (*m)[l]; ok {
		return n
	}
	if n, ok := (*m)[strings.TrimPrefix(l, "gpu-")]; ok {
		return n
	}
	return box
}

// canonRes: a resource under its box's own name ("node-4:2,3" -> "b300-node4:2,3").
func canonRes(r string) string {
	r = strings.TrimSpace(r)
	if i := strings.LastIndex(r, ":"); i >= 0 {
		return canonBox(r[:i]) + r[i:]
	}
	return canonBox(r)
}

func boxesPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".agent-agent", "boxes.json")
}

func parseBoxes(b []byte) ([]gpuBox, error) {
	var list []gpuBox
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	seen := map[string]string{}
	for i := range list {
		x := &list[i]
		if x.Name = strings.ToLower(strings.TrimSpace(x.Name)); x.Name == "" || strings.Contains(x.Name, ":") {
			return nil, fmt.Errorf("box %d needs a name without a colon", i+1)
		}
		for _, n := range append([]string{x.Name}, x.Aka...) {
			n = strings.ToLower(strings.TrimSpace(n))
			if o, dup := seen[n]; dup && o != x.Name {
				return nil, fmt.Errorf("%s is a name of both %s and %s", n, o, x.Name)
			}
			seen[n] = x.Name
		}
	}
	return list, nil
}

// gpuWatch holds what nvidia-smi last said on each box.
type gpuWatch struct {
	sampling atomic.Bool
	sampled  time.Time
	mu       sync.Mutex
	mod      time.Time
	boxes    []gpuBox
	state    map[string]boxState
	running  map[string]chan struct{} // closed when that box's reading is in
}

// loadBoxes reads boxes.json again when it has changed, and puts what is claimed under the boxes' names.
func (s *Server) loadBoxes(ctx context.Context) {
	var mod time.Time
	var raw []byte
	if fi, err := os.Stat(boxesPath()); err == nil {
		mod = fi.ModTime()
	}
	s.gpus.mu.Lock()
	same := mod.Equal(s.gpus.mod)
	s.gpus.mod = mod
	s.gpus.mu.Unlock()
	if same {
		return
	}
	list := []gpuBox{}
	if !mod.IsZero() {
		var err error
		if raw, err = os.ReadFile(boxesPath()); err == nil {
			list, err = parseBoxes(raw)
		}
		if err != nil {
			log.Printf("boxes.json: %v (keeping the boxes known so far)", err)
			return
		}
	}
	s.gpus.mu.Lock()
	s.gpus.boxes = list
	s.gpus.state = map[string]boxState{}
	s.gpus.mu.Unlock()
	setBoxes(list)
	if err := s.st.renameBoxes(ctx); err != nil {
		log.Printf("boxes.json: renaming claims: %v", err)
	}
}

// renameBoxes puts claims and places in line made under another name of a box under its own. One
// session holding the same thing under two names keeps the claim that lasts longer.
func (st *Store) renameBoxes(ctx context.Context) error {
	tx, err := st.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('agent-agent locks'))`); err != nil {
		return err
	}
	for _, table := range []string{"locks", "lock_requests"} {
		rows, err := tx.Query(ctx, `SELECT DISTINCT resource FROM `+table)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var r string
			if err := rows.Scan(&r); err != nil {
				rows.Close()
				return err
			}
			names = append(names, r)
		}
		rows.Close()
		for _, old := range names {
			name := canonRes(old)
			if name == old {
				continue
			}
			if table == "locks" {
				if _, err := tx.Exec(ctx, `UPDATE locks a SET expires_at=greatest(a.expires_at, b.expires_at), claimed_at=least(a.claimed_at, b.claimed_at)
					FROM locks b WHERE a.resource=$1 AND b.resource=$2 AND a.session_id=b.session_id`, name, old); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM locks b USING locks a WHERE a.resource=$1 AND b.resource=$2 AND a.session_id=b.session_id`, name, old); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET resource=$1 WHERE resource=$2`, name, old); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// ---- what the GPUs are doing ----

// gpuScript prints the GPUs, the processes on them, and those processes with their parents.
const gpuScript = `nvidia-smi --query-gpu=index,uuid,memory.used,memory.total,utilization.gpu --format=csv,noheader,nounits || exit 9
echo ==apps
A=$(nvidia-smi --query-compute-apps=gpu_uuid,pid,used_memory --format=csv,noheader,nounits)
echo "$A"
echo ==ps
P=$(echo "$A" | cut -d, -f2 | tr -d ' ' | grep -E '^[0-9]+$' | sort -u | paste -sd, -)
[ -n "$P" ] && { ps -o pid=,ppid=,user=,etimes=,args= -p "$P" | cut -c1-300
Q=$(ps -o ppid= -p "$P" | tr -d ' ' | sort -u | paste -sd, -)
[ -n "$Q" ] && ps -o pid=,ppid=,user=,etimes=,args= -p "$Q" | cut -c1-300; }
exit 0`

var (
	plainWord = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,39}$`)
	modelWord = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,59}$`)
	pythonBin = regexp.MustCompile(`^python[0-9.]*$`)
	modelArg  = regexp.MustCompile(`(?:\s--(?:model|model-path|checkpoint|ckpt|embed-model)[ =]|/vllm serve )([^\s-]\S*)`)
	servedAs  = regexp.MustCompile(`\s--served-model-name[ =]([^\s-]\S*)`)   // shorter than the model's path
	vagueName = regexp.MustCompile(`::|^(app\.)?main$`)                      // says nothing by itself: the parent's name is better
	wrapper   = regexp.MustCompile(`^(containerd-shim.*|tini|ba|da|)(sh)?$`) // starts things, is not what runs
)

// procName: what to call a process, from its command line. Only the program's, module's or
// script's name is kept: the rest of a command line can hold keys and tokens.
func procName(args string) string {
	f := strings.Fields(args)
	if len(f) == 0 {
		return ""
	}
	name := filepath.Base(strings.TrimSuffix(f[0], ":"))
	if !pythonBin.MatchString(name) {
		if !plainWord.MatchString(name) {
			return ""
		}
		return name
	}
	for i := 1; i < len(f); i++ {
		a := f[i]
		switch {
		case a == "-c":
			return ""
		case a == "-m" && i+1 < len(f):
			a = f[i+1]
			i++
		case strings.HasPrefix(a, "-"):
			continue
		}
		a = strings.TrimSuffix(filepath.Base(a), ".py")
		if a == "uvicorn" || a == "gunicorn" { // the app it serves says more
			for _, x := range f[i+1:] {
				if mod, _, ok := strings.Cut(x, ":"); ok && !strings.HasPrefix(x, "-") && plainWord.MatchString(mod) {
					return mod
				}
			}
		}
		if plainWord.MatchString(a) {
			return a
		}
		return ""
	}
	return ""
}

// procLabel: a process's name and the model it serves ("vllm Whisper-Large-V3"). A worker is
// called after its parent.
func procLabel(args, parent string) string {
	name := procName(args)
	if name == "" || vagueName.MatchString(name) {
		if p := procName(parent); p != "" && !wrapper.MatchString(p) {
			name, args = p, parent
		}
	}
	if name == "" {
		return "a process"
	}
	m := servedAs.FindStringSubmatch(args)
	if m == nil {
		m = modelArg.FindStringSubmatch(args)
	}
	if m != nil {
		if model := filepath.Base(m[1]); modelWord.MatchString(model) {
			name += " " + model
		}
	}
	return name
}

func parseGPUs(out string) ([]gpuState, error) {
	gpus := []gpuState{}
	byUUID := map[string]int{}
	type proc struct {
		ppid, user, args string
		secs             int
	}
	procs := map[string]proc{}
	type onGPU struct{ uuid, pid, mib string }
	var apps []onGPU
	part := ""
	num := func(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n }
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "==") {
			part = strings.TrimSpace(line)
			continue
		}
		c := strings.Split(line, ",")
		switch part {
		case "":
			if len(c) != 5 {
				continue // a login banner
			}
			id, err := strconv.Atoi(strings.TrimSpace(c[0]))
			if err != nil {
				continue
			}
			byUUID[strings.TrimSpace(c[1])] = len(gpus)
			gpus = append(gpus, gpuState{ID: id, Used: num(c[2]), Total: num(c[3]), Util: num(c[4]), Apps: []gpuApp{}})
		case "==apps":
			if len(c) == 3 {
				apps = append(apps, onGPU{strings.TrimSpace(c[0]), strings.TrimSpace(c[1]), c[2]})
			}
		case "==ps":
			if f := strings.Fields(line); len(f) >= 5 {
				procs[f[0]] = proc{f[1], f[2], strings.Join(f[4:], " "), num(f[3])}
			}
		}
	}
	if len(gpus) == 0 {
		return nil, fmt.Errorf("nvidia-smi listed no GPUs")
	}
	for _, a := range apps {
		i, ok := byUUID[a.uuid]
		if !ok {
			continue
		}
		p := procs[a.pid]
		name := procLabel(p.args, procs[p.ppid].args)
		gpus[i].Apps = append(gpus[i].Apps, gpuApp{PID: num(a.pid), Name: name, User: p.user, MiB: num(a.mib), Secs: p.secs})
	}
	for i := range gpus {
		g := &gpus[i]
		sort.SliceStable(g.Apps, func(a, b int) bool { return g.Apps[a].MiB > g.Apps[b].MiB })
		g.Busy = g.Used >= gpuBusyMB || g.Util >= 5
	}
	return gpus, nil
}

func readGPUs(b gpuBox) ([]gpuState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	args := append([]string{"-n", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}, b.SSH...)
	cmd := exec.CommandContext(ctx, "ssh", append(args, gpuScript)...)
	cmd.WaitDelay = 2 * time.Second
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("no answer in 25 s")
	}
	if err != nil {
		lines := strings.Split(strings.TrimSpace(errb.String()), "\n")
		if why := strings.TrimSpace(lines[len(lines)-1]); why != "" {
			return nil, fmt.Errorf("%s", head(why, 160))
		}
		return nil, err
	}
	return parseGPUs(string(out))
}

// gpuStates returns what is known about each listed box, and has the ones not read in the last
// minute read again, waiting up to wait for those readings. With a resource named, only its box.
func (s *Server) gpuStates(wait time.Duration, res string) []boxState {
	g := &s.gpus
	only := ""
	if res != "" {
		only, _, _ = resParts(res)
	}
	g.mu.Lock()
	if g.running == nil {
		g.running = map[string]chan struct{}{}
	}
	var pending []chan struct{}
	for _, b := range g.boxes {
		if len(b.SSH) == 0 || (only != "" && b.Name != only) || time.Since(g.state[b.Name].tried) < gpuFresh {
			continue
		}
		ch := g.running[b.Name]
		if ch == nil {
			ch = make(chan struct{})
			g.running[b.Name] = ch
			go func(b gpuBox, ch chan struct{}) {
				gpus, err := readGPUs(b)
				g.mu.Lock()
				st := g.state[b.Name]
				st.Box, st.tried = b.Name, time.Now()
				if err != nil {
					st.Err = err.Error() // the last good reading stays, with its age
				} else {
					st.Err, st.GPUs, st.At = "", gpus, st.tried
				}
				g.state[b.Name] = st
				delete(g.running, b.Name)
				g.mu.Unlock()
				close(ch)
			}(b, ch)
		}
		pending = append(pending, ch)
	}
	g.mu.Unlock()
	late := time.After(wait)
waiting:
	for _, ch := range pending {
		select {
		case <-ch:
		case <-late:
			break waiting
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []boxState{}
	for _, b := range g.boxes {
		if only != "" && b.Name != only {
			continue
		}
		st := g.state[b.Name]
		st.Box, st.Wait = b.Name, st.tried.IsZero() && g.running[b.Name] != nil
		if st.GPUs == nil {
			st.GPUs = []gpuState{}
		}
		out = append(out, st)
	}
	return out
}

// GET /api/gpus : what nvidia-smi says on the boxes in boxes.json.
func (s *Server) handleGPUs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"boxes": s.gpuStates(12*time.Second, "")})
}

// gpuUseText: the GPUs that are busy with nobody claiming them, a line per box. Only the ones res
// names, when it is given.
func gpuUseText(boxes []boxState, locks []Lock, res string) string {
	var b strings.Builder
	for _, x := range boxes {
		if x.At.IsZero() || time.Since(x.At) > gpuOld {
			continue
		}
		var parts []string
		for _, g := range x.GPUs {
			id := fmt.Sprintf("%s:%d", x.Box, g.ID)
			if !g.Busy || (res != "" && !clash(res, id)) {
				continue
			}
			taken := false
			for _, l := range locks {
				taken = taken || clash(l.Resource, id)
			}
			if !taken {
				parts = append(parts, fmt.Sprintf("%d (%s)", g.ID, g.what()))
			}
		}
		if len(parts) > 0 {
			fmt.Fprintf(&b, "%s: GPU %s\n", x.Box, strings.Join(parts, ", "))
		}
	}
	return b.String()
}

// what is on a GPU, in a few words: "fer, 31 GB".
func (g gpuState) what() string {
	var names []string
	seen := map[string]bool{}
	for _, a := range g.Apps {
		if !seen[a.Name] && len(names) < 2 && (a.MiB >= 512 || len(names) == 0) {
			seen[a.Name] = true
			names = append(names, a.Name)
		}
	}
	size := fmt.Sprintf("%d GB", (g.Used+512)/1024)
	if len(names) == 0 {
		return size
	}
	return strings.Join(names, " + ") + ", " + size
}
