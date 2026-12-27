package main

// The dashboard from another device (a phone).
//
// By default the supervisor listens on loopback only. With AA_ADDR=0.0.0.0:7717 it is
// reachable from the network, and then who is asking matters: this API can type into
// terminals. So a request that does not come from this machine needs a device cookie, and a
// device gets one by typing a six-digit code that only someone at this machine can create.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	deviceCookie = "aa_device"
	pairTTL      = 10 * time.Minute
	pairTries    = 5
)

type pairing struct {
	code    string
	expires time.Time
	tries   int
}

type device struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Created  time.Time `json:"created_at"`
	LastSeen time.Time `json:"last_seen"`
	Current  bool      `json:"current,omitempty"`
	hash     string
}

// dialAddr is where a client on this machine reaches a listener bound to addr.
func dialAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// lanOpen says whether addr is reachable from other devices.
func lanOpen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" || host == "localhost" {
		return host == ""
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func fromThisMachine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func tokenHash(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// guard decides who may talk to the API.
//   - From this machine: as before. The Host and Origin checks stop a web page on another
//     origin from making the browser call us (DNS rebinding, cross-site POST).
//   - From another device: only with a paired device cookie. Without one, only the sign-in page,
//     the static assets it needs, and the pairing call itself are served.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if fromThisMachine(r) {
			host := r.Host
			if i := strings.LastIndex(host, ":"); i >= 0 {
				host = host[:i]
			}
			if host != "127.0.0.1" && host != "localhost" && host != "[::1]" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		switch {
		case p == "/hook" || p == "/wait" || p == "/health" || p == "/api/phone":
			// hooks and device management belong to this machine alone
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		case p == "/api/pair":
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			s.handlePair(w, r)
			return
		case p == "/login.html" || p == "/manifest.webmanifest" || strings.HasPrefix(p, "/assets/"):
			next.ServeHTTP(w, r) // nothing in these is data
			return
		}
		if d := s.deviceOf(r); d != nil {
			if p == "/api/logout" && r.Method == http.MethodPost {
				s.forget(r.Context(), d.ID)
				http.SetCookie(w, &http.Cookie{Name: deviceCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
				writeJSON(w, opResp{OK: true, Text: "Signed out."})
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && (p == "/" || strings.HasSuffix(p, ".html")) {
			http.Redirect(w, r, "/login.html", http.StatusFound)
			return
		}
		http.Error(w, "not signed in", http.StatusUnauthorized)
	})
}

// devices returns this machine's paired devices, read from the database at most every 20 s.
func (s *Server) devices(ctx context.Context) []*device {
	s.devMu.Lock()
	defer s.devMu.Unlock()
	if s.devs != nil && time.Since(s.devAt) < 20*time.Second {
		return s.devs
	}
	rows, err := s.st.db.Query(ctx, `SELECT id, name, token_hash, created_at, last_seen FROM devices
		WHERE machine=$1 ORDER BY id`, s.st.Machine)
	if err != nil {
		return s.devs
	}
	defer rows.Close()
	list := []*device{}
	for rows.Next() {
		d := &device{}
		if rows.Scan(&d.ID, &d.Name, &d.hash, &d.Created, &d.LastSeen) == nil {
			list = append(list, d)
		}
	}
	s.devs, s.devAt = list, time.Now()
	return list
}

func (s *Server) deviceOf(r *http.Request) *device {
	c, err := r.Cookie(deviceCookie)
	if err != nil || len(c.Value) < 32 {
		return nil
	}
	h := tokenHash(c.Value)
	for _, d := range s.devices(r.Context()) {
		if subtle.ConstantTimeCompare([]byte(d.hash), []byte(h)) == 1 {
			if time.Since(d.LastSeen) > time.Minute {
				d.LastSeen = time.Now()
				_ = s.st.Exec(r.Context(), `UPDATE devices SET last_seen=now() WHERE id=$1`, d.ID)
			}
			return d
		}
	}
	return nil
}

func (s *Server) forget(ctx context.Context, id int64) {
	_ = s.st.Exec(ctx, `DELETE FROM devices WHERE id=$1 AND machine=$2`, id, s.st.Machine)
	s.devMu.Lock()
	s.devs = nil
	s.devMu.Unlock()
}

// newPairing makes the code a device has to type. One code, a few minutes, a few tries.
func (s *Server) newPairing() pairing {
	p := pairing{code: pairCode(), expires: time.Now().Add(pairTTL)}
	s.devMu.Lock()
	s.pair = &p
	s.devMu.Unlock()
	return p
}

func deviceName(ua string) string {
	kind := "A device"
	for _, k := range []string{"iPhone", "iPad", "Android", "Macintosh", "Windows", "Linux"} {
		if strings.Contains(ua, k) {
			kind = strings.Replace(k, "Macintosh", "Mac", 1)
			break
		}
	}
	return kind
}

// POST /api/pair {"code":"123456"} from a device that is not signed in.
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in)
	code := strings.Join(strings.Fields(in.Code), "")
	fail := func(status int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(opResp{Text: msg})
	}
	s.devMu.Lock()
	p := s.pair
	if p == nil || time.Now().After(p.expires) {
		s.pair = nil
		s.devMu.Unlock()
		fail(http.StatusForbidden, "No pairing is in progress. On the computer, open Settings and choose Pair a phone, or run: agent-agent phone")
		return
	}
	if subtle.ConstantTimeCompare([]byte(p.code), []byte(code)) != 1 {
		p.tries++
		left := pairTries - p.tries
		if left <= 0 {
			s.pair = nil // a guesser gets five tries per code, and a new code needs someone at the computer
		}
		s.devMu.Unlock()
		s.st.Event(r.Context(), "", "phone", "a wrong pairing code was tried from "+remoteIP(r))
		if left <= 0 {
			fail(http.StatusForbidden, "Too many wrong codes. Create a new one on the computer.")
		} else {
			fail(http.StatusForbidden, fmt.Sprintf("That is not the code. %d tries left.", left))
		}
		return
	}
	s.pair = nil // single use
	s.devMu.Unlock()

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		fail(http.StatusInternalServerError, "could not create a device key")
		return
	}
	tok := hex.EncodeToString(raw)
	name := deviceName(r.UserAgent())
	if err := s.st.Exec(r.Context(), `INSERT INTO devices (machine, name, token_hash) VALUES ($1,$2,$3)`,
		s.st.Machine, name, tokenHash(tok)); err != nil {
		fail(http.StatusServiceUnavailable, err.Error())
		return
	}
	s.devMu.Lock()
	s.devs = nil
	s.devMu.Unlock()
	s.st.Event(r.Context(), "", "phone", "paired "+name+" from "+remoteIP(r))
	http.SetCookie(w, &http.Cookie{Name: deviceCookie, Value: tok, Path: "/", MaxAge: 180 * 24 * 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, opResp{OK: true, Text: "Paired."})
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type phoneAddr struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

// lanAddrs lists the addresses another device could use to reach us.
func lanAddrs(port string) []phoneAddr {
	out := []phoneAddr{}
	_, tailnet, _ := net.ParseCIDR("100.64.0.0/10")
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || ipn.IP.IsLinkLocalUnicast() {
				continue
			}
			label := "same Wi-Fi or network"
			if tailnet.Contains(ipn.IP) {
				label = "Tailscale"
			}
			out = append(out, phoneAddr{URL: "http://" + net.JoinHostPort(ipn.IP.String(), port) + "/", Label: label})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label == "Tailscale" && out[j].Label != "Tailscale" }) // the encrypted one first
	if name := localName(); name != "" {
		out = append(out, phoneAddr{URL: "http://" + name + ":" + port + "/", Label: "same Wi-Fi, by name"})
	}
	return out
}

// localName is this machine's Bonjour name ("my-mac.local"), which a phone on the same Wi-Fi resolves.
func localName() string {
	if b, err := exec.Command("scutil", "--get", "LocalHostName").Output(); err == nil {
		if n := strings.TrimSpace(string(b)); n != "" {
			return strings.ToLower(n) + ".local"
		}
	}
	if h, err := os.Hostname(); err == nil && strings.HasSuffix(h, ".local") {
		return strings.ToLower(h)
	}
	return ""
}

// setListen moves the listener to addr. The old one is closed first (both cannot hold the
// port), and put back if the new one cannot be opened. Connections already open carry on.
func (s *Server) setListen(addr string) error {
	s.lnMu.Lock()
	defer s.lnMu.Unlock()
	old, oldAddr := s.ln, s.lnAddr
	if old != nil {
		if oldAddr == addr {
			return nil
		}
		_ = old.Close()
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if old != nil {
			if back, err2 := net.Listen("tcp", oldAddr); err2 == nil {
				s.ln = back
				go func() { _ = s.srv.Serve(back) }()
			}
		}
		return err
	}
	s.ln, s.lnAddr = ln, addr
	go func() { _ = s.srv.Serve(ln) }()
	log.Printf("listening on %s", addr)
	return nil
}

func (s *Server) listening() string {
	s.lnMu.Lock()
	defer s.lnMu.Unlock()
	return s.lnAddr
}

// GET /api/phone: is the dashboard reachable from other devices, where, and which are paired.
// POST /api/phone {"action":"enable|disable|pair|revoke","id":n}. Both from this machine only.
func (s *Server) handlePhone(w http.ResponseWriter, r *http.Request) {
	if !fromThisMachine(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	cfg := s.c()
	// where we really listen: the environment can override the settings file
	_, port, _ := net.SplitHostPort(s.listening())
	if r.Method == http.MethodPost {
		var in struct {
			Action string `json:"action"`
			ID     int64  `json:"id"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in)
		switch in.Action {
		case "enable", "disable":
			addr := "127.0.0.1:" + port
			if in.Action == "enable" {
				addr = "0.0.0.0:" + port
			}
			if err := s.setListen(addr); err != nil {
				writeJSON(w, opResp{Text: "could not listen on " + addr + ": " + err.Error()})
				return
			}
			if err := saveSettings(cfg.Home, map[string]string{"AA_ADDR": addr}); err != nil {
				writeJSON(w, opResp{Text: err.Error()})
				return
			}
			s.reload()
			if in.Action == "disable" {
				s.devMu.Lock()
				s.pair = nil
				s.devMu.Unlock()
			}
			s.st.Event(ctx, "", "phone", map[string]string{"enable": "the dashboard is reachable from other devices", "disable": "the dashboard is reachable from this machine only"}[in.Action])
		case "pair":
			if !lanOpen(s.listening()) {
				writeJSON(w, opResp{Text: "Turn on access from other devices first."})
				return
			}
			s.newPairing()
		case "revoke":
			s.forget(ctx, in.ID)
		default:
			writeJSON(w, opResp{Text: "unknown action"})
			return
		}
	}
	open := lanOpen(s.listening())
	out := map[string]any{"ok": true, "enabled": open, "port": port, "addresses": []phoneAddr{}, "devices": s.devices(ctx)}
	if open {
		out["addresses"] = lanAddrs(port)
	}
	s.devMu.Lock()
	if p := s.pair; p != nil && time.Now().Before(p.expires) {
		out["pair"] = map[string]any{"code": p.code, "expires": p.expires, "tries_left": pairTries - p.tries}
	}
	s.devMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// runPhone is `agent-agent phone [off]`: open the dashboard to other devices and print the
// address and a pairing code.
func runPhone(cfg Config, args []string) error {
	type reply struct {
		Enabled   bool        `json:"enabled"`
		Addresses []phoneAddr `json:"addresses"`
		Devices   []device    `json:"devices"`
		Pair      *struct {
			Code string `json:"code"`
		} `json:"pair"`
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	do := func(action string) (reply, error) {
		var out reply
		err := post(cfg, "/api/phone", map[string]any{"action": action}, 15*time.Second, &out)
		if err == nil && !out.OK {
			err = fmt.Errorf("%s", out.Text)
		}
		return out, err
	}
	if len(args) > 0 && args[0] == "off" {
		if _, err := do("disable"); err != nil {
			return err
		}
		fmt.Println("The dashboard is reachable from this machine only. Paired devices are kept for next time.")
		return nil
	}
	if _, err := do("enable"); err != nil {
		return err
	}
	out, err := do("pair")
	if err != nil {
		return err
	}
	fmt.Println("On your phone, open one of these:")
	for _, a := range out.Addresses {
		fmt.Printf("  %-34s %s\n", a.URL, a.Label)
	}
	if out.Pair != nil {
		fmt.Printf("\nThen type this code:  %s   (good for 10 minutes, once)\n", out.Pair.Code)
	}
	fmt.Println("\nIf the page does not load: the phone must be on the same network (or on Tailscale), and the macOS\nfirewall must allow incoming connections for agent-agent. Turn it off again with: agent-agent phone off")
	return nil
}
