/* The Sessions page as a map: a tile per session, for looking after dozens at once.
   Sessions sit in lanes by what they need from you (needs you, working, waiting, quiet), and colour
   is kept for the ones that need you. A tile says what the session is doing now, for how long, and
   how its last three hours went; a click opens the rest at the side. */
(function () {
  const { $, esc, icon, rel, home, sessionPill, goalPill, latestLine, sessionMenu, paused, canPause } = UI;
  const alive = (s) => s.status !== "dead" && s.status !== "ended";
  const base = (p) => String(p || "").split("/").filter(Boolean).pop() || "~";
  const LANES = [
    ["needs", "Needs you", "blocked, or at a permission prompt"],
    ["working", "Working", ""],
    ["waiting", "Waiting", "for a job or a usage limit; a clock time is when it goes on"],
    ["quiet", "Quiet", "nothing left to do, or no goal"],
    ["gone", "Exited", ""],
  ];
  function lane(s) {
    if (!alive(s)) return "gone";
    if (UI.needsYou({ sessions: [s] }).length) return "needs";
    if (s.limited_until) return "waiting";
    if (s.status === "busy" || s.status === "restoring") return "working";
    return s.goal ? "waiting" : "quiet";
  }

  /* what /api/state does not carry: the last three hours, since when, and what it is doing */
  let pulse = { sessions: {}, step: 300, until: null }, asked = 0;
  function loadPulse() {
    if (!window.AA || !AA.pulse || Date.now() - asked < 12000) return;
    asked = Date.now();
    AA.pulse().then((p) => { const first = !pulse.until; pulse = p; if (first) document.dispatchEvent(new CustomEvent("aa-changed")); }).catch(() => {});
  }
  const pulseOf = (s) => pulse.sessions[s.id] || {};
  const doing = (s) => pulseOf(s).doing || "";

  const span = (ms) => { const m = Math.max(0, Math.round(ms / 60000)); return m < 1 ? "<1m" : m < 60 ? m + "m" : m < 2880 ? Math.floor(m / 60) + "h" : Math.floor(m / 1440) + "d"; };
  const hhmm = (iso) => new Date(iso).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  // how long it has been in the state it is in: [short, the sentence behind it]
  function held(s) {
    if (!alive(s)) return [span(Date.now() - new Date(s.last_seen)), "Last seen " + rel(s.last_seen)];
    if (s.limited_until) return [hhmm(s.limited_until), UI.limitOf(s)[0] + " until " + hhmm(s.limited_until)];
    if (s.status === "busy") {
      const p = pulseOf(s);
      return p.since ? [span(Date.now() - new Date(p.since)), "Working since " + hhmm(p.since)] : p.bar ? ["3h+", "Working for more than three hours"] : ["", ""];
    }
    if (s.goal && s.goal.recheck_at && new Date(s.goal.recheck_at) > Date.now()) return [hhmm(s.goal.recheck_at), "Looked at again at " + hhmm(s.goal.recheck_at)];
    const at = s.idle_since || s.last_seen;
    return [span(Date.now() - new Date(at)), "Since " + hhmm(at)];
  }
  // one line on what it is doing, or why it is not
  function line(s) {
    const l = lane(s), g = s.goal || s.last_goal, last = latestLine(s);
    if (l === "needs") return s.status === "waiting" ? "At a permission prompt in its terminal" : ((g && g.note) || "").trim().split("\n").pop() || "Its goal is blocked";
    if (l === "working") return doing(s) || (last && last.text) || (g && g.text) || "Working";
    if (l === "waiting") return s.limited_until ? UI.limitOf(s)[0] + "; it is resumed by itself" : (last && last.text) || (g && g.text) || "";
    if (g && g.status !== "replaced" && g.status !== "cancelled") return ({ done: "Done: ", paused: "Paused: ", stalled: "Stalled: " }[g.status] || "") + g.text;
    return doing(s) || "No goal";
  }

  const strip = (bar, cls) => `<svg class="fl-strip ${cls || ""}" viewBox="0 0 36 10" preserveAspectRatio="none" aria-hidden="true">${[...(bar || "")].map((c, i) => {
    if (c === ".") return "";
    const h = c === "h" ? 10 : c === "0" ? 1.2 : 2 + (+c / 9) * 8;
    return `<rect class="${c === "h" ? "h" : c === "0" ? "z" : "w"}" x="${i + 0.1}" y="${10 - h}" width=".8" height="${h}"/>`;
  }).join("")}</svg>`;

  const STATE_WORD = { needs: "Needs you", working: "Working", waiting: "Waiting", quiet: "Quiet", gone: "Exited" };
  const mark = (l) => `<i class="fl-dot ${l}">${l === "needs" ? icon("hand") : ""}</i>`;
  function tile(s, opt) {
    const l = lane(s), [t, why] = held(s), text = line(s), p = pulseOf(s), small = l === "quiet" || l === "gone";
    const unread = s.unread ? `<span class="fl-un" title="${s.unread} unread message${s.unread > 1 ? "s" : ""}">${s.unread}</span>` : "";
    return `<a class="fl-t ${l}${small ? " sm" : ""}" href="session.html?id=${esc(s.id)}" data-peek="${esc(s.id)}" title="${esc(s.name + " · " + home(s.cwd) + "\n" + text)}">
      <span class="fl-h">${opt.byFolder || small ? mark(l) : ""}<b>${esc(s.name)}</b>${s.lead ? `<span class="fl-lead" title="Leads its folder: gives out the work">${icon("flag")}</span>` : ""}${unread}<time title="${esc(why)}">${t}</time></span>
      <span class="fl-x">${esc(text)}</span>
      ${small ? "" : `<span class="fl-f">${strip(p.bar)}<span class="fl-d">${opt.byFolder ? STATE_WORD[l] : esc(base(s.cwd))}</span></span>`}
    </a>`;
  }

  // Tiles keep their place: by number, so a refresh never shuffles them. Quiet ones: the latest to stop first.
  const byNum = (a, b) => (a.num || 0) - (b.num || 0);
  const byStop = (a, b) => new Date(b.idle_since || b.last_seen) - new Date(a.idle_since || a.last_seen);
  const longest = (a, b) => new Date(a.idle_since || a.last_seen) - new Date(b.idle_since || b.last_seen);

  function put(el, html) { // leave the page alone when nothing changed: no flicker, and focus stays
    if (el._html === html) return;
    const f = document.activeElement && el.contains(document.activeElement) && document.activeElement.dataset.peek;
    const at = [...el.querySelectorAll("[data-scroll]")].map((x) => [x.dataset.scroll, x.scrollTop]);
    el.innerHTML = el._html = html;
    el.style.setProperty("--beat", -(performance.now() % 2400) + "ms"); // the pulse goes on where it was
    at.forEach(([k, y]) => { const x = el.querySelector(`[data-scroll="${k}"]`); if (x) x.scrollTop = y; });
    if (f) el.querySelector(`[data-peek="${CSS.escape(f)}"]`)?.focus({ preventScroll: true });
  }

  // Codex tells nobody about a terminal until someone types in it, so these have no name or goal yet
  const PEND = "Codex, waiting for you to type", pendTip = (p) => `${PEND} in it (${home(p.cwd)}, opened ${rel(p.started)}). It gets its name, goal and messages then.`;
  const pendTile = (p, where) => `<div class="fl-t sm new" title="${esc(pendTip(p))}"><span class="fl-h">${mark("new")}<b>Codex</b><time>${span(Date.now() - new Date(p.started))}</time></span><span class="fl-x">Type in it to start${where === true ? " · " + esc(base(p.cwd)) : ""}</span></div>`;

  function map(el, rows, opt) {
    loadPulse();
    const list = rows.filter((s) => lane(s) !== "needs" || opt.byFolder);
    let html = "";
    if (opt.byFolder) {
      const cols = Math.max(1, Math.floor((el.clientWidth + 8) / (innerWidth <= 720 ? 170 : 194))), dirs = {};
      list.forEach((s) => (dirs[s.cwd] = dirs[s.cwd] || []).push(s));
      const fresh = {};
      opt.pending.forEach((p) => { dirs[p.cwd] = dirs[p.cwd] || []; (fresh[p.cwd] = fresh[p.cwd] || []).push(p); });
      const order = Object.entries(dirs).sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0]));
      html = `<div class="fl-folders" style="--cols:${cols}">${order.map(([d, ss]) => {
        const add = fresh[d] || [], n = Math.min(cols, ss.length + add.length), w = ss.filter((s) => lane(s) === "working").length;
        return `<section class="fl-box" style="--n:${n}"><h2 title="${esc(d)}">${icon("folder")}<span>${esc(base(d))}</span><small>${ss.length > 1 ? `${ss.length} sessions${w ? ` · ${w} working` : ""}` : ""}</small></h2><div class="fl-grid">${ss.sort(byNum).map((s) => tile(s, opt)).join("")}${add.map((p) => pendTile(p)).join("")}</div></section>`;
      }).join("")}</div>`;
    } else {
      html = LANES.slice(1).map(([key, name, hint]) => {
        const ss = list.filter((s) => lane(s) === key).sort(key === "quiet" || key === "gone" ? byStop : byNum);
        return ss.length ? `<section class="fl-lane"><h2>${mark(key)}${name}<b>${ss.length}</b><small>${hint}</small></h2><div class="fl-grid${key === "quiet" || key === "gone" ? " sm" : ""}">${ss.map((s) => tile(s, opt)).join("")}</div></section>` : "";
      }).join("");
      if (opt.pending.length) html += `<section class="fl-lane"><h2>${mark("new")}Not started<b>${opt.pending.length}</b></h2><div class="fl-grid sm">${opt.pending.map((p) => pendTile(p, true)).join("")}</div></section>`;
    }
    html += pendLine(opt.pending);
    put(el, html || (rows.length ? "" : opt.empty));
  }
  const pendLine = (list) => !list.length ? "" : `<p class="fl-pend">${icon("code")}<span><b>${list.length} Codex terminal${list.length > 1 ? "s wait" : " waits"} for you to type:</b> ${list.map((p) => `<span title="${esc(pendTip(p))}">${esc(base(p.cwd))} ${UI.startBtn(p)}</span>`).join(", ")}. Codex says nothing about a terminal until then, so ${list.length > 1 ? "they have" : "it has"} no name, goal or messages yet.</span></p>`;

  // The bar over the page: how the fleet divides, and the filter.
  function bar(el, parts, on) {
    const all = parts.reduce((a, p) => a + p.n, 0);
    const key = { "needs-you": "needs" };
    el.hidden = !all;
    put(el, parts.map((p) => `<button data-f="${p.key}" class="${key[p.key] || p.key}${p.n ? "" : " none"}" style="flex-grow:${p.n || 0}" aria-pressed="${on === p.key}" title="${on === p.key ? "Show all live sessions again" : "Show only these"}"><i></i><span><b>${p.n}</b> ${p.label}</span></button>`).join(""));
  }

  // What cannot go on without you, longest waiting first, each with the way out beside it.
  function needs(el, rows) {
    put(el, rows.length ? `<section class="fl-lane fl-needs"><h2>${mark("needs")}Needs you<b>${rows.length}</b><small>the longest wait first</small></h2><div class="fl-cards">${rows.sort(longest).map((s) => {
      const perm = s.status === "waiting";
      return `<div class="fl-card" data-peek="${esc(s.id)}"><div class="fl-h"><a href="session.html?id=${esc(s.id)}" data-peek="${esc(s.id)}"><b>${esc(s.name)}</b></a><time title="${esc(held(s)[1])}">${held(s)[0]}</time></div>
        <p title="${esc(line(s))}">${esc(line(s))}</p>
        <div class="fl-a">${perm ? `<span class="hint">Approve or deny it in its terminal</span>` : `<button class="btn sm" data-act="send" data-id="${esc(s.id)}">${icon("send")}Answer it</button>`}<a class="btn sm ghost" href="session.html?id=${esc(s.id)}">Open session</a></div></div>`;
    }).join("")}</div></section>` : "");
  }

  /* ── the side panel ── */
  let open = null;
  const kv = (k, v) => (v ? `<div><dt>${k}</dt><dd>${v}</dd></div>` : "");
  function peek(id) {
    const el = $("#peek"), st = UI.state();
    if (id !== undefined) { open = id; if (id) loadPulse(); }
    const s = open && st && st.sessions.find((x) => x.id === open);
    document.querySelectorAll("[data-peek].on").forEach((x) => x.classList.remove("on"));
    if (!s) { open = null; el.hidden = true; el._html = ""; return; }
    const g = s.goal || (s.last_goal && s.last_goal.status !== "replaced" ? s.last_goal : null), p = pulseOf(s), last = latestLine(s), l = lane(s);
    const talk = st.messages.filter((m) => m.from_id === s.id || m.to_id === s.id).slice(0, 4);
    const mates = st.sessions.filter((x) => x.id !== s.id && alive(x) && x.cwd === s.cwd);
    const top = el.scrollTop, fresh = el.hidden;
    const html = `<div class="pk-h"><div class="grow"><span class="nm">${UI.numTag(s)}<h2>${esc(s.name)}</h2></span><span class="mono pk-p" title="${esc(s.cwd)}">${esc(home(s.cwd))}</span></div>
        <div class="pop-anchor"><button class="btn sm icon-only ghost" data-menu-toggle aria-label="Actions">${icon("ellipsis")}</button>${sessionMenu(s)}</div>
        <button class="btn sm icon-only ghost" data-peek-close aria-label="Close" title="Close (Esc)">${icon("x")}</button></div>
      <div class="pk-s">${sessionPill(s)}<span class="muted">${esc(held(s)[1])}</span></div>
      <div class="pk-a">${alive(s) ? `<button class="btn sm primary" data-act="send" data-id="${esc(s.id)}">${icon("send")}Message</button>` : `<button class="btn sm primary" data-act="resume" data-id="${esc(s.id)}">${icon("play")}Reopen</button>`}<a class="btn sm" href="session.html?id=${esc(s.id)}">Open session</a><button class="btn sm ghost" data-act="goal" data-id="${esc(s.id)}">${icon("target")}${s.goal ? "Change goal" : "Set a goal"}</button></div>
      ${p.doing ? `<h3>${l === "working" ? "Right now" : "Last thing it did"}</h3><p>${esc(p.doing)}</p>` : ""}
      ${p.bar ? `<h3>Last three hours</h3>${strip(p.bar, "lg")}<div class="pk-ax"><span>${hhmm(pulse.from)}</span><span>${hhmm(pulse.until)}</span></div>` : ""}
      ${g ? `<h3>Goal</h3><p class="pk-g">${esc(g.text)}</p><div class="pk-m">${goalPill(g)}${s.goal ? `<span class="muted num">${g.nudges}/${g.max_nudges} nudges</span>` : ""}${paused(s) ? `<button class="gbtn go" data-act="unpause" data-id="${esc(s.id)}">${icon("play")}Resume</button>` : canPause(s) ? `<button class="gbtn" data-act="pause" data-id="${esc(s.id)}">${icon("pause")}Pause</button>` : ""}</div>${last ? `<p class="pk-l">${last.lead ? `<b>${esc(last.lead)}</b> ` : ""}${esc(last.text)} <time>${rel(last.at)}</time></p>` : ""}` : ""}
      ${talk.length ? `<h3>Messages</h3><ul class="pk-t">${talk.map((m) => `<li><span><b>${esc(m.from_id === s.id ? "to " + m.to : "from " + (m.from === "user" ? "you" : m.from))}</b><time>${rel(m.created_at)}</time></span><p title="${esc(m.body)}">${esc(m.body)}</p></li>`).join("")}</ul>` : ""}
      <dl>${kv("Model", esc([UI.modelName(s.model), s.effort].filter(Boolean).join(" · ")))}${kv("Context", p.ctx ? Math.round(p.ctx / 1000) + "k tokens" : "")}${kv("Agent", (s.agent === "codex" ? "Codex" : "Claude Code") + (s.lead ? ", leads this folder" : ""))}${kv("Machine", (st.machines || []).length > 1 ? esc(s.machine) : "")}${kv("Same folder", mates.map((x) => `<a href="session.html?id=${esc(x.id)}" data-peek="${esc(x.id)}">${esc(x.name)}</a>`).join(", "))}</dl>`;
    put(el, html);
    el.hidden = false;
    el.scrollTop = fresh || id !== undefined ? 0 : top;
    document.querySelectorAll(`.page [data-peek="${CSS.escape(open)}"]`).forEach((x) => x.classList.add("on"));
  }
  document.addEventListener("click", (e) => {
    if (e.target.closest("[data-peek-close]")) return peek(null);
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.target.closest("[data-act], .btn, .menu, .scrim")) return; // a new tab, or a button of its own
    const t = e.target.closest("[data-peek]");
    if (t) { e.preventDefault(); return peek(open === t.dataset.peek && !t.closest("#peek") ? null : t.dataset.peek); }
    if (open && !e.target.closest("#peek, .tabbar, .toast")) peek(null);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !open || document.querySelector(".scrim:not([hidden])")) return;
    const back = open; peek(null);
    document.querySelector(`.page a[data-peek="${CSS.escape(back)}"]`)?.focus();
  });
  let wait; addEventListener("resize", () => { clearTimeout(wait); wait = setTimeout(() => document.dispatchEvent(new CustomEvent("aa-changed")), 200); });

  window.Fleet = { alive, lane, doing, map, bar, needs, peek, held, line, strip, put, base, pulseOf, pulse: () => pulse, longest, byNum, byStop, loadPulse, pendLine, pendTip, span, hhmm };
})();
