package main

// codexset.go: changes the model and effort of an open Codex conversation. All Codex terminals share
// one server, which listens on a socket in Codex's folder and speaks JSON-RPC over WebSocket. Its
// thread/settings/update holds from the next turn on: nothing restarts, a running turn goes on as it
// was, and the terminal shows the new choice.

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"
)

func codexSet(thread, model, effort string) error {
	args := map[string]any{"threadId": thread}
	if model != "" {
		args["model"] = model
	}
	if effort != "" {
		args["effort"] = effort
	}
	err := codexCall("thread/settings/update", args)
	if err != nil && strings.Contains(err.Error(), "thread not found") {
		return errors.New("Codex does not have this conversation open: open its terminal first")
	}
	return err
}

// codexCall makes one call to Codex's shared server.
func codexCall(method string, params any) error {
	c, err := net.DialTimeout("unix", realPath(filepath.Join(codexHome(), "app-server-control", "app-server-control.sock")), 5*time.Second)
	if err != nil {
		return errors.New("Codex's server is not running: open a Codex terminal first")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		base64.StdEncoding.EncodeToString(key))
	r := bufio.NewReader(c)
	status, err := r.ReadString('\n')
	if err != nil || !strings.Contains(status, " 101 ") {
		return fmt.Errorf("Codex's server did not take the connection: %s", strings.TrimSpace(status))
	}
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		if strings.TrimSpace(l) == "" {
			break
		}
	}
	// the experimental interface, because this call is part of it
	hello := map[string]any{"clientInfo": map[string]string{"name": "agent-agent", "version": version}, "capabilities": map[string]bool{"experimentalApi": true}}
	if err := wsAsk(c, r, 1, "initialize", hello); err != nil {
		return err
	}
	if err := wsSend(c, map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	return wsAsk(c, r, 2, method, params)
}

func wsAsk(w io.Writer, r *bufio.Reader, id int, method string, params any) error {
	if err := wsSend(w, map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		b, err := wsRead(r)
		if err != nil {
			return fmt.Errorf("Codex's server did not answer: %w", err)
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &m) != nil || m.Method != "" || string(m.ID) != fmt.Sprint(id) {
			continue // news for all its clients
		}
		if m.Error != nil {
			return errors.New("Codex: " + m.Error.Message)
		}
		return nil
	}
}

func wsSend(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	h := []byte{0x81} // one whole text message
	switch n := len(b); {
	case n < 126:
		h = append(h, 0x80|byte(n))
	case n < 1<<16:
		h = binary.BigEndian.AppendUint16(append(h, 0x80|126), uint16(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 0x80|127), uint64(n))
	}
	mask := make([]byte, 4) // a client has to mask what it sends
	_, _ = rand.Read(mask)
	h = append(h, mask...)
	for i, x := range b {
		h = append(h, x^mask[i%4])
	}
	_, err = w.Write(h)
	return err
}

// wsRead returns the next text message. One too big to be our answer comes back empty.
func wsRead(r *bufio.Reader) ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		n := uint64(h[1] & 0x7f)
		if n >= 126 {
			ext := make([]byte, map[uint64]int{126: 2, 127: 8}[n])
			if _, err := io.ReadFull(r, ext); err != nil {
				return nil, err
			}
			n = 0
			for _, x := range ext {
				n = n<<8 | uint64(x)
			}
		}
		op := h[0] & 0x0f
		if op == 8 {
			return nil, io.EOF
		}
		if n > 1<<20 || op > 2 { // a big piece of news, or a ping
			if _, err := io.CopyN(io.Discard, r, int64(min(n, 1<<40))); err != nil {
				return nil, err
			}
		} else {
			b := make([]byte, n)
			if _, err := io.ReadFull(r, b); err != nil {
				return nil, err
			}
			if len(msg) < 1<<20 {
				msg = append(msg, b...)
			}
		}
		if op <= 2 && h[0]&0x80 != 0 {
			return msg, nil
		}
	}
}

// codexWant checks a change against what Codex offers this account: Codex itself takes any word, and
// the next turn then fails.
func codexWant(model, effort, nowOn string) error {
	list := codexModels()
	if model != "" && len(list) > 0 {
		var names []string
		known := false
		for _, m := range list {
			names, known = append(names, m.Slug), known || m.Slug == model
		}
		if !known {
			return fmt.Errorf("model %q: Codex offers %s", model, strings.Join(names, ", "))
		}
	}
	return codexEffort(orText(model, nowOn), effort)
}
