package main

import "testing"

func TestParseRates(t *testing.T) {
	for in, want := range map[string]string{
		"25 MB/s": "25 MB/s", "4 MB/s up, 11 MB/s down": "4 MB/s up, 11 MB/s down", "200 Mbit/s": "25 MB/s", "200 Mbps": "25 MB/s", "80 Mb/s upload": "10 MB/s up",
		"500 KB/s": "0.5 MB/s", "1 GB/s": "1000 MB/s", "20 rps": "20 requests/s", "max 20 requests per second": "20 requests/s", "120 req/min": "2 requests/s",
		"2 at a time": "2 at a time", "3 in flight": "3 at a time", "64 cores": "64 cores", "1,000 requests/s in total": "1000 requests/s", "5 tickets": "5 tickets", "": "",
	} {
		rs, err := parseRates(in)
		if err != nil || ratesText(rs) != want {
			t.Errorf("parseRates(%q) = %q, %v; want %q", in, ratesText(rs), err, want)
		}
	}
	for _, in := range []string{"fast", "MB/s", "25"} {
		if rs, err := parseRates(in); err == nil {
			t.Errorf("parseRates(%q) = %v, want an error", in, rs)
		}
	}
}

func TestRatesInANote(t *testing.T) {
	for in, want := range map[string]string{
		"30 s chunks; up to 32 nice-19 workers, no GPU, internet capped at 6 MB/s in+out together": "6 MB/s",
		"through the endpoint, at most 3 in flight and 3 requests/s unless raised":                 "3 at a time, 3 requests/s",
		"seven 12k-step runs (GPUs 0-4,6,7), scoring on 5; most end ~08:30 on 26 Dec":              "",
		"at most 64 cores, nice 19, until 12-28 06:00":                                             "64 cores",
	} {
		if got := ratesText(ratesIn(in)); got != want {
			t.Errorf("ratesIn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShareOut(t *testing.T) {
	limits := []Limit{{Resource: "lab-net", Set: true, Amount: 25, Unit: "MB/s"}, {Resource: "lab-net", Set: true, Amount: 5, Unit: "MB/s", What: "up"}, {Resource: "api", Set: true, Amount: 4, Unit: "requests/s"}}
	locks := []Lock{
		{Resource: "lab-net", SessionID: "a", Holder: "a", Rate: "11 MB/s down, 4 MB/s up"},
		{Resource: "lab-net", SessionID: "b", Holder: "b"},
		{Resource: "api", SessionID: "a", Holder: "a", Note: "at 5 rps"},
		{Resource: "lab-cpu", SessionID: "b", Holder: "b", Note: "6 MB/s"},
	}
	out := shareOut(limits, locks)
	if len(out) != 4 {
		t.Fatalf("%d entries: %+v", len(out), out)
	}
	if l := out[0]; l.Used != 15 || len(l.Shares) != 2 || len(l.Silent) != 1 || l.Silent[0].Who != "b" {
		t.Errorf("the whole link: %+v", l)
	}
	if l := out[1]; l.Used != 4 || len(l.Shares) != 1 {
		t.Errorf("only what goes up: %+v", l)
	}
	if l := out[2]; l.Used != 5 || !l.Shares[0].FromNote {
		t.Errorf("read from the note, over the limit: %+v", l)
	}
	if l := out[3]; l.Set || l.Resource != "lab-cpu" || l.Used != 6 {
		t.Errorf("no limit set: %+v", l)
	}
}
