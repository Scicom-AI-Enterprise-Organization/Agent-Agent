package main

import (
	"strings"
	"testing"
	"time"
)

func TestAdvise(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	in := func(d time.Duration) time.Time { return now.Add(d) }
	acct := func(key string, h, d, hours float64) acctUse {
		return acctUse{Key: key, Name: key + "@example.com", OK: true, Weight: 1, Windows: []useWindow{
			{Label: "5 h", Pct: h, Resets: in(2 * time.Hour)}, {Label: "7 days", Pct: d, Resets: in(time.Duration(hours * float64(time.Hour)))}}}
	}
	on := func(a acctUse) acctUse { a.Active = true; return a }
	none := time.Time{}
	try := func(name string, list []acctUse, runsOut time.Time, level, to string) *swapAdvice {
		t.Helper()
		a := advise(list, 90, "claude-opus-5", runsOut, now)
		if a == nil {
			if level != "" {
				t.Errorf("%s: no advice, want %s to %s", name, level, to)
			}
			return nil
		}
		if a.Level != level || a.To != to {
			t.Errorf("%s: %s to %q (%s), want %s to %q", name, a.Level, a.To, a.Why, level, to)
		}
		return a
	}
	try("room", []acctUse{on(acct("1", 60, 60, 90)), acct("2", 0, 0, 90)}, none, "", "")
	try("5 h low", []acctUse{on(acct("1", 91, 20, 90)), acct("2", 50, 0, 90), acct("3", 10, 10, 90)}, none, "low", "3")
	try("week low", []acctUse{on(acct("1", 5, 92, 90)), acct("2", 50, 0, 90)}, none, "low", "2")
	try("full", []acctUse{on(acct("1", 100, 92, 90)), acct("2", 50, 0, 90)}, none, "out", "2")
	try("full soon at this pace", []acctUse{on(acct("1", 70, 20, 90)), acct("2", 0, 0, 90)}, in(12*time.Minute), "low", "2")
	try("full, but not soon", []acctUse{on(acct("1", 70, 20, 90)), acct("2", 0, 0, 90)}, in(50*time.Minute), "", "")

	soon := on(acct("1", 97, 20, 90))
	soon.Windows[0].Resets = in(5 * time.Minute)
	try("resets in a moment", []acctUse{soon, acct("2", 0, 0, 90)}, none, "", "")
	over := on(acct("1", 99, 20, 90))
	over.Windows[0].Resets = in(-time.Minute)
	try("has reset since", []acctUse{over, acct("2", 0, 0, 90)}, none, "", "")

	big := acct("3", 40, 40, 90)
	big.Weight = 5
	try("a bigger plan has more left", []acctUse{on(acct("1", 95, 20, 90)), acct("2", 5, 5, 90), big}, none, "low", "3")
	try("of two alike, the week that ends first", []acctUse{on(acct("1", 95, 20, 90)), acct("2", 5, 5, 90), acct("3", 5, 5, 10)}, none, "low", "3")
	gone := acct("2", 0, 0, 90)
	gone.OK = false
	try("a login that does not work is not offered", []acctUse{on(acct("1", 95, 20, 90)), gone}, none, "low", "")
	a := try("nobody has room", []acctUse{on(acct("1", 95, 20, 90)), acct("2", 0, 100, 30), acct("3", 100, 5, 30)}, none, "low", "")
	if a == nil || a.Next != "3@example.com" || !a.NextAt.Equal(in(2*time.Hour)) {
		t.Errorf("who gets room first: %+v", a)
	}

	fable := on(acct("1", 5, 5, 90))
	fable.Windows = append(fable.Windows, useWindow{Label: "Fable 7 days", Model: "Fable", Pct: 95, Resets: in(90 * time.Hour)})
	try("a model nobody runs", []acctUse{fable, acct("2", 0, 0, 90)}, none, "", "")
	if a := advise([]acctUse{fable, acct("2", 0, 0, 90)}, 90, "claude-fable-5", none, now); a == nil || !strings.HasPrefix(a.Why, "Fable") {
		t.Errorf("a model a session runs: %+v", a)
	}
}

func TestUsePace(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	var p usePace
	if !p.add("1", 40, now).IsZero() || !p.add("1", 41, now.Add(2*time.Minute)).IsZero() {
		t.Error("too little to go by")
	}
	if got := p.add("1", 60, now.Add(10*time.Minute)); !got.Equal(now.Add(30 * time.Minute)) {
		t.Errorf("20%% in 10 minutes: full at %s", got)
	}
	if !p.add("1", 2, now.Add(12*time.Minute)).IsZero() || len(p.seen) != 1 {
		t.Error("a reset starts over")
	}
	if !p.add("2", 50, now.Add(20*time.Minute)).IsZero() || len(p.seen) != 1 {
		t.Error("another account starts over")
	}
}

func TestClaudeUse(t *testing.T) {
	list := claudeUse([]byte(`{"accounts":[
	 {"number":1,"email":"one@example.com","active":true,"usageStatus":"ok","plan":{"tier":"default_claude_max_5x","expired":false},
	  "usage":{"fiveHour":{"pct":12.0},"sevenDay":{"pct":40,"resetsAt":"2030-01-05T00:00:00+00:00"},"scoped":[{"name":"Fable","pct":7}]}},
	 {"number":2,"email":"two@example.com","alias":"two","usageStatus":"relogin_required","lastGoodUsage":{"fiveHour":{"pct":1}}},
	 {"number":3,"email":"three@example.com","usageStatus":"ok","disabled":true,"usage":{"fiveHour":{"pct":1}},"usableAt":"2030-01-05T00:00:00Z"}]}`))
	if len(list) != 3 || !list[0].Active || !list[0].OK || list[0].Weight != 5 || len(list[0].Windows) != 3 || list[0].Windows[2].Model != "Fable" || list[0].Windows[1].Resets.Year() != 2030 {
		t.Errorf("read wrong: %+v", list)
	}
	if list[1].Name != "two" || list[1].OK || list[2].OK || list[2].FreeAt.IsZero() {
		t.Errorf("accounts that cannot be used: %+v", list[1:])
	}
}
