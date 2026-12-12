/* Agent-Agent — shared shell: sidebar, top bar, icons, theme, and the small behaviours every page
   uses (menus, copy, toast, dialogs). Structure and class names follow the Scicom console standard
   (budgie/redesign/assets/shell.js) so the consoles read as one family.
   Pages read data through window.AA (assets/data.js): mock from disk, live when the daemon serves it. */
(function () {
  const $ = (s, r = document) => r.querySelector(s);
  const $$ = (s, r = document) => [...r.querySelectorAll(s)];
  const esc = (s) => String(s == null ? "" : s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));
  let STATE = null;

  /* ── Icons ── <i data-icon="bot"></i> → inline Lucide SVG */
  function icon(name, cls = "") {
    return `<svg class="icon ${cls}" viewBox="0 0 24 24" aria-hidden="true">${(window.ICONS || {})[name] || ""}</svg>`;
  }
  function hydrate(root = document) {
    $$("i[data-icon]", root).forEach((el) => {
      const t = document.createElement("template");
      t.innerHTML = icon(el.dataset.icon, el.className);
      el.replaceWith(t.content.firstChild);
    });
  }

  /* ── Theme ── */
  function setTheme(theme) {
    document.documentElement.dataset.theme = theme;
    try { localStorage.setItem("agent-agent-theme", theme); } catch (_) { /* private mode */ }
    const btn = $("#theme-toggle");
    if (btn) btn.innerHTML = icon(theme === "dark" ? "sun" : "moon");
  }

  /* ── Formatting ── */
  function rel(iso) {
    if (!iso) return "—";
    const s = (Date.now() - new Date(iso).getTime()) / 1000;
    if (s < 0) { const m = Math.ceil(-s / 60); return m < 60 ? `in ${m} min` : `in ${Math.round(m / 60)} h`; }
    if (s < 45) return "just now";
    if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min ago`;
    if (s < 86400) return `${Math.round(s / 3600)} h ago`;
    return `${Math.round(s / 86400)} d ago`;
  }
  const clock = (iso) => { const d = new Date(iso); return d.toLocaleString("en-GB", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" }); };
  const home = (p) => String(p || "").replace(/^\/Users\/[^/]+/, "~");
  const short = (id) => String(id || "").slice(0, 8);

  /* Status colour only ever means status. */
  const SESSION = {
    busy: ["run pulse", "Working"], idle: ["", "Idle"], waiting: ["warn", "Needs permission"],
    restoring: ["run", "Restoring"], dead: ["bad", "Exited"], ended: ["", "Closed"],
  };
  const sessionPill = (s) => { const [c, t] = SESSION[s.status] || ["", s.status]; return `<span class="pill ${c}">${t}</span>`; };
  const GOAL = {
    active: ["run", "Active"], done: ["good", "Done"], blocked: ["warn", "Waiting on you"],
    stalled: ["bad", "Stalled"], cancelled: ["", "Cancelled"], replaced: ["", "Replaced"],
  };
  const goalPill = (g) => {
    if (g.status === "active" && g.recheck_at) return `<span class="pill violet" title="Waiting on an external job. Next check ${rel(g.recheck_at)}">Waiting on a job</span>`;
    const [c, t] = GOAL[g.status] || ["", g.status];
    return `<span class="pill ${c}">${t}</span>`;
  };
  const HOST = { vscode: ["square-terminal", "VS Code"], terminal: ["terminal", "Terminal"], iterm: ["terminal", "iTerm"], tmux: ["layers", "tmux"] };
  const hostChip = (h) => (HOST[h] ? `<span class="chip">${icon(HOST[h][0])}${HOST[h][1]}</span>` : "");
  const EVENT = {
    nudge: ["zap", "run"], verdict: ["list-checks", ""], wake: ["zap", "violet"], wake_failed: ["triangle-alert", "bad"],
    message: ["send", ""], delivered: ["check", "good"], goal_set: ["target", "run"], goal_done: ["circle-check", "good"],
    goal_blocked: ["hand", "warn"], goal_stalled: ["triangle-alert", "bad"], goal_cancelled: ["x", ""], goal_reopened: ["rotate-cw", "run"],
    progress: ["flag", ""], restored: ["history", "good"], resumed: ["refresh-cw", "good"], dead: ["power", "bad"],
    start: ["play", ""], end: ["power", ""], revived: ["history", "good"], renamed: ["pencil", ""], judge_error: ["triangle-alert", "warn"], stop_failure: ["wifi-off", "warn"],
  };

  /* ── Sidebar ── */
  const NAV = {
    supervise: [
      { id: "sessions", label: "Sessions", icon: "bot", href: "index.html" },
      { id: "goals", label: "Goals", icon: "target", href: "goals.html" },
      { id: "messages", label: "Messages", icon: "messages-square", href: "messages.html" },
      { id: "activity", label: "Activity", icon: "activity", href: "activity.html" },
    ],
    configure: [
      { id: "settings", label: "Settings", icon: "sliders-horizontal", href: "settings.html" },
    ],
    help: [
      { id: "guide", label: "Guide", icon: "book-open", href: "guide.html" },
    ],
  };
  const item = (it, active) => `
    <a class="nav-item${it.id === active ? " active" : ""}" href="${it.href}"${it.title ? ` title="${esc(it.title)}"` : ""}${it.id === active ? ' aria-current="page"' : ""}>
      ${icon(it.icon)}<span>${it.label}</span>
      ${it.alert ? '<span class="alert-dot"></span>' : it.count ? `<span class="count${it.live ? " live" : ""}">${it.live ? '<span class="eq" style="height:9px;margin-right:5px;vertical-align:-1px"><i></i><i></i><i></i></span>' : ""}${it.count}</span>` : ""}
    </a>`;

  const live = (st) => st.sessions.filter((s) => s.status !== "dead" && s.status !== "ended");
  const needsYou = (st) => st.sessions.filter((s) => s.status === "waiting" || (s.last_goal && !s.goal && s.last_goal.status === "blocked" && s.status !== "dead"));

  function renderSidebar() {
    const el = $("#sidebar");
    if (!el) return;
    const active = el.dataset.active || "";
    const st = STATE || { sessions: [], goals: [], messages: [], daemon: {}, user: {} };
    const L = live(st), working = L.filter((s) => s.status === "busy").length;
    const d = st.daemon || {};
    const ok = STATE ? d.postgres !== false : true;
    const nav = JSON.parse(JSON.stringify(NAV));
    nav.supervise[0].count = L.length ? String(working ? working : L.length) : "";
    nav.supervise[0].live = working > 0;
    nav.supervise[0].title = working ? `${working} working now` : "";
    const ag = st.goals.filter((g) => g.status === "active").length;
    nav.supervise[1].count = ag ? String(ag) : "";
    nav.supervise[1].alert = needsYou(st).length > 0 && active !== "goals" ? false : false;
    const unread = st.messages.filter((m) => !m.delivered_at).length;
    nav.supervise[2].count = unread ? String(unread) : "";
    nav.supervise[2].title = unread ? `${unread} not delivered yet` : "";
    el.className = "sidebar";
    el.innerHTML = `
      <a class="brand" href="index.html" title="Scicom AI — Agent-Agent">${window.SCICOM_LOGO || ""}<span class="product">Agent-Agent</span></a>
      <div class="pop-anchor" style="display:block">
        <button class="cluster-switch" data-menu-toggle title="The supervisor daemon on this machine">
          <span class="glyph" style="${ok ? "" : "background:var(--bad-soft);color:var(--bad)"}">${icon(ok ? "shield-check" : "triangle-alert")}</span>
          <span class="grow"><div class="name truncate">${ok ? "Supervisor on" : "Supervisor down"}</div><div class="sub truncate">${STATE ? `${esc(d.addr || "")} · ${rel(d.started) === "just now" ? "just started" : "up " + esc(rel(d.started).replace(" ago", ""))}` : "connecting…"}</div></span>
          ${icon("chevrons-up-down", "sm muted")}
        </button>
        <div class="menu" hidden style="top:calc(100% - 2px);left:12px;right:12px;min-width:0">
          <a href="settings.html#daemon">${icon("database")}Postgres<small style="color:var(--${d.postgres ? "good" : "bad"})">${d.postgres ? "connected" : "down"}</small></a>
          <a href="settings.html#daemon">${icon("zap")}Hooks<small style="color:var(--${d.hooks ? "good" : "warn"})">${d.hooks ? "installed" : "missing"}</small></a>
          <a href="settings.html#daemon">${icon("server")}MCP tools<small style="color:var(--${d.mcp ? "good" : "warn"})">${d.mcp ? "registered" : "missing"}</small></a>
          <hr>
          <a href="settings.html">${icon("sliders-horizontal")}Settings<small>v${esc(d.version || "")}</small></a>
        </div>
      </div>
      <nav class="nav" aria-label="Primary">
        <div class="nav-label" style="margin-top:6px">Supervise</div>
        ${nav.supervise.map((i) => item(i, active)).join("")}
        <div class="nav-label">Configure</div>
        ${nav.configure.map((i) => item(i, active)).join("")}
        <div class="nav-label">Help</div>
        ${nav.help.map((i) => item(i, active)).join("")}
      </nav>
      <div class="sidebar-foot" style="display:block">
        <div class="user-btn" style="cursor:default">
          <span class="avatar">${esc(((st.user && st.user.name) || "me").slice(0, 2).toUpperCase())}</span>
          <span class="grow"><div class="who truncate">${esc((st.user && st.user.name) || "")}</div><div class="role truncate">${esc((st.user && st.user.host) || "this Mac")}</div></span>
        </div>
      </div>`;
  }

  function renderTopbar() {
    const el = $("#topbar");
    if (!el) return;
    let crumbs = [];
    try { crumbs = JSON.parse(el.dataset.crumbs || "[]"); } catch (_) { /* leave empty */ }
    const st = STATE || { sessions: [] };
    const working = live(st).filter((s) => s.status === "busy").length;
    const ny = needsYou(st).length;
    el.className = "topbar";
    el.innerHTML = `
      <button class="icon-btn menu-btn" id="menu-btn" aria-label="Open navigation">${icon("menu")}</button>
      <nav class="crumbs" aria-label="Breadcrumb">
        ${crumbs.map((c, i) => {
          const last = i === crumbs.length - 1;
          const text = c.mono ? `<span class="mono">${esc(c.label)}</span>` : esc(c.label);
          const href = c.href || { Sessions: "index.html", Goals: "goals.html", Messages: "messages.html" }[c.label] || "#";
          return (last ? `<span class="here truncate">${text}</span>` : `<a href="${href}">${text}</a>`) + (last ? "" : '<span class="sep">/</span>');
        }).join("")}
      </nav>
      <span class="grow"></span>
      ${window.AA && !AA.live ? '<span class="chip" title="Opened from disk: illustrative data. The daemon serves the same pages with live data.">Mockup data</span>' : ""}
      ${ny ? `<a class="btn sm" href="index.html#needs-you" title="Sessions that cannot continue without you" style="gap:7px;color:var(--warn)">${icon("hand")}<span class="num">${ny}</span> need you</a>` : ""}
      <a class="btn sm ghost" href="index.html#working" title="Sessions working right now" style="gap:7px"><span class="eq"><i></i><i></i><i></i><i></i></span><span class="num">${working}</span> working</a>
      <button class="btn sm" id="tb-send" title="Send a message to one session or all of them">${icon("send")}Message</button>
      <a class="icon-btn" href="guide.html" title="Guide" aria-label="Help">${icon("circle-help")}</a>
      <button class="icon-btn" id="theme-toggle" title="Toggle theme" aria-label="Toggle theme"></button>`;
    $("#tb-send", el).addEventListener("click", () => sendDialog());
  }

  /* ── Dialogs ── */
  const close = (m) => { const s = typeof m === "string" ? document.getElementById(m) : m; if (s && !s.dataset.busy) { s.hidden = true; if (s.dataset.temp) s.remove(); } };
  function modal(html, wide) {
    const s = document.createElement("div");
    s.className = "scrim"; s.dataset.temp = "1";
    s.innerHTML = `<div class="modal${wide ? " wide" : ""}" role="dialog" aria-modal="true">${html}</div>`;
    document.body.appendChild(s);
    hydrate(s);
    s.querySelector("textarea, input:not([type=hidden]):not([type=radio]):not([type=checkbox]), select")?.focus();
    return s;
  }
  function confirm({ title, body = "", action = "Confirm", danger = false, icon: ic, onConfirm }) {
    const s = modal(`<div class="modal-head"><h2>${esc(title)}</h2>${body ? `<p>${body}</p>` : ""}</div>
      <div class="modal-foot"><button class="btn" data-close>Cancel</button><button class="btn ${danger ? "danger-solid" : "primary"}" data-go>${ic ? icon(ic) : ""}${esc(action)}</button></div>`);
    $("[data-go]", s).addEventListener("click", () => { close(s); onConfirm && onConfirm(); });
    return s;
  }

  /* ── Toast ── (confirms something that DID happen; failures render inline) */
  function toast(msg, ic = "check") {
    let wrap = $(".toast-wrap");
    if (!wrap) { wrap = document.createElement("div"); wrap.className = "toast-wrap"; document.body.appendChild(wrap); }
    const t = document.createElement("div");
    t.className = "toast";
    t.innerHTML = icon(ic) + `<span>${esc(msg)}</span>`;
    wrap.appendChild(t);
    setTimeout(() => t.remove(), 2600);
  }

  /* ── Actions shared by every page ── */
  // Runs a daemon op from a dialog: failure stays inline in the dialog, success closes and toasts.
  async function run(scrim, op, args, okMsg, okIcon) {
    const err = $("[data-err]", scrim), go = $("[data-go]", scrim);
    if (err) err.textContent = "";
    if (go) go.disabled = true;
    let res;
    try { res = await AA.op(op, args); } catch (e) { res = { ok: false, text: "The supervisor did not answer: " + e.message }; }
    if (go) go.disabled = false;
    if (!res.ok) { if (err) err.innerHTML = icon("triangle-alert", "sm") + esc(res.text); return false; }
    if (scrim) close(scrim);
    toast(okMsg || res.text, okIcon);
    document.dispatchEvent(new CustomEvent("aa-changed"));
    return true;
  }
  const errRow = '<div class="hint" data-err style="color:var(--bad);display:flex;gap:6px;align-items:flex-start;margin-right:auto;text-align:left"></div>';

  function sendDialog(to) {
    const st = STATE || { sessions: [] };
    const L = live(st);
    const s = modal(`<div class="modal-head"><h2>Send a message</h2><p>It lands in the session's context: a working session reads it after its next tool call, an idle one is woken up to read it.</p></div>
      <div class="modal-body">
        <div class="field"><label for="sd-to">To</label>
          <select class="select" id="sd-to"><option value="all">All live sessions (${L.length})</option>${L.map((x) => `<option value="${esc(x.name)}"${x.name === to ? " selected" : ""}>${esc(x.name)} · ${esc((SESSION[x.status] || ["", x.status])[1])}</option>`).join("")}</select></div>
        <div class="field" style="margin-top:12px"><label for="sd-body">Message</label>
          <textarea class="input" id="sd-body" rows="5" style="height:auto;padding:9px 11px;line-height:1.5;resize:vertical" placeholder="Self-contained: the session reads this without your context."></textarea></div>
      </div>
      <div class="modal-foot">${errRow}<button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("send")}Send</button></div>`);
    $("[data-go]", s).addEventListener("click", () => {
      const body = $("#sd-body", s).value.trim(), target = $("#sd-to", s).value;
      if (!body) { $("[data-err]", s).innerHTML = icon("triangle-alert", "sm") + "Write a message first."; return; }
      run(s, "send", { to: target, message: body }, target === "all" ? "Sent to every live session" : `Sent to ${target}`, "send");
    });
    return s;
  }

  function goalDialog(session, current) {
    const s = modal(`<div class="modal-head"><h2>${current ? "Change the goal" : "Set a goal"} · ${esc(session.name)}</h2><p>The session is kept working until this is done: each time it stops, the supervisor checks the goal and sends it back to work if it is not finished.</p></div>
      <div class="modal-body">
        <div class="field"><label for="gd-text">Goal</label>
          <textarea class="input" id="gd-text" rows="4" style="height:auto;padding:9px 11px;line-height:1.5;resize:vertical" placeholder="What done looks like, in a way that can be checked. e.g. All tests in tests/api pass and the PR is open.">${esc(current ? current.text : "")}</textarea>
          <span class="hint">A checkable finish line works best. Vague goals get marked done too early or never.</span></div>
        <div class="field" style="margin-top:12px;max-width:220px"><label for="gd-max">Stop pushing after</label>
          <div class="row"><input class="input num" id="gd-max" type="number" min="1" max="200" value="${current ? current.max_nudges : (STATE && STATE.settings.AA_MAX_NUDGES) || 25}" style="width:90px"><span class="hint">nudges</span></div></div>
      </div>
      <div class="modal-foot">${errRow}<button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("target")}${current ? "Replace goal" : "Set goal"}</button></div>`);
    $("[data-go]", s).addEventListener("click", () => {
      const text = $("#gd-text", s).value.trim();
      if (!text) { $("[data-err]", s).innerHTML = icon("triangle-alert", "sm") + "Describe the goal first."; return; }
      run(s, "goal_set", { session: session.id, goal: text, max_nudges: $("#gd-max", s).value }, `Goal set for ${session.name}`, "target");
    });
    return s;
  }

  const resumeCmd = (s) => `cd ${JSON.stringify(s.cwd)} && claude --resume ${s.id}${s.mode && s.mode !== "default" ? " --permission-mode " + s.mode : ""}`;

  // The ⋯ menu of one session (list row and detail page share it).
  function sessionMenu(s) {
    const alive = s.status !== "dead" && s.status !== "ended";
    return `<div class="menu" hidden style="right:0;top:calc(100% + 4px)">
      <button data-act="send" data-id="${s.id}">${icon("send")}Send a message</button>
      <button data-act="goal" data-id="${s.id}">${icon("target")}${s.goal ? "Change the goal" : "Set a goal"}</button>
      ${s.goal ? `<button data-act="done" data-id="${s.id}">${icon("circle-check")}Mark goal done</button><button data-act="cancel" data-id="${s.id}">${icon("x")}Drop the goal</button>` : ""}
      <hr>
      ${alive ? `<button data-act="wake" data-id="${s.id}" title="Type a continue prompt into its terminal">${icon("zap")}Nudge it now</button>` : `<button data-act="resume" data-id="${s.id}">${icon("play")}Reopen the session</button>`}
      <button data-copy="${esc(resumeCmd(s))}" data-copy-label="Resume command copied">${icon("terminal")}Copy resume command</button>
      <button data-copy="${esc(s.id)}" data-copy-label="Session ID copied">${icon("copy")}Copy session ID</button>
    </div>`;
  }
  function act(name, id) {
    const s = (STATE.sessions || []).find((x) => x.id === id);
    if (!s) return;
    if (name === "send") return sendDialog(s.name);
    if (name === "goal") return goalDialog(s, s.goal);
    if (name === "wake") return run(null, "wake", { to: s.id }, `Typed a nudge into ${s.name}`, "zap").then((ok) => ok || toast(`Could not reach ${s.name}'s terminal`, "triangle-alert"));
    if (name === "resume") return run(null, "resume", { session: s.id }, `Reopening ${s.name}`, "play").then((ok) => ok || toast(`Could not reopen ${s.name}`, "triangle-alert"));
    if (name === "done") return confirm({ title: `Mark ${s.name}'s goal done?`, body: esc(s.goal.text), action: "Mark done", icon: "circle-check", onConfirm: () => run(null, "goal_done", { session: s.id, evidence: "marked done from the dashboard" }, "Goal marked done", "circle-check") });
    if (name === "cancel") return confirm({ title: `Drop ${s.name}'s goal?`, body: "The session stops being pushed to finish it. " + esc(s.goal.text), action: "Drop goal", danger: true, onConfirm: () => run(null, "goal_cancel", { session: s.id, reason: "dropped from the dashboard" }, "Goal dropped", "x") });
  }

  function closeMenus(except) { $$(".menu").forEach((m) => { if (m !== except) m.hidden = true; }); }

  document.addEventListener("click", (e) => {
    const a = e.target.closest("[data-act]");
    if (a) { e.preventDefault(); e.stopPropagation(); closeMenus(); return void act(a.dataset.act, a.dataset.id); }
    const t = e.target.closest("[data-copy], [data-menu-toggle], #theme-toggle, #menu-btn, [data-close]");
    if (!e.target.closest(".menu") && !(t && t.matches("[data-menu-toggle]"))) closeMenus();
    if (!t) { if (!e.target.closest(".sidebar")) $(".app")?.classList.remove("nav-open"); return; }
    if (t.id === "theme-toggle") return setTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark");
    if (t.id === "menu-btn") return $(".app")?.classList.toggle("nav-open");
    if (t.hasAttribute("data-close")) return close(t.closest(".scrim"));
    if (t.dataset.copy != null) {
      e.preventDefault(); e.stopPropagation();
      navigator.clipboard?.writeText(t.dataset.copy || t.textContent.trim()).catch(() => {});
      closeMenus();
      return toast(t.dataset.copyLabel || "Copied to clipboard", "clipboard");
    }
    if (t.hasAttribute("data-menu-toggle")) {
      e.preventDefault(); e.stopPropagation();
      const menu = t.parentElement.querySelector(".menu");
      if (menu) { closeMenus(menu); menu.hidden = !menu.hidden; }
    }
  });
  document.addEventListener("mousedown", (e) => { if (e.target.classList?.contains("scrim")) close(e.target); });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    closeMenus();
    const up = $$(".scrim:not([hidden])");
    if (up.length) close(up[up.length - 1]);
  });

  /* ── Data loop ── every page registers one render(state); it re-runs on refresh and after actions. */
  let renderPage = null, failed = false;
  async function refresh() {
    try {
      STATE = await AA.state();
      failed = false;
    } catch (e) {
      if (!failed) { failed = true; STATE = STATE || null; }
      const main = $("main.page");
      if (!STATE && main) { main.innerHTML = `<div class="notice bad">${icon("triangle-alert")}<div><strong>The supervisor is not answering.</strong> ${esc(e.message)}<div class="hint" style="margin-top:4px">Start it with <code>agent-agent serve</code>, or run <code>./install.sh</code> so launchd keeps it up.</div></div></div>`; }
      renderSidebar(); renderTopbar(); setTheme(document.documentElement.dataset.theme || "light");
      return;
    }
    // don't redraw under an open menu, dialog or a field the user is typing in
    const busy = $$(".menu").some((m) => !m.hidden && !m.closest(".sidebar")) || $(".scrim:not([hidden])") || (document.activeElement && /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName) && !document.activeElement.closest(".toolbar"));
    renderSidebar(); renderTopbar();
    if (renderPage && !busy) { renderPage(STATE); }
    hydrate();
    setTheme(document.documentElement.dataset.theme || "light");
  }
  function page(fn) {
    renderPage = fn;
    refresh();
    if (window.AA && AA.live) setInterval(() => { if (!document.hidden) refresh(); }, 4000);
    document.addEventListener("aa-changed", () => { closeMenus(); refresh(); });
    document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
  }

  window.UI = { $, $$, esc, icon, hydrate, toast, setTheme, close, modal, confirm, rel, clock, home, short, sessionPill, goalPill, hostChip, sessionMenu, sendDialog, goalDialog, resumeCmd, run, page, live, needsYou, SESSION, GOAL, EVENT, state: () => STATE };
  renderSidebar(); renderTopbar(); hydrate();
  setTheme(document.documentElement.dataset.theme || "light");
})();
