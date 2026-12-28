package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSprintWindow(t *testing.T) {
	zone := time.FixedZone("east", 19800)
	for _, c := range []struct {
		day, hour, minute int
		weeks, wantWeeks  int
		start             string
		samples           int
	}{
		{13, 0, 0, 1, 1, "04-13", 1},
		{19, 23, 59, 1, 1, "04-13", 85},
		{15, 11, 15, 2, 2, "04-06", 58},
		{13, 0, 0, 4, 4, "03-23", 64},
		{13, 4, 0, 3, 2, "04-06", 44},
	} {
		now := time.Date(2026, 4, c.day, c.hour, c.minute, 0, 0, zone)
		a := sprintReport(now, c.weeks, "", nil)
		if a.Weeks != c.wantWeeks || a.StepHours != c.wantWeeks*2 || a.Start.Format("01-02 15:04") != c.start+" 00:00" ||
			a.End != time.Date(2026, 4, 20, 0, 0, 0, 0, zone) || len(a.Samples) != c.samples || a.Samples[c.samples-1].T != now {
			t.Errorf("%v, weeks %d: %v to %v, step %d, samples %d", now, c.weeks, a.Start, a.End, a.StepHours, len(a.Samples))
		}
		for i, b := range a.Samples[:len(a.Samples)-1] {
			if b.T != a.Start.Add(time.Duration(i*a.StepHours)*time.Hour) {
				t.Errorf("sample %d at %v", i, b.T)
			}
		}
	}
}

func TestSprintClockChange(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no zone data")
	}
	a := sprintReport(time.Date(2026, 11, 1, 22, 0, 0, 0, zone), 1, "", nil)
	if a.Start.Hour() != 0 || a.End.Hour() != 0 || a.End.Sub(a.Start) != 169*time.Hour {
		t.Errorf("across repeated hour: %v to %v", a.Start, a.End)
	}
}

func sprintAt(mins int) time.Time {
	return time.Date(2026, 4, 13, 0, mins, 0, 0, time.UTC)
}

func TestSprintEmpty(t *testing.T) {
	a := sprintReport(sprintAt(0), 1, "", nil)
	if a.Lead.N != 0 || a.Lead.MedianMin != -1 || a.Lead.P85Min != -1 || len(a.Lead.Buckets) != 7 ||
		a.Cycle != (sprintTimes{0, -1}) || len(a.Sprints) != 1 || a.Sprints[0] != a.sprintPeriod || len(a.Samples) != 1 {
		t.Fatalf("empty sprint: %+v", a)
	}
	raw, err := json.Marshal(a)
	if err != nil || strings.Contains(string(raw), "null") {
		t.Fatalf("empty lists: %s %v", raw, err)
	}
	for _, field := range []string{`"sessions":[]`, `"projects":[]`, `"oldest":[]`, `"open_at_start":0`, `"prev":{"added":0,"finished":0}`, `"open":{"todo":0,"doing":0,"blocked":0}`} {
		if !strings.Contains(string(raw), field) {
			t.Errorf("missing %s in %s", field, raw)
		}
	}
}

func TestSprintEvents(t *testing.T) {
	for _, c := range []struct {
		name                                                  string
		moves                                                 []sprintMove
		openAtStart, added, finished, reopened, removed, done int
		lead, cycle                                           sprintTimes
	}{
		{"carry over", []sprintMove{
			{1, sprintAt(-90), "todo", "kite", "fern", "", ""},
			{1, sprintAt(-60), "doing", "kite", "fern", "", ""},
			{1, sprintAt(120), "done", "kite", "fern", "", ""},
		}, 1, 0, 1, 0, 0, 1, sprintTimes{1, 210}, sprintTimes{1, 180}},
		{"born done", []sprintMove{
			{1, sprintAt(0), "done", "kite", "fern", "", ""},
		}, 0, 1, 1, 0, 0, 1, sprintTimes{1, 0}, sprintTimes{0, -1}},
		{"two finishes", []sprintMove{
			{1, sprintAt(0), "todo", "kite", "fern", "", ""},
			{1, sprintAt(20), "doing", "kite", "fern", "", ""},
			{1, sprintAt(25), "done", "kite", "fern", "", ""},
			{1, sprintAt(35), "doing", "kite", "fern", "", ""},
			{1, sprintAt(90), "done", "kite", "fern", "", ""},
		}, 1, 1, 2, 1, 0, 1, sprintTimes{1, 90}, sprintTimes{1, 70}},
		{"removed open", []sprintMove{
			{1, sprintAt(-30), "blocked", "kite", "", "", ""},
			{1, sprintAt(90), "removed", "kite", "", "", ""},
		}, 1, 0, 0, 0, 1, 0, sprintTimes{0, -1}, sprintTimes{0, -1}},
		{"removed done", []sprintMove{
			{1, sprintAt(10), "done", "kite", "", "", ""},
			{1, sprintAt(10), "removed", "kite", "", "", ""},
		}, 0, 1, 1, 0, 0, 0, sprintTimes{1, 0}, sprintTimes{0, -1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := sprintReport(sprintAt(120), 1, "", c.moves)
			last := a.Samples[1]
			if a.OpenAtStart != c.openAtStart || a.Added != c.added || a.Finished != c.finished || a.Reopened != c.reopened ||
				a.Removed != c.removed || last.Done != c.done || last.Added != c.added || a.Open.total() != 0 ||
				a.Lead.sprintTimes != c.lead || a.Cycle != c.cycle || len(a.Projects) != 1 || a.Projects[0].MedianLeadMin != c.lead.MedianMin {
				t.Errorf("got %+v", a)
			}
		})
	}
}

func TestSprintSamples(t *testing.T) {
	a := sprintReport(sprintAt(361), 1, "", []sprintMove{
		{1, sprintAt(-10), "done", "pine", "", "", ""},
		{2, sprintAt(-5), "doing", "elm", "leaf", "", ""},
		{2, sprintAt(120), "done", "elm", "leaf", "", ""},
		{2, sprintAt(240), "blocked", "elm", "leaf", "", ""},
		{2, sprintAt(361), "done", "elm", "twig", "", ""},
		{3, sprintAt(1), "todo", "ash", "", "", ""},
		{3, sprintAt(121), "removed", "ash", "", "", ""},
	})
	want := []sprintSample{
		{sprintAt(0), sprintOpen{Doing: 1}, 0, 0},
		{sprintAt(120), sprintOpen{Todo: 1}, 1, 1},
		{sprintAt(240), sprintOpen{Blocked: 1}, 0, 1},
		{sprintAt(360), sprintOpen{Blocked: 1}, 0, 1},
		{sprintAt(361), sprintOpen{}, 1, 1},
	}
	if !slices.Equal(a.Samples, want) || !slices.Equal(a.Sessions, []sprintSession{{Name: "leaf", Finished: 1}, {Name: "twig", Finished: 1}}) {
		t.Errorf("samples %+v, owners %+v", a.Samples, a.Sessions)
	}
}

func TestSprintMoveOrder(t *testing.T) {
	now := sprintAt(15)
	a := sprintReport(now, 1, "", []sprintMove{
		{1, now, "done", "arch", "stone", "/gate", ""},
		{1, now, "doing", "arch", "brick", "/gate", ""},
		{1, sprintAt(16), "done", "arch", "tile", "/later", ""},
		{2, sprintAt(17), "todo", "bridge", "tile", "/later", ""},
	})
	if a.Added != 1 || a.Finished != 1 || a.Reopened != 1 || a.Cycle.N != 0 || a.Open.Doing != 1 ||
		a.Samples[1].Done != 0 || len(a.Oldest) != 1 || a.Oldest[0].Owner != "brick" || a.Oldest[0].Folder != "/gate" {
		t.Errorf("doing came after the finish: %+v", a)
	}
}

func TestSprintProjects(t *testing.T) {
	moves := []sprintMove{
		{1, sprintAt(-20), "todo", "acorn", "leaf", "/old", ""},
		{1, sprintAt(10), "done", "acorn", "twig", "/wood/", ""},
		{1, sprintAt(20), "removed", "acorn", "bark", "/wood", ""},
		{2, sprintAt(5), "doing", "cone", "fir", "/wood///", ""},
		{3, sprintAt(10), "blocked", "seed", "", "", ""},
		{4, sprintAt(5), "todo", "bud", "", "/", ""},
		{5, sprintAt(-50000), "done", "moss", "", "/old", ""},
	}
	for _, folder := range []string{"/wood", "/wood/", "/wood///"} {
		a := sprintReport(sprintAt(30), 1, folder, moves)
		if a.Folder != "/wood" || len(a.Projects) != 0 || a.OpenAtStart != 1 || a.Open != (sprintOpen{Doing: 1}) ||
			a.Added != 1 || a.Finished != 1 || a.Lead.MedianMin != 30 || len(a.Sprints) != 2 ||
			!slices.Equal(a.Sessions, []sprintSession{{Name: "twig", Finished: 1}, {Name: "fir", sprintOpen: sprintOpen{Doing: 1}}}) {
			t.Errorf("%q: %+v", folder, a)
		}
	}
	if a := sprintReport(sprintAt(30), 1, "/", moves); a.Added != 1 || a.Open.Todo != 1 || len(a.Projects) != 0 {
		t.Errorf("root folder: %+v", a)
	}
	a := sprintReport(sprintAt(30), 1, "", moves)
	if len(a.Projects) != 3 || a.Projects[0].Folder != "/wood" || a.Projects[0].OpenAtStart != 1 || a.Projects[0].Open != 1 ||
		a.Projects[0].sprintCounts != (sprintCounts{1, 1}) || a.Projects[0].MedianLeadMin != 30 ||
		a.Projects[1].Folder != "" || a.Projects[1].MedianLeadMin != -1 || a.Projects[2].Folder != "/" {
		t.Errorf("projects: %+v", a.Projects)
	}
}

func TestSprintBuckets(t *testing.T) {
	var moves []sprintMove
	for i, minutes := range []int{14, 15, 59, 60, 239, 240, 1439, 1440, 4319, 4320, 10079, 10080} {
		id := int64(i + 1)
		moves = append(moves, sprintMove{id, sprintAt(-minutes), "todo", "bell", "", "", ""}, sprintMove{id, sprintAt(0), "done", "bell", "", "", ""})
	}
	l := sprintReport(sprintAt(0), 1, "", moves).Lead
	want := []sprintBucket{
		{"Under 15 min", 1}, {"15 to 60 min", 2}, {"1 to 4 h", 2}, {"4 to 24 h", 2},
		{"1 to 3 d", 2}, {"3 to 7 d", 2}, {"Over 7 d", 1},
	}
	if !slices.Equal(l.Buckets, want) || l.N != 12 || l.MedianMin != 839.5 || l.P85Min != 10079 {
		t.Errorf("lead: %+v", l)
	}
}

func TestSprintPeriods(t *testing.T) {
	const week = 7 * 24 * 60
	for _, c := range []struct{ created, count int }{
		{1, 1}, {0, 1}, {-1, 2}, {-week, 2}, {-week - 1, 3}, {-8 * week, 6},
	} {
		a := sprintReport(sprintAt(60), 1, "", []sprintMove{{1, sprintAt(c.created), "todo", "beam", "", "", ""}})
		if len(a.Sprints) != c.count || a.Sprints[0].Start != sprintAt((1-c.count)*week) || a.Sprints[c.count-1] != a.sprintPeriod {
			t.Errorf("created %d: %+v", c.created, a.Sprints)
		}
	}
	a := sprintReport(sprintAt(60), 1, "", []sprintMove{
		{1, sprintAt(-week), "doing", "beam", "sun", "", ""},
		{1, sprintAt(-1), "done", "beam", "sun", "", ""},
		{2, sprintAt(-week - 1), "todo", "ray", "sky", "", ""},
		{2, sprintAt(0), "done", "ray", "sky", "", ""},
	})
	want := []sprintPeriod{
		{sprintAt(-2 * week), sprintAt(-week), 0, sprintCounts{1, 0}},
		{sprintAt(-week), sprintAt(0), 2, sprintCounts{1, 1}},
		{sprintAt(0), sprintAt(week), 0, sprintCounts{0, 1}},
	}
	if !slices.Equal(a.Sprints, want) || a.Prev != want[1].sprintCounts {
		t.Errorf("sprints: %+v, prev: %+v", a.Sprints, a.Prev)
	}
}

func TestSprintSessionsAndOldest(t *testing.T) {
	var moves []sprintMove
	for i := range 14 {
		moves = append(moves, sprintMove{int64(i + 1), sprintAt(-i), "todo", "shell", fmt.Sprintf("reef-%02d", i), "/sea", ""})
	}
	moves = append(moves,
		sprintMove{15, sprintAt(1), "blocked", "pearl", "reef-13", "/sea", ""},
		sprintMove{16, sprintAt(2), "done", "sand", "wave", "/sea", ""},
		sprintMove{17, sprintAt(3), "done", "water", "reef-12", "/sea", ""})
	a := sprintReport(sprintAt(15), 1, "", moves)
	if len(a.Sessions) != 12 || a.Sessions[0].Name != "reef-12" || a.Sessions[1].Name != "wave" ||
		a.Sessions[2].Name != "reef-13" || a.Sessions[3].Name != "reef-00" || a.Sessions[11].Name != "reef-08" {
		t.Errorf("sessions: %+v", a.Sessions)
	}
	if len(a.Oldest) != 5 || a.Oldest[0] != (sprintCard{14, "shell", "todo", "reef-13", "/sea", 28}) || a.Oldest[4].ID != 10 {
		t.Errorf("oldest: %+v", a.Oldest)
	}
}

// A card with no owner is nobody's while it is open, and whoever closes it finished it.
func TestSprintNobody(t *testing.T) {
	a := sprintReport(sprintAt(60), 1, "", []sprintMove{
		{1, sprintAt(1), "todo", "moss", "", "", "you"},
		{2, sprintAt(2), "todo", "fern", "", "", "you"},
		{2, sprintAt(3), "done", "fern", "", "", "reed"},
		{3, sprintAt(4), "done", "sage", "oak", "", "reed"},
	})
	want := []sprintSession{{Name: "oak", Finished: 1}, {Name: "reed", Finished: 1}, {Name: "", sprintOpen: sprintOpen{Todo: 1}}}
	if !slices.Equal(a.Sessions, want) || a.Oldest[0].Owner != "" {
		t.Errorf("sessions %+v, oldest %+v", a.Sessions, a.Oldest)
	}
}
