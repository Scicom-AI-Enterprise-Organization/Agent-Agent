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
    const tc = document.querySelector('meta[name="theme-color"]'); // the phone's status bar follows the page
    if (tc) tc.setAttribute("content", getComputedStyle(document.documentElement).getPropertyValue("--bg").trim() || (theme === "dark" ? "#0f1115" : "#f3f4f7"));
  }

  /* ── Formatting ── */
  function rel(iso) {
    if (!iso) return "—";
    const s = (Date.now() - new Date(iso).getTime()) / 1000;
    if (s < 0) { const m = Math.ceil(-s / 60); return m < 60 ? `in ${m} min` : m < 2880 ? `in ${Math.round(m / 60)} h` : `in ${Math.round(m / 1440)} d`; }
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
  const hhmm = (iso) => new Date(iso).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  // why a session is parked until limited_until: [short, the sentence behind it]
  const limitOf = (s) => (s.limited_by === "too_many_requests"
    ? ["Too many requests", "Codex was refused with 429 Too Many Requests. It is tried again by itself at that time."]
    : ["Usage limit", "It hit a usage limit. It is left alone until then, and resumed by itself."]);
  const sessionPill = (s) => {
    const alive = s.status !== "dead" && s.status !== "ended";
    if (alive && s.limited_until) return `<span class="pill violet" title="${limitOf(s)[1]}">${limitOf(s)[0]} · until ${hhmm(s.limited_until)}</span>`;
    const [c, t] = SESSION[s.status] || ["", s.status];
    return `<span class="pill ${c}">${t}</span>`;
  };
  // More than one machine shares the database: say where a session runs.
  const machineChip = (s) => (STATE && (STATE.machines || []).length > 1 && s.machine ? `<span class="chip" title="Runs on ${esc(s.machine)}">${icon("server")}${esc(s.machine)}</span>` : "");
  // The check command of a goal and how its last run went.
  const checkChip = (g) => (g && g.check ? `<span class="chip" title="Done when this exits 0: ${esc(g.check)}${g.check_at ? "\nLast run " + rel(g.check_at) + ": " + (g.check_ok ? "passed" : "failed") : ""}">${icon(g.check_ok ? "circle-check" : "list-checks")}check${g.check_at ? (g.check_ok ? " passed" : " failing") : ""}</span>` : "");
  // What is known about a session's progress right now, in one line.
  const VERDICT = { continue: "Kept going", waiting: "Waiting", done: "Done", needs_user: "Needs you" };
  function latestLine(s) {
    const l = s.latest;
    if (!l || !l.detail) return null;
    let text = l.detail, lead = "";
    if (l.kind === "verdict") { const i = text.indexOf(": "); if (i > 0 && VERDICT[text.slice(0, i)]) { lead = VERDICT[text.slice(0, i)]; text = text.slice(i + 2); } }
    else if (l.kind === "progress") lead = "Note";
    else if (l.kind === "goal_reopened") lead = "Re-opened";
    else if (l.kind === "goal_resumed") lead = "Resumed";
    else if (l.kind === "goal_paused") lead = "Paused";
    return { lead, text, at: l.at };
  }
  const GOAL = {
    active: ["run", "Active"], done: ["good", "Done"], blocked: ["warn", "Waiting on you"],
    stalled: ["bad", "Stalled"], cancelled: ["", "Cancelled"], replaced: ["", "Replaced"],
  };
  // On hold by the human: the supervisor leaves the session alone for this goal until it is resumed.
  const paused = (s) => !s.goal && s.last_goal && s.last_goal.status === "paused";
  const goalPill = (g) => {
    if (g.status === "paused") return `<span class="pill no-dot hold" title="On hold: not checked, pushed or woken for this goal until you resume it">${icon("pause")}Paused</span>`;
    if (g.status === "active" && g.recheck_at) return `<span class="pill violet" title="${esc(`Waiting on an external job. Next check ${rel(g.recheck_at)}${g.wake_msg ? ". Then it is told: " + g.wake_msg : ""}`)}">Waiting on a job</span>`;
    const [c, t] = GOAL[g.status] || ["", g.status];
    return `<span class="pill ${c}">${t}</span>`;
  };
  const HOST = { vscode: ["square-terminal", "VS Code"], terminal: ["terminal", "Terminal"], iterm: ["terminal", "iTerm"], tmux: ["layers", "tmux"] };
  const hostChip = (h) => (HOST[h] ? `<span class="chip">${icon(HOST[h][0])}${HOST[h][1]}</span>` : "");
  // Codex CLI sessions are marked; Claude Code is the default and carries no chip
  // a Codex terminal says nothing before its first message: this types one
  const startBtn = (p) => `<button class="gbtn go" data-start-codex="${p.pid}" title="Types a first message into that terminal, so it joins and the others can give it work">${icon("play")}Start it</button>`;
  const leadChip = (s) => (s && s.lead ? `<span class="chip" title="Leads its folder: splits the work into cards and gives them out. ${s.lead === "you" ? "You chose it" : "Chosen because it is the Claude Code session open longest; choose another in a session's menu"}">${icon("flag")}Lead</span>` : "");
  const agentChip = (s) => (s && s.agent === "codex" ? `<span class="chip" title="A Codex CLI session">${icon("code")}Codex</span>` : "") + leadChip(s);
  // A dropdown in the theme, in place of the browser's own <select>: a button that shows the choice and a
  // menu of options. The value lives in a hidden input, which fires "change" like a select does.
  // options: [[value, label], …]; attrs go on the input (id="…", data-k="…").
  function dropdown({ attrs = "", value = "", options = [], label = "", cls = "", width = "" }) {
    const cur = options.find((o) => o[0] === value) || options[0] || ["", ""];
    return `<span class="dd ${cls}"${width ? ` style="width:${width}"` : ""}><button type="button" class="select dd-btn" data-menu-toggle aria-haspopup="listbox" aria-expanded="false"${label ? ` aria-label="${esc(label)}"` : ""}><span class="dd-val">${esc(cur[1])}</span></button><div class="menu dd-menu" role="listbox" hidden>${options.map(([v, l]) => `<button type="button" role="option" data-dd="${esc(v)}" aria-selected="${v === cur[0]}">${icon("check", "sm")}<span>${esc(l)}</span></button>`).join("")}</div><input type="hidden" ${attrs} value="${esc(cur[0])}"></span>`;
  }
  // Open below the button (above when there is no room), in viewport coordinates so a dialog's scrolling body cannot clip it.
  function placeDropdown(menu) {
    const btn = menu.parentElement.querySelector(".dd-btn"); if (!btn) return;
    btn.setAttribute("aria-expanded", String(!menu.hidden));
    if (menu.hidden || window.matchMedia("(max-width: 720px)").matches) return; // a phone shows every menu as a sheet
    const r = btn.getBoundingClientRect(), below = window.innerHeight - r.bottom - 12, above = r.top - 12;
    const want = Math.min(menu.scrollHeight + 2, 320), up = below < want && above > below;
    Object.assign(menu.style, { position: "fixed", minWidth: Math.max(r.width, 150) + "px", maxHeight: Math.max(120, Math.min(320, up ? above : below)) + "px",
      left: "", right: "", top: up ? "auto" : r.bottom + 4 + "px", bottom: up ? window.innerHeight - r.top + 4 + "px" : "auto" });
    const w = menu.offsetWidth;
    menu.style.left = Math.max(8, Math.min(r.left, window.innerWidth - w - 8)) + "px";
    (menu.querySelector('[aria-selected="true"]') || menu.querySelector("[data-dd]"))?.focus({ preventScroll: true });
  }
  function chooseDropdown(opt) {
    const dd = opt.closest(".dd"), input = dd.querySelector("input"), was = input.value;
    dd.querySelectorAll("[data-dd]").forEach((o) => o.setAttribute("aria-selected", String(o === opt)));
    dd.querySelector(".dd-val").textContent = opt.textContent.trim();
    input.value = opt.dataset.dd;
    closeMenus(); dd.querySelector(".dd-btn").focus({ preventScroll: true });
    if (input.value !== was) input.dispatchEvent(new Event("change", { bubbles: true }));
  }
  document.addEventListener("keydown", (e) => {
    const dd = e.target.closest && e.target.closest(".dd"); if (!dd) return;
    const menu = dd.querySelector(".dd-menu"), opts = [...dd.querySelectorAll("[data-dd]")];
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (menu.hidden) return void dd.querySelector(".dd-btn").click();
      const i = opts.indexOf(document.activeElement), n = e.key === "ArrowDown" ? i + 1 : i - 1;
      opts[Math.max(0, Math.min(opts.length - 1, n))].focus();
    } else if (e.key === "Escape" && !menu.hidden) { e.stopPropagation(); closeMenus(); dd.querySelector(".dd-btn").focus(); }
    else if (e.key === "Tab" && !menu.hidden) closeMenus();
  }, true);
  // a menu placed in viewport coordinates would stay behind when the page scrolls under it
  const shutDropdowns = () => { if ($$(".dd-menu").some((m) => !m.hidden)) closeMenus(); };
  document.addEventListener("scroll", (e) => { if (!(e.target.closest && e.target.closest(".dd-menu"))) shutDropdowns(); }, true);
  window.addEventListener("resize", shutDropdowns);

  // The model that checks a goal when a session stops, decides when to wake it and writes what it is told.
  const MODELS = ["haiku", "sonnet", "opus", "fable"];
  const defaultModel = (st) => (st.settings && st.settings.AA_JUDGE_MODEL) || "haiku";
  const modelOf = (st, s) => s.judge_model || defaultModel(st);
  // own = "": the select for every session. Otherwise one session's, whose first choice is the default.
  function modelSelect(st, s) {
    const def = defaultModel(st), cur = s ? s.judge_model || "" : def;
    const list = MODELS.includes(cur) || !cur ? MODELS : MODELS.concat(cur);
    return dropdown({ attrs: `data-jm="${s ? esc(s.id) : "all"}"`, value: cur, cls: "jm", label: s ? "Model that checks this session" : "Model that checks every session",
      options: (s ? [["", `Default (${def})`]] : []).concat(list.map((m) => [m, m])) });
  }
  document.addEventListener("change", (e) => {
    const el = e.target.closest && e.target.closest("input[data-jm]"); if (!el) return;
    const id = el.dataset.jm, m = el.value, s = id === "all" ? null : STATE && STATE.sessions.find((x) => x.id === id);
    run(null, "judge_model", { session: id, model: m || "default" }, s ? (m ? `${s.name} is now checked by ${m}` : `${s.name} is back on the default model`) : `Every session is now checked by ${m}`, "sparkles");
  });

  const EVENT = {
    check: ["list-checks", ""], stuck: ["rotate-cw", "warn"], limited: ["hourglass", "violet"], memory: ["microchip", "warn"], board: ["clipboard", ""], task: ["clipboard-check", ""],
    claimed: ["lock", "run"], released: ["lock", ""], claim_wait: ["hourglass", "warn"], limit: ["gauge", ""], rule: ["scale", ""], digest: ["scroll-text", ""], telegram: ["send", "good"], telegram_sent: ["bell", "good"], telegram_received: ["message-square-text", "run"], telegram_failed: ["triangle-alert", "bad"], restore_failed: ["triangle-alert", "bad"],
    nudge: ["zap", "run"], verdict: ["list-checks", ""], wake: ["zap", "violet"], wake_planned: ["hourglass", "violet"], judge_model: ["sparkles", ""], wake_failed: ["triangle-alert", "bad"],
    message: ["send", ""], delivered: ["check", "good"], ask: ["messages-square", "run"], answer: ["message-square-text", "good"], ask_failed: ["message-square", "bad"], goal_set: ["target", "run"], goal_done: ["circle-check", "good"],
    goal_suggested: ["sparkles", ""], message_drafted: ["sparkles", ""], account_switched: ["user-check", "run"], account_low: ["triangle-alert", "warn"], goal_blocked: ["hand", "warn"], rule_broken: ["scale", "bad"], rule_go: ["scale", "run"], goal_stalled: ["triangle-alert", "bad"], goal_cancelled: ["x", ""], goal_reopened: ["rotate-cw", "run"], goal_paused: ["pause", ""], goal_resumed: ["play", "run"],
    same_file: ["files", "warn"], points_asked: ["message-square", "warn"], progress: ["flag", ""], restored: ["history", "good"], resumed: ["refresh-cw", "good"], dead: ["power", "bad"],
    start: ["play", ""], end: ["power", ""], restarted: ["rotate-cw", "good"], run_changed: ["microchip", "good"], started: ["plus", "good"], restart_failed: ["triangle-alert", "bad"], run_queued: ["hourglass", ""], compacted: ["minimize-2", ""], revived: ["history", "good"], renamed: ["pencil", ""], judge_error: ["triangle-alert", "warn"], stop_failure: ["wifi-off", "warn"],
  };

  /* ── Sidebar ── */
  const NAV = {
    supervise: [
      { id: "sessions", label: "Sessions", icon: "bot", href: "index.html" },
      { id: "goals", label: "Goals", icon: "target", href: "goals.html" },
      { id: "messages", label: "Messages", icon: "messages-square", href: "messages.html" },
      { id: "board", label: "Board", icon: "clipboard", href: "board.html" },
      { id: "resources", label: "Resources", icon: "cpu", href: "resources.html" },
    ],
    review: [
      { id: "metrics", label: "Metrics", icon: "chart-line", href: "metrics.html" },
      { id: "pairs", label: "Claude and Codex", icon: "arrow-left-right", href: "pairs.html" },
      { id: "digest", label: "Digest", icon: "scroll-text", href: "digest.html" },
      { id: "activity", label: "Activity", icon: "activity", href: "activity.html" },
    ],
    configure: [
      { id: "rules", label: "Rules", icon: "scale", href: "rules.html" },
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
  const needsYou = (st) => st.sessions.filter((s) => s.status === "waiting" || (s.last_goal && !s.goal && s.last_goal.status === "blocked" && s.status !== "dead" && s.status !== "ended"));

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
    const doing = (st.tasks || []).filter((t) => t.status === "doing").length;
    nav.supervise[3].count = doing ? String(doing) : "";
    nav.supervise[3].title = doing ? `${doing} task${doing > 1 ? "s" : ""} in progress` : "";
    const held = (st.locks || []).length, waiting = (st.waiting || []).length;
    nav.supervise[4].count = held ? String(held) : "";
    nav.supervise[4].title = held ? `${held} resource${held > 1 ? "s" : ""} in use${waiting ? `, ${waiting} waiting` : ""}` : "";
    el.className = "sidebar";
    el.innerHTML = `
      <a class="brand" href="index.html" title="Scicom AI — Agent-Agent">${window.SCICOM_LOGO || ""}<span class="product">Agent-Agent</span></a>
      <div class="pop-anchor" style="display:block">
        <button class="cluster-switch" data-menu-toggle title="The supervisor daemon on this machine">
          <span class="glyph" style="${ok ? "" : "background:var(--bad-soft);color:var(--bad)"}">${icon(ok ? "shield-check" : "triangle-alert")}</span>
          <span class="grow"><div class="name truncate">${ok ? "Supervisor on" : "Supervisor down"}</div><div class="sub truncate">${STATE ? `${esc(d.machine || d.addr || "")} · ${rel(d.started) === "just now" ? "just started" : "up " + esc(rel(d.started).replace(" ago", ""))}` : "connecting…"}</div></span>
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
        <div class="nav-label">Review</div>
        ${nav.review.map((i) => item(i, active)).join("")}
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

  /* ── Phone: a tab bar in place of the sidebar, and a sheet for the rest ── */
  const TABS = [["sessions", "Sessions", "bot", "index.html"], ["goals", "Goals", "target", "goals.html"], ["messages", "Messages", "messages-square", "messages.html"], ["activity", "Activity", "activity", "activity.html"]];
  const MORE = [["board", "Board", "clipboard", "board.html", "tasks and shared facts"], ["resources", "Resources", "cpu", "resources.html", "who uses which GPU, node or service"], ["metrics", "Metrics", "chart-line", "metrics.html", "work, nudges and outcomes over time"], ["pairs", "Claude and Codex", "arrow-left-right", "pairs.html", "how much each improves the other's work"], ["digest", "Digest", "scroll-text", "digest.html", "the daily summary"], ["rules", "Rules", "scale", "rules.html", "what every agent has to follow"], ["settings", "Settings", "sliders-horizontal", "settings.html", "goals, restarts, Telegram, phone access"], ["guide", "Guide", "book-open", "guide.html", "how it all works"]];
  function renderTabbar() {
    const side = $("#sidebar");
    if (!side) return;
    let el = $("#tabbar");
    if (!el) { el = document.createElement("nav"); el.id = "tabbar"; el.className = "tabbar"; el.setAttribute("aria-label", "Sections"); document.body.appendChild(el); }
    const active = side.dataset.active || "";
    const st = STATE || { sessions: [], messages: [] };
    const ny = needsYou(st).length, unread = st.messages.filter((m) => !m.delivered_at).length;
    const badge = { sessions: ny ? `<span class="bdg warn" title="${ny} need you">${ny}</span>` : "", messages: unread ? `<span class="bdg">${unread}</span>` : "" };
    const inMore = MORE.some((m) => m[0] === active);
    el.innerHTML = TABS.map(([id, label, ic, href]) => `<a href="${href}"${id === active ? ' aria-current="page"' : ""}>${icon(ic)}${badge[id] || ""}<span>${label}</span></a>`).join("")
      + `<button id="tab-more"${inMore ? ' aria-current="page"' : ""} aria-haspopup="dialog">${icon("layout-grid")}<span>More</span></button>`;
  }
  function moreSheet() {
    const st = STATE || {}, d = st.daemon || {};
    const dark = document.documentElement.dataset.theme === "dark";
    const s = modal(`<div class="modal-head"><h2>More</h2></div>
      <div class="more-list">${MORE.map(([, label, ic, href, sub]) => `<a href="${href}"><span class="ic">${icon(ic)}</span><span>${label}<br><small>${sub}</small></span>${icon("chevron-right", "sm muted")}</a>`).join("")}
        <button id="more-theme"><span class="ic">${icon(dark ? "sun" : "moon")}</span><span>${dark ? "Light" : "Dark"} appearance</span><span></span></button></div>
      <div class="more-foot">${d.machine ? `Supervisor on ${esc(d.machine)} · v${esc(d.version || "")}` : "Agent-Agent"}</div>`);
    $("#more-theme", s).addEventListener("click", () => { setTheme(dark ? "light" : "dark"); close(s); });
    s.addEventListener("click", (e) => { if (e.target === s) close(s); });
  }
  document.addEventListener("click", (e) => { if (e.target.closest("#tab-more")) moreSheet(); });

  // On a phone a table is drawn as cards, and each cell says which column it is.
  function labelCells() {
    $$("table.tbl").forEach((t) => {
      const heads = $$("thead th", t).map((th) => th.textContent.trim());
      if (!heads.length) return;
      $$("tbody > tr", t).forEach((tr) => Array.from(tr.children).forEach((td, i) => { if (heads[i] && !td.dataset.label && !td.hasAttribute("colspan")) td.dataset.label = heads[i]; }));
    });
  }
  let labelQueued = false;
  new MutationObserver(() => { if (labelQueued) return; labelQueued = true; requestAnimationFrame(() => { labelQueued = false; labelCells(); }); }).observe(document.documentElement, { childList: true, subtree: true });

  function renderTopbar() {
    const el = $("#topbar");
    if (!el) return;
    let crumbs = [];
    try { crumbs = JSON.parse(el.dataset.crumbs || "[]"); } catch (_) { /* leave empty */ }
    const st = STATE || { sessions: [] };
    const working = live(st).filter((s) => s.status === "busy").length;
    const ny = needsYou(st).length;
    el.className = "topbar";
    const keepAcct = $("#tb-acct", el);
    el.innerHTML = `
      <button class="icon-btn menu-btn" id="menu-btn" aria-label="Open navigation">${icon("menu")}</button>
      <nav class="crumbs" aria-label="Breadcrumb">
        ${crumbs.map((c, i) => {
          const last = i === crumbs.length - 1;
          const text = c.mono ? `<span class="mono">${esc(c.label)}</span>` : esc(c.label);
          const href = c.href || { Sessions: "index.html", Goals: "goals.html", Messages: "messages.html", Board: "board.html", Resources: "resources.html" }[c.label] || "#";
          return (last ? `<span class="here truncate">${text}</span>` : `<a href="${href}"${href !== "#" ? " data-back" : ""}>${href !== "#" ? icon("chevron-left") : ""}${text}</a>`) + (last ? "" : '<span class="sep">/</span>');
        }).join("")}
      </nav>
      <span class="grow"></span>
      ${window.AA && !AA.live ? '<span class="chip" title="Opened from disk: illustrative data. The daemon serves the same pages with live data.">Mockup data</span>' : ""}
      ${ny ? `<a class="btn sm" href="index.html#needs-you" title="Sessions that cannot continue without you" style="gap:7px;color:var(--warn)">${icon("hand")}<span class="num">${ny}</span><span class="lbl">&nbsp;need you</span></a>` : ""}
      <a class="btn sm ghost" href="index.html#working" title="Sessions working right now" style="gap:7px"><span class="eq"><i></i><i></i><i></i><i></i></span><span class="num">${working}</span><span class="lbl">&nbsp;working</span></a>
      <button class="btn sm" id="tb-send" title="Send a message to one session or all of them">${icon("send")}<span class="lbl">Message</span></button>
      <span class="acct" id="tb-acct"></span>
      <a class="icon-btn" href="guide.html" title="Guide" aria-label="Help">${icon("circle-help")}</a>
      <button class="icon-btn" id="theme-toggle" title="Toggle theme" aria-label="Toggle theme"></button>`;
    $("#tb-send", el).addEventListener("click", () => sendDialog());
    if (keepAcct) $("#tb-acct", el).replaceWith(keepAcct); else paintAcct();
  }

  /* ── Accounts ── Claude's through claude-swap, Codex's kept by the supervisor. It says when the one
     in use runs low and which to use instead; switching is only ever done by a person. */
  let ACCTS = null, acctLoading = null;
  function loadAccounts(fresh) {
    if (!window.AA || !AA.accounts) return Promise.resolve();
    if (acctLoading && !fresh) return acctLoading;
    acctLoading = AA.accounts(fresh).then((a) => { ACCTS = a; }).catch((e) => { ACCTS = { installed: true, error: e.message }; })
      .finally(() => { acctLoading = null; paintAcct(); });
    return acctLoading;
  }
  const acctName = (a) => a ? (a.alias || a.email || "Account " + a.number) : "";
  const acctLevel = (p) => p >= 90 ? "bad" : p >= 70 ? "warn" : "good";
  function acctWin(label, w) {
    if (!w || w.pct == null) return "";
    const p = Math.round(w.pct);
    const when = w.resetsAt ? `resets ${w.countdown ? "in " + esc(w.countdown) : rel(w.resetsAt)}` : "";
    return `<div class="aw"><span class="awl">${esc(label)}</span><span class="meter ${acctLevel(p)}" role="img" aria-label="${esc(label)} ${p}% used"><i style="width:${Math.min(100, Math.max(0, p))}%"></i></span><span class="awp num">${p}%</span><span class="awr">${when}</span></div>`;
  }
  const USAGE_STATUS = { token_expired: "Login expired: Claude Code refreshes it on its next use.", relogin_required: "Needs a new login: run cswap login in a terminal.",
    no_credentials: "No login stored for it.", keychain_unavailable: "The Keychain could not be read.", foreign_credential: "The stored login belongs to another account.",
    api_key: "API key: no plan limits.", unavailable: "Usage could not be read just now." };
  function acctRow(a, list) {
    const u = a.usage || a.lastGoodUsage || {};
    const plan = a.plan ? a.plan.label : "";
    const wins = acctWin("5 h", u.fiveHour) + acctWin("7 days", u.sevenDay) + (u.scoped || []).map((w) => acctWin(w.name + " 7 d", w)).join("");
    const note = a.usageStatus && a.usageStatus !== "ok" ? `<div class="hint">${esc(USAGE_STATUS[a.usageStatus] || a.usageStatus)}</div>` : "";
    const until = a.usableAt && !a.active ? `<div class="hint" style="color:var(--warn)">At its limit until ${esc(new Date(a.usableAt).toLocaleString("en-GB", { weekday: "short", hour: "2-digit", minute: "2-digit" }))}</div>` : "";
    const btn = a.active ? `<span class="chip good">${icon("check", "sm")}In use</span>`
      : `<button class="btn sm" data-acct-switch="${a.number}" data-acct-name="${esc(a.email || acctName(a))}"${a.disabled ? ' title="Held out of rotation in cswap; you can still switch to it"' : ""}>${icon("repeat", "sm")}Switch</button>`;
    return `<div class="arow${a.active ? " on" : ""}">
      <div class="ahead"><span class="anum num">${a.number}</span><div class="aname"><strong class="truncate">${esc(acctName(a))}</strong><span>${esc([a.alias ? a.email : "", a.organizationName, plan].filter(Boolean).join(" · "))}</span></div>${btn}</div>
      ${wins ? `<div class="awins">${wins}</div>` : ""}${until}${note}</div>`;
  }
  // Codex's quota, as of its last turn (read from its own logs: nothing to switch)
  const CODEX_PLAN = { plus: "ChatGPT Plus", pro: "ChatGPT Pro", prolite: "ChatGPT Pro Lite", team: "ChatGPT Team", business: "ChatGPT Business", enterprise: "ChatGPT Enterprise", edu: "ChatGPT Edu", free: "ChatGPT Free" };
  // "1h 14m", "6d 8h": the way cswap writes Claude's, so both read alike
  function countdown(at) {
    const m = Math.round((new Date(at) - Date.now()) / 60000);
    if (!(m > 0)) return "";
    if (m < 60) return m + "m";
    if (m < 1440) return Math.floor(m / 60) + "h " + (m % 60) + "m";
    return Math.floor(m / 1440) + "d " + Math.floor((m % 1440) / 60) + "h";
  }
  const codexWins = (list) => (list || []).map((w) => w.reset
      ? `<div class="aw"><span class="awl">${esc(w.label)}</span><span class="meter good" role="img" aria-label="${esc(w.label)} reset"><i style="width:0%"></i></span><span class="awp num">0%</span><span class="awr">reset since</span></div>`
      : acctWin(w.label, { pct: w.pct, resetsAt: w.resets_at, countdown: countdown(w.resets_at) })).join("");
  const codexName = (a) => a.email ? a.email + (a.workspace ? " (" + a.workspace + ")" : "") : "Account " + a.number;
  function codexRow(a) {
    const btn = a.active ? `<span class="chip good">${icon("check", "sm")}In use</span>`
      : a.relogin ? "" : `<button class="btn sm" data-acct-switch="${a.number}" data-acct-of="codex" data-acct-name="${esc(codexName(a))}">${icon("repeat", "sm")}Switch</button>`;
    const wins = codexWins(a.windows);
    const note = a.relogin ? `<div class="hint" style="color:var(--warn)">Needs a new login: run <code>agent-agent codex add</code> and log in as this account.</div>`
      : a.error ? `<div class="hint">Could not be read just now: ${esc(a.error)}</div>` : "";
    return `<div class="arow${a.active ? " on" : ""}">
      <div class="ahead"><span class="anum num">${a.number}</span><div class="aname"><strong class="truncate">${esc(codexName(a))}</strong><span>${esc(CODEX_PLAN[a.plan] || a.plan || "")}</span></div>${btn}</div>
      ${wins ? `<div class="awins">${wins}</div>` : ""}${note}</div>`;
  }
  // what to do when the account in use runs low
  function swapPart(of) {
    const a = ((ACCTS || {}).swap || {})[of];
    if (!a) return "";
    const what = of === "codex" ? "Codex" : "Claude", at = a.next_at ? new Date(a.next_at).toLocaleString("en-GB", { weekday: "short", hour: "2-digit", minute: "2-digit" }) : "";
    const then = a.to ? `Use <b>${esc(a.to_name)}</b> now: ${esc(a.to_why)}.`
      : a.next ? `No other account has room. <b>${esc(a.next)}</b> is the first to get some, ${esc(at)}.`
      : a.others ? "No other account has room." : "There is no other account to switch to.";
    return `<div class="aswap ${a.level === "out" ? "bad" : "warn"}">${icon("triangle-alert", "sm")}<div><strong>${what} is ${a.level === "out" ? "at its limit" : "running low"}</strong><span>${esc(a.why)}. ${then}</span></div>${a.to ? `<button class="btn sm primary" data-acct-switch="${esc(a.to)}" data-acct-of="${of}" data-acct-name="${esc(a.to_name)}">Switch</button>` : ""}</div>`;
  }
  function codexPart() {
    const C = (ACCTS || {}).codex, L = (ACCTS || {}).codex_accounts || [];
    if (L.length) return `<div class="amenu-h ax"><strong>Codex accounts</strong></div>${swapPart("codex")}${L.map(codexRow).join("")}
      <div class="hint amenu-f">Switching restarts Codex's server; its terminals connect again by themselves. Add one with <code>agent-agent codex add</code>.</div>`;
    if (!C) return "";
    const wins = codexWins(C.windows);
    return `<div class="amenu-h ax"><strong>Codex</strong><span class="grow"></span><span class="hint" title="Codex writes its quota after every turn, and is asked after a new login; this is the latest">as of ${esc(rel(C.as_of))}</span></div>
      <div class="arow"><div class="ahead"><span class="anum">${icon("code", "sm")}</span><div class="aname"><strong>Codex</strong><span>${esc(CODEX_PLAN[C.plan] || C.plan || "")}</span></div>${C.reached ? `<span class="chip" style="color:var(--bad)">${icon("hourglass", "sm")}At its limit</span>` : ""}</div>
      ${wins ? `<div class="awins">${wins}</div>` : ""}</div>${swapPart("codex")}
      <div class="hint amenu-f">To switch between Codex accounts too, run <code>agent-agent codex add</code> in a terminal and log in with another one.</div>`;
  }
  function acctMenu() { return claudePart() + codexPart(); }
  function claudePart() {
    const A = ACCTS || {};
    if (!A.installed) return "";
    if (A.error) return `<div class="amenu-h"><strong>Claude accounts</strong></div><div class="hint" style="padding:4px 10px 10px;color:var(--bad)">cswap did not answer: ${esc(A.error)}</div>`;
    const list = (A.list && A.list.accounts) || [];
    if (!list.length) return `<div class="amenu-h"><strong>Claude accounts</strong></div><div class="hint" style="padding:4px 10px 10px">No accounts yet. In a terminal run <code>cswap add</code> to save the one you are logged in with, and <code>cswap login</code> to add another.</div>`;
    const warm = list.filter((a) => a.usableAt).length;
    return `<div class="amenu-h"><strong>Claude accounts</strong><span class="grow"></span><span class="hint">read ${esc(rel(A.read_at))}</span><button class="icon-btn sm" data-acct-refresh title="Read usage again" aria-label="Read usage again">${icon("refresh-cw", "sm")}</button></div>
      ${swapPart("claude")}${list.map((a) => acctRow(a, list)).join("")}
      <div class="hint amenu-f">Switching changes the login for every Claude Code session on this Mac. It is only done when you press Switch.</div>`;
  }
  // the chip's own reading: a meter for the fuller window, then each window's percent
  // (on a phone only the fuller one fits; the title spells out both)
  function chipUse(wins) {
    wins = wins.filter((w) => w[1] != null);
    if (!wins.length) return "";
    const top = wins.reduce((a, b) => (b[1] > a[1] ? b : a));
    return `<span class="meter ${acctLevel(top[1])} amini" aria-hidden="true"><i style="width:${Math.min(100, top[1])}%"></i></span>`
      + `<span class="aq num" aria-hidden="true">${wins.map((w) => `<span class="aqw${w === top ? " top" : ""}"><small>${esc(w[0])}</small>${w[1]}%</span>`).join("")}</span>`;
  }
  function paintAcct() {
    const wrap = $("#tb-acct");
    if (!wrap) return;
    const menu = $(".menu", wrap), sheet = $(".scrim[data-acct] .amenu");
    if (sheet) sheet.innerHTML = acctMenu();
    if (menu && !menu.hidden) { menu.innerHTML = acctMenu(); return; }
    const A = ACCTS;
    if (!A || (!A.installed && !A.codex)) { wrap.innerHTML = ""; wrap.hidden = true; return; }
    wrap.hidden = false;
    const list = (A.list && A.list.accounts) || [];
    const on = list.find((a) => a.active);
    let face, title;
    if (!A.installed) { face = ""; title = ""; }
    else if (A.error) { face = `${icon("triangle-alert", "sm")}<span class="lbl">Accounts</span>`; title = "cswap did not answer"; }
    else if (!on) { face = `${icon("user", "sm")}<span class="lbl">Accounts</span>`; title = list.length ? "No account is active" : "No accounts added to cswap yet"; }
    else {
      const u = on.usage || on.lastGoodUsage || {}, h = u.fiveHour ? Math.round(u.fiveHour.pct) : null, d = u.sevenDay ? Math.round(u.sevenDay.pct) : null;
      face = `${icon("user", "sm")}<span class="lbl truncate" style="max-width:150px">${esc(acctName(on))}</span>${chipUse([["5h", h], ["7d", d]])}`;
      title = `Claude account in use: ${on.email}` + (h != null ? ` · 5 h ${h}%` : "") + (d != null ? ` · 7 days ${d}%` : "");
    }
    const C = A.codex;
    if (C) {
      const short = { 300: "5h", 10080: "7d" };
      face += `${face ? '<span class="asep" aria-hidden="true"></span>' : ""}${icon("code", "sm")}<span class="lbl">Codex</span>${chipUse((C.windows || []).map((w) => [short[w.window_minutes] || w.label.replace(/\s+/g, ""), w.reset ? 0 : Math.round(w.pct)]))}`;
      title = [title, "Codex: " + ((C.windows || []).map((w) => `${w.label} ${w.reset ? 0 : Math.round(w.pct)}%`).join(" · ") || "no limits read") + (C.reached ? " (at its limit)" : "")].filter(Boolean).join(" | ");
    }
    const low = Object.entries(A.swap || {}).filter(([, a]) => a.others);
    if (low.length) {
      face = `<span class="alow ${low.some(([, a]) => a.level === "out") ? "bad" : "warn"}">${icon("triangle-alert", "sm")}</span>` + face;
      title = low.map(([of, a]) => `${of === "codex" ? "Codex" : "Claude"} is ${a.level === "out" ? "at its limit" : "running low"}${a.to ? ": switch to " + a.to_name : ""}`).join(" · ") + " | " + title;
    }
    // a phone gets a sheet: menus there are pinned above the tab bar, which the top bar cannot hold
    wrap.innerHTML = matchMedia("(max-width: 720px)").matches
      ? `<button class="btn sm ghost" data-acct-sheet title="${esc(title)}" aria-label="${esc(title)}">${face}</button>`
      : `<button class="btn sm ghost" data-menu-toggle title="${esc(title)}" aria-label="${esc(title)}">${face}</button><div class="menu amenu" hidden>${acctMenu()}</div>`;
  }
  document.addEventListener("click", (e) => {
    const t = e.target.closest("#tb-acct [data-menu-toggle]");
    if (t) { const m = t.parentElement.querySelector(".menu"); if (m) m.innerHTML = acctMenu(); loadAccounts(); return; }
    if (e.target.closest("[data-acct-sheet]")) {
      const s = modal(`<div class="amenu sheet">${acctMenu()}</div><div class="modal-foot"><button class="btn" data-close>Close</button></div>`);
      s.dataset.acct = "1";
      loadAccounts();
      return;
    }
    if (e.target.closest("[data-acct-refresh]")) { e.stopPropagation(); loadAccounts(true); return; }
    const sw = e.target.closest("[data-acct-switch]");
    if (!sw) return;
    const to = sw.dataset.acctSwitch, name = sw.dataset.acctName;
    const st = STATE || { sessions: [] };
    if (sw.dataset.acctOf === "codex") {
      const at = live(st).filter((s) => s.agent === "codex" && s.status === "busy");
      closeMenus();
      const sheet = $(".scrim[data-acct]");
      if (sheet) close(sheet);
      return confirm({
        title: `Switch Codex to ${name}?`,
        body: `Every Codex session on this Mac uses this account from its next prompt. Codex's shared server restarts for it, and its terminals connect again by themselves.` +
          (at.length ? ` <strong>${at.map((s) => "#" + s.num + " " + esc(s.name)).join(", ")} ${at.length === 1 ? "is" : "are"} working right now</strong> and get${at.length === 1 ? "s" : ""} a minute to finish; what is cut off after that is told to go on.` : ""),
        action: at.length ? "Switch anyway" : "Switch", icon: "repeat",
        onConfirm: async () => {
          toast("Switching. This can take a minute.", "repeat");
          if (await run(null, "codex_switch", { to, force: at.length ? "1" : "" }, null, "user-check")) loadAccounts();
        },
      });
    }
    const working = live(st).filter((s) => s.status === "busy").length;
    closeMenus();
    const sheet = $(".scrim[data-acct]");
    if (sheet) close(sheet);
    const s = confirm({
      title: `Switch Claude Code to ${name}?`,
      body: `Every Claude Code session on this Mac uses this account from its next request, within about 30 seconds.` +
        (working ? ` <strong>${working} session${working === 1 ? " is" : "s are"} working right now.</strong>` : "") +
        ` An open session may stop with &ldquo;This session belongs to another account&rdquo; until it is answered in its terminal. To let open sessions carry on, run <code>cswap config set claude.disableAccountDialog true</code> once, then restart them.`,
      action: "Switch", icon: "repeat",
      onConfirm: async () => { if (await run(null, "account_switch", { to }, null, "user-check")) loadAccounts(true); },
    });
    return s;
  });
  // a notification that an account is low opens the page with this menu open
  function openAccounts() {
    if (location.hash !== "#accounts") return;
    history.replaceState(null, "", location.pathname + location.search);
    loadAccounts().then(() => { const b = $("#tb-acct [data-menu-toggle], #tb-acct [data-acct-sheet]"); if (b) b.click(); });
  }
  window.addEventListener("hashchange", openAccounts);
  setInterval(() => { if (!document.hidden && !$("#tb-acct .menu:not([hidden])")) loadAccounts(); }, 60000);

  /* ── Dialogs ── */
  const close = (m) => { const s = typeof m === "string" ? document.getElementById(m) : m; if (s && !s.dataset.busy) { s.hidden = true; if (s.dataset.temp) s.remove(); const f = s.onclosed; if (f) { s.onclosed = null; f(); } } };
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

  /* ── Toast ── confirms something that DID happen. A failure with no dialog to show it in also lands here, and stays longer. */
  function toast(msg, ic = "check") {
    let wrap = $(".toast-wrap");
    if (!wrap) { wrap = document.createElement("div"); wrap.className = "toast-wrap"; document.body.appendChild(wrap); }
    const t = document.createElement("div");
    t.className = "toast";
    t.innerHTML = icon(ic) + `<span>${esc(msg)}</span>`;
    wrap.appendChild(t);
    setTimeout(() => t.remove(), ic === "triangle-alert" ? 7000 : 2600);
  }

  /* ── Actions shared by every page ── */
  // Runs a daemon op from a dialog: failure stays inline in the dialog, success closes and toasts.
  // Runs one supervisor operation. From a dialog (scrim) the error shows in the dialog; from a
  // plain button (no scrim) it shows as a toast, so a failure is never silent.
  async function run(scrim, op, args, okMsg, okIcon) {
    const err = scrim ? $("[data-err]", scrim) : null, go = scrim ? $("[data-go]", scrim) : null;
    if (err) err.textContent = "";
    if (go) go.disabled = true;
    let res;
    try { res = await AA.op(op, args); } catch (e) { res = { ok: false, text: "The supervisor did not answer: " + e.message }; }
    if (go) go.disabled = false;
    if (!res.ok) {
      if (err) err.innerHTML = icon("triangle-alert", "sm") + esc(res.text);
      else toast(res.text || "That did not work", "triangle-alert");
      return false;
    }
    if (scrim) close(scrim);
    toast(okMsg || res.text, okIcon);
    document.dispatchEvent(new CustomEvent("aa-changed"));
    return true;
  }
  const errRow = '<div class="hint" data-err style="color:var(--bad);display:flex;gap:6px;align-items:flex-start;margin-right:auto;text-align:left"></div>';

  // The Send dialog is part of the address, as ?send=<session name, or all>: the open dialog can be
  // linked to and survives a reload, and Back closes it. Opened by a click it adds a history entry;
  // opened from the address (a link, a reload, Forward) it reuses the entry it came from.
  const sendParam = () => new URLSearchParams(location.search).get("send");
  function sendUrl(v) {
    const u = new URL(location.href);
    if (v == null) u.searchParams.delete("send"); else u.searchParams.set("send", v);
    return u.pathname + u.search + u.hash;
  }
  const address = (how, v, state) => { try { history[how](state === undefined ? history.state : state, "", sendUrl(v)); } catch (e) { /* a page that may not rewrite its address */ } };
  function sendDialog(to, fromAddress) {
    const was = $(".scrim[data-send]");
    if (was) return was;
    const st = STATE || { sessions: [] };
    const L = live(st);
    const gone = to && to !== "all" && !L.some((x) => x.name === to);
    const s = modal(`<div class="modal-head"><h2>Send a message</h2><p>It lands in the session's context: a working session reads it after its next tool call, an idle one is woken up to read it.</p></div>
      <div class="modal-body">
        <div class="field"><span class="lbl">To</span>
          ${dropdown({ attrs: 'id="sd-to"', value: to && L.some((x) => x.name === to) ? to : "all", label: "To", width: "100%", options: [["all", `All live sessions (${L.length})`]].concat(L.map((x) => [x.name, `${x.num ? "#" + x.num + " " : ""}${x.name} · ${(SESSION[x.status] || ["", x.status])[1]}`])) })}
          ${gone ? `<span class="hint" style="color:var(--warn)">${esc(to)} is not running, so this is set to every live session. Pick someone else if that is not what you want.</span>` : ""}</div>
        <div class="field" style="margin-top:12px"><div class="row" style="justify-content:space-between"><label for="sd-body" style="font-size: 13px;font-weight: 500;color:var(--text-2)">Message</label><button class="btn sm ghost" id="sd-ai" type="button" title="Jot a few words, and Claude writes the message out using what the session is working on. Nothing is sent until you press Send.">${icon("sparkles")}Write it with Claude</button></div>
          <textarea class="input" id="sd-body" rows="5" style="height:auto;padding:9px 11px;line-height:1.5;resize:vertical" placeholder="Self-contained: the session reads this without your context. Or jot a few words and let Claude write it out."></textarea>
          <span class="hint" id="sd-hint"></span></div>
      </div>
      <div class="modal-foot">${errRow}<button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("send")}Send</button></div>`);
    $("[data-go]", s).addEventListener("click", () => {
      const body = $("#sd-body", s).value.trim(), target = $("#sd-to", s).value;
      if (!body) { $("[data-err]", s).innerHTML = icon("triangle-alert", "sm") + "Write a message first."; return; }
      run(s, "send", { to: target, message: body }, target === "all" ? "Sent to every live session" : `Sent to ${target}`, "send");
    });
    s.dataset.send = "1";
    const pick = $("#sd-to", s);
    // Claude writes the message out from the note in the box. It only fills the box: sending stays a click on Send.
    $("#sd-ai", s).addEventListener("click", async (e) => {
      const b = e.currentTarget, ta = $("#sd-body", s), hint = $("#sd-hint", s), go = $("[data-go]", s), was = b.innerHTML, note = ta.value.trim(), to = pick.value;
      const say = (html, color) => { hint.style.color = color || ""; hint.innerHTML = html; };
      b.disabled = go.disabled = ta.readOnly = true; b.innerHTML = icon("sparkles") + "Writing…";
      $("[data-err]", s).textContent = "";
      say(to === "all" ? "Claude is writing it for every live session…" : `Claude is reading where ${esc(to)} is, then writing it…`);
      let res, d = null;
      try { res = await AA.op("message_draft", { to, note }); } catch (err) { res = { ok: false, text: "The supervisor did not answer: " + err.message }; }
      if (!s.isConnected) return;
      b.disabled = go.disabled = ta.readOnly = false; b.innerHTML = was;
      if (res.ok) { try { d = JSON.parse(res.text); } catch (_) { res = { ok: false, text: "unexpected answer" }; } }
      if (!res.ok) return say(icon("triangle-alert", "sm") + " Claude could not write it: " + esc(res.text), "var(--bad)");
      if (!d.message) return say(esc(d.why || "Claude had nothing to write. Jot a few words first."), "var(--warn)");
      ta.value = d.message;
      say(`${esc(d.why || "")} Read it before you send.${note ? ' <button class="btn sm ghost" type="button" id="sd-undo" style="height:22px;padding:0 6px">Put my words back</button>' : ""}`);
      const undo = $("#sd-undo", s);
      if (undo) undo.addEventListener("click", () => { ta.value = note; say(""); ta.focus(); });
      ta.focus();
    });
    if (fromAddress || sendParam() != null) address("replaceState", pick.value); else address("pushState", pick.value, { aaSend: 1 });
    pick.addEventListener("change", () => address("replaceState", pick.value));
    s.onclosed = () => {
      if (s.dataset.viaHistory) return;                      // Back already took it out of the address
      if (history.state && history.state.aaSend) history.back(); else address("replaceState", null);
    };
    return s;
  }
  window.addEventListener("popstate", () => {
    const want = sendParam(), open = $(".scrim[data-send]");
    if (want == null && open) { open.dataset.viaHistory = "1"; close(open); }
    else if (want != null && !open && STATE) sendDialog(want, true);
  });

  function goalDialog(session, current) {
    const s = modal(`<div class="modal-head"><h2>${current ? "Change the goal" : "Set a goal"} · ${esc(session.name)}</h2><p>The session is kept working until this is done: each time it stops, the supervisor checks the goal and sends it back to work if it is not finished.</p></div>
      <div class="modal-body">
        <div class="field"><div class="row" style="justify-content:space-between"><label for="gd-text" style="font-size: 13px;font-weight: 500;color:var(--text-2)">Goal</label><button class="btn sm ghost" id="gd-sug" type="button" title="Read this session's history and propose its goal">${icon("sparkles")}Suggest from its history</button></div>
          <textarea class="input" id="gd-text" rows="4" style="height:auto;padding:9px 11px;line-height:1.5;resize:vertical" placeholder="What done looks like, in a way that can be checked. e.g. All tests in tests/api pass and the PR is open.">${esc(current ? current.text : "")}</textarea>
          <span class="hint" id="gd-hint">A checkable finish line works best. Vague goals get marked done too early or never.</span></div>
        <div class="field" style="margin-top:12px"><label for="gd-check">Check command <span class="muted" style="font-weight: 400">(optional)</span></label>
          <input class="input mono" id="gd-check" value="${esc(current && current.check ? current.check : "")}" placeholder="pytest -q tests/api">
          <span class="hint">Runs in the session's folder each time it stops. The goal is done exactly when it exits 0, whatever the session says.</span></div>
        <div class="field" style="margin-top:12px;max-width:220px"><label for="gd-max">Stop pushing after</label>
          <div class="row"><input class="input num" id="gd-max" type="number" min="1" max="200" value="${current ? current.max_nudges : (STATE && STATE.settings.AA_MAX_NUDGES) || 25}" style="width:90px"><span class="hint">nudges</span></div></div>
      </div>
      <div class="modal-foot">${errRow}<button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("target")}${current ? "Replace goal" : "Set goal"}</button></div>`);
    $("[data-go]", s).addEventListener("click", () => {
      const text = $("#gd-text", s).value.trim();
      if (!text) { $("[data-err]", s).innerHTML = icon("triangle-alert", "sm") + "Describe the goal first."; return; }
      run(s, "goal_set", { session: session.id, goal: text, check: $("#gd-check", s).value.trim(), max_nudges: $("#gd-max", s).value }, `Goal set for ${session.name}`, "target");
    });
    $("#gd-sug", s).addEventListener("click", async (e) => {
      const b = e.currentTarget, hint = $("#gd-hint", s), was = b.innerHTML;
      b.disabled = true; b.innerHTML = icon("sparkles") + "Reading the session…";
      const [g] = await suggest(session.id);
      b.disabled = false; b.innerHTML = was;
      if (!g || g.state === "error") { hint.style.color = "var(--bad)"; hint.textContent = "Could not read its history: " + (g ? g.why : "no answer"); return; }
      if (g.goal && g.state !== "has_goal") $("#gd-text", s).value = g.goal;
      hint.style.color = "";
      hint.innerHTML = `${suggestPill(g)} ${esc(g.why)}${g.goal ? " Edit it before you set it." : ""}`;
    });
    return s;
  }

  /* ── Goals from history ── the supervisor reads what you typed in a session and where the agent
     left off, and proposes the goal. Nothing is set until you say so. */
  const SUGGEST = { open: ["run", "Work left"], done: ["good", "Finished"], needs_you: ["warn", "Waiting on you"], unclear: ["", "No clear goal"], has_goal: ["", "Has a goal"], error: ["bad", "Could not read"] };
  const suggestPill = (g) => { const [c, t] = SUGGEST[g.state] || ["", g.state]; return `<span class="pill ${c}">${t}</span>`; };
  async function suggest(spec) {
    let res;
    try { res = await AA.op("goal_suggest", { session: spec }); } catch (e) { res = { ok: false, text: e.message }; }
    if (!res.ok) return [{ state: "error", why: res.text, goal: "", session: spec, session_id: spec }];
    try { return JSON.parse(res.text); } catch (_) { return [{ state: "error", why: "unexpected answer", goal: "", session: spec, session_id: spec }]; }
  }
  // "Set all goals": one proposal per session that has no goal, reviewed in one place, set in one click.
  function suggestDialog() {
    const st = STATE || { sessions: [] };
    const todo = live(st).filter((x) => !x.goal);
    if (!todo.length) { toast(live(st).length ? "Every live session already has a goal" : "No live sessions", "target"); return; }
    const name = (id) => (todo.find((x) => x.id === id) || {}).name || id;
    const s = modal(`<div class="modal-head"><h2>Set all goals from session history</h2><p>For each session without a goal, the supervisor reads what you asked for and where the agent left off, and proposes a goal. Nothing is set until you confirm.</p></div>
      <div class="modal-body" id="sg-body"><div class="sg-wait"><span class="eq"><i></i><i></i><i></i><i></i></span><span>Reading <b id="sg-n">0</b> of ${todo.length} session${todo.length > 1 ? "s" : ""}. A few seconds each.</span></div></div>
      <div class="modal-foot"><label class="check" id="sg-all-wrap" hidden><input type="checkbox" id="sg-all">Select all</label>${errRow}<span class="hint" id="sg-note"></span><button class="btn" data-close>Cancel</button><button class="btn primary" data-go disabled>${icon("target")}Set goals</button></div>`, true);
    s.querySelector(".modal").style.width = "min(900px, 100%)";
    const go = $("[data-go]", s);
    const boxes = () => $$(".sg input[type=checkbox]:not(:disabled)", s);
    const count = () => {
      const all = boxes(), n = all.filter((b) => b.checked).length;
      go.disabled = !n;
      go.innerHTML = icon("target") + (!n ? "Set goals" : n === all.length && n > 1 ? `Set all ${n} goals` : `Set ${n} goal${n > 1 ? "s" : ""}`);
      $("#sg-all", s).checked = n > 0 && n === all.length;
      $("#sg-note", s).textContent = n ? "Idle sessions are woken and start working." : "";
    };
    let read = 0;
    Promise.all(todo.map((x) => suggest(x.id).then((r) => { read++; const el = $("#sg-n", s); if (el) el.textContent = read; const g = r[0] || { state: "error", why: "no answer", goal: "" }; g.session_id = x.id; g.session = x.name; return g; }))).then((list) => {
      if (!s.isConnected) return;
      const order = { open: 0, needs_you: 1, done: 2, unclear: 3, has_goal: 4, error: 5 };
      list.sort((a, b) => (order[a.state] ?? 9) - (order[b.state] ?? 9));
      $("#sg-body", s).innerHTML = list.map((g) => {
        const can = !!g.goal && g.state !== "has_goal" && g.state !== "error";
        return `<div class="sg${can ? "" : " off"}" data-id="${esc(g.session_id)}">
          <label class="check"><input type="checkbox" ${g.state === "open" ? "checked" : ""} ${can ? "" : "disabled"} aria-label="Set this goal"></label>
          <div class="grow"><div class="hd"><b>${esc(g.session)}</b>${suggestPill(g)}<span class="why">${esc(g.why)}</span></div>
          ${can ? `<textarea class="input" rows="2" aria-label="Goal for ${esc(g.session)}">${esc(g.goal)}</textarea>` : ""}</div></div>`;
      }).join("");
      $("#sg-all-wrap", s).hidden = boxes().length < 2;
      count();
    });
    s.addEventListener("change", (e) => {
      if (e.target.id === "sg-all") boxes().forEach((b) => { b.checked = e.target.checked; });
      count();
    });
    go.addEventListener("click", async () => {
      const rows = $$(".sg", s).filter((r) => { const b = r.querySelector("input[type=checkbox]"); return b.checked && !b.disabled; });
      go.disabled = true; s.dataset.busy = "1";
      let ok = 0; const failed = [];
      for (const r of rows) {
        const text = r.querySelector("textarea").value.trim();
        if (!text) continue;
        let res; try { res = await AA.op("goal_set", { session: r.dataset.id, goal: text }); } catch (e) { res = { ok: false, text: e.message }; }
        if (res.ok) { ok++; r.remove(); } else failed.push(`${name(r.dataset.id)}: ${res.text}`);
      }
      delete s.dataset.busy;
      document.dispatchEvent(new CustomEvent("aa-changed"));
      if (failed.length) { $("[data-err]", s).innerHTML = icon("triangle-alert", "sm") + esc(failed.join(" · ")); count(); return; }
      close(s);
      toast(`${ok} goal${ok === 1 ? "" : "s"} set`, "target");
    });
    return s;
  }

  const resumeCmd = (s) => s.agent === "codex"
    ? `cd ${JSON.stringify(s.cwd)} && codex resume ${s.id}${s.mode === "bypassPermissions" ? " --dangerously-bypass-approvals-and-sandbox" : ""}`
    : `cd ${JSON.stringify(s.cwd)} && claude --resume ${s.id}${s.mode && s.mode !== "default" ? " --permission-mode " + s.mode : ""}`;

  // A goal that is running can be put on hold, and so can one that would re-arm by itself when
  // you type in the session (waiting on you, stalled).
  const canPause = (s) => !!s.goal || (!!s.last_goal && ["blocked", "stalled"].includes(s.last_goal.status));
  // The ⋯ menu of one session (list row and detail page share it).
  const mates = (s) => (STATE.sessions || []).some((x) => x.id !== s.id && x.cwd === s.cwd && x.machine === s.machine && x.status !== "dead" && x.status !== "ended");
  function sessionMenu(s) {
    const alive = s.status !== "dead" && s.status !== "ended";
    return `<div class="menu" hidden style="right:0;top:calc(100% + 4px)">
      <button data-act="send" data-id="${s.id}">${icon("send")}Send a message</button>
      ${alive && s.lead !== "you" && mates(s) ? `<button data-act="lead" data-id="${s.id}" title="It splits the work in this folder into cards and gives them to the other sessions there">${icon("flag")}Make it the lead of its folder</button>` : ""}
      ${alive && s.lead === "you" ? `<button data-act="unlead" data-id="${s.id}" title="With three or more sessions in a folder, the Claude Code session open longest leads">${icon("flag")}Stop choosing it as the lead</button>` : ""}
      <button data-act="rename" data-id="${s.id}">${icon("pencil")}Rename${alive ? " it and its terminal" : ""}</button>
      <button data-act="goal" data-id="${s.id}">${icon("target")}${s.goal ? "Change the goal" : paused(s) ? "Set a new goal" : "Set a goal"}</button>
      ${paused(s) ? `<button data-act="unpause" data-id="${s.id}" title="Check, push and wake it for this goal again">${icon("play")}Resume the goal</button>` : ""}
      ${canPause(s) ? `<button data-act="pause" data-id="${s.id}" title="Stop checking, pushing and waking it for this goal until you resume it">${icon("pause")}Pause the goal</button>` : ""}
      ${s.goal || paused(s) ? `<button data-act="done" data-id="${s.id}">${icon("circle-check")}Mark goal done</button><button data-act="cancel" data-id="${s.id}">${icon("x")}Drop the goal</button>` : ""}
      <hr>
      ${alive ? `<button data-act="wake" data-id="${s.id}" title="Type a continue prompt into its terminal">${icon("zap")}Nudge it now</button>` : `<button data-act="resume" data-id="${s.id}">${icon("play")}Reopen the session</button>`}
      ${alive ? `<button data-act="run" data-id="${s.id}">${icon("microchip")}Change model or effort</button><button data-act="compact" data-id="${s.id}" title="Type /compact into it${s.status === "busy" ? " when it stops" : ""}">${icon("minimize-2")}Compact its context</button>` : ""}
      <button data-copy="${esc(resumeCmd(s))}" data-copy-label="Resume command copied">${icon("terminal")}Copy resume command</button>
      <button data-copy="${esc(s.id)}" data-copy-label="Session ID copied">${icon("copy")}Copy session ID</button>
    </div>`;
  }
  function act(name, id) {
    const s = (STATE.sessions || []).find((x) => x.id === id);
    if (!s) return;
    if (name === "send") return sendDialog(s.name);
    if (name === "goal") return goalDialog(s, s.goal);
    if (name === "rename") return renameDialog(s);
    if (name === "lead") return run(null, "lead", { session: s.id }, `${s.name} leads its folder`, "flag");
    if (name === "unlead") return run(null, "lead", { session: s.id, on: "false" }, `${s.name} is no longer your choice of lead`, "flag");
    if (name === "run") return runDialog(s);
    if (name === "compact") return runDialog(s, true);
    if (name === "wake") return run(null, "wake", { to: s.id }, `Typed a nudge into ${s.name}`, "zap");
    if (name === "resume") return run(null, "resume", { session: s.id }, `Reopening ${s.name}`, "play");
    const g = s.goal || s.last_goal || {};
    if (name === "pause") return run(null, "goal_pause", { session: s.id, reason: "from the dashboard" }, `Paused ${s.name}'s goal`, "pause");
    if (name === "unpause") return run(null, "goal_resume", { session: s.id, reason: "from the dashboard" }, `Resumed ${s.name}'s goal`, "play");
    if (name === "done") return confirm({ title: `Mark ${s.name}'s goal done?`, body: esc(g.text), action: "Mark done", icon: "circle-check", onConfirm: () => run(null, "goal_done", { session: s.id, evidence: "marked done from the dashboard" }, "Goal marked done", "circle-check") });
    if (name === "cancel") return confirm({ title: `Drop ${s.name}'s goal?`, body: "The session stops being pushed to finish it. " + esc(g.text), action: "Drop goal", danger: true, onConfirm: () => run(null, "goal_cancel", { session: s.id, reason: "dropped from the dashboard" }, "Goal dropped", "x") });
  }

  // A better name for a session, and its terminal tab named after it. Suggestions come from its
  // folder and its goal, which say more than "claude" or "node".
  const slug = (t) => String(t || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32).replace(/-+$/, "");
  function nameIdeas(s) {
    const dir = slug(String(s.cwd || "").split("/").filter(Boolean).pop());
    const g = (s.goal || s.last_goal || {}).text || "";
    const words = g.toLowerCase().replace(/[^a-z0-9 ]+/g, " ").split(/\s+/).filter((w) => w.length > 2 && !STOP.has(w)).slice(0, 3);
    const out = [dir && (s.agent === "codex" ? dir + "-codex" : dir), words.length ? slug((dir ? dir.split("-")[0] + "-" : "") + words.join("-")) : ""];
    if (dir && s.agent !== "codex") out.push(dir + "-claude");
    const taken = new Set((STATE.sessions || []).filter((x) => x.id !== s.id && x.status !== "dead" && x.status !== "ended").map((x) => x.name));
    return [...new Set(out.filter(Boolean))].filter((n) => n !== s.name && !taken.has(n));
  }
  const numTag = (s) => (s && s.num ? `<span class="anum" title="Agent #${s.num}: send to it as #${s.num}${s.named ? "" : ". Its name only says which folder it started in: rename it with the pencil"}">#${s.num}</span>` : "");
  const STOP = new Set("the and for with that this into from when then make sure every keep until done all any are its not but has have was will can use using new get got".split(" "));
  // The model and effort a session runs on. Claude Code's own /model and /effort would also
  // change the default for every new session, so a change here restarts just this one in its
  // terminal, on the same conversation, with --model and --effort.
  const RUN_MODELS = [["claude-opus-5-6", "Opus 5.6"], ["claude-opus-5-6[1m]", "Opus 5.6, 1M context"], ["claude-opus-5-5", "Opus 5.5"], ["claude-sonnet-5-6", "Sonnet 5.6"], ["claude-sonnet-5-5", "Sonnet 5.5"], ["claude-haiku-5-5", "Haiku 5.5"], ["claude-fable-5-2", "Fable 5.2"]];
  const EFFORTS = [["low", "Low"], ["medium", "Medium"], ["high", "High"], ["xhigh", "Extra high"], ["max", "Max"]];
  function modelName(m) {
    if (!m) return "";
    const k = RUN_MODELS.find((x) => x[0] === m);
    if (k) return k[1];
    const c = /^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(\[1m\])?$/.exec(m);
    return c ? `${c[1][0].toUpperCase() + c[1].slice(1)} ${c[2]}${c[3] ? "." + c[3] : ""}${c[4] ? ", 1M" : ""}` : m;
  }
  function runChip(s) {
    if (!s.model && !s.run_queued) return "";
    const t = [modelName(s.model), s.effort].filter(Boolean).join(" · ");
    return `<span class="chip runchip" title="${esc(`Its last turn ran on ${s.model || "?"}${s.effort ? ", effort " + s.effort : ""}`)}${s.run_queued ? esc(`. When it stops: ${s.run_queued}`) : ""}">${icon("microchip")}${esc(t || "…")}${s.run_queued ? `<span class="rq">${icon("hourglass")}</span>` : ""}</span>`;
  }
  // The models and efforts there are for a kind of agent; Codex's come from its own list.
  const modelsFor = (kind, info) => kind === "codex" ? (info.codex_models || []).map((x) => [x.slug, x.name]) : RUN_MODELS;
  const effortName = (e) => (EFFORTS.find((x) => x[0] === e) || [e, e[0].toUpperCase() + e.slice(1)])[1];
  function effortsFor(kind, info, model) {
    if (kind !== "codex") return EFFORTS;
    const m = (info.codex_models || []).find((x) => x.slug === model);
    return (m && m.efforts && m.efforts.length ? m.efforts : ["low", "medium", "high", "xhigh"]).map((e) => [e, effortName(e)]);
  }
  async function runDialog(s, compactOnly) {
    let info = {};
    if (s.agent === "codex" && !compactOnly) try { info = await AA.startinfo(); } catch (e) { return toast("The supervisor did not answer: " + e.message, "triangle-alert"); }
    const codex = s.agent === "codex", busy = s.status === "busy" || s.status === "waiting";
    const all = modelsFor(s.agent, info), models = all.some((x) => x[0] === s.model) || !s.model ? all : [[s.model, modelName(s.model)]].concat(all);
    const showRun = !compactOnly;
    const effortDrop = (model, was) => { const l = effortsFor(s.agent, info, model), has = l.some((x) => x[0] === was); return dropdown({ attrs: 'id="re"', label: "Effort", value: has ? was : "", options: (has ? [] : [["", "Keep it"]]).concat(l) }); };
    const m = modal(`<div class="modal-head"><h2>${compactOnly ? "Compact" : "Model and effort for"} ${s.num ? "#" + s.num + " " : ""}${esc(s.name)}</h2><p>${showRun && codex
      ? `Holds from its next turn, for this conversation only. Nothing restarts, and a turn that is running goes on as it is.`
      : showRun
      ? `A new model or effort restarts it in its terminal on the same conversation, with <code>--model</code> and <code>--effort</code> for this session only. Your default for new sessions stays as it is. Anything it runs in the background stops with it.`
      : `Types <code>/compact</code> into it: its conversation so far is summed up to free its context.`}${busy && !(showRun && codex) ? " <b>It is working, so this happens when it stops.</b>" : ""}</p></div>
      <div class="modal-body">
        ${showRun ? `<div class="run-grid"><div class="field"><label>Model</label>${dropdown({ attrs: 'id="rm"', value: s.model || "", options: (s.model ? [] : [["", "Unknown: keep it"]]).concat(models) })}</div>
        <div class="field"><label>Effort</label><span id="re-w">${effortDrop(s.model, s.effort)}</span></div></div>
        <label class="kb-tell"><input type="checkbox" id="rc">Compact its context too</label>` : `<input type="checkbox" id="rc" checked hidden>`}
        <div class="field" id="rf-w"${showRun ? " hidden" : ""}><label for="rf">What the summary should keep <span class="muted">(optional)</span></label><input class="input" id="rf" maxlength="400" placeholder="e.g. the open TODOs and the last eval numbers"></div>
        ${s.run_queued ? `<div class="notice" style="margin-top:12px">${icon("hourglass")}<div>Already waiting for it to stop: ${esc(s.run_queued)}. This replaces it.</div></div>` : ""}
      </div>
      <div class="modal-foot"><div class="hint" data-err style="color:var(--bad);display:flex;gap:6px;align-items:flex-start;margin-right:auto;text-align:left"></div><button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon(!showRun ? "minimize-2" : codex ? "check" : "rotate-cw")}${showRun ? "Apply" : "Compact"}</button></div>`);
    const rc = $("#rc", m);
    if (showRun && codex) m.addEventListener("change", (e) => { if (e.target.id === "rm") { $("#re-w", m).innerHTML = effortDrop(e.target.value, $("#re", m).value); hydrate(m); } });
    if (showRun) rc.addEventListener("change", () => { $("#rf-w", m).hidden = !rc.checked; });
    $("[data-go]", m).addEventListener("click", () => {
      const a = { session: s.id };
      if (showRun) {
        const mv = $("#rm", m).value, ev = $("#re", m).value;
        if (mv && mv !== s.model) a.model = mv;
        if (ev && ev !== s.effort) a.effort = ev;
      }
      if (rc.checked) { a.compact = "true"; a.focus = $("#rf", m).value.trim(); }
      if (!a.model && !a.effort && !a.compact) return close(m);
      run(m, "run_set", a, null, a.model || a.effort ? "rotate-cw" : "minimize-2");
    });
  }

  // Open a new Claude Code or Codex session, where Settings says terminals open.
  async function startDialog() {
    let info; try { info = await AA.startinfo(); } catch (e) { return toast("The supervisor did not answer: " + e.message, "triangle-alert"); }
    const where = { vscode: "a VS Code terminal", tmux: "tmux" }[info.target] || "a Terminal window";
    const kinds = [["claude", "Claude Code"], ["codex", "Codex"]].filter(([k]) => info[k]);
    if (!kinds.length) return toast("Neither Claude Code nor Codex is installed on this computer", "triangle-alert");
    const m = modal(`<div class="modal-head"><h2>New agent</h2><p>It opens in ${where}, as set in <a href="settings.html">Settings</a>.</p></div>
      <div class="modal-body na-body">
        <div class="field"><label>Agent</label><div class="seg" id="na-kind" role="group" aria-label="Agent">${kinds.map(([k, n]) => `<button type="button" data-k="${k}" aria-pressed="false">${n}</button>`).join("")}</div></div>
        <div class="field"><label for="na-dir">Folder</label><input class="input mono" id="na-dir" value="${esc(info.folders[0] || "~")}" spellcheck="false" autocomplete="off">
          ${info.folders.length > 1 ? `<div class="rn-ideas">${info.folders.slice(0, 6).map((f) => `<button type="button" class="chip" data-dir="${esc(f)}" title="${esc(f)}">${esc(f.split("/").pop() || f)}</button>`).join("")}</div>` : ""}</div>
        <div class="run-grid"><div class="field"><label>Model</label><span id="na-m"></span></div><div class="field"><label>Effort</label><span id="na-e"></span></div></div>
        <div class="field"><label for="na-name">Name <span class="muted">(optional)</span></label><input class="input mono" id="na-name" maxlength="40" spellcheck="false" placeholder="after the work it does, e.g. login-tests"></div>
        <div class="field"><label for="na-msg">First message <span class="muted">(optional)</span></label><textarea class="input" id="na-msg" rows="3" placeholder="What it should do"></textarea></div>
        <label class="kb-tell"><input type="checkbox" id="na-yolo">Let it work without asking for permission</label>
      </div>
      <div class="modal-foot">${errRow}<button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("plus")}Start</button></div>`);
    let kind = "";
    const drawEffort = () => {
      const list = effortsFor(kind, info, $("#na-mv", m).value);
      const was = $("#na-ev", m)?.value || "";
      $("#na-e", m).innerHTML = dropdown({ attrs: 'id="na-ev"', label: "Effort", value: list.some((x) => x[0] === was) ? was : "", options: [["", "Its default"]].concat(list) });
      hydrate(m);
    };
    const pick = (k) => {
      kind = k;
      $$("#na-kind button", m).forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.k === k)));
      $("#na-m", m).innerHTML = dropdown({ attrs: 'id="na-mv"', label: "Model", value: "", options: [["", "Its default"]].concat(modelsFor(k, info)) });
      $("#na-yolo", m).checked = !!(info.yolo || {})[k];
      drawEffort();
    };
    pick(kinds[0][0]);
    m.addEventListener("click", (e) => {
      const k = e.target.closest("[data-k]"), d = e.target.closest("[data-dir]");
      if (k) pick(k.dataset.k);
      if (d) $("#na-dir", m).value = d.dataset.dir;
    });
    m.addEventListener("change", (e) => { if (e.target.id === "na-mv") drawEffort(); });
    $("[data-go]", m).addEventListener("click", () => run(m, "start", { agent: kind, cwd: $("#na-dir", m).value.trim(), model: $("#na-mv", m).value, effort: $("#na-ev", m).value,
      name: $("#na-name", m).value.trim().replace(/\s+/g, "-"), prompt: $("#na-msg", m).value.trim(), yolo: $("#na-yolo", m).checked ? "true" : "false" }, null, "plus"));
  }

  function renameDialog(s) {
    const alive = s.status !== "dead" && s.status !== "ended", ideas = nameIdeas(s);
    const vs = s.host === "vscode";
    const m = modal(`<div class="modal-head"><h2>Rename ${s.num ? "#" + s.num + " " : ""}${esc(s.name)}</h2><p>Name it after the work it does, not the folder: other sessions send to it by this name${s.num ? ` or by #${s.num}, which stays` : ""}. One word: letters, digits and dashes.${s.aliases && s.aliases.length ? ` Its old names still reach it: ${s.aliases.map(esc).join(", ")}.` : ""}</p></div>
      <div class="modal-body">
        <div class="field"><label for="rn">Name</label><input class="input mono" id="rn" value="${esc(s.name)}" maxlength="40" spellcheck="false"></div>
        ${ideas.length ? `<div class="rn-ideas"><span class="muted">Ideas:</span>${ideas.map((n) => `<button type="button" class="chip" data-idea="${esc(n)}">${esc(n)}</button>`).join("")}</div>` : ""}
        ${alive ? `<label class="kb-tell"><input type="checkbox" id="rt" checked>Rename its ${vs ? "VS Code " : ""}terminal tab too</label>` : ""}
      </div>
      <div class="modal-foot"><div class="hint" data-err style="color:var(--bad);display:flex;gap:6px;align-items:flex-start;margin-right:auto;text-align:left"></div><button class="btn" data-close>Cancel</button><button class="btn primary" data-go>${icon("pencil")}Rename</button></div>`);
    const input = $("#rn", m);
    m.addEventListener("click", (e) => { const b = e.target.closest("[data-idea]"); if (b) { input.value = b.dataset.idea; input.focus(); } });
    const go = () => {
      const name = input.value.trim().replace(/\s+/g, "-");
      const t = $("#rt", m);
      if (name === s.name) {
        if (t && t.checked) return run(m, "terminal_title", { session: s.id }, `Named ${s.name}'s terminal`, "pencil");
        return close(m);
      }
      run(m, "rename", { session: s.id, name, terminal: t && t.checked ? "true" : "false" }, `${s.name} is now ${name}`, "pencil");
    };
    $("[data-go]", m).addEventListener("click", go);
    input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); go(); } });
    setTimeout(() => { input.focus(); input.select(); }, 30);
  }

  function closeMenus(except) {
    $$(".menu").forEach((m) => { if (m !== except) m.hidden = true; });
    $$(".dd-btn[aria-expanded=true]").forEach((b) => { if (!except || !b.parentElement.contains(except)) b.setAttribute("aria-expanded", "false"); });
  }

  document.addEventListener("click", (e) => {
    const opt = e.target.closest("[data-dd]");
    if (opt) { e.preventDefault(); e.stopPropagation(); return void chooseDropdown(opt); }
    const sc = e.target.closest("[data-start-codex]");
    if (sc) { e.preventDefault(); sc.disabled = true; return void run(null, "codex_start", { pid: sc.dataset.startCodex }, "Typed a first message into it; it joins in a few seconds", "play").finally(() => { sc.disabled = false; }); }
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
      if (menu) { closeMenus(menu); menu.hidden = !menu.hidden; if (menu.classList.contains("dd-menu")) placeDropdown(menu); }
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
  let renderPage = null, linked = false, misses = 0, lastAt = 0;
  // One missed answer is a restart of a second or a busy computer: ask again soon, and only then say
  // so. It is said above the page, which keeps what it shows and goes on by itself after that.
  function down(e) {
    const main = $("main.page");
    misses++;
    if (window.AA && AA.live && misses < 5) setTimeout(() => { if (misses) refresh(); }, 1000);
    if (!main || (STATE && misses < 4)) return;
    let n = $("#sup-down");
    if (!n) { n = document.createElement("div"); n.id = "sup-down"; main.prepend(n); }
    const long = misses >= 4;
    n.className = "notice" + (long ? " bad" : "");
    n.innerHTML = `${icon(long ? "triangle-alert" : "refresh-cw")}<div><strong>${long ? "The supervisor is not answering." : "Connecting to the supervisor…"}</strong>${long ? ` ${esc(e.message)}<div class="hint" style="margin-top:4px">${STATE ? `This page shows what it said at ${esc(new Date(lastAt).toTimeString().slice(0, 5))}. ` : ""}It goes on by itself once the supervisor answers. If this stays, start it with <code>agent-agent install</code>.</div>` : ""}</div>`;
  }
  async function refresh() {
    try {
      STATE = await AA.state();
      misses = 0; lastAt = Date.now();
      $("#sup-down")?.remove();
    } catch (e) {
      down(e);
      renderSidebar(); renderTopbar(); renderTabbar(); setTheme(document.documentElement.dataset.theme || "light");
      return;
    }
    // don't redraw under an open menu, dialog or a field the user is typing in
    const busy = $$(".menu").some((m) => !m.hidden && !m.closest(".sidebar")) || $(".scrim:not([hidden])") || (document.activeElement && /INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName) && !document.activeElement.closest(".toolbar"));
    renderSidebar(); renderTopbar(); renderTabbar();
    if (renderPage && !busy) { renderPage(STATE); }
    if (!linked) { linked = true; const to = sendParam(); if (to != null) sendDialog(to || "all", true); }
    hydrate();
    setTheme(document.documentElement.dataset.theme || "light");
  }
  function page(fn) {
    renderPage = fn;
    refresh().then(openAccounts);
    loadAccounts();
    if (window.AA && AA.live) setInterval(() => { if (!document.hidden) refresh(); }, 4000);
    document.addEventListener("aa-changed", () => { closeMenus(); refresh(); });
    document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
  }

  // is the page laid out by the window's height (the same rule as .page.fit in agent.css)?
  const fits = () => matchMedia("(min-width: 1101px) and (min-height: 700px)").matches && !!document.querySelector(".page.fit");
  window.UI = { startBtn, errRow, fits, runChip, runDialog, modelName, $, $$, esc, icon, hydrate, toast, setTheme, close, modal, confirm, rel, clock, home, short, limitOf, sessionPill, goalPill, hostChip, agentChip, machineChip, checkChip, latestLine, sessionMenu, dropdown, modelSelect, modelOf, defaultModel, sendDialog, goalDialog, suggestDialog, startDialog, renameDialog, numTag, resumeCmd, run, page, live, needsYou, paused, canPause, SESSION, GOAL, EVENT, state: () => STATE };
  renderSidebar(); renderTopbar(); renderTabbar(); hydrate(); labelCells();
  setTheme(document.documentElement.dataset.theme || "light");
})();
