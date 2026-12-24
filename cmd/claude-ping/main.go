// claude-ping by itself: a small binary to copy to a remote box (for `heartbeat`), or to use
// without agent-agent. The installed `claude-ping` command is agent-agent under another name.
package main

import (
	"os"

	"github.com/Scicom-AI-Enterprise-Organization/Agent-Agent/ping"
)

func main() { ping.Main(os.Args[1:]) }
