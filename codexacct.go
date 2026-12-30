package main

// Codex accounts. Codex keeps one login, in <codex home>/auth.json. Each further account gets a
// Codex home of its own under ~/.agent-agent/codex/<number>, where the user logs in with `codex
// login`, and where Codex itself says who it is and how much is used (its app server's account/read
// and account/rateLimits/read). To switch, the two auth.json files change places while Codex's
// shared server is stopped. A login is only ever moved: it is in one place at a time, because Codex
// renews it there, and it is never opened or sent by us.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type codexAccount struct {
	Number  int           `json:"number"`
	Email   string        `json:"email"`
	Space   string        `json:"workspace,omitempty"`
	ID      string        `json:"id,omitempty"` // OpenAI's id of the account: one email can have several
	Plan    string        `json:"plan"`
	Windows []codexWindow `json:"windows"`
	ReadAt  time.Time     `json:"read_at"`
	Err     string        `json:"error,omitempty"` // why it could not be read
	Relogin bool          `json:"relogin,omitempty"`
	Active  bool          `json:"active"`
}

func (a *codexAccount) name() string {
	if a.Email == "" {
		return "Account " + strconv.Itoa(a.Number)
	}
	if a.Space != "" {
		return a.Email + " (" + a.Space + ")"
	}
	return a.Email
}

func (a *codexAccount) same(b *codexAccount) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	return a.Email != "" && a.Email == b.Email && a.Space == b.Space
}

type codexState struct {
	Accounts   []*codexAccount `json:"accounts"`
	SwitchedAt time.Time       `json:"switched_at"`
	Login      string          `json:"login"` // the file the active login was last seen in: size and time, to notice a new one
}

type codexAccounts struct {
	busy sync.Mutex // one change (or round of reading) at a time
	mu   sync.Mutex // guards st
	st   codexState
	read bool
	one  codexOne

	active time.Time // with several accounts: when the one in use was last asked about
}

// codexOne is what Codex said about its only login. Its logs say how much is used, but not before the
// next turn: after a new login or another plan they are still about the one before.
type codexOne struct {
	mark string        // the login file it was asked about
	at   time.Time     // when it was asked
	next time.Time     // ask again then; zero: when the login changes
	acct *codexAccount // nil: not known. Kept up to date from the logs
}

func (s *Server) codexDir() string { return filepath.Join(s.c().Home, "codex") }
func (s *Server) codexSlot(n int) string {
	return filepath.Join(s.codexDir(), strconv.Itoa(n))
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (s *Server) codexLoad() {
	c := &s.cx
	if c.read {
		return
	}
	c.read = true
	if b, err := os.ReadFile(filepath.Join(s.codexDir(), "accounts.json")); err == nil {
		_ = json.Unmarshal(b, &c.st)
	}
	// a switch that was cut short between its two moves left Codex without a login: put it back
	home := filepath.Join(codexHome(), "auth.json")
	for _, a := range c.st.Accounts {
		if slot := filepath.Join(s.codexSlot(a.Number), "auth.json"); a.Active && !exists(home) && exists(slot) {
			_ = os.Rename(slot, home)
		}
	}
}

// codexSave is called with mu held.
func (s *Server) codexSave() error {
	b, _ := json.MarshalIndent(s.cx.st, "", " ")
	if err := os.MkdirAll(s.codexDir(), 0o700); err != nil {
		return err
	}
	p := filepath.Join(s.codexDir(), "accounts.json")
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// codexList is a copy of the known accounts. The one in use also gets what Codex wrote into its own
// logs since it is in use, when that is newer.
func (s *Server) codexList() []codexAccount {
	s.cx.mu.Lock()
	s.codexLoad()
	since := s.cx.st.SwitchedAt
	var out []codexAccount
	for _, a := range s.cx.st.Accounts {
		out = append(out, *a)
	}
	s.cx.mu.Unlock()
	now := time.Now()
	for i := range out {
		a := &out[i]
		if q := codexQuota(); a.Active && q != nil && q.AsOf.After(since) && q.AsOf.After(a.ReadAt) && !weekClash(a.Windows, q.Windows, now) {
			a.Windows, a.ReadAt = q.Windows, q.AsOf
		}
		ws := append([]codexWindow{}, a.Windows...)
		for j := range ws {
			if ws[j].ResetsAt.Unix() > 0 && now.After(ws[j].ResetsAt) {
				ws[j].Pct, ws[j].Reset = 0, true
			}
		}
		a.Windows = ws
	}
	return out
}

func (s *Server) codexUse() []acctUse {
	list := s.codexList()
	if len(list) == 0 { // only the one Codex is logged in with
		if q := s.codexNow(); q != nil {
			list = []codexAccount{{Number: 1, Email: "Codex", Plan: q.Plan, Windows: q.Windows, Active: true}}
		}
	}
	var out []acctUse
	for i := range list {
		a := &list[i]
		x := acctUse{Key: strconv.Itoa(a.Number), Name: a.name(), Active: a.Active, OK: !a.Relogin && len(a.Windows) > 0, Weight: 1}
		if strings.HasPrefix(a.Plan, "pro") {
			x.Weight = 5
		}
		for _, w := range a.Windows {
			u := useWindow{Label: w.Label, Pct: w.Pct}
			if w.ResetsAt.Unix() > 0 {
				u.Resets = w.ResetsAt
			}
			x.Windows = append(x.Windows, u)
		}
		out = append(out, x)
	}
	return out
}

// codexAcct: the Codex account in use and whether it has room (see claudeAccount). With one login it
// is that login and its plan, so that a new login or a better plan counts as a change. Empty when
// not known.
func (s *Server) codexAcct() (string, bool) {
	list := s.codexUse()
	for _, a := range list {
		if !a.Active {
			continue
		}
		key := a.Key
		if len(list) == 1 {
			s.cx.mu.Lock()
			one := s.cx.one.acct
			s.cx.mu.Unlock()
			if one == nil {
				return "", false
			}
			key = one.ID + " " + one.Email + " " + one.Plan
		}
		return key, a.OK && a.room(time.Now(), "") > 0
	}
	return "", false
}

// codexNow is how much of the only login's limits is used: what Codex wrote into its logs or what it
// answered when asked, whichever is newer.
func (s *Server) codexNow() *codexQuotaInfo {
	q := codexQuota()
	s.cx.mu.Lock()
	one := s.cx.one.acct
	s.cx.mu.Unlock()
	if one == nil || len(one.Windows) == 0 || (q != nil && !one.ReadAt.After(q.AsOf) && !weekClash(one.Windows, q.Windows, time.Now())) {
		return q
	}
	out := &codexQuotaInfo{Plan: one.Plan, AsOf: one.ReadAt, Windows: append([]codexWindow{}, one.Windows...)}
	for i := range out.Windows {
		w := &out.Windows[i]
		if w.ResetsAt.Unix() > 0 && time.Now().After(w.ResetsAt) {
			w.Pct, w.Reset = 0, true
		} else if w.Pct >= 100 {
			out.Reached = w.Label
		}
	}
	return out
}

// codexAskOne asks Codex about its only login when that has changed, and now and then while it is at
// its limit: a better plan or more credits can lift it early. Also when the logs speak of another
// window than the one it named (weekClash). Called with busy held.
func (s *Server) codexAskOne(ctx context.Context, now bool) {
	mark := loginMark(codexHome())
	s.cx.mu.Lock()
	one := s.cx.one
	s.cx.mu.Unlock()
	if mark == "" {
		one = codexOne{}
	} else {
		if one.next.IsZero() && mark == one.mark {
			if q := s.codexNow(); q != nil && q.Reached != "" {
				one.next = time.Now()
			}
			if q := codexQuota(); q != nil && one.acct != nil && q.AsOf.After(one.acct.ReadAt) {
				if weekClash(one.acct.Windows, q.Windows, time.Now()) {
					one.next = one.at.Add(codexDoubt)
				} else if q.Reached == "" {
					a := *one.acct
					a.Windows, a.ReadAt = q.Windows, q.AsOf
					one.acct = &a
					s.cx.mu.Lock()
					s.cx.one.acct = &a
					s.cx.mu.Unlock()
				}
			}
		}
		if !now && mark == one.mark && (one.next.IsZero() || time.Now().Before(one.next)) {
			return
		}
		got, err := codexAsk(ctx, codexHome())
		if err != nil || got.Err != "" {
			if mark != one.mark {
				one.acct = nil
			}
			one.next = time.Now().Add(15 * time.Minute)
		} else {
			one.acct, one.next = got, time.Time{}
			for _, w := range got.Windows {
				if w.Pct >= 100 {
					one.next = time.Now().Add(2 * time.Minute)
				}
			}
		}
		one.mark, one.at = loginMark(codexHome()), time.Now() // Codex may have renewed it when asked
	}
	s.cx.mu.Lock()
	s.cx.one = one
	s.cx.mu.Unlock()
}

// codexDoubt: how often Codex is asked while its logs contradict what it said.
const codexDoubt = 5 * time.Minute

// codexAskNow asks Codex about the login in use, unless that was just done.
func (s *Server) codexAskNow(ctx context.Context) {
	if codexBin() == "" || !s.cx.busy.TryLock() { // it is being asked, or a switch is under way
		return
	}
	defer s.cx.busy.Unlock()
	s.cx.mu.Lock()
	s.codexLoad()
	n, at := len(s.cx.st.Accounts), s.cx.one.at
	if n > 1 {
		at = s.cx.active
	}
	s.cx.mu.Unlock()
	switch {
	case time.Since(at) < codexFresh:
	case n > 1:
		_ = s.codexActive(ctx, true)
	default:
		s.codexAskOne(ctx, true)
	}
}

// ---- asking Codex ----

// codexEnv: this process's environment with Codex's home set and the usual places on PATH.
func codexEnv(home string) []string {
	h, _ := os.UserHomeDir()
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CODEX_HOME=") && !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	return append(env, "CODEX_HOME="+home, "PATH="+strings.Join([]string{os.Getenv("PATH"), h + "/.local/bin",
		"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":"))
}

// codexAsk has Codex say who is logged in in a Codex home and how much of the limits is used.
func codexAsk(ctx context.Context, home string) (*codexAccount, error) {
	bin := codexBin()
	if bin == "" {
		return nil, errors.New("codex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "app-server")
	cmd.Env, cmd.Dir, cmd.WaitDelay = codexEnv(home), home, 3*time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	_, _ = in.Write([]byte(`{"id":0,"method":"initialize","params":{"clientInfo":{"name":"agent-agent","title":"Agent-Agent","version":"` + version + `"}}}
{"method":"initialized"}
{"id":1,"method":"account/read","params":{"refreshToken":false}}
{"id":2,"method":"account/rateLimits/read","params":{}}
`))
	type window struct {
		Used    float64 `json:"usedPercent"`
		Minutes int     `json:"windowDurationMins"`
		Resets  int64   `json:"resetsAt"`
	}
	a := &codexAccount{ReadAt: time.Now()}
	who, much := false, false
	r := bufio.NewScanner(out)
	r.Buffer(nil, 8<<20)
	for !(who && much) && r.Scan() {
		var l struct {
			ID     *int `json:"id"`
			Result struct {
				Account *struct {
					Type  string `json:"type"`
					Email string `json:"email"`
					Plan  string `json:"planType"`
					Space string `json:"workspaceName"`
				} `json:"account"`
				Routing *struct {
					ID string `json:"chatgptAccountId"`
				} `json:"workspaceRouting"`
				ID     string `json:"accountId"`
				Limits *struct {
					Primary   *window `json:"primary"`
					Secondary *window `json:"secondary"`
				} `json:"rateLimits"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(r.Bytes(), &l) != nil || l.ID == nil {
			continue
		}
		switch *l.ID {
		case 1:
			who = true
			if l.Error != nil {
				return nil, errors.New(l.Error.Message)
			}
			if l.Result.Account == nil {
				return nil, errNoLogin
			}
			if l.Result.Account.Type != "chatgpt" {
				return nil, errors.New("this Codex login is not a ChatGPT account, so it has no limits to read")
			}
			a.Email, a.Plan, a.Space = l.Result.Account.Email, l.Result.Account.Plan, l.Result.Account.Space
			if l.Result.Routing != nil {
				a.ID = l.Result.Routing.ID
			}
		case 2:
			much = true
			if l.Error != nil {
				a.Err = head(oneLine(l.Error.Message), 200)
				low := strings.ToLower(a.Err)
				a.Relogin = strings.Contains(low, "sign in again") || strings.Contains(low, "log in again") || strings.Contains(low, "401") || strings.Contains(low, "authentication required")
				continue
			}
			if l.Result.ID != "" {
				a.ID = l.Result.ID
			}
			if l.Result.Limits != nil {
				for _, w := range []*window{l.Result.Limits.Primary, l.Result.Limits.Secondary} {
					if w != nil && w.Minutes > 0 {
						a.Windows = append(a.Windows, codexWindow{Label: windowLabel(w.Minutes), Pct: w.Used, Minutes: w.Minutes, ResetsAt: time.Unix(w.Resets, 0)})
					}
				}
			}
		}
	}
	if !who {
		return nil, errors.New("codex did not say who is logged in")
	}
	if !much {
		a.Err = "codex did not say how much is used"
	}
	return a, nil
}

var errNoLogin = errors.New("nobody is logged in")

// loginMark tells whether a login file is still the one seen before, without opening it.
func loginMark(home string) string {
	fi, err := os.Stat(filepath.Join(home, "auth.json"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
}

// take puts a reading into the list. Called with mu held.
func (a *codexAccount) take(b *codexAccount) {
	a.Err, a.Relogin = b.Err, b.Relogin
	if b.Email != "" {
		a.Email, a.Plan, a.Space = b.Email, b.Plan, b.Space
	}
	if b.ID != "" {
		a.ID = b.ID
	}
	if len(b.Windows) > 0 {
		a.Windows, a.ReadAt = b.Windows, b.ReadAt
	}
}

// codexActive makes sure the list agrees with the login Codex has now: the user may have logged in
// as someone else by hand. Called with busy held.
func (s *Server) codexActive(ctx context.Context, fresh bool) error {
	c := &s.cx
	mark := loginMark(codexHome())
	c.mu.Lock()
	s.codexLoad()
	known := mark != "" && mark == c.st.Login
	c.mu.Unlock()
	if known && !fresh {
		return nil
	}
	if mark == "" {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, a := range c.st.Accounts {
			a.Active = false
		}
		c.st.Login = ""
		_ = s.codexSave()
		return errors.New("Codex has no login in " + filepath.Join(codexHome(), "auth.json") + " (log in with `codex login`; logins kept in the Keychain cannot be switched)")
	}
	got, err := codexAsk(ctx, codexHome())
	c.mu.Lock()
	c.active = time.Now()
	c.mu.Unlock()
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var on *codexAccount
	for _, a := range c.st.Accounts {
		if a.same(got) {
			on = a
		}
	}
	if on == nil {
		on = &codexAccount{Number: c.st.free(s)}
		c.st.Accounts = append(c.st.Accounts, on)
	}
	for _, a := range c.st.Accounts {
		if a.Active && a != on {
			c.st.SwitchedAt = time.Now() // the logs so far are about another account
			if !exists(filepath.Join(s.codexSlot(a.Number), "auth.json")) {
				a.Relogin, a.Err = true, "its login was replaced by `codex login`"
			}
		}
		a.Active = a == on
	}
	on.take(got)
	c.st.Login = loginMark(codexHome())
	return s.codexSave()
}

func (st *codexState) free(s *Server) int {
	for n := 1; ; n++ {
		used := exists(filepath.Join(s.codexSlot(n), "auth.json"))
		for _, a := range st.Accounts {
			used = used || a.Number == n
		}
		if !used {
			return n
		}
	}
}

// codexRefresh reads the accounts again: the ones not in use every 15 minutes, all of them when
// asked. With one account Codex's logs say how much is used, and it is only asked when they cannot
// know (codexAskOne).
func (s *Server) codexRefresh(ctx context.Context, all bool) {
	c := &s.cx
	c.mu.Lock()
	s.codexLoad()
	n := len(c.st.Accounts)
	c.mu.Unlock()
	if !c.busy.TryLock() {
		return
	}
	defer c.busy.Unlock()
	if n < 2 {
		s.codexAskOne(ctx, all)
		return
	}
	var wg sync.WaitGroup
	_ = s.codexActive(ctx, all || s.codexClash())
	for _, a := range s.codexList() {
		if a.Active || (!all && time.Since(a.ReadAt) < 15*time.Minute) || !exists(filepath.Join(s.codexSlot(a.Number), "auth.json")) {
			continue
		}
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			s.codexReadSlot(ctx, n)
		}(a.Number)
	}
	wg.Wait()
}

// codexClash: with several accounts, whether the logs contradict what is known of the one in use and
// it is time to ask. When they do not, what they say is kept.
func (s *Server) codexClash() bool {
	c, q, now := &s.cx, codexQuota(), time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.st.Accounts {
		if !a.Active || q == nil || !q.AsOf.After(c.st.SwitchedAt) || !q.AsOf.After(a.ReadAt) {
			continue
		}
		if weekClash(a.Windows, q.Windows, now) {
			return now.Sub(c.active) >= codexDoubt
		}
		a.Windows, a.ReadAt = q.Windows, q.AsOf
	}
	return false
}

func (s *Server) codexReadSlot(ctx context.Context, n int) (*codexAccount, error) {
	got, err := codexAsk(ctx, s.codexSlot(n))
	if err != nil {
		got = &codexAccount{Err: head(oneLine(err.Error()), 200), Relogin: errors.Is(err, errNoLogin)}
	}
	s.cx.mu.Lock()
	defer s.cx.mu.Unlock()
	for _, a := range s.cx.st.Accounts {
		if a.Number == n {
			a.take(got)
			if len(got.Windows) == 0 {
				a.ReadAt = time.Now() // not again at once
			}
			_ = s.codexSave()
			cp := *a
			return &cp, err
		}
	}
	return got, err
}

// ---- adding, switching, removing ----

// codexPrepare makes a Codex home for one more account and returns it; the user then logs in there.
func (s *Server) codexPrepare(ctx context.Context) (string, error) {
	s.cx.busy.Lock()
	defer s.cx.busy.Unlock()
	if err := s.codexActive(ctx, false); err != nil { // the one in use becomes number 1
		return "", err
	}
	s.cx.mu.Lock()
	defer s.cx.mu.Unlock()
	dir := s.codexSlot(s.cx.st.free(s))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("# an account Agent-Agent can switch Codex to\ncli_auth_credentials_store = \"file\"\n"), 0o600)
}

// codexAdded takes in the account the user logged in with in dir.
func (s *Server) codexAdded(ctx context.Context, dir string) (string, error) {
	s.cx.busy.Lock()
	defer s.cx.busy.Unlock()
	n, err := strconv.Atoi(filepath.Base(dir))
	if err != nil || dir != s.codexSlot(n) {
		return "", errors.New("not a folder for a Codex account")
	}
	if !exists(filepath.Join(dir, "auth.json")) {
		return "", errors.New("nobody logged in, so nothing was added")
	}
	got, err := codexAsk(ctx, dir)
	if err != nil {
		return "", err
	}
	s.cx.mu.Lock()
	defer s.cx.mu.Unlock()
	for _, a := range s.cx.st.Accounts {
		if !a.same(got) {
			continue
		}
		if a.Active {
			_ = os.RemoveAll(dir)
			return "", errors.New(a.name() + " is the account Codex already uses. Log in with another one (sign out of chatgpt.com in the browser first, or use --device-auth)")
		}
		// known: this is its new login
		if err := os.MkdirAll(s.codexSlot(a.Number), 0o700); err != nil {
			return "", err
		}
		if err := os.Rename(filepath.Join(dir, "auth.json"), filepath.Join(s.codexSlot(a.Number), "auth.json")); err != nil {
			return "", err
		}
		_ = os.RemoveAll(dir)
		a.take(got)
		return fmt.Sprintf("Account %d, %s, is logged in again.", a.Number, a.name()), s.codexSave()
	}
	got.Number = n
	s.cx.st.Accounts = append(s.cx.st.Accounts, got)
	return fmt.Sprintf("Added %s as Codex account %d.", got.name(), n), s.codexSave()
}

// codexSwitch makes account `to` (its number or email) the one Codex uses. Codex's shared server
// holds the login in memory, so it is stopped first; the terminals connect to the new one by
// themselves. A turn that is running gets up to a minute to finish, then it is cut off.
func (s *Server) codexSwitch(ctx context.Context, to string, force bool) (string, error) {
	working := s.codexWorking(ctx)
	if len(working) > 0 && !force {
		return "", errWorking{working}
	}
	c := &s.cx
	c.busy.Lock()
	defer c.busy.Unlock()
	ctx = context.WithoutCancel(ctx) // never stop halfway
	loginErr := s.codexActive(ctx, false)
	c.mu.Lock()
	var on, next *codexAccount
	for _, a := range c.st.Accounts {
		if a.Active {
			on = a
		}
		if strconv.Itoa(a.Number) == to || (to != "" && strings.EqualFold(a.Email, to)) {
			next = a
		}
	}
	c.mu.Unlock()
	home := filepath.Join(codexHome(), "auth.json")
	switch {
	case next == nil:
		return "", fmt.Errorf("no Codex account %q", to)
	case next == on:
		return "Codex already uses " + on.name() + ".", nil
	case on == nil && exists(home): // a login we do not know would be lost
		return "", fmt.Errorf("could not tell which account Codex uses now: %v", loginErr)
	}
	slot := filepath.Join(s.codexSlot(next.Number), "auth.json")
	if !exists(slot) {
		return "", fmt.Errorf("%s has no login. Add it again: agent-agent codex add", next.name())
	}
	if got, err := s.codexReadSlot(ctx, next.Number); err != nil || got.Relogin {
		why := got.Err
		if err != nil {
			why = err.Error()
		}
		return "", fmt.Errorf("the login of %s does not work (%s). Log in again: agent-agent codex add", next.name(), why)
	}
	running, err := codexDaemon(ctx, "stop")
	if err != nil {
		return "", fmt.Errorf("Codex's server did not stop, so nothing was changed: %v", err)
	}
	var kept string
	if on != nil {
		kept = filepath.Join(s.codexSlot(on.Number), "auth.json")
		err = os.MkdirAll(filepath.Dir(kept), 0o700)
		if err == nil {
			err = os.Rename(home, kept)
		}
	}
	if err == nil {
		if err = os.Rename(slot, home); err != nil && on != nil {
			_ = os.Rename(kept, home)
		}
	}
	if err == nil {
		c.mu.Lock()
		for _, a := range c.st.Accounts {
			a.Active = a == next
		}
		c.st.SwitchedAt, c.st.Login = time.Now(), loginMark(codexHome())
		err = s.codexSave()
		c.mu.Unlock()
	}
	// restart, not start: a terminal may have started one itself in between, with the old login
	var warn string
	if running {
		if _, e := codexDaemon(ctx, "restart"); e != nil {
			warn = "\nCodex's server did not start again: " + e.Error() + ". Run: codex app-server daemon start"
		}
	}
	if err != nil {
		return "", fmt.Errorf("not switched: %v%s", err, warn)
	}
	msg := "Switched Codex to " + next.name()
	s.st.Event(ctx, "", "account_switched", msg)
	if len(working) > 0 {
		go s.codexCarryOn(ctx, working)
	}
	return msg + warn, nil
}

// errWorking: Codex sessions are in the middle of something, which a switch may cut off.
type errWorking struct{ list []*Session }

func (e errWorking) Error() string {
	var n []string
	for _, x := range e.list {
		n = append(n, x.Tag())
	}
	verb := " is"
	if len(n) > 1 {
		verb = " are"
	}
	return strings.Join(n, ", ") + verb + " working in Codex, and switching restarts Codex's server: work still going after a minute is cut off"
}

func (s *Server) codexWorking(ctx context.Context) []*Session {
	list, _ := s.st.SessionsMine(ctx)
	var out []*Session
	for _, x := range list {
		if x.Agent == "codex" && x.Status == "busy" && x.GoneSince == nil {
			out = append(out, x)
		}
	}
	return out
}

// codexCarryOn tells the sessions a switch cut off to go on. One whose turn ended in time has
// stopped by itself and is left alone.
func (s *Server) codexCarryOn(ctx context.Context, was []*Session) {
	time.Sleep(10 * time.Second)
	if !s.c().AutoResume {
		return
	}
	for _, x := range s.codexWorking(ctx) {
		for _, w := range was {
			if w.ID != x.ID || x.LastSeen.After(w.LastSeen.Add(2*time.Minute)) || s.typing(x) {
				continue
			}
			if err := s.typeIn(x, s.c().ResumeText); err != nil {
				s.st.Event(ctx, x.ID, "wake_failed", "after a change of Codex account: "+err.Error())
			} else {
				s.st.Event(ctx, x.ID, "resumed", fmt.Sprintf("the Codex account changed while it worked, typed %q", s.c().ResumeText))
			}
		}
	}
}

// codexDaemon stops or restarts Codex's shared server; it says whether one was running. The new one
// gets the environment of a login shell, as if it had been started in a terminal: commands Codex
// runs inherit it.
func codexDaemon(ctx context.Context, what string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second) // a running turn gets 60 s
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, codexBin(), append([]string{"app-server", "daemon"}, args...)...)
		cmd.Env, cmd.WaitDelay = codexEnv(codexHome()), 3*time.Second
		if what == "restart" {
			if p := loginPath(ctx); p != "" {
				cmd.Env = append(cmd.Env, "PATH="+p)
			}
		}
		out, err := cmd.Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				err = errors.New(head(lastLine(strings.TrimSpace(string(ee.Stderr))), 200))
			}
		}
		return out, err
	}
	if what == "stop" {
		var v struct {
			Status string `json:"status"`
		}
		out, err := run("version")
		if err != nil || json.Unmarshal(out, &v) != nil || v.Status != "running" {
			return false, nil
		}
	}
	_, err := run(what)
	return true, err
}

// loginPath is PATH as a terminal has it; launchd gives this process a bare one.
func loginPath(ctx context.Context) string {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-lc", `printf '\n%s' "$PATH"`)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return lastLine(string(out))
}

func (s *Server) codexRemove(ctx context.Context, which string) (string, error) {
	s.cx.busy.Lock()
	defer s.cx.busy.Unlock()
	s.cx.mu.Lock()
	defer s.cx.mu.Unlock()
	s.codexLoad()
	for i, a := range s.cx.st.Accounts {
		if strconv.Itoa(a.Number) != which && !strings.EqualFold(a.Email, which) {
			continue
		}
		if a.Active {
			return "", errors.New("Codex uses " + a.name() + " now: switch to another account first")
		}
		if err := os.RemoveAll(s.codexSlot(a.Number)); err != nil {
			return "", err
		}
		s.cx.st.Accounts = append(s.cx.st.Accounts[:i:i], s.cx.st.Accounts[i+1:]...)
		return "Removed " + a.name() + " from this computer.", s.codexSave()
	}
	return "", fmt.Errorf("no Codex account %q", which)
}

func (s *Server) codexTable() string {
	list := s.codexList()
	if len(list) < 2 {
		return "One Codex account. Add another: agent-agent codex add"
	}
	var b strings.Builder
	for i := range list {
		a := &list[i]
		mark := " "
		if a.Active {
			mark = "*"
		}
		fmt.Fprintf(&b, "%s %d  %s  %s", mark, a.Number, a.name(), a.Plan)
		for _, w := range a.Windows {
			fmt.Fprintf(&b, "  %s %.0f%%", w.Label, w.Pct)
		}
		if a.Err != "" {
			b.WriteString("  (" + a.Err + ")")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// ---- agent-agent codex … ----

func runCodexAccounts(cfg Config, args []string) error {
	const use = "usage: agent-agent codex | codex add [--device-auth] | codex switch <number|email> [--force] | codex rm <number|email>"
	var out string
	var err error
	switch {
	case len(args) == 0:
		out, err = callOpT(cfg, "codex_accounts", nil, 2*time.Minute)
	case args[0] == "add":
		out, err = codexLogin(cfg, args[1:])
	case args[0] == "switch" && (len(args) == 2 || (len(args) == 3 && args[2] == "--force")):
		a := map[string]string{"to": args[1]}
		if len(args) == 3 {
			a["force"] = "1"
		}
		if _, agent := agentAncestor(os.Getppid()); agent != "" || os.Getenv("CODEX_THREAD_ID") != "" {
			return errors.New("only the user changes accounts: run this in a terminal of your own, or press Switch on the dashboard")
		}
		fmt.Fprintln(os.Stderr, "Switching. Codex's server restarts, which can take a minute…")
		if out, err = callOpT(cfg, "codex_switch", a, 5*time.Minute); err != nil && strings.Contains(err.Error(), "working in Codex") {
			err = errors.New(err.Error() + ". To switch all the same, add --force")
		}
	case args[0] == "rm" && len(args) == 2:
		out, err = callOp(cfg, "codex_remove", map[string]string{"account": args[1]})
	default:
		return errors.New(use)
	}
	if err != nil {
		return err
	}
	fmt.Println(strings.TrimRight(out, "\n"))
	return nil
}

func codexLogin(cfg Config, args []string) (string, error) {
	for _, a := range args {
		if a != "--device-auth" {
			return "", errors.New("usage: agent-agent codex add [--device-auth]")
		}
	}
	dir, err := callOpT(cfg, "codex_prepare", nil, time.Minute)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(os.Stderr, "Log in with the account to add. If the browser opens the one you already use, sign out of chatgpt.com there first.")
	cmd := exec.Command(codexBin(), append([]string{"login"}, args...)...)
	cmd.Env = codexEnv(dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("codex login: %v", err)
	}
	return callOpT(cfg, "codex_added", map[string]string{"dir": dir}, time.Minute)
}
