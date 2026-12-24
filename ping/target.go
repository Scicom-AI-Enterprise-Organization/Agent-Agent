package ping

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	reUse  = regexp.MustCompile(`(?:^|[\s;&|("'/])claude-ping\s+[a-z]|\bagent-agent\s+ping\s+[a-z]`)
	reFile = regexp.MustCompile(`\bCLAUDE_PING_CONFIG=["']?([^\s"';&|]+)`)
	reHost = regexp.MustCompile(`\bPING_HOST=["']?([^\s"';&|]+)`)
	rePort = regexp.MustCompile(`\bPING_PORT=["']?([0-9]+)`)
	reCd   = regexp.MustCompile(`(?:^|[;&|]\s*)cd\s+["']?([^\s"';&|]+)`)
)

// Used: does this shell command call claude-ping?
func Used(cmd string) bool { return reUse.MatchString(cmd) }

// Target: the host and port a shell command that calls claude-ping goes to when it is run in
// cwd, as far as the command and its config file say. Empty when they do not (an empty port is
// ssh's own default).
func Target(cmd, cwd string) (host, port string) {
	first := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(cmd); m != nil {
			return m[1]
		}
		return ""
	}
	at := func(base, p string) string {
		if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		}
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	if d := first(reCd); d != "" {
		cwd = at(cwd, d)
	}
	file := first(reFile)
	if file == "" {
		file = "claude-ping.json"
	}
	var m map[string]any
	if raw, err := os.ReadFile(at(cwd, file)); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	if host = first(reHost); host == "" {
		host = mapStr(m, "host")
	}
	if port = first(rePort); port == "" {
		port = mapStr(m, "port")
	}
	return host, port
}
