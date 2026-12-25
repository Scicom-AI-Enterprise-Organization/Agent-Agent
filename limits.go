package main

// Limits on shared resources: how fast a link may be used, how many requests a second a service
// takes, over all sessions together. Each session says with its claim how much of it is its own
// (rate), so everybody can see what is left. Nothing is enforced here: sessions are told, and the
// dashboard shows it.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Rate is an amount of something: 4 MB/s up, 3 requests/s, 2 at a time.
type Rate struct {
	Amount float64 `json:"amount"`
	Unit   string  `json:"unit"`
	What   string  `json:"what"` // up, down, or whatever else tells it apart; "" is all of it
}

func (r Rate) String() string {
	s := num(r.Amount) + " " + r.Unit
	if r.What != "" {
		s += " " + r.What
	}
	return s
}

func num(f float64) string {
	return strconv.FormatFloat(float64(int64(f*100+0.5))/100, 'f', -1, 64)
}

const rateUnits = `(?:[kKmMgG](?:i?[bB])(?:/s(?:ec)?|ps)|[kKmMgG]bit/s|(?i:requests?/(?:s(?:ec(?:ond)?)?|min(?:ute)?)|requests? (?:per|a) (?:second|minute)|reqs?/(?:s(?:ec)?|min)|rps|qps|rpm|in[ -]flight|at (?:a time|once)|concurrent|cores?))`

var (
	reRate     = regexp.MustCompile(`^(?i:up to|at most|max(?:imum)?|about|~|<=|≤)?\s*([0-9]+(?:\.[0-9]+)?)\s*([^0-9.\s].*)$`)
	reKnown    = regexp.MustCompile(`^(` + rateUnits + `)(?:\s+(.*))?$`)
	reNoteRate = regexp.MustCompile(`(?:^|[^0-9.\-])([0-9]+(?:\.[0-9]+)?)\s*(` + rateUnits + `)\b(?:\s+(up|down|in\+out|in|out)\b)?`)
	reThousand = regexp.MustCompile(`([0-9]),([0-9]{3})\b`)
)

// rateOf puts an amount in the unit it is compared in.
func rateOf(amount float64, unit, what string) Rate {
	l := strings.ToLower(unit)
	r := Rate{Amount: amount, Unit: l, What: whatOf(what)}
	switch {
	case strings.HasPrefix(l, "req") && strings.Contains(l, "min"), l == "rpm":
		r.Amount, r.Unit = amount/60, "requests/s"
	case strings.HasPrefix(l, "req"), l == "rps", l == "qps":
		r.Unit = "requests/s"
	case l == "in flight", l == "in-flight", l == "at a time", l == "at once", l == "concurrent":
		r.Unit = "at a time"
	case l == "core", l == "cores":
		r.Unit = "cores"
	case strings.HasSuffix(l, "/s"), strings.HasSuffix(l, "ps"), strings.HasSuffix(l, "/sec"):
		mul := map[byte]float64{'k': 0.001, 'm': 1, 'g': 1000}[l[0]]
		// a small b after a capital, or "bit", is bits: Mbps, Mb/s, Mbit/s
		if strings.Contains(l, "bit") || (len(unit) > 1 && unit[1] == 'b' && (unit[0] != 'm' && unit[0] != 'k' && unit[0] != 'g' || strings.HasSuffix(l, "ps"))) {
			mul /= 8
		}
		r.Amount, r.Unit = amount*mul, "MB/s"
	}
	return r
}

func whatOf(s string) string {
	s = strings.Trim(strings.ToLower(strings.TrimSpace(s)), "().")
	switch s {
	case "in", "inbound", "download", "downloads", "downloading", "down":
		return "down"
	case "out", "outbound", "upload", "uploads", "uploading", "up":
		return "up"
	case "in+out", "total", "in total", "together", "in all", "both ways", "in+out together", "up+down", "shared":
		return ""
	}
	return s
}

// parseRates reads "4 MB/s up, 3 requests/s".
func parseRates(s string) ([]Rate, error) {
	var out []Rate
	s = reThousand.ReplaceAllString(s, "$1$2")
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		m := reRate.FindStringSubmatch(p)
		if m == nil {
			return nil, fmt.Errorf("%q is not a number and a unit: write it like 4 MB/s up, 3 requests/s, 2 at a time", head(p, 60))
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		unit, what := strings.TrimSpace(m[2]), ""
		if k := reKnown.FindStringSubmatch(unit); k != nil {
			unit, what = k[1], k[2]
		}
		r := rateOf(n, unit, what)
		if len(r.Unit) > 24 || len(r.What) > 24 {
			return nil, fmt.Errorf("%q is too long: give a number and a unit here, and put the rest in the note", head(p, 60))
		}
		if len(out) == 8 {
			return nil, errors.New("up to 8 amounts at once")
		}
		out = append(out, r)
	}
	return out, nil
}

// ratesIn finds speeds and request rates in a note, for a session that wrote its share there.
// The first of each unit counts.
func ratesIn(note string) []Rate {
	var out []Rate
	seen := map[string]bool{}
	for _, m := range reNoteRate.FindAllStringSubmatch(note, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		if r := rateOf(n, m[2], m[3]); !seen[r.Unit] {
			seen[r.Unit] = true
			out = append(out, r)
		}
	}
	return out
}

func ratesText(rs []Rate) string {
	p := make([]string, len(rs))
	for i, r := range rs {
		p[i] = r.String()
	}
	return strings.Join(p, ", ")
}

// rates: what a claim says it uses, and whether that was only read from its note.
func (l Lock) rates() (rs []Rate, fromNote bool) {
	if l.Rate != "" {
		rs, _ = parseRates(l.Rate)
		return rs, false
	}
	return ratesIn(l.Note), true
}

// Share is one session's part of a limit.
type Share struct {
	SessionID string  `json:"session_id"`
	Who       string  `json:"who"`
	Amount    float64 `json:"amount"`
	What      string  `json:"what"`
	Resource  string  `json:"resource"`  // the claim it is on
	FromNote  bool    `json:"from_note"` // read from the claim's note, not stated as its rate
}

// Limit is one limit with who shares it. Set is false when nobody set a limit and sessions only
// said what they use.
type Limit struct {
	Resource  string    `json:"resource"`
	Set       bool      `json:"set"`
	Amount    float64   `json:"amount"`
	Unit      string    `json:"unit"`
	What      string    `json:"what"`
	Note      string    `json:"note"`
	By        string    `json:"by"`
	UpdatedAt time.Time `json:"updated_at"`
	Used      float64   `json:"used"`
	Shares    []Share   `json:"shares"`
	Silent    []Share   `json:"silent"` // hold a claim on it but did not say how much they use
}

func (l Limit) rate() Rate { return Rate{l.Amount, l.Unit, l.What} }

func (st *Store) limits(ctx context.Context) ([]Limit, error) {
	rows, err := st.db.Query(ctx, `SELECT resource, amount, unit, what, note, by_name, updated_at FROM limits ORDER BY resource, unit, what`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Limit{}
	for rows.Next() {
		l := Limit{Set: true, Shares: []Share{}, Silent: []Share{}}
		if err := rows.Scan(&l.Resource, &l.Amount, &l.Unit, &l.What, &l.Note, &l.By, &l.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// shareOut fills in who uses how much of each limit, and adds an entry for what sessions say they
// use of something that has no limit.
func shareOut(limits []Limit, locks []Lock) []Limit {
	out := append([]Limit{}, limits...)
	loose := map[string]int{}
	for _, k := range locks {
		rs, note := k.rates()
		counted := make([]bool, len(rs))
		for i := range out {
			l := &out[i]
			if !l.Set || !clash(k.Resource, l.Resource) {
				continue
			}
			said := false
			for j, r := range rs {
				if r.Unit != l.Unit || (l.What != "" && r.What != "" && l.What != r.What) {
					continue
				}
				said, counted[j] = true, true
				l.Used += r.Amount
				l.Shares = append(l.Shares, Share{k.SessionID, k.Holder, r.Amount, r.What, k.Resource, note})
			}
			if !said && strings.EqualFold(canonRes(k.Resource), canonRes(l.Resource)) {
				l.Silent = append(l.Silent, Share{SessionID: k.SessionID, Who: k.Holder, Resource: k.Resource})
			}
		}
		for j, r := range rs {
			if counted[j] {
				continue
			}
			key := strings.ToLower(k.Resource) + "|" + r.Unit
			i, ok := loose[key]
			if !ok {
				i = len(out)
				loose[key] = i
				out = append(out, Limit{Resource: k.Resource, Unit: r.Unit, Shares: []Share{}, Silent: []Share{}})
			}
			out[i].Used += r.Amount
			out[i].Shares = append(out[i].Shares, Share{k.SessionID, k.Holder, r.Amount, r.What, k.Resource, note})
		}
	}
	for i := range out {
		sh := out[i].Shares
		sort.SliceStable(sh, func(a, b int) bool { return sh[a].Amount > sh[b].Amount })
	}
	return out
}

// line says how a limit stands, in one line.
func (l Limit) line() string {
	if !l.Set {
		return fmt.Sprintf("%s: no limit set; %s in use (%s)", l.Resource, Rate{l.Used, l.Unit, ""}, sharesText(l.Shares))
	}
	s := fmt.Sprintf("%s: at most %s over all sessions together; ", l.Resource, l.rate())
	switch left := l.Amount - l.Used; {
	case len(l.Shares) == 0:
		s += "nobody says they use any"
	case left < -0.001:
		s += fmt.Sprintf("%s in use, %s OVER (%s)", num(l.Used), num(-left), sharesText(l.Shares))
	default:
		s += fmt.Sprintf("%s in use, %s left (%s)", num(l.Used), num(left), sharesText(l.Shares))
	}
	if len(l.Silent) > 0 {
		var who []string
		for _, x := range l.Silent {
			who = append(who, x.Who)
		}
		s += "; also claimed, without saying how much, by " + strings.Join(who, ", ")
	}
	if l.Note != "" {
		s += ". " + strings.TrimSuffix(head(oneLine(l.Note), 300), ".")
	}
	return s + " (set by " + l.By + ")"
}

func sharesText(sh []Share) string {
	p := make([]string, len(sh))
	for i, x := range sh {
		p[i] = x.Who + " " + num(x.Amount)
		if x.What != "" {
			p[i] += " " + x.What
		}
	}
	return strings.Join(p, ", ")
}

// limitsOn: how the limits on this resource stand, for the session that just claimed it.
func (s *Server) limitsOn(ctx context.Context, me *Session, res string) string {
	limits, err := s.st.limits(ctx)
	if err != nil || len(limits) == 0 {
		return ""
	}
	locks, err := s.st.locks(ctx)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, l := range shareOut(limits, locks) {
		if !l.Set || !clash(l.Resource, res) {
			continue
		}
		b.WriteString("\nLimit on " + l.line() + ".")
		for _, x := range l.Silent {
			if x.SessionID == me.ID {
				fmt.Fprintf(&b, " Say how much of it you use: claim %s again with rate=\"<number> %s\", within what is left.", x.Resource, l.Unit)
				break
			}
		}
		if l.Used > l.Amount+0.001 {
			b.WriteString(" That is too much together: lower yours, or agree on a split with the others (send) before you go on.")
		}
	}
	return b.String()
}

// limitOp sets and removes limits. me is nil when the human is calling.
func (s *Server) limitOp(ctx context.Context, op string, me *Session, a map[string]string) (string, error) {
	st, who, sid := s.st, "you", ""
	if me != nil {
		who, sid = me.Name, me.ID
	}
	res := canonRes(a["resource"])
	if res == "" || len(res) > 120 {
		return "", errors.New("name the resource (up to 120 characters), the same name sessions claim it under")
	}
	var by string
	if me != nil { // what the user set, only the user changes
		_ = st.db.QueryRow(ctx, `SELECT by_name FROM limits WHERE lower(resource)=lower($1) AND by_name='you' LIMIT 1`, res).Scan(&by)
	}
	if by == "you" {
		return "", fmt.Errorf("the user set the limit on %s: ask them if it should change", res)
	}
	if op == "limit_remove" {
		q, args := `DELETE FROM limits WHERE lower(resource)=lower($1)`, []any{res}
		if u := strings.TrimSpace(a["unit"]); u != "" {
			q, args = q+` AND unit=$2 AND what=$3`, append(args, u, strings.TrimSpace(a["what"]))
		}
		tag, err := st.db.Exec(ctx, q, args...)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", fmt.Errorf("%s has no such limit", res)
		}
		st.Event(ctx, sid, "limit", res+": limit removed by "+who)
		return "Removed the limit on " + res + ".", nil
	}
	rs, err := parseRates(a["limit"])
	if err != nil {
		return "", err
	}
	if len(rs) == 0 {
		return "", errors.New("how much? Write it like 25 MB/s, 20 requests/s, 2 at a time")
	}
	note := strings.TrimSpace(a["note"])
	if len(note) > 1000 {
		return "", errors.New("the note is too long (up to 1000 characters)")
	}
	for _, r := range rs {
		if r.Amount <= 0 {
			return "", errors.New("a limit is more than 0")
		}
		if err := st.Exec(ctx, `INSERT INTO limits (resource, unit, what, amount, note, by_name) VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (resource, unit, what) DO UPDATE SET amount=excluded.amount, note=excluded.note, by_name=excluded.by_name, updated_at=now()`,
			res, r.Unit, r.What, r.Amount, note, who); err != nil {
			return "", err
		}
	}
	st.Event(ctx, sid, "limit", fmt.Sprintf("%s: at most %s, set by %s", res, ratesText(rs), who))

	// whoever uses it now hears about it at its next step
	locks, _ := st.locks(ctx)
	told, names := map[string]bool{sid: true}, []string{}
	var to []*Session
	for _, l := range locks {
		if clash(l.Resource, res) && !told[l.SessionID] {
			told[l.SessionID] = true
			if x, err := st.Session(ctx, l.SessionID); err == nil && x != nil {
				to, names = append(to, x), append(names, x.Name)
			}
		}
	}
	by = who
	if me == nil {
		by = "the user"
	}
	msg := fmt.Sprintf("%s set a limit on %s: at most %s over all sessions together.", by, res, ratesText(rs))
	if note != "" {
		msg += " " + note
	}
	msg += fmt.Sprintf(" You hold a claim there. Say how much of it is yours by claiming again with rate=\"<number> %s\", and stay within what is left (the resources tool shows it).", rs[0].Unit)
	_ = st.send(ctx, aaSender, aaSender, to, msg, true)
	out := fmt.Sprintf("Limit on %s: at most %s over all sessions together. It is on the Resources page, and everyone who claims %s is told.", res, ratesText(rs), res)
	if len(names) > 0 {
		out += " Told: " + strings.Join(names, ", ") + "."
	}
	return out, nil
}
