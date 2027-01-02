# Agent-Agent reference

Everything in detail. For what it is and how to start, see the [README](../README.md).

[Installation](#installation) · [Goals](#goals) · [Between sessions](#between-sessions) · [On your phone](#on-your-phone) · [Telegram](#telegram) · [Dashboard](#dashboard) · [Command line](#command-line) · [Codex](#codex) · [Claude accounts](#claude-accounts) · [More than one machine](#more-than-one-machine) · [How it works](#how-it-works) · [Settings](#settings) · [Limits](#limits) · [Uninstall](#uninstall) · [Development](#development)

## Installation

Needs macOS or Linux, and a Postgres it can reach. On macOS, `install.sh` installs Go, Claude Code and a local `postgresql@16` through [Homebrew](https://brew.sh) if they are missing.

```bash
git clone https://github.com/Scicom-AI-Enterprise-Organization/Agent-Agent ~/Documents/Agent-Agent
cd ~/Documents/Agent-Agent

# reopen sessions in VS Code integrated terminals (workspace optional)
./install.sh --vscode --workspace ~/Documents/my.code-workspace

# or: reopen sessions in Terminal.app windows
./install.sh --terminal

# your own Postgres instead of the local one
./install.sh --vscode --dsn 'postgres://user:pass@host:5432/agent_agent'
```

`install.sh` is safe to re-run. It builds the binary and runs `agent-agent install`, which:

1. copies the binary to `~/.agent-agent/bin/agent-agent` (and links it into `~/.local/bin`, also as `claude-ping`; a `claude-ping` of your own there is left alone)
2. creates the database and tables if they are not there, and upgrades older ones in place
3. adds its hooks to `~/.claude/settings.json` (backup: `settings.json.bak-agent-agent`)
4. registers the `agent-agent` MCP server for every project (`claude mcp add --scope user`)
5. loads the supervisor as a launchd agent, `com.scicom.agent-agent` (starts at login, restarted if it dies)
6. with `--vscode`: installs the **Agent-Agent** VS Code extension
7. builds the menu bar app into `~/Applications/Agent-Agent.app` and starts it at login

If continue-claude-code is installed, the installer takes over from it: its tracked sessions and settings are imported, and its hooks, launchd agents, menu bar app and extension are removed. Its folder `~/.claude/session-restore` is left alone.

**On macOS, allow it your folders once.** With projects in Documents, Desktop or Downloads, macOS asks whether `agent-agent` may use that folder: click **Allow**. Until then `git`, `ssh` and background partners hang there. It is not asked again after an update.

**Terminal target only:** approve Terminal automation once, or the macOS prompt blocks the first restore:

```bash
osascript -e 'tell application "Terminal" to do script "echo ok"'
```

## Goals

### Give a session a goal

In any Claude Code session, type a prompt that starts with `goal:`

```
goal: all tests in tests/api pass and the PR is open
```

From then on, each time that session stops, a small model (through your own `claude` login) reads the goal and the session's last message and decides:

| Verdict | What happens |
| --- | --- |
| **continue** | The stop is blocked. The session gets the reason and the next step, and keeps working. |
| **done** | The goal is closed. You are told. |
| **waiting on a job** | Training, CI or a deploy is running. The session is left idle until the job should be done, then woken to check. |
| **needs you** | It needs a decision, a credential or approval. The goal pauses and resumes when you reply. |

`goal: off` drops the goal, `goal: done` closes it, `goal: ?` shows it. A session can also set its own goal when you ask it to ("set a goal to…").

**Pausing a goal.** When you want to work in a session yourself, or just want it left alone for a while, pause its goal: the **Pause** button on the Sessions page or the session's own page, `goal: pause` typed in the session, `/pause <session>` in Telegram, or `agent-agent goal <session> --pause`. A paused goal is not checked when the session stops, the session is not pushed back to work or woken for it, and typing in the session or a finished background job does not restart it. Only **Resume** does (`goal: resume`, `/resume <session>`, `--resume`). Messages are still delivered, and the session finishes whatever it was doing when you paused. Paused goals are listed in the daily digest so one is not forgotten.

### Check commands: done is an exit code

Add a command, and the goal is done exactly when it exits 0:

```
goal: MOS on the dev clips is at least 3.0 | check: python score.py --min 3.0
```

The command runs in the session's folder every time the session stops. While it fails, the session is sent back with the command's output, and the model's opinion cannot overrule it. A session cannot mark a checked goal done by itself (`goal_done` runs the check first); you still can, from the dashboard or the CLI. The session waits for the command, so keep it quick: it is cut off after `AA_CHECK_TIMEOUT` (2 minutes by default, 4 at most).

### Goals from a session's history

For sessions already under way you do not have to write the goals. The supervisor reads each session's transcript (what you typed, the latest compaction summary, the agent's last message) and proposes a goal with one of four states: **work left**, **finished**, **waiting on you**, **no clear goal**.

- **Dashboard:** **Set all goals** on the Sessions page lists a proposal for every session without a goal. The ones with work left are ticked. Edit, tick or untick, then set them in one click. **Suggest from its history** in the goal dialog does it for one session.
- **Menu bar:** **Set all goals…** opens that dialog.
- **Command line:** `agent-agent goal all --suggest` proposes and sets nothing; `--auto` also sets the ones with work left.

Setting a goal on an idle session wakes it, so it starts working right away.

### When a session is woken, and with what

A session is only typed into while it sits idle at its prompt. When and what is worked out from the session itself, by the same model call that checks the goal, so it costs nothing extra:

- **Waiting on a job.** The session said what it is waiting for (`training started, about 2 hours`, `CI takes 6 minutes`, `done by 14:30`). It is woken just after the job should be done, and told what it was waiting for and what to do with the result: *It is 12:44, 2 h since you stopped to wait. The eval of checkpoint 12 should be finished: read the WER, and push the model if it beats 8.1.* If the job is still running, the next wait is worked out again from what the session says then. No wait is longer than `AA_WAKE_MAX` (2 hours), so a job that hung is noticed. The session's page shows the time and the message.
- **Idle and unchecked.** You interrupted it, or it was just reopened, so nobody looked at it when it stopped. After `AA_IDLE_WAKE` its last message is read and it is told its next step, left to wait, or its goal is closed.
- **Waiting on you.** It ended on a question for you, or needs a credential or an approval. It is not woken. The goal pauses and you are told.

The old behaviour is the fallback: the goal text again (`Continue your goal: …`), every `AA_RECHECK` for a waiting job. It is used when the session gave nothing to estimate from, when the model call fails, when a wake-up went unanswered, and always when **Work out when to wake a session** is off in Settings (`AA_SMART_WAKE=0`) or the judge is off.

### Which model does the checking

One model checks a goal when a session stops, decides when to wake the session and writes what it is told. `haiku` by default: it answers in a few seconds. A larger model judges long or subtle work better and takes longer at every stop.

- **For every session:** the **Checked by** menu at the top of the Sessions page, or `agent-agent model all sonnet`. Sessions that had a model of their own follow it too.
- **For one session:** the **Checked by** menu on that session's page, or `agent-agent model <session> opus`. **Default** puts it back on the one for all.

### When it stops pushing

A goal is marked **stalled**, and you are told, when:

- it has used its nudges (25 by default),
- the session stopped 3 times in a row without using a tool,
- the session stopped 5 times **in the same place**: the same message apart from the numbers, or the model seeing the same failure again. From the third time it is told to drop what it has been trying and take another approach,
- it was woken 12 times in a row and never answered (a session that answers and is still waiting on a job is not counted).

A prompt you type yourself resets the counts. A session that hit a **usage limit** is not nudged at all: it is left alone until the limit resets (the time is read from the error, including a weekly limit's day and time zone), then resumed. If the resume hits the limit again it waits for the new reset time; with no time given, tries back off from 20 minutes to 3 hours. Switching to a Claude account with room (cswap) resumes it right away.

Codex can also stop on **429 Too Many Requests** (`exceeded retry limit`): too many requests at once, not your 5-hour or weekly limit. Codex has retried for some minutes by then and gives a time to try again, about a minute later. At that time the session is told to carry on from where it stopped. If it is refused again, the wait grows to 2, 4, 8 and then 15 minutes, and after three refusals in a row you get a notification. A background Codex that answers an `ask` is retried the same way, up to five times. `AA_AUTO_RESUME=0` turns this off for sessions, not for an `ask`.

## Between sessions

Each session gets a name: its folder name (`<folder>-codex` for a Codex session), with `-2`, `-3` added when two sessions share a folder. These MCP tools are available in every session:

| Tool | What it does |
| --- | --- |
| `sessions` | who else is running, their status and goal |
| `send` | message one session by name. A session's message to `all` is a note for information: each session reads it at its next turn, nobody is woken for it and nobody is asked to reply. Your own message to all still wakes them |
| `ask` | ask one session and get its answer back in the same tool call. `to=codex` or `to=claude` is the session of that kind in the asker's folder; when none is open there, a partner is started in the background. See **Asking** below |
| `inbox`, `whoami` | read messages, see own name and goal |
| `goal_set`, `goal_progress`, `goal_done`, `goal_blocked` | manage its own goal |
| `task_add`, `task_update`, `task_list` | the task board: a card per piece of work, moved through to do, in progress, blocked, done |
| `board_set`, `board_get`, `board_delete` | facts other sessions may need: an endpoint, a path, a result |
| `limit_set`, `limit_remove` | a cap that all sessions share: a link's speed, a service's requests per second |
| `rules`, `rule_add` | what the user wants of every session |
| `quota` | how much of Claude's and Codex's usage limits is used, by window, and when each resets; either kind can look at both |
| `claim`, `release`, `resources` | claim every shared resource used (GPUs, nodes, ports, YouTube downloads), alone or shared, or wait in line for it; give it back; see who uses what |

**Names and numbers.** Every agent has a number, shown as `#17`, and a name. Send to either: `send #17 …`, `agent-agent send 17 …`.
- The number stays for the agent's life, also after `/clear` in the same terminal (a new conversation there carries on as the same agent, with the same name).
- A new agent starts with its folder's name, which says little when several work in one folder or a session works on a remote box. Agents never rename themselves: you name them, from the dashboard (the pencil by the name) or with `agent-agent rename`, best after the work in 2 to 4 words (`search-index-rebuild`, `staging-deploy-watch`).
- Its old names keep working: a message to one reaches it. Messages say who sent them by number and name: `from #12 search-codex`.

**Messages.** A working session reads a message after its next tool call. One that is about to stop reads it before stopping. An idle one is woken up: the supervisor types a short prompt into its terminal.

**Asking.** With `send`, a question and its answer cost three turns and two wake-ups: the asker stops, the other one is woken, answers, and the asker is woken again. `ask` keeps the asker's tool call open until the answer is there, so it lands in the turn that asked.

- The other session gets the question at its next step, marked as one that is waited for, and is told to answer first. An idle one is woken after 2 seconds, not after `AA_MSG_WAKE`.
- It answers with a plain `send` to the asker's number. That message is tied to the question, and only it is handed to the asker: a card it gives away meanwhile, or a note about a resource, arrives the usual way. One that stops without answering is sent back once to answer.
- One question is open between two sessions at a time; a second is refused until the first is answered or its wait is over.
- `wait` is how many seconds to wait (300 unless given, 30 minutes at most). With no answer in that time the asker is told to carry on, and the answer reaches it later as a normal message.
- Two sessions that ask each other do not wait for each other: the second question goes to the first asker as its answer.
- `to=codex` and `to=claude` mean the session of that kind in the asker's folder, with several the one with the least to do (`to=partner`: the other kind than the asker). When none is open there, the supervisor starts one without a terminal, `codex exec` or `claude -p`, in that folder, and hands back its last message. It is kept: the next `ask` carries on in the same conversation (`codex exec resume`, `claude --resume`). It shows as a session named `<folder>-codex-partner` or `<folder>-claude-partner`, over between questions.
- A partner may do what its asker may, never more: everything when the asker runs without permission prompts, change files in the folder when the asker accepts edits, and only read otherwise. For a Codex asker that is: everything when it runs with `--yolo` right now, only read otherwise.
- A partner starts no partner of its own: its `ask` is refused. A Codex partner that may not do everything cannot use the agent-agent tools at all, because Codex wants each call approved and nobody is there to approve it. Its answer comes back all the same.
- Codex ends a tool call after 60 seconds, so `install` sets `tool_timeout_sec = 900` for our tools in `~/.codex/config.toml`. Without it a Codex session waits 45 seconds at most.

The Metrics page shows how fast questions got their answers.

**Remote boxes.** Every session is told, when it starts, to work on remote boxes with [`claude-ping`](claude-ping.md) and not with plain `ssh` or `tail -f`. One that uses plain `ssh` anyway is reminded, at most every half hour. When a claude-ping command uses GPUs, the box is recognised by its address in `boxes.json`, so the reminder to claim them names the right box.

**Sessions in the same folder.** A Claude Code and a Codex session on one repo (or two of either) share its files, so they are put in touch:

- a session that starts in a folder is told who else works there and what they are doing, and the others are told it started;
- when one sets a goal or finishes it, the others in the folder hear about it;
- when one changes a file (Edit, Write, Codex's apply_patch) that another one changed in the last 30 minutes, it is told to check with the other before going on, and the other is told the file changed under it.

Two sessions are told to work as a pair: to split the work, and to `ask` (not `send`) when one needs a check, a review or a piece built before it can go on.

**Three or more in one folder** (two Codex and a Claude Code, or any mix) are a team, and one of them leads:

- *Who leads.* The Claude Code session that is open longest, or the longest-open one when all are Codex. Choose another in a session's menu on the dashboard, **Make it the lead of its folder**; a session cannot choose itself. A flag marks the lead. When it closes, the next one takes over, and everybody is told.
- *What it does.* It splits the work into cards on the board, one per piece that can be done without waiting for another, each saying what done looks like and which files it may change, and gives them out. The others work on their card and move it. Whoever gave a card is told when it is done or blocked, so nobody has to ask how it is going.
- *Who gets it.* `task_add` with `assign=codex` or `assign=claude`, and `ask` with `to=codex` or `to=claude`, go to the session of that kind in the folder with the least to do: fewest open cards and unread messages, idle before working, never first one that is at a permission prompt or its usage limit. Between equals it is the one the asker wrote to last. A name or a number still reaches exactly that session.
- *Files.* No two open cards may change the same file; a piece that has to gets its own git worktree. The warning about a file changed by two of them stays.
- Questions go straight to the one who knows, not through the lead, and what you tell a session directly comes first.

They are told this, not forced to it. A Codex terminal joins with its first message, because Codex says nothing before: type one, or press **Start it** next to it on the Sessions page.

These notes reach a session at its next step. They never wake an idle one; a `send` or an `ask` between them still does. `whoami` lists the folder's other sessions. On the dashboard, sessions sharing a folder are grouped under it.

**Rules.** What you want of every session, whatever it works on (*commit and push when the work is done, no need to ask*), goes on the **Rules** page. Each Claude Code and Codex session gets the list when it starts and after its context is compacted, and the whole list again at its next step when it changes; nobody is woken for it. The page shows how many running sessions have read the current version. What you tell a session directly comes first, and so do a project's own instructions (CLAUDE.md, AGENTS.md, its notes) about that project. A session can write a rule down with `rule_add` when you ask it to, which you are notified of and which carries its name; changing and removing rules is yours alone. A rule can be for Claude Code or Codex only (**All / Claude / Codex** next to Add, or start it with `codex:` on Telegram and the command line): the others are never shown it, so they cannot act on it by mistake. Up to 40, of up to 600 characters.

**A question a rule already answers.** With a rule like *do what you recommend, no need to ask*, a session may still end hours later with "should I?". When it stops with such a question, Claude reads it against the rules, and if one answers it the session is told so and goes on, once per prompt. The same goes for a session without a goal that names its next step ("I haven't started on the fixes yet") and stops, unless it waits for a job. Deleting data, production, money, other people's work and anything it is not sure about stay yours to answer, and so do permission prompts. Needs `AA_JUDGE=claude`; a message that asks nothing costs no call. Beyond this and the check below, rules are told, not enforced.

**Who follows the rules** shows on the same page: one square per agent in each rule's row, and the reasons when you click the rule. After a session stops, Claude reads what it did since each rule was made (its commands, edits and replies), what git says about the folders it worked in, and the text of the papers it worked on, and answers per rule: followed, broken, never came up, or can't tell, with the reason. What an agent put right since, or asked and then did, counts as followed. It runs at most every `AA_RULE_CHECK` per session, only when the session did something new, and needs `AA_JUDGE=claude`; **Check now** does it at once. It can be wrong. An agent found breaking a rule is sent one message to put it right, or to say why it is right as it is, which wakes it if it is idle; **Tell it again** writes another for you to send.

**Claude and Codex on each other's work.** When a Claude Code and a Codex session write to each other, Claude reads their messages and lists every point one raised about the other's work: a bug, a claim, a fault in what was made, an idea. The page then shows, for each side, how many of its points improved the work, how many were right, wrong or never answered, and every point with what was changed and what was measured.

- A point is *right* when the other one tested it, or accepted it and acted on it. The one who raised it cannot settle it, only take it back. A later message settles a point that was open.
- A *hidden check* is something one of them planted with a known right answer, such as a fault or two clips that are the same, to see whether the other gets it right.
- A pair is read when it has been quiet for ten minutes, at most every `AA_PAIR_READ`, and only what is new; **Read now** does it at once. It needs at least four messages, some from each side, and `AA_JUDGE=claude`. It can be wrong: click a point to read the messages.
- *Points nobody answers.* A review is not a question, so whoever gets one tends to fix what it says and move on without a word, and the other one never learns what became of it. So a session that is handed something by the other kind is told to say, in one message, what came of each point: fixed, wrong or later. A fault Codex raised that Claude Code has still not answered after `AA_POINT_ASK` is put to it once, at most twelve at a time and every six hours. It settles them with `agent-agent points answer <numbers> fixed|wrong|later "<what changed, or why>"` (or the tool `points`), and Codex is told without being woken.
- *Friction* counts where they got in each other's way, by day and by pair: points that were wrong, flat refusals (read from the messages, from this version on), a file one changed within half an hour of the other, and waiting for something the other had claimed. The last two are recorded for 90 days.

**Memory guard** (macOS). One program that an agent starts can take all the memory within a minute, and then the whole computer goes down with every session on it. The supervisor looks every 3 seconds. When memory is short and such a program takes more than `AA_MEM_LIMIT` GB (6), or more than 60% of all there is, it is paused, the agent and you are told, and it is ended within two minutes (30 seconds when memory is critical). To let it go on: `kill -CONT <pid>`. When it is many small programs of one session that take more than that together, nothing is ended: the session is told to run fewer, and you are told. A program left running after its parent was ended is found by the session id in its environment. The agents themselves, Codex's shared server and what you start yourself are never touched.

**Storage** (Settings) shows what Claude Code and Codex left on this computer that nothing needs, and clears it when you press the button: old versions, temporary folders of old sessions and the desktop app's cache. The virtual machine of the Claude app (about 11 GB, used by Cowork) has its own **Delete** and is not part of **Clear all**, because files of Cowork sessions can be in it; quit the app first. Logins and settings are never deleted.

Two things happen by themselves, each with its own setting there:

- *Codex's logs are kept small.* Codex saves the whole history again each time it compacts, every sound clip and picture included: 50 to 120 MB every few minutes for a session that listens to audio, so tens of GB a day. About once a minute the older of these saved histories lose their clips. All text, the first copy of each clip and the two newest saved histories stay. It is done in place, so it works on conversations Codex has open: the file keeps its length and only its disk space shrinks (`du` shows it, `ls -l` does not). `AA_CODEX_TRIM=0` turns it off.
- *Old Codex conversations are deleted* once nobody has touched them for `AA_CODEX_KEEP` days (30; `0` = never), with `codex delete`. They cannot be resumed after that. One that a session has open is never deleted. It is looked at once a day.

**Resources.** Every session claims what it uses, so all of them (and you) can see who has what: GPUs as `gpu-<box>:<ids>` (`gpu-1024:4-6`), a whole node (`node-3`), ports, staging boxes, and outside services with limits such as `youtube`. A session is told so when it starts.

- **Limits.** `limit_set` records a cap over all sessions together, such as `25 MB/s`, `10 MB/s up`, `20 requests/s` or `2 at a time`. Each session says its own share with its claim (`shared=true`, `rate="4 MB/s up"`) and is told what is left. The Resources page shows each cap with the agents that share it. A speed written only in a claim's note is read from there. Those holding a claim when a limit changes are told without being woken. Nothing slows a session down that takes more; it is told, and the page shows it in red. Only you can change a limit you set.
- Claims on one box clash when their ids overlap: with `gpu-1024:0-4` held, `gpu-1024:4` is refused and `gpu-1024:5-7` is not. A bare `node-3` clashes with every `node-3:…`.
- `shared=true` claims something several sessions may use at once (they still see each other); it clashes only with a claim that is not shared.
- A refused session can `claim` again with `queue=true` to wait in line. The holder gets a message asking it to let go, and when the claim is released, runs out or its session exits, the first in line gets it and is told. A request waits up to 24 hours.
- A session that runs a GPU job (`CUDA_VISIBLE_DEVICES=…`, `torchrun`, `vllm serve`, `docker run --gpus`, Slurm) or a YouTube download (`yt-dlp`) without a matching claim is reminded right after, with what others hold there. Once per resource per half hour.
- A claim ends when it is released, when its time runs out, or when its session exits.
- A production service claims nothing, so its GPUs would look free. List a GPU box in `~/.agent-agent/boxes.json` (see *GPU boxes*) and `nvidia-smi` is asked too: a GPU that is busy without a claim is not shown as free, `resources` lists it, and a session that claims it is warned.

The **Resources** page draws who held each GPU and service over the last 24 hours or 7 days and until when it is booked, which GPUs of each box are free right now (and, on listed boxes, which are busy without a claim or claimed but idle), and GPU-hours by session; pick a session to follow it through all three. With them are the claims, who waits for what, and recent use; you can release a claim or take a session out of a line. `agent-agent resources` prints the same.

**The task board.** The Board page opens on a kanban: **To do**, **In progress**, **Blocked**, **Done**. Sessions add a card per piece of work (`task_add`) and move it as they go (`task_update`): a card a session starts becomes its own. A card added for another session (`assign`) is sent to it as a message, and the session that asked is told when it is done or blocked. Every session's goal is on the board too, as a dashed card in the column where it stands (working, waiting for you, at a usage limit, done); switch **Session goals** off to see only the tasks. Drag a card to move it, filter by project folder, or use `agent-agent tasks`. Done cards stay for two weeks.

## On your phone

The dashboard has a phone layout (a tab bar, cards instead of tables, charts you can tap), and it can be added to the Home Screen as an app.

```
agent-agent phone        # opens the dashboard to other devices, prints the addresses and a pairing code
agent-agent phone off    # back to this computer only
```

Or Settings → **Phone access**. Open one of the addresses on the phone and type the six-digit code. The code is good for 10 minutes, one device and five tries; after that the device keeps a key for 180 days, and you can remove it in Settings.

Why a code: from the dashboard a session can be messaged and nudged, and sessions often run with permissions bypassed. So a device that is not paired gets the pairing page and nothing else, hooks and device management never leave the computer, and only a hash of each device key is stored. The connection is plain HTTP: on Tailscale it is encrypted by Tailscale, on ordinary Wi-Fi it is not, so prefer Tailscale outside a network you trust.

## Telegram

Settings → Telegram:

1. In Telegram, message **@BotFather**, send `/newbot`, and copy the token it gives you.
2. Paste the token into Settings.
3. Send your bot the six-digit code Settings then shows. That chat becomes the only chat the bot answers.

You are told when a session needs you (with its question), when a goal stalls or finishes, when a permission prompt has waited two minutes, when a session hits a usage limit or exits with its goal unfinished, and you get the daily digest. Choose which in Settings.

**Just talk.** You have a conversation with the supervisor. It knows what every session works on and said last, and remembers the chat of the last two days. It works out whether your message is for it or for a session.

- **Ask and discuss:** *what should I look at first?*, *how did the last training go?*, *which of the two would you pick?* It answers in the chat, and looks into a session's conversation, the task board, the resources, the quota or the last 24 hours first when it needs to.
- **Give work:** it is passed on in your own words, the session wakes up if it was idle, and **its answer comes back to the chat**. When your words need the chat to make sense (*ok, tell it to do that*), it writes them out, shows you what it wrote, and the session sees your own words under it.
- **Open agents:** *open a codex in Shop on high to review the cart page*. It opens at once, with its work, in a folder your sessions worked in, one beside it, or a new one there. For work no open session fits it offers one, with a button. Up to four at a time.
- **Run things:** set, pause, resume, finish or drop a goal, change a model or effort, compact, rename, open a session again that closed lately, add a card or a rule.

Each message it placed has a button, **Not for it? Choose another**: the message is taken back, or the first session is told to drop it if it has read it already. When it is not clear who a message is for, it asks, with a button per session.

What sessions write is in front of it when it answers, and must not be able to give orders. So whatever it is about to do is first held against what you wrote, in a separate check that sees no session's words. If you did not ask for it, you get a **Yes, do it** button instead. It has no shell and no files, and cannot set a check command, switch accounts, change or remove rules, or answer permission prompts.

To say yourself who it is for:

- reply to any message about a session
- `#5 add streaming mode`, by number
- `for tiny tts, add streaming mode`, by a few words of its name, or `checkout: use staging`
- `#5` alone: what you write next goes to #5, until half an hour passes without a message or you send `/stop`

`all: …` goes to every session. When a session says a background job is still running, what it says at the end comes to the chat too. If you go on at the computer, its answers stay there. Only text gets through, no voice notes or pictures.

```
/ls                      what every session is doing; tap one to talk to it
/stop                    stop talking to it
/goal <session> <text>   set a goal (add " | check: <command>")
/send <session|all> <text>
/wake <session>   /done <session>   /drop <session>
/pause <session>  /resume <session>
/board                   facts and claimed resources
/rules                   the rules every agent follows
/rule <text>             add one
/digest                  the last 24 hours
```

Talking needs `AA_JUDGE=claude`. An answer is one call through your own `claude` login, two or three when it looks something up, and one more before it does something. Choose the model in Settings (Sonnet unless you change it). Without it you are asked who each message is for.

The token stays in `~/.agent-agent/env` on your machine and is never shown in the dashboard. What a session asks, what is said in the chat, goal texts and the digest pass through Telegram's servers.

## Dashboard

```bash
agent-agent open        # http://127.0.0.1:7717/
```

or **Open dashboard** in the menu bar.

| Page | What is on it |
| --- | --- |
| **Sessions** | four tabs over the same sessions; it opens on **Swarm**, and the tab is in the address (`?view=tiles`, `timeline`, `swarm`, `columns`), so a tab can be bookmarked. **Tiles**: a small tile per session, in lanes by what it needs: **Needs you** (its question, with **Answer it**, the longest wait first), **Working**, **Waiting** (for a job or a usage limit) and **Quiet**. A tile says what the session is doing now, for how long, and how its last three hours went; click it for its goal, messages, model and context size at the side. The bar on top shows how the sessions divide and filters them, and **Group by folder** boxes the tiles by folder. **Timeline**: a line per session on one clock, so you see who is busy, who stopped and when. **Swarm**: a circle per session, boxed by folder, bigger the more it worked in the last three hours, with a line between sessions that wrote to each other (point at one to bring out its own). **Columns**: needs you, working, waiting and quiet side by side, each scrolling by itself. Tiles also has a **List**, with a row per session: its status, its goal and the latest progress line, grouped under a header per folder (click a header to fold that folder to one line with how many work and how many are idle, **Fold all** for every folder; **Group by folder** turns grouping off); the model and effort each one runs on; a pencil by each name to rename the session and its terminal tab, with name ideas from its folder and goal; **Name terminals**; **Set all goals** |
| a session's own page | its goal and notes, its model and effort with **Change** and **Compact**, a **working hours** plot (a row per day: working, idle with a goal, held up, idle), its timeline a page at a time, its messages |
| **Goals** | five tiles for where every goal stands (working now, waiting, needs you, on hold, finished) that also filter the page; a timeline with a lane per goal: what its session was doing, each nudge and wake-up, and the next planned check; what share of its time each goal was worked on; goals finished a day; and the finished ones. Pick a lane, a bar or a finished goal to read it below the timeline: where its time went, what is happening now and what happens next |
| **Messages** | every message relayed (click one to read all of it), 25 to a page, filtered by sender, recipient, text and whether it was read. Beside the list, the busiest lines: the pairs that write to each other most, each with how many went one way and how many came back; pick one to read both directions. Below, messages a day and how long until they are read. `?from=<name>&to=<name>` links to one line, and `&both=1` adds the answers |
| the **Send a message** dialog | on every page. **Write it with Claude** writes the message out from a few words, using where the session left off; you still press Send. Its address is `?send=<session>` or `?send=all`, so it can be linked to |
| **Board** | the task kanban and shared facts. Four lanes that scroll by themselves; a card is its title, the last line of its note, who is on it, its project and how long it has been in its lane (a card blocked for more than a day, or in progress for more than three, says so). The six projects with the most open cards are one click away. A card with a rule down its left is a session's goal. **Reports** shows the same cards the way a scrum board reports a sprint, for all projects or one: a burndown of open cards against a steady pace to none, the cumulative flow through the four lanes, the cards finished in each of the last sprints, the lead time from added to done, who holds and who finished what, the sprint in each project and the oldest open cards. A sprint is one, two or four whole weeks ending on Sunday night, and the unit is one card (`GET /api/sprint?weeks=1|2|4&folder=`) |
| **Resources** | who uses which GPU, node or service, grouped by box, who is waiting in line, and recent use |
| **Rules** | what every agent has to follow, how many have read it, and who follows it |
| **Claude and Codex** | how much each improved the other's work and how often it was right, by folder and by day, where they got in each other's way, and every point with the messages it is from |
| **Metrics** | agent work per day, how much of the time a goal was open the session actually worked, at which hours of the day the sessions work (a grid of days and hours; over 30 days, of weekdays and hours), nudges and wake-ups over time, how checks concluded, how goals ended, how long finished goals took and how many nudges they needed, what got in the way (usage limits, errors, sessions that died, wake-ups that failed, stalled goals: pick one to see when), how long sessions waited for your answer, where the work went by folder, agent or machine, the board's cards open and finished, how fast the 5-hour and weekly limits of the account in use fill, and the numbers per session. The range is in the address (`?range=7d`); how fast one session answered another's `ask`; and five histories kept from this version on: tokens used per hour or day and per session (read from the transcripts), how full the context got and how often it was compacted, how hard the GPUs of claimed boxes worked and which claims sat idle, how long cards stay in a column, and which rules were broken on which day |
| **Digest** | the daily summary, and the last 24 hours on demand |
| **Activity** | the full event log of the last 90 days, fifty to a page, with search and filters over all of it, including what was sent to and received from Telegram; above it, events per hour or per day, following the search and the filter |
| **Settings** | everything below, storage to clear, plus Telegram and the list of machines |

Goals, Messages and Resources stay within about a screen and a half: long lists scroll inside their own card. On a small window or a phone the cards stack.

The pages are the ones in [`redesign/`](../redesign), in the colours, sizes and shapes of the Scicom Design System, as plain HTML and CSS: opened from disk they show mock data, served by the supervisor they show live data.

**A new Codex terminal** writes nothing until its first prompt, so until then the Sessions page shows it in its folder as *Codex, type to start* (a dashed circle in the swarm); it becomes a full session (name, goals, messages) when you type its first prompt. A session that is opened again (`codex resume <id>`, or its terminal connecting again after Codex's shared server restarted) is found without that: within about 15 seconds it is live again, and messages that waited for it are delivered. When agent-agent types into a Codex terminal it presses Enter a second time a moment later: Codex can take a fast burst of typing for a paste and keep the first Enter as a new line.

**Model, effort and compact.** A session's page, and **Change model or effort** / **Compact its context** in its `…` menu, change what a running session runs on. Claude Code's own `/model` and `/effort` also make the choice your default for every new session (and `/effort` reaches every open session on that model), so the dashboard does not type them: it stops that one Claude Code process and starts it again in the same terminal with `claude --resume <id> --model <m> --effort <e>`, which keeps the conversation and holds for that process only. Anything the session was running in the background stops with it. **Compact** types `/compact`, with what the summary should keep if you give it. A session that is working gets the change when it next stops. Codex is different, see below.

A Codex session takes the change from its next turn, through Codex's own server: nothing restarts and a running turn goes on as it was. The models and efforts offered are the ones Codex lists for your account. Agents can do the same for each other and for themselves with the `model_set` tool; Activity says who asked.

**Menu bar.** The icon shows `working/live` (orange while any session works, yellow when one needs you). Click it for the usage of the Claude account in use and of Codex (5-hour and weekly, with when each resets), the dashboard, **Set all goals…**, every session with its status and goal, and per session: send a message, set or change the goal, nudge it, reopen it.

## Command line

```bash
agent-agent ls                        # sessions, status, goals, unread
agent-agent goal <session> <text> [--check <command>]
agent-agent goal <session> --done | --cancel | --pause | --resume
agent-agent goal <session|all> --suggest | --auto
agent-agent send <session|all> <text> # message a session as yourself
agent-agent model <session|all> <model|default>   # which model checks goals and writes wake-ups
agent-agent wake <session> [text]     # type into its terminal now
agent-agent resume <session>          # reopen an exited session
agent-agent board                     # facts and claimed resources
agent-agent quota [claude|codex]      # how much of Claude's and Codex's limits is used
agent-agent points                    # for a session: what the other kind found in its work and it has not answered
agent-agent points answer 14,15 fixed "what changed"   # or wrong / later, and why
agent-agent resources                 # who uses what, and who waits
agent-agent rules                     # what every session follows
agent-agent rules add <text> | change <number> <text> | rm <number>
agent-agent rules check [session]     # read what it did against the rules now
agent-agent rename <session> <name>   # rename a session and its terminal tab
agent-agent rename --terminals all    # name every terminal tab after its session
agent-agent new claude|codex [folder] [--model <m>] [--effort <level>] [--name <name>] [--yolo] [-- <first message>]  # open a new session
agent-agent restart <session> [--model <m>] [--effort low|medium|high|xhigh|max]  # same conversation, new model or effort
agent-agent compact <session> [what to keep]  # type /compact (when it stops, if it is working)
agent-agent resources release <resource> [session]
agent-agent resources limit <resource> "25 MB/s" [note] | unlimit <resource>   # a cap all sessions share
agent-agent board set <key> <value> | rm <key> | release <resource>
agent-agent tasks                     # the task board, by column
agent-agent tasks add <title> | mv <id> <todo|doing|blocked|done> | done <id> | give <id> <session> | rm <id>
agent-agent backup                            # copy the database to a file now (daily by itself)
agent-agent backup restore <file>             # put one back
agent-agent digest                    # the last 24 hours
agent-agent notify                    # send a test message to Telegram
agent-agent log [session] [-n N]      # recent events
agent-agent status                    # is the supervisor up?
claude-ping <command>                 # work on a remote box; same as agent-agent ping
```

`<session>` is a name from `ls` or the start of a session ID.

## Codex

When the [Codex CLI](https://github.com/openai/codex) is installed, `install` also writes our hooks to `~/.codex/hooks.json` (Codex reads Claude Code style hooks) and registers the MCP tools with `codex mcp add`. Codex sessions then get goals, messages, the board and wake-ups like Claude Code sessions, and show as **Codex** on the dashboard. All Codex sessions share one background server; a tool call is matched to its session by the thread ID Codex sends with it (by folder with an older Codex that sends none). A `codex exec` run is listed while it runs and closed as soon as it ends.

- Codex asks once, when a Codex session next starts, whether to trust the new hooks. Sessions already open must be restarted to report in.
- Interactive Codex runs every thread in one shared background server, which also runs the hooks and MCP servers. So a Codex session's terminal is found by its folder, and its tools know who is calling by folder too: two Codex sessions in one folder can be confused.
- It is woken by typing into its terminal; with no terminal found, with `codex queue --thread <id> --message … --resume`.
- `install` sets `tool_timeout_sec = 900` under `[mcp_servers.agent-agent]` in `~/.codex/config.toml` (when it is not set), so that an `ask` from Codex can wait for its answer. Nothing else in that file is changed.
- A Claude Code session with no Codex session in its folder can still work with Codex: `ask to=codex` starts one with `codex exec`, and the other way round with `claude -p`.
- After a restart it is reopened with `codex resume <id>` (with `--dangerously-bypass-approvals-and-sandbox` if it was started with `--yolo`).
- Goal checks and wake-up planning still use Claude (`AA_JUDGE_MODEL`).

## Claude accounts

With [claude-swap](https://github.com/realiti4/claude-swap) installed, the dashboard's top bar shows the Claude account in use and its usage; its menu lists every account (5-hour, 7-day and per-model usage) and switches to one after you confirm.

**When to switch.** The supervisor looks at the accounts about once a minute and tells you, once, when the one in use is running low, and which other one to use:

- *Low* is a 5-hour or weekly limit that is 90% used (`AA_SWAP_AT`), or a 5-hour limit that will be full within 20 minutes at the present pace. A limit that resets within 10 minutes is not worth a switch and is left out. A model's own weekly limit counts only while a live session runs that model.
- The account it names is the one with the most left, counting the size of its plan; of two alike, the one whose week ends first. When none has room, it says which gets some first, and tells you again once one has.
- You are told by a notification (a click opens the accounts menu), in the menu bar, on the dashboard's top bar, and on Telegram with a **Switch** button.

Switching is always your decision: the supervisor never does it by itself, and a session that tries is refused. Sessions parked on a usage limit go on by themselves after a switch.

**Codex quota.** Codex writes its quota into its logs after every turn, so the top bar also shows Codex's 5-hour and weekly usage, as of its last turn (no cswap needed). Once the limit is reached Codex writes no percentages any more; the refused turn then counts as 100% until the reset it names. After a new login or another plan the logs are still about the old one, so Codex itself is asked, within about a minute, and every two minutes while it is at its limit; sessions that were waiting for the limit go on as soon as there is room. Codex is also asked when a log speaks of another week than the one it named: when OpenAI starts a new week early, some sessions still get the old number for a few minutes. The chip reads out each window's percent for both (on a phone, the fuller one), and its menu has a Codex section with when each window resets.

**Quota for agents.** Every session can ask for both with the tool `quota` (or `agent-agent quota` in the shell), so a rule such as "work with Codex while less than 90% of its quota is used" can be followed. Codex itself is asked, at most once a minute; Claude's numbers come from cswap. The answer covers the accounts in use on this computer and does not name them.

**Codex accounts.** Codex keeps one login. To switch between several, add the others:

```bash
agent-agent codex add                  # log in with another ChatGPT account (--device-auth: with a code, in any browser)
agent-agent codex                      # the accounts and how much of each is used
agent-agent codex switch <number|email>
agent-agent codex rm <number|email>
```

They then have a **Switch** button in the same menu. Each added account has its own Codex home, `~/.agent-agent/codex/<number>`; Codex itself is asked there who it is and how much is used, every 15 minutes. A login is never read, copied or sent: on a switch the two `auth.json` files change places, so each is in one place and Codex can go on renewing it.

- Codex's shared server holds the login in memory, so a switch restarts it. Its terminals connect again by themselves. A session that is working gets a minute to finish; one that was cut off is told to go on. From Telegram and the command line you are asked first (`--force`).
- Conversations stay where they are: every account goes on with the same ones.
- A login Codex keeps in the Keychain (`cli_auth_credentials_store = "keyring"`) cannot be switched.

## More than one machine

Install the supervisor on another machine (a GPU box, a second laptop) and point it at the same database. Its sessions then show up on your dashboard, can be messaged by name, and share the board and its claims.

```bash
# on the other machine: Linux or macOS, with claude logged in
make build            # or copy dist/agent-agent-linux-amd64 from `make dist`
./agent-agent install --dsn 'postgres://USER:PASSWORD@DB-HOST:5432/agent_agent'
```

Each supervisor looks after its own machine: it runs the hooks, the goal checks and the watchdog for the sessions there. A nudge for a session on the box, asked from your laptop's dashboard or from Telegram, is passed through the database and typed by the supervisor on the box within about 3 seconds. Telegram and the digest are handled by whichever supervisor has them configured, so there is one voice.

**On Linux** there is no menu bar app or VS Code extension. Run `claude` inside tmux: that is how sessions are typed into, and after a reboot they are reopened as detached tmux sessions (`tmux ls`). The supervisor runs as a systemd user service (`agent-agent.service`).

**The database has to be reachable from every machine.** If Postgres lives on your Mac and is only listening on a local socket (the Homebrew default), let the other machines in, over Tailscale for example:

```bash
# postgresql.conf
listen_addresses = 'localhost,100.x.y.z'        # this Mac's Tailscale address

# pg_hba.conf: Tailscale's address range, password required
host  agent_agent  agent  100.64.0.0/10  scram-sha-256

psql -d postgres -c "CREATE ROLE agent LOGIN PASSWORD '…'; GRANT ALL ON DATABASE agent_agent TO agent;"
brew services restart postgresql@16
```

While the database is unreachable (the Mac is asleep, say), the other machines' hooks do nothing and their sessions run unsupervised; they pick up again when it is back. For machines that work overnight, a Postgres on an always-on host is the better home.

## How it works

```
 Claude Code session ──hooks──▶ agent-agent hook ──HTTP──▶ ┌────────────────────┐
        ▲      │                                           │  agent-agent serve │──▶ Postgres ◀── other machines
        │      └──MCP tools──▶ agent-agent mcp ───HTTP───▶ │  (launchd/systemd) │
        │                                                  └─────────┬──────────┘
        └────── types into the terminal (VS Code extension, ─────────┘
                Terminal.app, iTerm, tmux)          dashboard · menu bar · CLI · Telegram
```

- **Hooks** (`SessionStart`, `UserPromptSubmit`, `PostToolUse`, `Notification`, `Stop`, `StopFailure`, `SessionEnd`) report every session to the supervisor. The `Stop` hook is where a goal is enforced: its answer can block the stop. `PostToolUse` and `UserPromptSubmit` are where messages are injected. If the supervisor is down, the hooks do nothing and Claude carries on. A restart takes about a second: the start and the end of a turn wait up to three for it, so none is lost.
- **The watchdog** runs every 15 seconds. It reopens sessions from before a reboot, marks dead ones, finds `claude` processes the hooks never reported, resumes sessions stuck on a network error or a usage limit, wakes idle sessions that have unread messages or an unfinished goal, frees expired claims, samples what every session is doing once a minute, and writes the daily digest.
- **Waking a session** never disturbs what you are typing. Nothing is sent while keys are being pressed in its terminal: it waits until the keyboard has been quiet for 10 seconds, or for a minute (`AA_TYPE_QUIET`) where text has to be typed into the prompt, and what is waiting goes along if you send your prompt first. Messages from other sessions and reminders of a goal then arrive through a hook that waits in the background (`agent-agent hook --wait`, an `asyncRewake` hook started at `SessionStart` and `Stop`), so the input box is not touched. Claude Code marks such a wake-up as not being user input, so what you send yourself (dashboard, Telegram) is still typed; a draft left in the input box is put aside first (Ctrl+S) and comes back once the text is sent. Codex sessions have no such hook and no such key: they are typed into once the keyboard is quiet. `claude -p` and SDK runs get no waiting hook. A session that is woken for its messages and does not react is tried again after 2 and 10 minutes; then it is left alone and you are told, once.
- **Typing into a session** is only done when it is idle at its prompt. In VS Code this goes through the extension (job files in `~/.agent-agent/send` and `~/.agent-agent/pending`); Terminal.app and iTerm are driven with AppleScript, tmux with `send-keys`.
- **New agent** on the Sessions page opens a Claude Code or Codex session in a folder you choose, on the model and effort you choose, with a name and a first message if you like. It opens where `AA_TARGET` says (Settings: VS Code, Terminal or tmux). The models and efforts of Codex are the ones it lists for your account. Without a first message a Codex session is told to say it is ready, because Codex joins only at its first prompt. In a folder that is new to it, the agent first asks in its terminal whether you trust it. Only you can start one; a session that needs help uses `ask`.
- **Terminal tabs** are renamed only when you ask: when you rename a session (untick the box in the dialog to leave its tab alone), and for every live session with **Name terminals** on the Sessions page or `agent-agent rename --terminals all`. VS Code can only rename the active terminal, so the extension (2.1 or later: reload VS Code windows after installing) shows the terminal for a moment, names it and puts back the one that was showing (jobs in `~/.agent-agent/title`). tmux renames the window, Terminal.app sets the tab's custom title, iTerm the session name.
- **Mac notifications** are posted by the menu bar app, so they carry Agent-Agent's name and icon, and a click opens the session's page. macOS asks once whether Agent-Agent may show notifications; until you allow it they fall back to `osascript`, which shows Script Editor's icon.
- **Postgres** tables: `sessions`, `goals`, `messages`, `events`, `board`, `locks`, `samples`, `usage_samples`, `token_samples`, `gpu_samples`, `task_moves`, `rule_verdicts`, `partners`, `notifications`, `digests`, `machines`, `commands`, `rules`, `rule_checks`, `points`, `point_tests`, `pair_reads`.

### After a restart

Sessions are reopened folder by folder, in each folder Claude Code first and then Codex.

Sessions recorded during a previous boot are reopened once the network is up: `claude --resume <id> [--permission-mode <mode>]` in the original folder, with a prompt to continue if the session was mid-turn. Sessions you closed yourself (`/exit`, Ctrl+D, `/clear`) are never reopened. A session is never opened twice. Goals, unread messages and claims are still there, because they never lived in the session.

## Settings

Stored in `~/.agent-agent/env` on each machine, editable from the dashboard, the menu bar or by hand. Changes apply within 15 seconds, no restart.

| Key | Default | Meaning |
| --- | --- | --- |
| `AA_DSN` | local socket, db `agent_agent` | Postgres connection string |
| `AA_ADDR` | `127.0.0.1:7717` | where the supervisor listens; `0.0.0.0:7717` opens it to paired devices (see *On your phone*) |
| `AA_MACHINE` | the hostname | this machine's name on the dashboard |
| `AA_JUDGE` | `claude` | `none` = no model check; a session is pushed until it calls `goal_done` or its check passes |
| `AA_JUDGE_MODEL` | `haiku` | the model that checks goals and writes wake-ups: `haiku`, `sonnet`, `opus`, `fable` or a full model id. A session can have its own |
| `AA_INFER_MODEL` | `sonnet` | model alias for proposing a goal from a session's history, and for **Write it with Claude** in the Send dialog |
| `AA_BACKUP_AT` | `12:00` | when the database is backed up; empty = never. See *Backup* |
| `AA_BACKUP_DIR` | | a folder for a second copy of each backup |
| `AA_BACKUP_KEEP` | `14` | how many backups are kept in each place |
| `AA_MEM_LIMIT` | `6` | GB one program started by an agent may take when memory runs short (macOS); `0` = no limit |
| `AA_CODEX_TRIM` | `1` | keep Codex's logs small: take repeated sound and pictures out. See *Storage* |
| `AA_CODEX_KEEP` | `30` | delete Codex conversations untouched for this many days; `0` = never |
| `AA_CHECK_TIMEOUT` | `2m` | how long a goal's check command may run |
| `AA_MAX_NUDGES` | `25` | nudges per goal before it is stalled |
| `AA_MAX_WAKES` | `12` | wake-ups in a row that the session never picks up |
| `AA_RULE_CHECK` | `3h` | read what a session did against the rules at most this often, after it stops; `0`: only when asked |
| `AA_PAIR_READ` | `1h` | read what a Claude Code and a Codex session wrote to each other at most this often; `0`: only when asked |
| `AA_POINT_ASK` | `2h` | put to Claude Code what Codex found in its work and it did not answer for this long; `0`: never |
| `AA_SWAP_AT` | `90` | the Claude or Codex account in use is low once its 5-hour or weekly limit is this full, in percent |
| `AA_TYPE_QUIET` | `1m` | no key pressed in a session's terminal for this long: nobody is typing there, so text may be typed into it. A Claude Code session that is woken without typing waits 10 seconds at most |
| `AA_IDLE_WAKE` | `15m` | idle this long with a goal and unchecked, then looked at and woken |
| `AA_SMART_WAKE` | `1` | work out from the session when to wake it and what to say; `0` = the goal text at fixed intervals |
| `AA_WAKE_MAX` | `2h` | longest a waiting session is left before it is looked at again |
| `AA_RECHECK` | `10m` | how long a "waiting on a job" session is left alone when nothing says how long the job takes |
| `AA_RESTORE` | `1` | reopen sessions after a restart |
| `AA_TARGET` | `terminal` (`tmux` on Linux) | `vscode`, `terminal` or `tmux` |
| `AA_VSCODE_WORKSPACE` | | workspace to open before restoring |
| `AA_AUTO_RESUME` | `1` | resume sessions that stopped on a network error or a usage limit |
| `AA_RESUME_TEXT` | `update` | what is typed to resume them |
| `AA_DIGEST_AT` | `08:00` | when the daily digest is written; empty = never |
| `AA_TELEGRAM_TOKEN` | | bot token; empty = Telegram off |
| `AA_TELEGRAM_CHAT` | | the paired chat, set by pairing |
| `AA_TELEGRAM_MODEL` | `sonnet` | the model you talk to in the chat |
| `AA_TELEGRAM_NOTIFY` | all | which of `blocked,stalled,done,permission,limited,swap,dead,digest` are sent |

### Backup

Once a day the supervisor beside the database writes all of it to one file in `~/.agent-agent/backups` (`pg_dump`, a few MB), reads the file back to see that it is whole, and removes the oldest beyond `AA_BACKUP_KEEP`. A computer that slept through the hour makes up for it when it wakes. **Settings → Backup** shows the last one, makes one now, and sets a folder for a second copy: iCloud Drive, Google Drive, Dropbox and OneDrive are offered when their Mac app is installed, and any other folder can be typed in. macOS may ask once whether `agent-agent` may use it.

The file holds the text of messages and goals and is not encrypted, so the second copy is off until you choose a place. Not in it: `~/.agent-agent/env` with your settings and tokens, and the conversations of Claude Code and Codex.

**Restore**, in the same place or `agent-agent backup restore <file>`, puts everything back as it was: all of it, or on an error nothing. How things are now is backed up first; what is written in the few seconds between that copy and the restore is in neither. Paired phones and current claims stay as they are now. Running sessions stay as they are; one that started after the backup gets a new number at its next step. Sessions that were open at the time of the backup are not reopened, and messages from then are not delivered again. Only you can restore, not a session.

**On a new computer:** install Agent-Agent, let the cloud app sync, and choose the backup under Restore.

### GPU boxes

`~/.agent-agent/boxes.json` lists the GPU boxes whose GPUs the supervisor can look at. Changes apply within 15 seconds.

```json
[
  { "name": "lab-node4", "aka": ["node-4"], "ssh": ["-p", "825", "-i", "/Users/me/.ssh/lab", "me@203.0.113.7"] }
]
```

- `name` is the box's one name. A claim under any name in `aka`, with or without `gpu-` in front, is filed under it, so `node-4:2` and `gpu-lab-node4:2` clash. Claims already made are renamed.
- `ssh` is what goes after `ssh` to reach it (key login, no password). Leave it out to give the box its names only.
- A box is read when somebody opens the Resources page, asks for `resources` or claims a GPU on it, and at most once a minute. It runs `nvidia-smi` and `ps` there, changes nothing, and needs no root. Of each command line only the program's and the model's name are kept.

## Limits

- It never answers a permission prompt. A session waiting on one is shown as **needs permission**, and you are told after two minutes.
- The dashboard listens on `127.0.0.1` only and rejects requests from other origins. It can type into your terminals, so keep it there.
- The Telegram bot answers one chat only, the one you paired. Anyone who has your bot token can read what the bot is sent, so treat it like a password.
- A check command is run by the supervisor with your permissions, exactly as written. Only set ones you would run yourself.
- The goal check costs one small model call per stop of a session that has a goal. Proposing goals from history costs one `sonnet` call per session.
- Metrics start when you install this version: activity is sampled from then on, not reconstructed. How full the accounts were is written down every five minutes from then on too, for the account in use on that machine, and kept for 35 days.
- With FileVault on you still have to log in after a reboot. Restore runs at login.
- Restored sessions open as separate terminals or windows. Old tabs, splits and positions are not kept.

## Uninstall

```bash
./uninstall.sh
```

Removes the launchd agents (or the systemd service), the hooks, the MCP server, the VS Code extension and the menu bar app. Keeps `~/.agent-agent` and the database.

## Development

```bash
make build    # ./agent-agent
make test     # go vet + go test
make dist     # macOS and Linux binaries in dist/
make ping     # claude-ping by itself for Linux, to copy to a box
PGPORT=5434 python3 scripts/integration_test.py ./agent-agent   # two supervisors, one scratch database, a stand-in Telegram
PGPORT=5434 python3 scripts/accounts_test.py ./agent-agent      # low accounts, and switching Claude and Codex, with stand-ins for both
PGPORT=5434 python3 scripts/telegram_test.py ./agent-agent      # talking in Telegram, and who a message goes to
PGPORT=5434 python3 scripts/trim_test.py ./agent-agent          # Codex's logs kept small, old conversations deleted
PGPORT=5434 python3 scripts/memory_test.py ./agent-agent        # the memory guard, on programs of 300 MB (macOS)
PGPORT=5434 python3 scripts/browser_test.py ./agent-agent       # clicks the dashboard's buttons in headless Chrome (needs node)
AA_ADDR=127.0.0.1:7799 AA_DSN='postgres:///agent_agent_dev?host=/tmp' ./agent-agent serve
```

| File | What is in it |
| --- | --- |
| `server.go` | hook handling: registering sessions, goal enforcement on `Stop`, message injection |
| `judge.go`, `check.go` | the done / continue / waiting / needs-you decision; check commands and going-in-circles detection |
| `infer.go`, `draft.go` | proposing a goal from a session's transcript; writing out a message from a note |
| `codex.go` | Codex sessions: finding their terminal, reading rollouts, `codex queue`, installing hooks and MCP |
| `cswap.go` | Claude accounts through claude-swap |
| `codexacct.go` | Codex accounts: adding, reading, switching |
| `swap.go` | when the account in use runs low, and which one to use instead |
| `quota.go` | the `quota` tool, and which reading of Codex's to believe |
| `codexquota.go` | Codex's quota, read from its rollouts |
| `folder.go` | sessions in the same folder: who is there, their goals, files both changed |
| `watchdog.go` | the 15-second sweep and waking idle sessions |
| `startagent.go` | opens a new session, from the dashboard or `agent-agent new` |
| `codexset.go` | changes the model and effort of an open Codex conversation |
| `storage.go` | what Claude and Codex leave on disk, and clearing it |
| `memguard.go` | pauses, then ends, a program of an agent that takes all the memory |
| `trim.go` | keeping Codex's logs small, and deleting its old conversations |
| `asks.go` | a session that stops to ask what a rule already answers |
| `rulecheck.go` | who follows the rules, from what each session did |
| `pairs.go` | what Claude Code and Codex found in each other's work |
| `friction.go` | points without an answer, and where the two got in each other's way |
| `direct.go` | `ask`: a question answered in the asker's turn, and partners without a terminal |
| `history.go` | tokens, context size, GPU use, card moves and rule verdicts over time |
| `sprint.go` | the Board's reports: the recorded card moves as a sprint |
| `wakeup.go` | the hook that waits to wake its session, and keeping off a terminal somebody types in |
| `restore.go`, `stall.go` | reboot restore, process scan, network-error and usage-limit resume |
| `board.go`, `tasks.go`, `resources.go` | shared facts, the task kanban, resource claims and the line for them |
| `rules.go` | what every session has to follow, and who has read it |
| `limits.go` | caps on speed and requests, and who uses how much of them |
| `gpus.go` | GPU boxes: one name each, and what `nvidia-smi` says runs on them |
| `ping/`, `cmd/claude-ping` | claude-ping: remote boxes over one lasting SSH connection; the second is the binary by itself |
| `telegram.go`, `telegram_chat.go`, `telegram_route.go`, `telegram_talk.go`, `digest.go` | the bot, notifications, the daily digest |
| `machines.go`, `linux.go` | several supervisors on one database; Linux install and tmux |
| `metrics.go`, `insight.go`, `timeline.go`, `views.go`, `api.go` | the dashboard API and the embedded pages |
| `ops.go`, `client.go` | the operations behind the MCP tools, CLI, dashboard, menu bar and Telegram |
| `store.go` | Postgres schema and queries |
| `install.go` | installer, launchd, extension packaging, menu bar build |
| `redesign/` | the dashboard: mockups from disk, the real thing when served |
| `vscode-extension/`, `menubar/` | embedded into the binary and installed by it |
