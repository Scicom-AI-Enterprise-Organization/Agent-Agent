// Agent-Agent's hands inside VS Code. The supervisor daemon cannot reach an integrated
// terminal from outside, so it leaves small job files here and every VS Code window polls:
//   ~/.agent-agent/pending/<session>.json  -> open an integrated terminal and run the launcher
//   ~/.agent-agent/send/<pid>-<n>.json     -> type text + Return into the terminal running that pid,
//   ~/.agent-agent/title/<pid>-<n>.json    -> give the tab of the terminal running that pid a name
const vscode = require('vscode');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');

const HOME = path.join(os.homedir(), '.agent-agent');
const PENDING = path.join(HOME, 'pending');
const SEND = path.join(HOME, 'send');
const TITLE = path.join(HOME, 'title');

function shq(s) { return "'" + s.replace(/'/g, "'\\''") + "'"; }

function drain() {
  let files;
  try { files = fs.readdirSync(PENDING).filter(f => f.endsWith('.json')).sort(); } catch { return; }
  for (const f of files) {
    const src = path.join(PENDING, f);
    const claimed = src + '.' + process.pid + '.claimed';
    try { fs.renameSync(src, claimed); } catch { continue; } // another window took it
    try {
      const job = JSON.parse(fs.readFileSync(claimed, 'utf8'));
      const cwd = fs.existsSync(job.cwd) ? job.cwd : os.homedir();
      const term = vscode.window.createTerminal({ name: job.name || 'claude', cwd });
      term.show(true);
      term.sendText(job.command ? job.command : shq(job.launcher));
    } catch (e) {
      console.error('agent-agent:', e);
    } finally {
      try { fs.unlinkSync(claimed); } catch {}
    }
  }
}

// pid plus its parents, up to launchd
function ancestors(pid) {
  const out = [];
  for (let p = pid, i = 0; p > 1 && i < 10; i++) {
    out.push(p);
    try { p = parseInt(execFileSync('ps', ['-o', 'ppid=', '-p', String(p)]).toString().trim(), 10); }
    catch { break; }
  }
  return out;
}

// VS Code can only rename the active terminal: make this one active for a moment, name it, and
// put back the one that was active (without taking the keyboard from wherever it is).
async function rename(term, name) {
  const before = vscode.window.activeTerminal;
  if (before !== term) {
    term.show(true);
    await new Promise((r) => setTimeout(r, 80));
  }
  await vscode.commands.executeCommand('workbench.action.terminal.renameWithArg', { name });
  if (before && before !== term) before.show(true);
}

// Every window polls; only the window that owns the terminal claims the job.
let sending = false;
async function drainSend() {
  if (sending) return;
  sending = true;
  try {
    let files = [];
    for (const dir of [SEND, TITLE]) {
      try { files.push(...fs.readdirSync(dir).filter(f => f.endsWith('.json')).map(f => path.join(dir, f))); } catch {}
    }
    for (const src of files) {
      let job;
      try { job = JSON.parse(fs.readFileSync(src, 'utf8')); } catch { continue; }
      if (Date.now() / 1000 - (job.ts || 0) > 60) { try { fs.unlinkSync(src); } catch {} continue; }
      if (!job.title && typeof job.text !== 'string') { try { fs.unlinkSync(src); } catch {} continue; }
      const chain = ancestors(job.pid);
      let term;
      for (const t of vscode.window.terminals) {
        const tp = await t.processId;
        if (tp && chain.includes(tp)) { term = t; break; }
      }
      if (!term) continue; // not ours, another window may own it
      const claimed = src + '.' + process.pid + '.claimed';
      try { fs.renameSync(src, claimed); } catch { continue; }
      if (job.title) {
        try { await rename(term, job.title); } catch (e) { console.error('agent-agent rename:', e); }
      } else {
        term.sendText(job.text, false);
        setTimeout(() => term.sendText('\r', false), 150); // separate Return so it submits, not pastes
      }
      try { fs.unlinkSync(claimed); } catch {}
    }
  } finally {
    sending = false;
  }
}

function activate(context) {
  drain();
  drainSend();
  const timer = setInterval(() => { drain(); drainSend(); }, 1500);
  context.subscriptions.push({ dispose: () => clearInterval(timer) });
  context.subscriptions.push(vscode.commands.registerCommand('agentAgent.check', drain));
  context.subscriptions.push(vscode.commands.registerCommand('agentAgent.dashboard', () => {
    let addr = '127.0.0.1:7717';
    try {
      const m = fs.readFileSync(path.join(HOME, 'env'), 'utf8').match(/^AA_ADDR=(.+)$/m);
      if (m) addr = m[1].trim().replace(/^(0\.0\.0\.0|\[::\])?:/, '127.0.0.1:'); // listening on every interface: still reached locally
    } catch {}
    vscode.env.openExternal(vscode.Uri.parse('http://' + addr + '/'));
  }));
}

function deactivate() {}
module.exports = { activate, deactivate };
