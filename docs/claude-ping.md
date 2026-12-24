# claude-ping

Work on a remote box over **one SSH connection that stays open**. Installed with agent-agent as the command `claude-ping` (the same binary; `agent-agent ping` does the same). It needs `ssh` and, for `sync`, `rsync`.

Agents working over plain SSH get stuck in two ways: `tail -f` never returns, and a new connection for every command fails on the first network blip. claude-ping keeps one connection open in the background, opens it again when it drops, and every command returns at once. Long jobs run on the box in tmux, so they survive your laptop sleeping or restarting.

agent-agent tells every session to use it when the session starts, and reminds one that uses plain `ssh` (at most every half hour).

## Which box

```bash
PING_HOST=lab1 claude-ping exec "nvidia-smi"      # a name from ~/.ssh/config, or an address
claude-ping exec "nvidia-smi"                     # the box in ./claude-ping.json
CLAUDE_PING_CONFIG=claude-ping-lab2.json claude-ping exec "nvidia-smi"
```

Start from [claude-ping.example.json](../ping/claude-ping.example.json). Every field can also come from the environment (`PING_HOST`, `PING_PORT`, `PING_USER`, `PING_KEY`, `PING_REMOTE_DIR`, …), which wins over the file. A user, port or key you do not set is left to `~/.ssh/config`. Keep your own `claude-ping.json` out of git: it says where your machines are.

## Everyday

```bash
claude-ping exec "<command>"      # run it; exits with its exit code. Retried only when the connection fails
claude-ping logs 200              # the end of the log
claude-ping gpu                   # nvidia-smi in one line per GPU
claude-ping sync                  # rsync local_dir to remote_dir. DELETES remote files that are not local
claude-ping env-sync              # copy the variables in secret_keys (from the environment or .env) to the box, mode 600
claude-ping proxy 8000 9000:6006  # local ports to the box's ports; proxy-stop ends them
claude-ping down                  # close the connection. Every session on this box shares it
```

## Long jobs

```bash
claude-ping run --session train "bash train.sh"   # a plain command: no nohup, no &, no redirect
claude-ping session --session train               # alive? exit code? last lines
claude-ping watch --session train                 # ends when the job does
claude-ping stop --session train                  # ends the job
claude-ping sessions                              # everything in tmux on the box
```

An agent runs `watch` in the background: when it exits, the agent is woken with the result. It can be started again at any time, also after the job has finished, because the exit code is kept on the box in `<run_dir>/<session>.done`. It can also wait for `--done-file`, `--log-contains` or `--no-proc` (all given conditions must hold), with `--interval` and `--timeout`.

`follow`, `shell` and `attach` are for people. They do not return, so agents must not use them.

## Without SSH

`claude-ping monitor` reads a run's metrics from WandB and the age of files on Hugging Face, from your computer (`monitor` in the config; `WANDB_API_KEY` and `HF_TOKEN` from the environment or `.env`).

`claude-ping heartbeat` runs on the box and writes `status.json` (GPU, newest checkpoint, last log line, disk) every 30 seconds, for `claude-ping status` to read. `make ping` builds a small Linux binary to copy there:

```bash
LOG_DIR=/work/out TRAIN_LOG=/work/train.log PROC_MATCH=train.py ./claude-ping-linux-amd64 heartbeat
```

`claude-ping help` lists every command.
