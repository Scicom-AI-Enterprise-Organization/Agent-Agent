package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupWanted(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		at, last, now string
		want          bool
	}{
		{"12:00", "2026-12-27 12:01", "2026-12-28 11:59", false},
		{"12:00", "2026-12-27 12:01", "2026-12-28 12:00", true},
		{"12:00", "2026-12-28 12:00", "2026-12-28 23:00", false},
		{"12:00", "2026-12-26 12:00", "2026-12-28 08:00", true}, // it slept through yesterday's
		{"", "2026-12-20 12:00", "2026-12-28 12:00", false},
	} {
		if got := backupWanted(c.at, at(c.last), at(c.now)); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
	if !backupWanted("12:00", time.Time{}, at("2026-12-28 08:00")) {
		t.Error("the first one does not wait for noon")
	}
}

func TestKeepNewest(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"agent-agent-2026-12-26-120000.dump", "agent-agent-2026-12-27-120000.dump", "agent-agent-2026-12-28-120000.dump", "agent-agent-mine.dump", "holiday.jpg"} {
		if err := os.WriteFile(filepath.Join(d, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keepNewest(d, 0, "")
	keepNewest(d, 2, "agent-agent-2026-12-28-120000.dump")
	left, _ := filepath.Glob(d + "/*")
	if len(left) != 4 || filepath.Base(left[0]) != "agent-agent-2026-12-27-120000.dump" {
		t.Errorf("only our own oldest file goes: %v", left)
	}
}

func TestKeepsTheOneJustMade(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"agent-agent-2031-01-01-120000.dump", "agent-agent-2026-12-28-120000.dump"} {
		_ = os.WriteFile(filepath.Join(d, n), nil, 0o600)
	}
	keepNewest(d, 1, filepath.Join(d, "agent-agent-2026-12-28-120000.dump")) // the clock was wrong once
	left, _ := filepath.Glob(d + "/*")
	if len(left) != 1 || filepath.Base(left[0]) != "agent-agent-2026-12-28-120000.dump" {
		t.Errorf("left: %v", left)
	}
}

func TestCopyTouchesNothingThere(t *testing.T) {
	d, to := t.TempDir(), t.TempDir()
	src, mine := filepath.Join(d, "a.dump"), filepath.Join(d, "mine")
	_ = os.WriteFile(src, []byte("new"), 0o600)
	_ = os.WriteFile(mine, []byte("mine"), 0o600)
	_ = os.Symlink(mine, filepath.Join(to, "a.dump.part"))
	if copyBackup(src, to, 0) == nil {
		t.Error("a link in the way is not written through")
	}
	_ = os.Remove(filepath.Join(to, "a.dump.part"))
	_ = os.WriteFile(filepath.Join(to, "a.dump"), []byte("old"), 0o600)
	if copyBackup(src, to, 0) == nil {
		t.Error("a file of that name is not replaced")
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Error("the file behind the link was changed")
	}
}

func TestPasswordsStayOut(t *testing.T) {
	for _, dsn := range []string{"postgres://u:s3cret@localhost:5432/x", "host=localhost user=u password=s3cret dbname=x", "postgres://u@localhost/x?password=s3cret", "host=localhost password='s3cret' dbname=x"} {
		args, env, err := pgTo(dsn)
		if err != nil || strings.Contains(strings.Join(args, " "), "s3cret") || !strings.Contains(strings.Join(env, " "), "PGPASSWORD=s3cret") {
			t.Errorf("%s: %v %v", dsn, args, err)
		}
		if strings.Contains(maskDSN(dsn), "s3cret") {
			t.Errorf("shown: %s", maskDSN(dsn))
		}
	}
}

func TestFreeName(t *testing.T) {
	d, now := t.TempDir(), time.Date(2026, 12, 28, 12, 0, 59, 0, time.Local)
	for _, want := range []string{"120059", "120100", "120101"} {
		p := freeName(d, now)
		if filepath.Base(p) != "agent-agent-2026-12-28-"+want+".dump" || !backupName.MatchString(filepath.Base(p)) {
			t.Fatalf("got %s, want …%s", p, want)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalDB(t *testing.T) {
	for dsn, want := range map[string]bool{
		"postgres:///agent_agent?host=/tmp&port=5434": true, "postgres://u:p@localhost/db": true, "host=/tmp dbname=x": true,
		"postgres://u:p@db.example.com:5432/x": false, "host=db.example.com dbname=x": false, "postgres:///x?host=10.0.0.4": false,
	} {
		if localDB(dsn) != want {
			t.Errorf("%s: want %v", dsn, want)
		}
	}
}
