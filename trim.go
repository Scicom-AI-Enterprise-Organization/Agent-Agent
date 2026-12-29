package main

// Keeping Codex's conversation logs small, also those of open conversations.
//
// Each time Codex compacts a conversation it writes the whole history into the log again, sound
// clips and pictures included: 50 to 120 MB every few minutes for a session that listens to audio.
// Codex goes on from the newest of these. In the older ones the clips are replaced by a short note,
// in place: the line gets shorter, what is left of it becomes zeros, and the disk blocks under the
// zeros are given back. The file keeps its length and every other line its position, so Codex can
// have it open and go on writing at the end. It skips the line of zeros when it reads the log.
//
// Conversations nobody has touched for AA_CODEX_KEEP days are deleted, with Codex's own command.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
)

const (
	trimFrom  = 100 << 20 // read a log again once this much was added
	trimLine  = 256 << 10 // shorter compactions are not worth it
	trimKeep  = 2         // the newest compactions stay as they are; Codex needs one
	diskBlock = 4096
)

type span struct {
	Off int64 `json:"off"`
	Len int64 `json:"len"`
}

// trimmed is how far a log was read, and the compactions in it that still hold their clips.
type trimmed struct {
	Inode uint64 `json:"inode"`
	Read  int64  `json:"read"`
	Whole []span `json:"whole,omitempty"`
}

func trimFile(dir string) string { return filepath.Join(dir, "trimmed.json") }

func trimState(dir string) map[string]trimmed {
	m := map[string]trimmed{}
	b, _ := os.ReadFile(trimFile(dir))
	_ = json.Unmarshal(b, &m)
	return m
}

func saveTrim(dir string, m map[string]trimmed) error {
	for p := range m {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			delete(m, p)
		}
	}
	b, _ := json.Marshal(m)
	tmp := trimFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, trimFile(dir))
}

func inode(st os.FileInfo) uint64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return s.Ino
	}
	return 0
}

// onDisk: the space a file takes, which is less than its length when it has holes.
func onDisk(st os.FileInfo) int64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return int64(s.Blocks) * 512
	}
	return st.Size()
}

// untrimmed: the logs with enough new in them to be worth reading, and how much that is.
func untrimmed(dir string) (paths []string, size int64) {
	done := trimState(dir)
	m, _ := filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*.jsonl"))
	for _, p := range m {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		n := st.Size()
		if d := done[p]; d.Inode == inode(st) && d.Read <= n {
			n -= d.Read
		}
		if n = min(n, onDisk(st)); n >= trimFrom {
			paths, size = append(paths, p), size+n
		}
	}
	return paths, size
}

// trimLog gives back the space of the repeated clips in one log and returns how much that was.
func trimLog(ctx context.Context, path string, was trimmed) (trimmed, int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return was, 0, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return was, 0, err
	}
	if was.Inode != inode(before) || was.Read > before.Size() {
		was = trimmed{Inode: inode(before)} // another file than the one we read
	}
	changed := false
	defer func() { // it was not used, so it should not look as if; unless Codex wrote meanwhile
		if now, err := f.Stat(); changed && err == nil && now.Size() == before.Size() {
			_ = os.Chtimes(path, time.Now(), before.ModTime())
		}
	}()
	next := was
	next.Whole = append([]span(nil), was.Whole...)
	err = compactions(ctx, io.NewSectionReader(f, was.Read, before.Size()-was.Read), was.Read, func(c span) {
		next.Whole = append(next.Whole, c)
	}, &next.Read)
	if err != nil {
		return was, 0, err
	}
	var bad error
	for len(next.Whole) > trimKeep {
		if err := ctx.Err(); err != nil {
			return next, 0, err
		}
		if c := next.Whole[0]; c.Len >= trimLine {
			changed = true
			if err := trimAt(f, c); err != nil { // it stays as it is, and does not keep the later ones from their turn
				bad = fmt.Errorf("at %d: %w", c.Off, err)
			}
		}
		next.Whole = next.Whole[1:]
	}
	after, err := f.Stat()
	if err != nil {
		return next, 0, err
	}
	return next, max(0, onDisk(before)+after.Size()-before.Size()-onDisk(after)), bad
}

// compactions finds the compactions in what r reads, which starts at off in the file. A last line
// without its end is still being written: read says where to go on. Lines run to 100 MB and are
// not kept.
func compactions(ctx context.Context, r io.Reader, off int64, found func(span), read *int64) error {
	b := bufio.NewReaderSize(r, 4<<20)
	start, first := off, true
	var is bool
	for {
		part, err := b.ReadSlice('\n')
		if first && len(part) > 0 {
			is, first = isCompacted(part), false
		}
		off += int64(len(part))
		switch {
		case err == nil:
			if is {
				found(span{start, off - start})
			}
			start, first = off, true
			*read = off
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			return nil
		default:
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// trimAt replaces the clips in one line by a note and gives back the space.
func trimAt(f *os.File, c span) error {
	l := make([]byte, c.Len)
	if _, err := f.ReadAt(l, c.Off); err != nil {
		return err
	}
	if !isCompacted(l) || l[len(l)-1] != '\n' {
		return errors.New("not the line that was there")
	}
	short, err := slimLine(l)
	if err != nil {
		return err
	}
	n := int64(len(short))
	if n+2*diskBlock > c.Len {
		return nil // nothing to gain
	}
	// the zeros end before the line's own newline, which stays: after it everything is as it was
	from, to, end := c.Off+n, c.Off+c.Len-1, (c.Off+c.Len-1)/diskBlock*diskBlock
	hole := (from + diskBlock - 1) / diskBlock * diskBlock
	if _, err := f.WriteAt(short, c.Off); err != nil {
		return err
	}
	if _, err := f.WriteAt(make([]byte, hole-from), from); err != nil {
		return err
	}
	if _, err := f.WriteAt(make([]byte, to-end), end); err != nil {
		return err
	}
	return punchHole(f, hole, end-hole)
}

// trimLogs trims every log that grew. One run at a time.
func (s *Server) trimLogs(ctx context.Context, each func(i, n int)) (int64, error) {
	s.trimMu.Lock()
	defer s.trimMu.Unlock()
	dir := s.c().Home
	paths, _ := untrimmed(dir)
	if len(paths) == 0 {
		return 0, nil
	}
	defer debug.FreeOSMemory() // a line is up to 100 MB, and the supervisor is small
	state, freed := trimState(dir), int64(0)
	var errs []string
	for i, p := range paths {
		if each != nil {
			each(i+1, len(paths))
		}
		next, n, err := trimLog(ctx, p, state[p])
		freed += n
		if err != nil {
			errs = append(errs, filepath.Base(p)+": "+err.Error())
			if ctx.Err() != nil {
				break
			}
		}
		state[p] = next
		if err := saveTrim(dir, state); err != nil {
			return freed, err
		}
	}
	if len(errs) > 0 {
		return freed, errors.New(head(strings.Join(errs, "; "), 400))
	}
	return freed, nil
}

// trimDue runs from the sweep, once a minute.
func (s *Server) trimDue(ctx context.Context) {
	if !s.c().CodexTrim || !s.trimming.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.trimming.Store(false)
		n, err := s.trimLogs(ctx, nil)
		if err != nil && ctx.Err() == nil {
			log.Printf("codex logs: %v", err)
		}
		if n >= 1e9 {
			s.st.Event(ctx, "", "storage", "Freed "+bytesText(n)+" of repeated sound and pictures in Codex's logs.")
		}
	}()
}

// ---------------- old conversations ----------------

var threadRe = regexp.MustCompile(`rollout-.*-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl(\.zst)?$`)

func threadOf(path string) string {
	m := threadRe.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1]
}

type oldThread struct {
	id   string
	size int64
}

// oldThreads: the conversations not touched for this many days that no session here still uses.
// Codex packs a closed log after a while (.zst); both forms count.
func (s *Server) oldThreads(ctx context.Context, days int, open map[string]bool) ([]oldThread, error) {
	if days < 1 {
		return nil, nil
	}
	live, err := s.st.SessionsMine(ctx)
	if err != nil {
		return nil, err // better none than one that is needed
	}
	used := map[string]bool{}
	for _, x := range live {
		used[x.ID] = true
	}
	m, _ := filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*.jsonl*"))
	var out []oldThread
	for _, p := range m {
		id := threadOf(p)
		st, err := os.Stat(p)
		if err != nil || id == "" || used[id] || open[p] || time.Since(st.ModTime()) < time.Duration(days)*24*time.Hour {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err != nil || open[r] {
			continue
		}
		out = append(out, oldThread{id, onDisk(st)})
	}
	return out, nil
}

// purgeThreads deletes them the way Codex does it, so its own lists stay right.
func purgeThreads(ctx context.Context, list []oldThread) (n int, freed int64, err error) {
	bin := codexBin()
	if bin == "" {
		return 0, 0, errors.New("codex is not installed")
	}
	for _, t := range list {
		c, cancel := context.WithTimeout(ctx, time.Minute)
		cmd := exec.CommandContext(c, bin, "delete", "--force", t.id)
		cmd.Env = codexEnv(codexHome()) // from the place where they were found
		out, e := cmd.CombinedOutput()
		cancel()
		if e != nil {
			err = fmt.Errorf("%s: %s", t.id, head(strings.TrimSpace(string(out))+" "+e.Error(), 200))
			if ctx.Err() != nil {
				return n, freed, err
			}
			continue
		}
		n, freed = n+1, freed+t.size
	}
	return n, freed, err
}

// purgeDue runs once a day.
func (s *Server) purgeDue(ctx context.Context) {
	days := s.c().CodexKeep
	if days < 1 {
		return
	}
	go func() {
		open, err := openFiles()
		if err != nil {
			return
		}
		list, err := s.oldThreads(ctx, days, open)
		if err != nil || len(list) == 0 {
			return
		}
		n, freed, err := purgeThreads(ctx, list)
		if err != nil {
			log.Printf("old codex conversations: %v", err)
		}
		if n > 0 {
			s.st.Event(ctx, "", "storage", fmt.Sprintf("Deleted %d Codex conversation(s) nobody touched for %d days (%s).", n, days, bytesText(freed)))
		}
	}()
}

// ---------------- the text of a line ----------------

const slimNote = `{"type":"input_text","text":"[a copy of a sound clip or picture from earlier in this conversation, removed to save disk space]"}`

var lineCompacted = []byte(`"type":"compacted"`)

func isCompacted(l []byte) bool { return bytes.Contains(l[:min(len(l), 300)], lineCompacted) }
