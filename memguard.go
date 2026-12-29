package main

// A program an agent starts can take all the memory of this computer in under a minute, and then the
// whole computer goes down with every session on it. The guard looks every few seconds. When memory
// is short and one such program is far too big, it is paused, which stops it growing. The session
// that started it and the user are told, and after two minutes it is ended, unless somebody let it
// go on. The agents themselves, Codex's shared server and everything the user started are never touched.

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	memEvery = 3 * time.Second
	memGrace = 2 * time.Minute
)

type memProc struct {
	pid, ppid int
	bytes     int64  // what it takes, compressed memory included
	state     string // ps: T = paused
	args      string
}

type memHeld struct {
	owner *Session
	at    time.Time
	start time.Time // a pid is used again: only the program that was paused is ended
	bytes int64
	args  string
}

// memTooBig picks the programs to pause: started by an agent, and over the limit while memory is
// short, or over 60% of all there is at any time. owner says whose it is; an agent's own process is nobody's.
func memTooBig(ps map[int]memProc, owner func(memProc) *Session, limit, total int64, short bool) map[int]*Session {
	out := map[int]*Session{}
	for pid, p := range ps {
		if p.bytes < limit || !short && p.bytes < total*6/10 {
			continue
		}
		if o := owner(p); o != nil {
			out[pid] = o
		}
	}
	return out
}

// memSums: what all programs of each session take together, for the sessions over the limit. Many small
// ones fill the memory as well as one big one, but none of them is the one to end: the session is told.
func memSums(ps map[int]memProc, owner func(memProc) *Session, limit int64) map[*Session]memSum {
	out := map[*Session]memSum{}
	for _, p := range ps {
		if p.bytes < 20<<20 || strings.HasPrefix(p.state, "T") {
			continue
		}
		if o := owner(p); o != nil {
			n := out[o]
			out[o] = memSum{n.n + 1, n.bytes + p.bytes}
		}
	}
	for o, n := range out {
		if n.bytes < limit || n.n < 2 {
			delete(out, o)
		}
	}
	return out
}

type memSum struct {
	n     int
	bytes int64
}

// memOwner finds the session a process descends from. agents: the sessions by their own pid. shared:
// what runs things for several sessions. whose tells for those, and for what was left running by
// itself when the program that started it was ended: that has no parent to follow any more.
func memOwner(ps map[int]memProc, agents map[int]*Session, shared func(int) bool, whose func(pid int, left bool) *Session) func(memProc) *Session {
	return func(p memProc) *Session {
		if agents[p.pid] != nil || shared(p.pid) {
			return nil
		}
		for i, at := 0, p.ppid; i < 30 && at > 1; i++ {
			if o := agents[at]; o != nil {
				return o
			}
			if shared(at) {
				return whose(p.pid, false)
			}
			at = ps[at].ppid
		}
		return whose(p.pid, true)
	}
}

// memSize reads top's 1081M, 14G+, 512K-.
func memSize(s string) int64 {
	s = strings.TrimRight(s, "+-")
	if s == "" {
		return 0
	}
	unit := map[byte]float64{'B': 1, 'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30, 'T': 1 << 40}[s[len(s)-1]]
	n, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil {
		return 0
	}
	return int64(n * unit)
}

// memProcs: every program and what it takes. Quick, it is what ps says, which leaves out what is
// compressed or swapped out and counts files that are only being read, which cost nothing: macOS drops
// them when it needs the room. full is what top says, which is right but half a second or more of work,
// so only when memory is short, and before anything is paused.
func memProcs(ctx context.Context, full bool) map[int]memProc {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,rss=,state=,args=").Output()
	if err != nil {
		return nil
	}
	m := map[int]memProc{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		kb, _ := strconv.ParseInt(f[2], 10, 64)
		m[pid] = memProc{pid: pid, ppid: ppid, bytes: kb << 10, state: f[3], args: strings.Join(f[4:], " ")}
	}
	if !full {
		return m
	}
	out, _ = exec.CommandContext(ctx, "top", "-l", "1", "-o", "mem", "-n", "20", "-stats", "pid,mem").Output()
	memFull(m, string(out))
	return m
}

// memFull puts top's numbers, of the programs that take most, in the place of ps's.
func memFull(m map[int]memProc, top string) {
	listed, least := map[int]bool{}, int64(0)
	for _, l := range strings.Split(top, "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimRight(f[0], "*+-"))
		n := memSize(f[1])
		if err != nil || n == 0 {
			continue
		}
		listed[pid] = true
		if least == 0 || n < least {
			least = n
		}
		if p, ok := m[pid]; ok {
			p.bytes = n
			m[pid] = p
		}
	}
	if len(listed) == 0 {
		return // top did not answer: ps's numbers are what there is
	}
	for pid, p := range m { // not among the biggest, whatever ps says
		if !listed[pid] && p.bytes > least {
			p.bytes = least
			m[pid] = p
		}
	}
}

func (s *Server) memGuard(ctx context.Context) {
	if memTotal() == 0 {
		return // not a Mac
	}
	held, told := map[int]memHeld{}, map[string]time.Time{}
	t := time.NewTicker(memEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.memLook(ctx, held, told)
		}
	}
}

func (s *Server) memLook(ctx context.Context, held map[int]memHeld, told map[string]time.Time) {
	limit := int64(s.c().MemLimit * float64(1<<30))
	if limit <= 0 && len(held) == 0 {
		return
	}
	level, free := memPressure()
	grace := memGrace
	if level >= 4 {
		grace /= 4
	}
	only := os.Getenv("AA_TEST_MEM_ONLY")
	if v, err := time.ParseDuration(os.Getenv("AA_TEST_MEM_SHORT")); err == nil { // the tests do not fill the computer
		if only == "" {
			return // a test supervisor sees the real sessions too: it may only touch its own programs
		}
		level, free, grace = 4, 5, v
	}
	for pid, h := range held {
		p, ok := psState(pid)
		switch {
		case !ok || !procStart(pid).Equal(h.start):
			delete(held, pid)
		case !strings.HasPrefix(p, "T"): // somebody let it go on: that is their decision, and it stays in held so it is not paused again
		case time.Since(h.at) >= grace:
			err := syscall.Kill(pid, syscall.SIGKILL)
			delete(held, pid)
			if err != nil {
				log.Printf("memory: end %d: %v", pid, err)
				continue
			}
			s.st.Event(ctx, h.owner.ID, "memory", fmt.Sprintf("ended pid %d, which had taken %s: %s", pid, bytesText(h.bytes), head(h.args, 160)))
		}
	}
	short := level >= 2 || free < 25
	if limit <= 0 || !short && free > 35 {
		return
	}
	look := func(full bool) map[int]memProc {
		ps := memProcs(ctx, full)
		for pid, p := range ps {
			if only != "" && !strings.Contains(p.args, only) {
				p.bytes = 0
				ps[pid] = p
			}
		}
		return ps
	}
	ps := look(short)
	list, err := s.st.SessionsMine(ctx)
	if err != nil || ps == nil {
		return
	}
	agents := map[int]*Session{}
	for _, x := range list {
		if x.PID > 0 && x.Boot == bootTime() {
			agents[x.PID] = x
		}
	}
	shared := func(pid int) bool { return pid == os.Getpid() || codexShared(ps[pid].args) }
	whose := func(pid int, left bool) *Session {
		// what an agent runs carries the session's id in its environment
		if m := memSidRe.FindStringSubmatch(procEnv(pid)); m != nil {
			for _, x := range list {
				if x.ID == m[1] && !(left && desktopApp(ps[pid].args)) {
					return x
				}
			}
		}
		if left {
			return nil // may be the user's own
		}
		var best *Session // the deepest session folder it works in
		cwd := procCwd(pid)
		for _, x := range list {
			if x.Cwd != "" && x.GoneSince == nil && (best == nil || len(x.Cwd) > len(best.Cwd)) && (sameDir(cwd, x.Cwd) || inDir(cwd, x.Cwd)) {
				best = x
			}
		}
		return best
	}
	big := memTooBig(ps, memOwner(ps, agents, shared, whose), limit, memTotal(), short)
	if !short && len(big) > 0 { // so far only ps says so
		ps = look(true)
		big = memTooBig(ps, memOwner(ps, agents, shared, whose), limit, memTotal(), short)
	}
	for pid, owner := range big {
		if _, had := held[pid]; had {
			continue
		}
		p, start := ps[pid], procStart(pid)
		if start.IsZero() || syscall.Kill(pid, syscall.SIGSTOP) != nil {
			continue
		}
		held[pid] = memHeld{owner: owner, at: time.Now(), start: start, bytes: p.bytes, args: p.args}
		what := fmt.Sprintf("pid %d at %s: %s", pid, bytesText(p.bytes), head(p.args, 200))
		s.st.Event(ctx, owner.ID, "memory", "paused "+what)
		s.st.Notify(ctx, owner.ID, "memory", owner.Name+" started something that takes "+bytesText(p.bytes)+" of memory",
			fmt.Sprintf("This computer was running out, so it is paused, and ended within two minutes.\n%s\nTo let it go on: kill -CONT %d", head(p.args, 200), pid))
		_ = s.st.Send(ctx, aaSender, aaSender, []*Session{owner}, fmt.Sprintf("A program you started took too much memory and this computer was running out, so it was paused (%s). "+
			"It is ended within two minutes. Do not start it again here: use a much smaller input, or run it on a remote box. Only the user may let it go on.", what))
	}
	if !short || limit <= 0 {
		return
	}
	byID, sids := map[string]*Session{}, memSids(ctx)
	for _, x := range list {
		byID[x.ID] = x
	}
	named := func(pid int, left bool) *Session {
		if left && desktopApp(ps[pid].args) {
			return nil
		}
		return byID[sids[pid]]
	}
	for o, n := range memSums(ps, memOwner(ps, agents, shared, named), limit) {
		if time.Since(told[o.ID]) < 10*time.Minute {
			continue
		}
		told[o.ID] = time.Now()
		what := fmt.Sprintf("%d programs, %s together", n.n, bytesText(n.bytes))
		s.st.Event(ctx, o.ID, "memory", "told to run less: "+what)
		s.st.Notify(ctx, o.ID, "memory", o.Name+" runs "+what, "This computer is short of memory. The session is told to run fewer at a time; nothing was ended.")
		_ = s.st.Send(ctx, aaSender, aaSender, []*Session{o}, fmt.Sprintf("What you run on this computer takes too much memory (%s) and it is running out. "+
			"Run far fewer at the same time now, or move the work to a remote box. Start nothing more here until it is down.", what))
	}
}

var memSidRe = regexp.MustCompile(`(?:^| )(?:CLAUDE_CODE_SESSION_ID|CODEX_THREAD_ID)=([0-9a-f-]{36})(?: |$)`)

// memSids: the session whose agent started each program, from the programs' environments.
func memSids(ctx context.Context) map[int]string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "ps", "-axEww", "-o", "pid=,command=").Output()
	m := map[int]string{}
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		n, _, _ := strings.Cut(l, " ")
		if pid, err := strconv.Atoi(n); err == nil {
			if x := memSidRe.FindStringSubmatch(l); x != nil {
				m[pid] = x[1]
			}
		}
	}
	return m
}

func procEnv(pid int) string {
	out, _ := exec.Command("ps", "-Eww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

// desktopApp: an app with windows that an agent opened is the user's from then on.
func desktopApp(args string) bool {
	return strings.HasPrefix(args, "/Applications/") && !strings.HasPrefix(args, "/Applications/Xcode") // its python3 is not
}

// codexShared: Codex's server for all its terminals, and the helper that runs their tools.
func codexShared(args string) bool {
	prog, rest, _ := strings.Cut(args, " ")
	base := filepath.Base(prog)
	return base == "codex" && strings.HasPrefix(rest, "app-server --listen") || base == "codex-code-mode-host"
}

func psState(pid int) (string, bool) {
	out, err := exec.Command("ps", "-o", "state=", "-p", strconv.Itoa(pid)).Output()
	st := strings.TrimSpace(string(out))
	return st, err == nil && st != "" && !strings.HasPrefix(st, "Z")
}
