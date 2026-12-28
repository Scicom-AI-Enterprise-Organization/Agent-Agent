package main

// When to change accounts: whether the account in use is running low, and which other one to use.
// Claude's accounts come from cswap, Codex's from codexacct.go. The supervisor watches both, says
// it once and offers the switch; a person presses it. It never switches by itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type useWindow struct {
	Label  string // "5 h", "7 days", "Fable 7 days"
	Model  string // only counts for sessions on this model; "" = always
	Pct    float64
	Resets time.Time // zero: not known, or nothing used yet
}

type acctUse struct {
	Key     string // its number
	Name    string
	Active  bool
	OK      bool    // its login works and it is not held out of use
	Weight  float64 // how big its plan is next to the others
	Windows []useWindow
	FreeAt  time.Time // said to be at its limit until then
}

type swapAdvice struct {
	Level  string     `json:"level"` // "low" or "out"
	From   string     `json:"from"`
	Why    string     `json:"why"`
	Resets time.Time  `json:"resets_at"`
	To     string     `json:"to,omitempty"`
	ToName string     `json:"to_name,omitempty"`
	ToWhy  string     `json:"to_why,omitempty"`
	Next   string     `json:"next,omitempty"` // no other has room: this one is the first to get some
	NextAt *time.Time `json:"next_at,omitempty"`
	Others int        `json:"others"` // accounts besides the one in use
}

const (
	swapSoon  = 20 * time.Minute // will run out within this at the present pace: low
	swapBlink = 10 * time.Minute // resets within this: not worth a switch
)

// live returns the windows that count now: one that has reset since it was read starts at 0 again.
func (a acctUse) live(now time.Time, models string) []useWindow {
	var out []useWindow
	for _, w := range a.Windows {
		if w.Model != "" && !strings.Contains(models, strings.ToLower(w.Model)) {
			continue
		}
		if !w.Resets.IsZero() && !now.Before(w.Resets) {
			w.Pct, w.Resets = 0, time.Time{}
		}
		out = append(out, w)
	}
	return out
}

func (a acctUse) room(now time.Time, models string) float64 {
	r := 100.0
	for _, w := range a.live(now, models) {
		r = min(r, 100-w.Pct)
	}
	if now.Before(a.FreeAt) {
		r = 0
	}
	return r
}

// advise is nil while the account in use has room. at: how full a window may get. models: the
// models the live sessions run, in lower case. runsOut: when the 5-hour window fills at the present
// pace (zero: not in sight).
func advise(list []acctUse, at float64, models string, runsOut, now time.Time) *swapAdvice {
	var on *acctUse
	for i := range list {
		if list[i].Active {
			on = &list[i]
		}
	}
	if on == nil {
		return nil
	}
	ad := &swapAdvice{From: on.Name, Others: len(list) - 1}
	worst := -1.0
	for _, w := range on.live(now, models) {
		if !w.Resets.IsZero() && w.Resets.Sub(now) < swapBlink {
			continue
		}
		level, why := "", fmt.Sprintf("%s at %.0f%%", w.Label, w.Pct)
		switch {
		case w.Pct >= 100:
			level = "out"
		case w.Pct >= at:
			level = "low"
		case w.Label == "5 h" && !runsOut.IsZero() && runsOut.Sub(now) <= swapSoon && (w.Resets.IsZero() || runsOut.Before(w.Resets)):
			level, why = "low", fmt.Sprintf("%s, full at about %s at this pace", why, stamp(runsOut, now))
		}
		if level == "" || w.Pct <= worst {
			continue
		}
		worst = w.Pct
		if !w.Resets.IsZero() {
			why += ", resets " + stamp(w.Resets, now)
		}
		ad.Level, ad.Why, ad.Resets = level, why, w.Resets
	}
	if ad.Level == "" {
		if !now.Before(on.FreeAt) || on.FreeAt.Sub(now) < swapBlink {
			return nil
		}
		ad.Level, ad.Why, ad.Resets = "out", "at its limit until "+stamp(on.FreeAt, now), on.FreeAt
	}
	// the one with the most left, counting the size of its plan; of two alike, the one whose week
	// ends first, as what is left there is lost
	var best *acctUse
	var bestLeft float64
	var bestWeek time.Time
	for i := range list {
		a := &list[i]
		if a.Active || !a.OK {
			continue
		}
		room := a.room(now, models)
		if room <= 100-at || room < on.room(now, models)+10 {
			free := a.FreeAt // when the last of its full windows resets
			for _, w := range a.live(now, models) {
				if 100-w.Pct <= 100-at && w.Resets.After(free) {
					free = w.Resets
				}
			}
			if free.After(now) && (ad.NextAt == nil || free.Before(*ad.NextAt)) {
				ad.Next, ad.NextAt = a.Name, &free
			}
			continue
		}
		week := time.Time{}
		for _, w := range a.live(now, models) {
			if w.Label == "7 days" {
				week = w.Resets
			}
		}
		left := room * max(a.Weight, 1)
		if best == nil || left > bestLeft+1 || (left > bestLeft-1 && !week.IsZero() && (bestWeek.IsZero() || week.Before(bestWeek))) {
			best, bestLeft, bestWeek = a, left, week
		}
	}
	if best != nil {
		ad.To, ad.ToName, ad.Next, ad.NextAt = best.Key, best.Name, "", nil
		var parts []string
		for _, w := range best.live(now, models) {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label, w.Pct))
		}
		ad.ToWhy = strings.Join(parts, ", ")
	}
	return ad
}

// ---- how fast the 5-hour window fills ----

type useSample struct {
	at  time.Time
	pct float64
}

type usePace struct {
	key  string
	seen []useSample
}

// add takes a reading of account key and returns when it reaches 100% at the pace of the last half
// hour; zero when that is not in sight, or there is too little to go by.
func (p *usePace) add(key string, pct float64, now time.Time) time.Time {
	if n := len(p.seen); key != p.key || (n > 0 && pct < p.seen[n-1].pct-1) { // another account, or it reset
		p.key, p.seen = key, nil
	}
	p.seen = append(p.seen, useSample{now, pct})
	for len(p.seen) > 1 && now.Sub(p.seen[0].at) > 30*time.Minute {
		p.seen = p.seen[1:]
	}
	first := p.seen[0]
	took, grew := now.Sub(first.at), pct-first.pct
	if took < 5*time.Minute || grew < 3 || pct >= 100 {
		return time.Time{}
	}
	return now.Add(time.Duration(float64(took) * (100 - pct) / grew))
}

// ---- Claude's accounts ----

func claudeUse(body []byte) []acctUse {
	type window struct {
		Pct      float64    `json:"pct"`
		ResetsAt *time.Time `json:"resetsAt"`
		Name     string     `json:"name"`
	}
	type usage struct {
		FiveHour *window  `json:"fiveHour"`
		SevenDay *window  `json:"sevenDay"`
		Scoped   []window `json:"scoped"`
	}
	var list struct {
		Accounts []struct {
			Number   json.Number `json:"number"`
			Email    string      `json:"email"`
			Alias    string      `json:"alias"`
			Active   bool        `json:"active"`
			Disabled bool        `json:"disabled"`
			Status   string      `json:"usageStatus"`
			UsableAt *time.Time  `json:"usableAt"`
			Usage    *usage      `json:"usage"`
			LastGood *usage      `json:"lastGoodUsage"`
			Plan     *struct {
				Tier    string `json:"tier"`
				Expired bool   `json:"expired"`
			} `json:"plan"`
		} `json:"accounts"`
	}
	if json.Unmarshal(body, &list) != nil {
		return nil
	}
	var out []acctUse
	for _, a := range list.Accounts {
		u := a.Usage
		if u == nil {
			u = a.LastGood
		}
		x := acctUse{Key: a.Number.String(), Name: a.Alias, Active: a.Active, Weight: 1,
			OK: u != nil && !a.Disabled && (a.Status == "" || a.Status == "ok" || a.Status == "token_expired" || a.Status == "unavailable")}
		if x.Name == "" {
			x.Name = a.Email
		}
		if a.Plan != nil {
			switch {
			case strings.Contains(a.Plan.Tier, "20x"):
				x.Weight = 20
			case strings.Contains(a.Plan.Tier, "5x"):
				x.Weight = 5
			}
			x.OK = x.OK && !a.Plan.Expired
		}
		if a.UsableAt != nil {
			x.FreeAt = *a.UsableAt
		}
		if u != nil {
			add := func(label, model string, w *window) {
				if w == nil {
					return
				}
				uw := useWindow{Label: label, Model: model, Pct: w.Pct}
				if w.ResetsAt != nil {
					uw.Resets = *w.ResetsAt
				}
				x.Windows = append(x.Windows, uw)
			}
			add("5 h", "", u.FiveHour)
			add("7 days", "", u.SevenDay)
			for i := range u.Scoped {
				add(u.Scoped[i].Name+" 7 days", u.Scoped[i].Name, &u.Scoped[i])
			}
		}
		out = append(out, x)
	}
	return out
}

// ---- watching both ----

type swapWatch struct {
	claude, codex usePace
	claudeOut     time.Time
	codexOut      time.Time
	usageAt       time.Time // when the accounts' usage was last written down (insight.go)
}

func fiveHour(list []acctUse, now time.Time) (string, float64, bool) {
	for _, a := range list {
		if a.Active {
			for _, w := range a.live(now, "") {
				if w.Label == "5 h" {
					return a.Key, w.Pct, true
				}
			}
		}
	}
	return "", 0, false
}

// liveModels: what the live Claude sessions run; a model's own weekly limit counts only for those.
func (s *Server) liveModels(ctx context.Context) string {
	list, err := s.st.SessionsMine(ctx)
	if err != nil {
		return ""
	}
	var m []string
	for _, x := range list {
		if x.Agent != "codex" && x.GoneSince == nil && x.Status != "dead" && x.Status != "ended" {
			model, _ := s.runOf(x)
			m = append(m, strings.ToLower(model))
		}
	}
	return strings.Join(m, " ")
}

// swapAdvice for the dashboard, from what was read last.
func (s *Server) swapNow(ctx context.Context, claude []byte) map[string]*swapAdvice {
	now, at := time.Now(), float64(s.c().SwapAt)
	s.swapMu.Lock()
	co, xo := s.swap.claudeOut, s.swap.codexOut
	s.swapMu.Unlock()
	out := map[string]*swapAdvice{}
	if a := advise(claudeUse(claude), at, s.liveModels(ctx), co, now); a != nil {
		out["claude"] = a
	}
	if a := advise(s.codexUse(), at, "", xo, now); a != nil {
		out["codex"] = a
	}
	return out
}

// watchAccounts looks at the accounts about once a minute and tells the user, once, when the one in
// use runs low and another has room.
func (s *Server) watchAccounts(ctx context.Context) {
	if !s.swapBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.swapBusy.Store(false)
		var claude []byte
		if cswapBin() != "" {
			claude, _, _ = accounts(ctx, false)
		}
		s.codexRefresh(ctx, false)
		now := time.Now()
		s.recordUsage(ctx, now, map[string][]acctUse{"claude": claudeUse(claude), "codex": s.codexUse()})
		s.swapMu.Lock()
		if k, p, ok := fiveHour(claudeUse(claude), now); ok {
			s.swap.claudeOut = s.swap.claude.add(k, p, now)
		}
		if k, p, ok := fiveHour(s.codexUse(), now); ok {
			s.swap.codexOut = s.swap.codex.add(k, p, now)
		}
		s.swapMu.Unlock()
		for which, a := range s.swapNow(ctx, claude) {
			s.tellSwap(ctx, which, a, now)
		}
	}()
}

type swapTold struct {
	From, Level string
	Room        bool // another account had room
	Until       time.Time
}

// tellSwap says it once for an account and window; again when it is full after all, or when an
// account to switch to turns up where there was none.
func (s *Server) tellSwap(ctx context.Context, which string, a *swapAdvice, now time.Time) {
	if a.Others == 0 {
		return // nothing to switch to: the dashboard shows how full it is
	}
	key := "swap:" + which + ":" + s.st.Machine
	var was swapTold
	_ = json.Unmarshal([]byte(s.st.KV(ctx, key)), &was)
	is := swapTold{a.From, a.Level, a.To != "", a.Resets}
	if is.Until.IsZero() {
		is.Until = now.Add(time.Hour)
	}
	if was.From == is.From && now.Before(was.Until) && (was.Level == "out" || is.Level == "low") && (was.Room || !is.Room) {
		return
	}
	b, _ := json.Marshal(is)
	s.st.SetKV(ctx, key, string(b))
	name := map[string]string{"claude": "Claude", "codex": "Codex"}[which]
	title := name + " account is running low"
	if a.Level == "out" {
		title = name + " account is at its limit"
	}
	body, button := a.From+": "+a.Why+".", ""
	switch {
	case a.To != "":
		body += "\nSwitch to " + a.ToName + " (" + a.ToWhy + ")."
		button = "Switch to " + a.ToName + "\nswap:" + which + ":" + a.To + ":" + s.st.Machine
	case a.Next != "":
		body += "\nNo other account has room. The first to get some is " + a.Next + ", " + stamp(*a.NextAt, now) + "."
	default:
		body += "\nNo other account has room."
	}
	s.st.Event(ctx, "", "account_low", name+" "+oneLine(body))
	s.st.NotifyButton(ctx, "", "swap", title, body, button)
	notify(title, body, "http://"+dialAddr(s.c().Addr)+"/index.html#accounts")
}

// tgSwap: Switch was tapped under such a message. The tap is the person's decision.
func (s *Server) tgSwap(ctx context.Context, cfg Config, msg int64, data string) string {
	p := strings.SplitN(data, ":", 4)
	if len(p) != 4 {
		return "That button no longer works"
	}
	if p[3] != s.st.Machine {
		return "Those accounts are on " + p[3] + ": switch in its dashboard"
	}
	go func() {
		var out string
		var err error
		var markup map[string]any
		if p[1] == "codex" {
			out, err = s.codexSwitch(ctx, p[2], p[0] == "swap!")
		} else {
			out, err = s.switchAccount(ctx, p[2])
		}
		if err != nil {
			out = "Not switched: " + err.Error()
			if errors.As(err, &errWorking{}) {
				markup = tgButton("Switch anyway\nswap!:" + strings.TrimPrefix(data, "swap:"))
			}
		}
		_, _ = tgSendWith(ctx, cfg, cfg.TGChat, out, msg, markup)
	}()
	return "Switching"
}
