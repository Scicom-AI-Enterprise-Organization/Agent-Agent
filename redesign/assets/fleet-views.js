/* Three more ways to see the fleet, beside the tiles of fleet.js: a timeline, a swarm and columns.
   They share its lanes, words, colours and side panel; only the drawing differs. */
(function () {
  const { esc, icon, home } = UI;
  const F = window.Fleet, { lane, held, line, strip, put, base, pulseOf, pulse, longest, byNum, byStop, loadPulse, pendLine, pendTip, span, hhmm } = F;
  const NAMES = { needs: "Needs you", working: "Working", waiting: "Waiting", quiet: "Quiet", gone: "Exited" };
  const ORDER = { needs: longest, working: byNum, waiting: byNum, quiet: byStop, gone: byStop };
  const lanes = (rows) => Object.keys(NAMES).map((k) => [k, rows.filter((s) => lane(s) === k).sort(ORDER[k])]);
  const name = (s) => `<a href="session.html?id=${esc(s.id)}" data-peek="${esc(s.id)}" title="${esc(s.name + " · " + home(s.cwd))}">${esc(s.name)}</a>`;
  const time = (s) => `<time title="${esc(held(s)[1])}">${held(s)[0]}</time>`;
  const answer = (s) => (s.status === "waiting" ? "" : `<button class="btn sm" data-act="send" data-id="${esc(s.id)}">Answer it</button>`);
  const unread = (s) => (s.unread ? `<span class="fl-un" title="${s.unread} unread message${s.unread > 1 ? "s" : ""}">${s.unread}</span>` : "");
  // what is left of the window under el, so a view can fill the screen without making the page scroll
  const room = (el) => innerHeight - (el.getBoundingClientRect().top + scrollY) - 18;

  /* ── timeline: a line per session, all on one clock ── */
  function timeline(el, rows, opt) {
    loadPulse();
    const p = pulse(), row = (s) => { const l = lane(s); return `<div class="tm-r ${l}" data-peek="${esc(s.id)}"><span class="tm-n"><i></i>${name(s)}${unread(s)}</span>${strip(pulseOf(s).bar)}<span class="tm-x" title="${esc(line(s))}">${esc(line(s))}</span><span class="tm-e">${l === "needs" ? answer(s) : ""}${time(s)}</span></div>`; };
    const fresh = (p) => `<div class="tm-r new" title="${esc(pendTip(p))}"><span class="tm-n"><i></i>Codex</span><span></span><span class="tm-x">Type in it to start${opt.byFolder ? "" : " · " + esc(base(p.cwd))}</span><span class="tm-e"><time>${span(Date.now() - new Date(p.started))}</time></span></div>`;
    let groups;
    if (opt.byFolder) {
      const dirs = {};
      rows.forEach((s) => (dirs[s.cwd] = dirs[s.cwd] || []).push(s));
      opt.pending.forEach((p) => (dirs[p.cwd] = dirs[p.cwd] || []));
      groups = Object.entries(dirs).sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0])).map(([d, ss]) => `<section><h2 title="${esc(home(d))}">${icon("folder")}${esc(base(d))}</h2>${ss.sort(byNum).map(row).join("")}${opt.pending.filter((p) => p.cwd === d).map(fresh).join("")}</section>`);
    } else groups = lanes(rows).filter((x) => x[1].length).map(([k, ss]) => `<section aria-label="${NAMES[k]}">${ss.map(row).join("")}</section>`).concat(opt.pending.length ? `<section aria-label="Not started">${opt.pending.map(fresh).join("")}</section>` : []);
    const t0 = p.from && +new Date(p.from), t1 = p.until && +new Date(p.until);
    const ax = t0 ? [0, 1, 2].map((i) => `<span>${hhmm(t0 + (i * (t1 - t0)) / 3)}</span>`).join("") + "<span>now</span>" : "";
    put(el, rows.length || opt.pending.length ? `<div class="tm${rows.some((s) => lane(s) === "needs" && answer(s)) ? " ask" : ""}"><div class="tm-ax"><span></span><div>${ax}</div><span>Doing now</span><span></span></div>${groups.join("")}</div>${pendLine(opt.pending)}` : opt.empty);
  }

  /* ── columns: a column per lane, each scrolling by itself ── */
  function columns(el, rows, opt) {
    loadPulse();
    const all = lanes(rows), only = opt.filtered;
    const shown = all.filter(([k, ss]) => ss.length || (!only && k !== "gone"));
    const item = (s, k) => `<div class="co-i" data-peek="${esc(s.id)}"><div class="co-h">${name(s)}${unread(s)}${k === "working" ? strip(pulseOf(s).bar) : ""}${time(s)}</div>${k === "quiet" || k === "gone" ? "" : `<p title="${esc(line(s))}">${esc(line(s))}</p>`}${k === "needs" ? answer(s) : ""}</div>`;
    put(el, rows.length ? `<div class="co" style="--h:${Math.max(420, room(el))}px;--c:${shown.map(([k]) => ({ needs: "1.15fr", working: "1.35fr", waiting: "1.15fr" }[k] || ".9fr")).join(" ")}">${shown.map(([k, ss]) => `<section class="co-c ${k}"><h2><b>${ss.length}</b>${NAMES[k]}</h2><div class="co-l" data-scroll="${k}" tabindex="0" aria-label="${NAMES[k]}">${ss.map((s) => item(s, k)).join("") || `<p class="co-0">${k === "needs" ? "Nothing is waiting on you." : "None."}</p>`}</div></section>`).join("")}</div>${pendLine(opt.pending)}` : opt.pending.length ? pendLine(opt.pending) : opt.empty);
  }

  /* ── swarm: a circle per session, together by folder, with lines between those that write to each other ── */
  const CW = 108, CH = 73; // the room one session takes: a circle and two lines of name under it
  // a name on two lines, split where it has a hyphen or a space, nearest the middle
  const short = (t, n) => (t.length > n ? t.slice(0, n - 1) + "…" : t);
  const middle = (t, n) => (t.length > n ? t.slice(0, n - 6) + "…" + t.slice(-5) : t); // folders often differ only at the end
  function twoLines(n) {
    const cut = (t) => short(t, 18);
    if (n.length <= 16) return [n];
    let at = 0;
    for (let i = 1; i < n.length - 1; i++) if (/[-_ ./]/.test(n[i]) && Math.abs(i + 1 - n.length / 2) < Math.abs(at - n.length / 2)) at = i + 1;
    return at ? [cut(n.slice(0, at)), cut(n.slice(at))] : [cut(n)];
  }
  // Each folder is a box of sessions; the biggest goes in the middle and the others as near to it as they
  // fit, trying wider and taller boxes and keeping the lowest picture. Only the folders and how many are in
  // them decide the places, so nothing moves when a session changes state.
  let kept = { key: "" };
  function layout(rows, W, H) {
    const dirs = {};
    rows.forEach((s) => (dirs[s.cwd] = dirs[s.cwd] || []).push(s));
    const list = Object.entries(dirs).sort((a, b) => b[1].length - a[1].length || a[0].localeCompare(b[0]));
    const key = JSON.stringify([W, H, list.map(([d, ss]) => [d, ss.length])]);
    if (kept.key !== key) {
      let best = null;
      for (const gap of [48, 32, 20, 8]) { // as airy as the window allows
        best = null;
        [0.7, 1, 1.4, 2, 3, 5, 9].forEach((wide) => [false, true].forEach((rows) => { const t = pack(list, W, H, wide, gap, rows); if (!best || t.tall < best.tall - 4) best = t; }));
        if (best.tall <= H) break;
      }
      kept = { key, ...best };
    }
    return { boxes: kept.boxes.map((b, i) => ({ ...b, ss: list[i][1].sort(byNum) })), h: kept.h };
  }
  function pack(list, W, H, wide, gap, inRows) {
    const most = Math.max(1, Math.floor((W - 8) / CW - 0.25)), step = list.length > 20 ? 16 : 8, done = [];
    let floor = Math.max(H, 200);
    list.forEach(([d, ss]) => {
      const n = ss.length, cols = Math.min(most, n < 3 || (n === 3 && wide > 1) ? n : Math.ceil(Math.sqrt(n * wide)), n), lines = Math.ceil(n / cols);
      const b = { d, cols, w: cols * CW + (lines > 1 ? CW / 4 : 0) + 6, h: lines * CH + 22 };
      let best = null;
      while (!best && b.w <= W) {
        for (let y = 0; y + b.h <= floor; y += step) for (let x = 0; x + b.w <= W; x += step) {
          const cost = inRows ? y * W + x : 3 * ((y + b.h / 2 - H / 2) / H) ** 2 + ((x + b.w / 2 - W / 2) / W) ** 2;
          if (best && cost >= best.cost) continue;
          if (!done.some((o) => x < o.x + o.w + gap && o.x < x + b.w + gap && y < o.y + o.h + gap && o.y < y + b.h + gap)) best = { x, y, cost };
        }
        if (!best) floor += CH;
      }
      done.push(Object.assign(b, best || { x: 0, y: floor }));
      if (!best) floor += b.h + gap; // wider than the picture: a line of its own
    });
    if (inRows) done.forEach((b) => { // each row to the middle
      if (b.row) return;
      const row = done.filter((o) => !o.row && o.y === b.y), clear = row.every((o) => done.every((q) => row.includes(q) || q.y >= o.y + o.h || q.y + q.h <= o.y));
      const dx = clear ? (W - Math.max(...row.map((o) => o.x + o.w)) - Math.min(...row.map((o) => o.x))) / 2 : 0;
      row.forEach((o) => { o.row = true; o.x += dx; });
    });
    const x0 = Math.min(...done.map((b) => b.x)), x1 = Math.max(...done.map((b) => b.x + b.w)), y0 = Math.min(...done.map((b) => b.y)), y1 = Math.max(...done.map((b) => b.y + b.h));
    const tall = y1 - y0, h = Math.max(H, tall);
    done.forEach((b) => { b.x += (W - x1 - x0) / 2; b.y += (h - y1 - y0) / 2; });
    return { boxes: done, h, tall };
  }
  function swarm(el, rows, opt) {
    loadPulse();
    if (!rows.length && !opt.pending.length) return put(el, opt.empty);
    const by = Object.fromEntries(lanes(rows)), wide = innerWidth > 1100, side = by.needs.length > 0;
    const W = Math.max(260, el.clientWidth - (side && wide ? 256 : 0) - 24), H = wide ? Math.max(420, room(el) - 56) : 300;
    const { boxes, h } = layout(rows.concat(opt.pending.map((p) => ({ id: "pid-" + p.pid, cwd: p.cwd, num: 1e9 + p.pid, fresh: p }))), W, H), at = {};
    boxes.forEach((b) => b.ss.forEach((s, i) => {
      const r = Math.floor(i / b.cols), bar = [...(pulseOf(s).bar || "")], share = bar.reduce((a, c) => a + (+c || 0), 0) / 324;
      at[s.id] = { x: b.x + 3 + CW * ((i % b.cols) + 0.5 + (r % 2 ? 0.25 : 0)), y: b.y + 38 + r * CH, r: 8 + 10 * Math.sqrt(share) };
    }));
    const talk = {};
    opt.messages.forEach((m) => { if (at[m.from_id] && at[m.to_id] && m.from_id !== m.to_id) { const k = [m.from_id, m.to_id].sort().join("|"); talk[k] = (talk[k] || 0) + 1; } });
    const f = (n) => n.toFixed(1);
    const lines = Object.entries(talk).map(([k, n]) => { const [i, j] = k.split("|"), a = at[i], b = at[j]; return `<path data-a="${esc(i)}" data-b="${esc(j)}" d="M${f(a.x)} ${f(a.y)}Q${f((a.x + b.x) / 2 - (b.y - a.y) * 0.14)} ${f((a.y + b.y) / 2 + (b.x - a.x) * 0.14)} ${f(b.x)} ${f(b.y)}" stroke-width="${f(Math.min(5, 0.8 + Math.sqrt(n) * 0.7))}"/>`; }).join("");
    const node = (s) => {
      if (s.fresh) { const p = at[s.id]; return `<g class="sw-n new"><title>${esc(pendTip(s.fresh))}</title><rect class="hit" x="${f(p.x - CW / 2 + 4)}" y="${f(p.y - 20)}" width="${CW - 8}" height="${CH - 5}" rx="3"/><circle class="b" cx="${f(p.x)}" cy="${f(p.y)}" r="8"/><text x="${f(p.x)}" y="${f(p.y + 30)}"><tspan x="${f(p.x)}">Codex</tspan><tspan x="${f(p.x)}" dy="12">type to start</tspan></text></g>`; }
      const l = lane(s), p = at[s.id], nm = twoLines(s.name);
      return `<a class="sw-n ${l}" href="session.html?id=${esc(s.id)}" data-peek="${esc(s.id)}" aria-label="${esc(s.name + ", " + NAMES[l] + ": " + line(s))}"><title>${esc(`${s.name} · ${NAMES[l]}${held(s)[0] ? " · " + held(s)[1] : ""}\n${line(s)}`)}</title>
        <rect class="hit" x="${f(p.x - CW / 2 + 4)}" y="${f(p.y - 20)}" width="${CW - 8}" height="${CH - 5}" rx="3"/>${l === "working" || l === "needs" ? `<circle class="p" cx="${f(p.x)}" cy="${f(p.y)}" r="${f(p.r)}"/>` : ""}<circle class="b" cx="${f(p.x)}" cy="${f(p.y)}" r="${f(l === "needs" ? Math.max(11, p.r) : p.r)}"/>${l === "needs" ? `<text class="q" x="${f(p.x)}" y="${f(p.y + 5)}">?</text>` : ""}${s.lead ? `<text class="ld" x="${f(p.x + Math.max(l === "needs" ? 11 : 8, p.r) + 7)}" y="${f(p.y - 6)}"><title>Leads this folder: gives out the work</title>⚑</text>` : ""}<text x="${f(p.x)}" y="${f(p.y + 30)}">${nm.map((t, i) => `<tspan x="${f(p.x)}" dy="${i ? 12 : 0}">${esc(t)}</tspan>`).join("")}</text></a>`;
    };
    const svg = `<svg width="${W}" height="${f(h)}" viewBox="0 0 ${W} ${f(h)}" role="group" aria-label="Sessions by folder">${boxes.map((b) => `<rect class="sw-b" x="${f(b.x)}" y="${f(b.y)}" width="${b.w}" height="${b.h}" rx="6"/>`).join("")}<g class="sw-l">${lines}</g>${boxes.map((b) => `<text class="sw-f" x="${f(b.x + b.w / 2)}" y="${f(b.y + 14)}"><title>${esc(home(b.d))}</title>${esc(middle(base(b.d), Math.floor((b.w - 4) / 6.8)))}</text>`).join("")}${boxes.map((b) => b.ss.map(node).join("")).join("")}</svg>`;
    put(el, `<div class="sw${side ? " side" : ""}"><div class="sw-c">${svg}<p class="sw-k">A box is a folder. A bigger circle worked more in the last three hours. A line joins two sessions that wrote to each other.${rows.some((s) => s.lead) ? " ⚑ leads its folder." : ""}</p>${opt.pending.length ? pendLine(opt.pending) : ""}</div>${side ? `<aside class="sw-q" style="--h:${Math.round(h + 56)}px" data-scroll="needs"><h2>Needs you<b>${by.needs.length}</b></h2>${by.needs.map((s) => `<div class="sw-i" data-peek="${esc(s.id)}"><div class="co-h">${name(s)}${time(s)}</div><p title="${esc(line(s))}">${esc(line(s))}</p>${answer(s)}</div>`).join("")}</aside>` : ""}</div>${pendLine(opt.pending)}`);
  }
  // pointing at a session brings out who it talks with
  const light = (id) => { const g = document.querySelector(".sw-l"); if (!g) return; g.classList.toggle("on", !!id); g.querySelectorAll("path").forEach((p) => p.classList.toggle("on", !!id && (p.dataset.a === id || p.dataset.b === id))); };
  ["mouseover", "focusin"].forEach((ev) => document.addEventListener(ev, (e) => { const n = e.target.closest && e.target.closest(".sw-n"); light(n ? n.dataset.peek : null); }));

  Object.assign(F, { timeline, columns, swarm });
})();
