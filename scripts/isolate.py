"""Keeps the tests away from the Claude Code and Codex sessions that are open on this computer.

A supervisor finds running sessions by itself (pgrep) and types into Terminal.app and iTerm with
AppleScript. A test's supervisor would do that to the real ones, so for the tests `pgrep` only finds
the programs a test started, and `osascript` writes down what it was asked and does nothing."""
import os, shutil

def isolate(work):
    """Puts the two stand-ins first on this process's PATH, for everything it starts."""
    d = os.path.join(work, "isolated"); os.makedirs(d, exist_ok=True)
    real = shutil.which("pgrep") or "/usr/bin/pgrep"
    for name, text in (("pgrep", '''#!/bin/sh
case "$*" in "-x claude"|"-x codex") ;; *) exec %s "$@" ;; esac
found=1
for p in $(%s "$@"); do
  case "$(ps -o args= -p "$p")" in *"/%s/"*) echo "$p"; found=0 ;; esac
done
exit $found
''' % (real, real, os.path.basename(work))), ("osascript", '''#!/bin/sh
printf '%%s\\n' "$*" >> '%s'
''' % os.path.join(d, "osascript.log"))):
        with open(os.path.join(d, name), "w") as f:
            f.write(text)
        os.chmod(os.path.join(d, name), 0o755)
    os.environ["PATH"] = d + os.pathsep + os.environ["PATH"]

def touched(work, sql):
    """What a test's supervisor did to sessions that are not the test's: nothing, if all is well."""
    log = os.path.join(work, "isolated", "osascript.log")
    typed = [l for l in open(log, errors="replace") if "tell application" in l] if os.path.exists(log) else []
    home = os.path.expanduser("~").replace("'", "''")  # the test's own sessions work in a temporary folder
    return sql("select name || ' ' || cwd from sessions where cwd = '%s' or cwd like '%s/%%'" % (home, home)).splitlines() + typed
