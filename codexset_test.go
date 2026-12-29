package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// a stand-in for Codex's shared server: takes the handshake, sends some news first, answers each call
func fakeCodexServer(t *testing.T) (calls chan map[string]any) {
	home, err := os.MkdirTemp("/tmp", "aa-cx") // a socket's path has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("CODEX_HOME", home)
	_ = os.MkdirAll(filepath.Join(home, "app-server-control"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-a","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},{"slug":"gpt-b","visibility":"list","supported_reasoning_levels":[{"effort":"ultra"}]}]}`), 0o644)
	l, err := net.Listen("unix", filepath.Join(home, "app-server-control", "app-server-control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	calls = make(chan map[string]any, 10)
	plain := func(c net.Conn, s string) { // unmasked, as a server sends it
		h := []byte{0x81, byte(len(s))}
		if len(s) > 125 {
			h = []byte{0x81, 126, byte(len(s) >> 8), byte(len(s))}
		}
		_, _ = c.Write(append(h, s...))
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			if _, err := http.ReadRequest(r); err != nil {
				continue
			}
			_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n\r\n")
			for {
				var h [2]byte
				if _, err := io.ReadFull(r, h[:]); err != nil {
					break
				}
				n := int(h[1] & 0x7f)
				if n == 126 {
					var e [2]byte
					_, _ = io.ReadFull(r, e[:])
					n = int(e[0])<<8 | int(e[1])
				}
				b := make([]byte, n+4)
				_, _ = io.ReadFull(r, b)
				for i := range b[4:] {
					b[4+i] ^= b[i%4]
				}
				var m map[string]any
				if json.Unmarshal(b[4:], &m) != nil {
					t.Error("not JSON: " + string(b[4:]))
					break
				}
				calls <- m
				if m["id"] == nil {
					continue
				}
				_, _ = c.Write([]byte{0x89, 0}) // a ping
				plain(c, `{"method":"thread/started","params":{"x":"`+strings.Repeat("y", 300)+`"}}`)
				id, _ := json.Marshal(m["id"])
				if p, _ := m["params"].(map[string]any); p["threadId"] == "gone" {
					plain(c, `{"id":`+string(id)+`,"error":{"code":-32600,"message":"thread not found: gone"}}`)
				} else {
					plain(c, `{"id":`+string(id)+`,"result":{}}`)
				}
			}
			c.Close()
		}
	}()
	return calls
}

func TestCodexSet(t *testing.T) {
	calls := fakeCodexServer(t)
	if err := codexSet("t1", "", "low"); err != nil {
		t.Fatal(err)
	}
	if a, b := <-calls, <-calls; a["method"] != "initialize" || b["method"] != "initialized" {
		t.Errorf("%v %v", a, b)
	}
	got, _ := json.Marshal(<-calls)
	if string(got) != `{"id":2,"method":"thread/settings/update","params":{"effort":"low","threadId":"t1"}}` {
		t.Errorf("%s", got)
	}
	if err := codexSet("gone", "gpt-a", ""); err == nil || !strings.Contains(err.Error(), "open its terminal") {
		t.Errorf("%v", err)
	}
	t.Setenv("CODEX_HOME", "/tmp/aa-no-codex-here")
	if err := codexSet("t1", "", "low"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("%v", err)
	}
}

// TestCodexSetReal: CODEX_HOME=<a scratch one> CODEX_THREAD=<open conversation> CODEX_EFFORT=low go test -run CodexSetReal .
func TestCodexSetReal(t *testing.T) {
	id := os.Getenv("CODEX_THREAD")
	if id == "" {
		t.Skip("needs a running Codex")
	}
	if err := codexSet(id, os.Getenv("CODEX_MODEL"), os.Getenv("CODEX_EFFORT")); err != nil {
		t.Fatal(err)
	}
}

func TestCodexWant(t *testing.T) {
	fakeCodexServer(t)
	for _, c := range []struct{ model, effort, on, bad string }{
		{"", "low", "gpt-a", ""}, {"gpt-b", "ultra", "gpt-a", ""}, {"", "ultra", "gpt-a", "takes low, high"},
		{"gpt-b", "low", "gpt-a", "takes ultra"}, {"gpt-z", "", "gpt-a", "Codex offers gpt-a, gpt-b"}, {"", "x y", "gpt-a", "not one"},
	} {
		err := codexWant(c.model, c.effort, c.on)
		if (err == nil) != (c.bad == "") || err != nil && !strings.Contains(err.Error(), c.bad) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
