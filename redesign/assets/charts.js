/* Agent-Agent — charts for the Metrics page. Plain SVG and DOM, no library.
   Rules they follow: one y-axis; thin columns (24px cap) with a 4px rounded top and a square
   baseline; a 2px surface gap between stacked segments; solid hairline grid; text in text tokens,
   never the series colour; a legend for two or more series; a tooltip that lists every series at
   the hovered column, reachable with the arrow keys too; and a table twin for every chart.
   Series colours are the --s-* tokens in agent.css, validated for both themes. */
(function () {
  const NS = "http://www.w3.org/2000/svg";
  const el = (tag, attrs = {}, text) => {
    const n = document.createElementNS(NS, tag);
    for (const k in attrs) n.setAttribute(k, attrs[k]);
    if (text != null) n.textContent = text;
    return n;
  };
  const h = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    return n;
  };

  // 0, step, 2·step … up to a round maximum that covers max.
  function ticks(max) {
    if (!(max > 0)) return [0, 1];
    const raw = max / 4, mag = Math.pow(10, Math.floor(Math.log10(raw)));
    const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) || raw; // never 2.5: counts would round to 3, 5, 8
    const out = [];
    for (let v = 0; v < max + step * 0.999; v += step) out.push(+v.toFixed(6));
    return out;
  }
  const num = (v) => (v >= 100 ? Math.round(v).toLocaleString("en-US") : v >= 10 ? v.toFixed(0) : (+v.toFixed(1)).toString());

  function tooltip(host) {
    let tip = host.querySelector(".ctip");
    if (!tip) { tip = h("div", "ctip"); tip.hidden = true; host.appendChild(tip); }
    return tip;
  }

  /* Stacked columns over time.
     opt: { label, series:[{key,name,color}], buckets:[{t, gap, v:{key:number}}], fmtX(t), fmtTip(t),
            fmtV(n), unit, gapText, emptyText } */
  function columns(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const { series, buckets } = opt;
    const fmtV = opt.fmtV || num;
    const total = (b) => series.reduce((a, s) => a + (b.v[s.key] || 0), 0);
    const has = buckets.some((b) => !b.gap);

    if (series.length > 1) {
      const lg = h("div", "legend");
      series.forEach((s) => { const it = h("span"); const sw = h("i"); sw.style.background = s.color; it.append(sw, document.createTextNode(s.name)); lg.appendChild(it); });
      host.appendChild(lg);
    }
    // drawn at the width it is shown at, so axis text is the same size on a phone as on a desk
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560;
    const H = narrow ? 210 : 250, L = narrow ? 30 : 40, R = narrow ? 4 : 10, T = 12, B = 26, pw = W - L - R, ph = H - T - B;
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: has ? 0 : -1 });
    host.appendChild(svg);
    const tk = ticks(Math.max(0, ...buckets.map(total)));
    const top = tk[tk.length - 1];
    const y = (v) => T + ph - (v / top) * ph;
    tk.forEach((v) => {
      svg.appendChild(el("line", { class: "grid", x1: L, x2: W - R, y1: y(v), y2: y(v) }));
      svg.appendChild(el("text", { class: "axis", x: L - 8, y: y(v) + 4, "text-anchor": "end" }, fmtV(v)));
    });
    svg.style.touchAction = "pan-y"; // a sideways drag reads the chart, an up-down one scrolls the page
    if (!has) {
      svg.appendChild(el("text", { class: "axis empty-msg", x: L + pw / 2, y: T + ph / 2, "text-anchor": "middle" }, opt.emptyText || "No data in this window"));
      host.appendChild(tableTwin(opt, series, buckets, fmtV));
      return;
    }
    const n = buckets.length, band = pw / n, bw = Math.max(2, Math.min(24, band - 2));
    const every = Math.max(1, Math.ceil(n / (narrow ? 4 : 7)));
    const bands = [];
    buckets.forEach((b, i) => {
      const x0 = L + i * band, cx = x0 + band / 2;
      const hi = el("rect", { class: "band-hi", x: x0, y: T, width: band, height: ph });
      svg.appendChild(hi);
      if (i % every === 0) svg.appendChild(el("text", { class: "axis", x: cx, y: H - 8, "text-anchor": "middle" }, opt.fmtX(b.t, i)));
      if (!b.gap) {
        let acc = 0;
        const live = series.filter((s) => (b.v[s.key] || 0) > 0);
        live.forEach((s, k) => {
          const v = b.v[s.key], y1 = y(acc + v), y0 = y(acc);
          acc += v;
          const isTop = k === live.length - 1;
          const hgt = y0 - y1 - (k > 0 ? 2 : 0); // 2px surface gap between segments
          if (hgt < 0.75) return;
          const yy = y1, x = cx - bw / 2, r = isTop ? Math.min(4, hgt, bw / 2) : 0;
          const d = r
            ? `M${x},${yy + hgt}V${yy + r}Q${x},${yy} ${x + r},${yy}H${x + bw - r}Q${x + bw},${yy} ${x + bw},${yy + r}V${yy + hgt}Z`
            : `M${x},${yy + hgt}V${yy}H${x + bw}V${yy + hgt}Z`;
          const p = el("path", { d });
          p.style.fill = s.color;
          svg.appendChild(p);
        });
      }
      bands.push({ hi, cx, b });
    });
    // the baseline, over the marks' square ends
    svg.appendChild(el("line", { class: "grid base", x1: L, x2: W - R, y1: y(0), y2: y(0) }));

    const tip = tooltip(host);
    let cur = -1;
    function show(i) {
      if (cur >= 0) bands[cur].hi.classList.remove("on");
      cur = i;
      if (i < 0) { tip.hidden = true; return; }
      const { hi, cx, b } = bands[i];
      hi.classList.add("on");
      tip.textContent = "";
      tip.appendChild(h("div", "ctip-h", opt.fmtTip(b.t, i)));
      if (b.gap) tip.appendChild(h("div", "ctip-note", opt.gapText || "No data"));
      else {
        series.forEach((s) => {
          const row = h("div", "ctip-r");
          const key = h("i"); key.style.background = s.color;
          row.append(key, h("b", "", fmtV(b.v[s.key] || 0) + (opt.unit || "")), h("span", "", s.name));
          tip.appendChild(row);
        });
        if (series.length > 1) { const row = h("div", "ctip-r tot"); row.append(h("i"), h("b", "", fmtV(total(b)) + (opt.unit || "")), h("span", "", "Total")); tip.appendChild(row); }
      }
      tip.hidden = false;
      const box = svg.getBoundingClientRect(), hostBox = host.getBoundingClientRect();
      const px = (cx / W) * box.width + (box.left - hostBox.left);
      const left = Math.min(Math.max(8, px + 12), hostBox.width - tip.offsetWidth - 8);
      tip.style.left = (px + 12 + tip.offsetWidth > hostBox.width - 8 ? Math.max(8, px - 12 - tip.offsetWidth) : left) + "px";
      tip.style.top = (box.top - hostBox.top + 8) + "px";
    }
    const point = (e) => {
      const box = svg.getBoundingClientRect();
      const x = ((e.clientX - box.left) / box.width) * W;
      const i = Math.floor((x - L) / band);
      show(i >= 0 && i < n ? i : -1);
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point); // a tap, on a phone
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1); });
    svg.addEventListener("blur", () => show(-1));
    svg.addEventListener("focus", () => { if (cur < 0) show(n - 1); });
    svg.addEventListener("keydown", (e) => {
      if (e.key === "ArrowLeft") { e.preventDefault(); show(Math.max(0, (cur < 0 ? n : cur) - 1)); }
      if (e.key === "ArrowRight") { e.preventDefault(); show(Math.min(n - 1, cur + 1)); }
      if (e.key === "Escape") show(-1);
    });
    host.appendChild(tableTwin(opt, series, buckets, fmtV));
  }

  // The same numbers as a table, for anyone who would rather read than hover.
  function tableTwin(opt, series, buckets, fmtV) {
    const d = h("details", "tview");
    d.appendChild(h("summary", "", "Show as a table"));
    const wrap = h("div", "tview-scroll"), t = h("table", "tbl");
    const hr = h("tr");
    hr.appendChild(h("th", "", opt.timeHead || "When"));
    series.forEach((s) => hr.appendChild(h("th", "r", s.name)));
    const thead = h("thead"); thead.appendChild(hr); t.appendChild(thead);
    const tb = h("tbody");
    // rows before the first recorded bucket are not data, so they are one line, not forty
    let lead = buckets.findIndex((b) => !b.gap);
    if (lead < 0) lead = buckets.length;
    if (lead > 0) {
      const tr = h("tr"), td = h("td", "muted", lead === buckets.length ? "Nothing recorded in this window." : `Nothing recorded before ${opt.fmtTip(buckets[lead].t, lead)}.`);
      td.colSpan = series.length + 1;
      tr.appendChild(td); tb.appendChild(tr);
    }
    buckets.forEach((b, i) => {
      if (i < lead) return;
      const tr = h("tr");
      tr.appendChild(h("td", "", opt.fmtTip(b.t, i)));
      series.forEach((s) => tr.appendChild(h("td", "r num", b.gap ? "—" : fmtV(b.v[s.key] || 0))));
      tb.appendChild(tr);
    });
    t.appendChild(tb); wrap.appendChild(t); d.appendChild(wrap);
    return d;
  }

  /* Ranked horizontal bars, one hue: for comparing a few parts with each other.
     opt: { rows:[{name, value, note}], color, fmtV, emptyText } */
  function hbars(host, opt) {
    host.textContent = "";
    const rows = opt.rows.slice().sort((a, b) => b.value - a.value);
    const max = Math.max(0, ...rows.map((r) => r.value)), sum = rows.reduce((a, r) => a + r.value, 0);
    if (!sum) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing in this window")); return; }
    const box = h("div", "hbars");
    rows.forEach((r) => {
      const row = h("div", "hb");
      row.title = `${r.name}: ${r.value} (${Math.round((r.value / sum) * 100)}%)` + (r.note ? `. ${r.note}` : "");
      const track = h("div", "hb-track"), bar = h("i");
      bar.style.width = (max ? (r.value / max) * 100 : 0) + "%";
      bar.style.background = opt.color;
      if (!r.value) bar.style.display = "none";
      track.append(bar, h("b", "", (opt.fmtV || num)(r.value)));
      row.append(h("span", "hb-name", r.name), track);
      box.appendChild(row);
    });
    host.appendChild(box);
  }

  /* One whole split into parts, read beside its figures: a thin segmented bar above a list
     that names each part and gives its amount. opt: { parts:[{name, value, color}], emptyText } */
  function split(host, opt) {
    host.textContent = "";
    const parts = opt.parts, sum = parts.reduce((a, p) => a + p.value, 0);
    if (!sum) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing in this window")); return; }
    const bar = h("div", "segbar");
    bar.setAttribute("role", "img");
    bar.setAttribute("aria-label", parts.map((p) => `${p.name} ${p.value}`).join(", "));
    parts.filter((p) => p.value > 0).forEach((p) => { const s = h("i"); s.style.flex = p.value + " 0 0"; s.style.background = p.color; s.title = `${p.name}: ${p.value} (${Math.round((p.value / sum) * 100)}%)`; bar.appendChild(s); });
    host.appendChild(bar);
    const list = h("div", "seglist");
    parts.forEach((p) => {
      const row = h("div", "sl");
      const sw = h("i"); sw.style.background = p.color;
      row.append(sw, h("span", "", p.name), h("b", "", String(p.value)), h("em", "", sum ? Math.round((p.value / sum) * 100) + "%" : ""));
      list.appendChild(row);
    });
    host.appendChild(list);
  }

  /* What one session was doing, a row per day with the day's 24 hours left to right. Each
     stretch of one state is a segment; a blank track means nothing was recorded (the session or
     the supervisor was not running). The day's working total is written at the end of its row.
     opt: { label, states:[{key,name,color}], main, runs:[{from,to,state}], until, emptyText } */
  function hours(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const states = opt.states, main = opt.main || states[0].key;
    const byKey = Object.fromEntries(states.map((s) => [s.key, s]));
    const midnight = (t) => { const d = new Date(t); d.setHours(0, 0, 0, 0); return d; };
    const nextDay = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1);
    const hhmm = (t) => new Date(t).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
    const dur = (ms) => { const m = Math.round(ms / 6e4); if (m < 60) return m + " min"; const hh = Math.floor(m / 60), r = m % 60; return r ? `${hh} h ${r} min` : `${hh} h`; };
    const until = new Date(opt.until || Date.now()), today = midnight(until);
    const dayName = (d) => (+d === +today ? "Today" : d.toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short" }));

    const runs = (opt.runs || []).map((r) => ({ a: +new Date(r.from), b: +new Date(r.to), state: r.state })).filter((r) => r.b > r.a && byKey[r.state]).sort((x, y) => x.a - y.a);
    if (!runs.length) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing recorded yet")); return; }

    // one row per day from the first day that has data to today, newest on top
    const days = [];
    for (let d = midnight(runs[0].a); d <= today; d = nextDay(d)) days.push({ d, end: nextDay(d), segs: [], tot: {}, first: 0, last: 0 });
    const at = (t) => days.find((x) => t >= +x.d && t < +x.end);
    const total = {};
    runs.forEach((r) => {
      for (let a = r.a; a < r.b; ) {
        const day = at(a);
        if (!day) break;
        const b = Math.min(r.b, +day.end);
        day.segs.push({ a, b, state: r.state, day });
        day.tot[r.state] = (day.tot[r.state] || 0) + (b - a);
        total[r.state] = (total[r.state] || 0) + (b - a);
        if (r.state === main) { if (!day.first) day.first = a; day.last = b; }
        a = b;
      }
    });
    days.reverse();

    const lg = h("div", "legend");
    states.forEach((s) => { const it = h("span"); const sw = h("i"); sw.style.background = s.color; it.append(sw, document.createTextNode(s.name), h("b", "", total[s.key] ? dur(total[s.key]) : "0 min")); lg.appendChild(it); });
    host.appendChild(lg);

    // drawn at the width it is shown at, so the labels keep their size in a narrow card
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560;
    const L = narrow ? 56 : 92, R = narrow ? 62 : 104, T = 24, B = 24, rowH = narrow ? 32 : 30, barH = narrow ? 16 : 14, pw = W - L - R, H = T + days.length * rowH + B;
    const short = (ms) => { const m = Math.round(ms / 6e4); return m < 60 ? m + "m" : `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}`; };
    const rowName = (d) => (!narrow ? dayName(d) : +d === +today ? "Today" : d.toLocaleDateString("en-GB", { weekday: "short", day: "numeric" }));
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: 0 });
    host.appendChild(svg);
    for (let hr = 0; hr <= 24; hr += narrow ? 6 : 3) {
      const x = L + (pw * hr) / 24;
      svg.appendChild(el("line", { class: "grid", x1: x, x2: x, y1: T - 6, y2: H - B }));
      svg.appendChild(el("text", { class: "axis", x, y: H - B + 16, "text-anchor": "middle" }, String(hr).padStart(2, "0") + ":00"));
    }
    svg.style.touchAction = "pan-y";
    svg.appendChild(el("text", { class: "axis", x: W - R + (narrow ? 8 : 12), y: 12 }, byKey[main].name));
    const flat = [];
    days.forEach((day, i) => {
      const y = T + i * rowH + (rowH - barH) / 2, len = day.end - day.d;
      day.y = y;
      svg.appendChild(el("text", { class: "day", x: L - (narrow ? 8 : 12), y: y + barH - 3, "text-anchor": "end" }, rowName(day.d)));
      svg.appendChild(el("rect", { class: "trk", x: L, y, width: pw, height: barH, rx: 4 }));
      day.segs.forEach((s) => {
        let x = L + (pw * (s.a - day.d)) / len, w = Math.max(1.5, (pw * (s.b - s.a)) / len);
        if (w > 6) { x += 1; w -= 2; } // the gap between neighbours
        s.x = x; s.w = w;
        svg.appendChild(el("rect", { x, y, width: w, height: barH, rx: Math.min(3, w / 2), fill: byKey[s.state].color }));
      });
      if (+day.d === +today) { const x = L + (pw * (until - day.d)) / len; svg.appendChild(el("line", { class: "now", x1: x, x2: x, y1: y - 4, y2: y + barH + 4 })); }
      svg.appendChild(el("text", { class: day.tot[main] ? "tot" : "axis", x: W - R + (narrow ? 8 : 12), y: y + barH - 3 }, day.tot[main] ? (narrow ? short : dur)(day.tot[main]) : "—"));
    });
    days.slice().reverse().forEach((day) => day.segs.forEach((s) => flat.push(s)));
    const hi = el("rect", { class: "seg-hi", height: barH + 4, rx: 4 });
    hi.style.display = "none";
    svg.appendChild(hi);

    const tip = tooltip(host);
    let cur = -1;
    function show(i, note) {
      cur = i;
      hi.style.display = "none";
      if (i < 0 && !note) { tip.hidden = true; return; }
      tip.textContent = "";
      let cx, cy;
      if (i >= 0) {
        const s = flat[i];
        hi.setAttribute("x", s.x - 2); hi.setAttribute("y", s.day.y - 2); hi.setAttribute("width", s.w + 4); hi.style.display = "";
        tip.appendChild(h("div", "ctip-h", `${dayName(s.day.d)}, ${hhmm(s.a)}–${s.b === +s.day.end ? "24:00" : hhmm(s.b)}`));
        const row = h("div", "ctip-r"), key = h("i"); key.style.background = byKey[s.state].color;
        row.append(key, h("b", "", dur(s.b - s.a)), h("span", "", byKey[s.state].name));
        tip.appendChild(row);
        cx = s.x + s.w / 2; cy = s.day.y;
      } else {
        tip.appendChild(h("div", "ctip-h", `${dayName(note.day.d)}, ${hhmm(note.t)}`));
        tip.appendChild(h("div", "ctip-note", note.t > +until ? "Not yet" : "Nothing recorded: not running"));
        cx = note.x; cy = note.day.y;
      }
      tip.hidden = false;
      const box = svg.getBoundingClientRect(), hostBox = host.getBoundingClientRect(), k = box.width / W;
      const px = cx * k + (box.left - hostBox.left);
      tip.style.left = Math.min(Math.max(8, px - tip.offsetWidth / 2), hostBox.width - tip.offsetWidth - 8) + "px";
      tip.style.top = (box.top - hostBox.top + (cy + barH + 10) * k) + "px";
    }
    const point = (e) => {
      const box = svg.getBoundingClientRect();
      const x = ((e.clientX - box.left) / box.width) * W, y = ((e.clientY - box.top) / box.height) * H;
      const day = days[Math.floor((y - T) / rowH)];
      if (!day || x < L || x > L + pw) return show(-1);
      let best = -1, gap = 4; // a little slack: one-minute segments are thin
      day.segs.forEach((s) => { const g = x < s.x ? s.x - x : x > s.x + s.w ? x - s.x - s.w : 0; if (g < gap) { gap = g; best = flat.indexOf(s); } });
      if (best >= 0) show(best); else show(-1, { day, x, t: +day.d + ((x - L) / pw) * (day.end - day.d) });
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point);
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1); });
    svg.addEventListener("blur", () => show(-1));
    svg.addEventListener("focus", () => { if (cur < 0) show(flat.length - 1); });
    svg.addEventListener("keydown", (e) => {
      if (e.key === "ArrowLeft") { e.preventDefault(); show(Math.max(0, (cur < 0 ? flat.length : cur) - 1)); }
      if (e.key === "ArrowRight") { e.preventDefault(); show(Math.min(flat.length - 1, cur + 1)); }
      if (e.key === "Escape") show(-1);
    });

    // the same numbers as a table
    const d = h("details", "tview");
    d.appendChild(h("summary", "", "Show as a table"));
    const wrap = h("div", "tview-scroll"), t = h("table", "tbl"), hr = h("tr");
    hr.appendChild(h("th", "", "Day"));
    states.forEach((s) => hr.appendChild(h("th", "r", s.name)));
    hr.appendChild(h("th", "r", byKey[main].name + " between"));
    const thead = h("thead"); thead.appendChild(hr); t.appendChild(thead);
    const tb = h("tbody");
    days.forEach((day) => {
      const tr = h("tr");
      tr.appendChild(h("td", "", dayName(day.d)));
      states.forEach((s) => tr.appendChild(h("td", "r num", day.tot[s.key] ? dur(day.tot[s.key]) : "—")));
      tr.appendChild(h("td", "r num", day.first ? `${hhmm(day.first)}–${day.last === +day.end ? "24:00" : hhmm(day.last)}` : "—"));
      tb.appendChild(tr);
    });
    t.appendChild(tb); wrap.appendChild(t); d.appendChild(wrap);
    host.appendChild(d);
  }

  /* A lane per row on one shared time axis: what each was doing (segments), each time it was
     pushed (shapes above its lane), and what is planned next (a ring past the "now" line). A lane
     only spans the time its row existed, so where it starts and ends is information too.
     opt: { label, states:[{key,name,color}], main, marks:[{key,name,color,shape:"tri"|"dot"}], nextName, nextColor,
            rows:[{name, sub, href, from, to, runs:[{from,to,state}], marks:[{at,kind,detail}], next:{at,text}}], totalName, rowName,
            since, until, ahead (ms of future drawn after now), emptyText } */
  function lanes(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const states = opt.states, main = opt.main || states[0].key, kinds = opt.marks || [];
    const byKey = Object.fromEntries(states.map((s) => [s.key, s])), byKind = Object.fromEntries(kinds.map((k) => [k.key, k]));
    const rows = opt.rows || [];
    if (!rows.length) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing to show yet")); return; }
    const t0 = +new Date(opt.since), now = +new Date(opt.until), t1 = now + (opt.ahead || 0), span = t1 - t0;
    const hhmm = (t) => new Date(t).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
    const dayOf = (t) => { const d = new Date(t), n = new Date(now); return d.toDateString() === n.toDateString() ? "Today" : d.toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short" }); };
    const dur = (ms) => { const m = Math.round(ms / 6e4); if (m < 60) return m + " min"; const hh = Math.floor(m / 60), r = m % 60; return r ? `${hh} h ${r} min` : `${hh} h`; };
    const cut = (s, n) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

    const lg = h("div", "legend");
    states.forEach((s) => { const it = h("span"), sw = h("i"); sw.style.background = s.color; it.append(sw, document.createTextNode(s.name)); lg.appendChild(it); });
    kinds.forEach((k) => { const it = h("span"), sw = h("i", k.shape); sw.style.background = k.color; it.append(sw, document.createTextNode(k.name)); lg.appendChild(it); });
    if (opt.nextName) { const it = h("span"), sw = h("i", "ring"); sw.style.borderColor = opt.nextColor; it.append(sw, document.createTextNode(opt.nextName)); lg.appendChild(it); }
    host.appendChild(lg);

    // drawn at the width it is shown at; on a narrow screen a lane's name moves above it
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 620;
    const L = narrow ? 6 : 176, R = narrow ? 10 : 92, T = 22, B = 26, barH = 14, rowH = narrow ? 62 : 46;
    const markY = narrow ? 18 : 8, barY = narrow ? 28 : 18;
    const pw = W - L - R, H = T + rows.length * rowH + B;
    const x = (t) => L + (pw * (Math.min(Math.max(+new Date(t), t0), t1) - t0)) / span;
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: 0 });
    svg.style.touchAction = "pan-y";
    host.appendChild(svg);

    // the axis: hours for a day or so, days beyond that
    const tick = (t, text) => {
      const tx = x(t);
      svg.appendChild(el("line", { class: "grid", x1: tx, x2: tx, y1: T - 4, y2: H - B }));
      if (Math.abs(tx - x(now)) > 34 || !opt.ahead) svg.appendChild(el("text", { class: "axis", x: tx, y: H - B + 16, "text-anchor": tx > W - R - 20 ? "end" : "middle" }, text));
    };
    if (span <= 40 * 36e5) {
      const step = (narrow ? 6 : 3) * 36e5, d = new Date(t0); d.setMinutes(0, 0, 0);
      for (let t = +d; t <= t1; t += 36e5) { const hr = new Date(t).getHours(); if (t >= t0 && hr % (step / 36e5) === 0) tick(t, hr === 0 ? new Date(t).toLocaleDateString("en-GB", { day: "numeric", month: "short" }) : String(hr).padStart(2, "0") + ":00"); }
    } else {
      const d = new Date(t0); d.setHours(24, 0, 0, 0);
      for (let i = 0; +d <= t1; d.setDate(d.getDate() + 1), i++) if (!narrow || i % 2 === 0) tick(+d, d.toLocaleDateString("en-GB", narrow ? { day: "numeric", month: "short" } : { weekday: "short", day: "numeric" }));
    }
    const nx = x(now);
    svg.appendChild(el("text", { class: "axis", x: nx, y: H - B + 16, "text-anchor": opt.ahead ? "middle" : "end" }, "now"));
    if (!narrow) svg.appendChild(el("text", { class: "axis", x: W - R + 14, y: 10 }, opt.totalName || byKey[main].name));

    const flat = [];
    rows.forEach((row, i) => {
      const y = T + i * rowH, by = y + barY, my = y + markY, a = +new Date(row.from), b = Math.min(+new Date(row.to), now);
      row.y = by;
      const work = (row.runs || []).reduce((n, r) => n + (r.state === main ? Math.max(0, +new Date(r.to) - Math.max(+new Date(r.from), t0)) : 0), 0);
      row.work = work;
      const name = (cls, text, attrs) => { const tx = el("text", Object.assign({ class: cls }, attrs), text); if (row.href && cls === "day") { const link = el("a", { href: row.href }); link.appendChild(tx); svg.appendChild(link); } else svg.appendChild(tx); };
      if (narrow) {
        name("day", cut(row.name, 30), { x: L, y: y + 11 });
        svg.appendChild(el("text", { class: work ? "tot" : "axis", x: W - R, y: y + 11, "text-anchor": "end" }, work ? dur(work) : "—"));
      } else {
        name("day", cut(row.name, 24), { x: L - 14, y: by + 5, "text-anchor": "end" });
        if (row.sub) svg.appendChild(el("text", { class: "axis", x: L - 14, y: by + 19, "text-anchor": "end" }, cut(row.sub, 28)));
        svg.appendChild(el("text", { class: work ? "tot" : "axis", x: W - R + 14, y: by + barH - 3 }, work ? dur(work) : "—"));
      }
      if (b > a) svg.appendChild(el("rect", { class: "trk", x: x(a), y: by, width: Math.max(2, x(b) - x(a)), height: barH, rx: 4 }));
      (row.runs || []).forEach((r) => {
        const ra = Math.max(+new Date(r.from), t0), rb = Math.min(+new Date(r.to), now);
        if (rb <= ra || !byKey[r.state]) return;
        let sx = x(ra), w = Math.max(1.5, x(rb) - x(ra));
        if (w > 6) { sx += 1; w -= 2; } // the gap between neighbours
        svg.appendChild(el("rect", { x: sx, y: by, width: w, height: barH, rx: Math.min(3, w / 2), fill: byKey[r.state].color }));
        flat.push({ row, type: "seg", a: ra, b: rb, state: r.state, x: sx, w, cx: sx + w / 2 });
      });
      // pushes that would land on top of each other are drawn as one shape that says how many it stands for
      const open = {}, groups = [];
      (row.marks || []).map((m) => ({ t: +new Date(m.at), kind: m.kind, detail: m.detail })).filter((m) => byKind[m.kind] && m.t >= t0 && m.t <= now).sort((p, q) => p.t - q.t).forEach((m) => {
        const mx = x(m.t), g = open[m.kind];
        if (g && mx - g.x0 < 11) { g.n++; g.x1 = mx; g.t1 = m.t; g.detail = m.detail; }
        else groups.push(open[m.kind] = { kind: m.kind, n: 1, x0: mx, x1: mx, t: m.t, t1: m.t, detail: m.detail });
      });
      groups.forEach((g) => {
        const k = byKind[g.kind], cx = (g.x0 + g.x1) / 2, cy = my + 5;
        svg.appendChild(k.shape === "tri"
          ? el("path", { class: "mk", d: `M${cx - 5} ${cy - 4.5}L${cx + 5} ${cy - 4.5}L${cx} ${cy + 4.5}Z`, fill: k.color })
          : el("circle", { class: "mk", cx, cy, r: 4.5, fill: k.color }));
        flat.push({ row, type: "mark", t: g.t, t1: g.t1, n: g.n, kind: g.kind, detail: g.detail, cx, cy });
      });
      if (row.next && row.next.at) {
        const t = Math.max(+new Date(row.next.at), now), cx = Math.min(Math.max(x(t), nx + 9), W - R - 5), cy = by + barH / 2;
        svg.appendChild(el("line", { class: "plan", x1: nx, x2: cx - 5, y1: cy, y2: cy }));
        svg.appendChild(el("circle", { class: "ring", cx, cy, r: 4.5, stroke: opt.nextColor }));
        flat.push({ row, type: "next", t: +new Date(row.next.at), text: row.next.text, cx, cy });
      }
    });
    if (narrow) rows.forEach((row) => svg.appendChild(el("line", { class: "now", x1: nx, x2: nx, y1: row.y - 12, y2: row.y + barH + 4 })));
    else svg.appendChild(el("line", { class: "now", x1: nx, x2: nx, y1: T - 6, y2: H - B + 2 }));
    const order = { seg: 0, mark: 0, next: 0 };
    flat.sort((p, q) => rows.indexOf(p.row) - rows.indexOf(q.row) || p.cx - q.cx || order[p.type] - order[q.type]);
    const hi = el("rect", { class: "seg-hi", rx: 4 });
    hi.style.display = "none";
    svg.appendChild(hi);

    const tip = tooltip(host);
    let cur = -1;
    function show(i) {
      cur = i;
      if (i < 0) { hi.style.display = "none"; tip.hidden = true; return; }
      const it = flat[i], box = it.type === "seg" ? { x: it.x - 2, y: it.row.y - 2, w: it.w + 4, hh: barH + 4, r: 4 } : { x: it.cx - 8, y: it.cy - 8, w: 16, hh: 16, r: 8 };
      hi.setAttribute("x", box.x); hi.setAttribute("y", box.y); hi.setAttribute("width", box.w); hi.setAttribute("height", box.hh); hi.setAttribute("rx", box.r); hi.style.display = "";
      tip.textContent = "";
      const line = (color, cls, strong, text) => { const r = h("div", "ctip-r"), key = h("i", cls); if (cls === "ring") key.style.borderColor = color; else key.style.background = color; r.append(key, h("b", "", strong), h("span", "", text)); tip.appendChild(r); };
      if (it.type === "seg") {
        tip.appendChild(h("div", "ctip-h", `${it.row.name} · ${dayOf(it.a)}, ${hhmm(it.a)}–${hhmm(it.b)}`));
        line(byKey[it.state].color, "", dur(it.b - it.a), byKey[it.state].name);
      } else if (it.type === "mark") {
        tip.appendChild(h("div", "ctip-h", `${it.row.name} · ${dayOf(it.t)}, ${hhmm(it.t)}${it.n > 1 ? "–" + hhmm(it.t1) : ""}`));
        line(byKind[it.kind].color, byKind[it.kind].shape, it.n > 1 ? `${it.n} × ` + byKind[it.kind].name : byKind[it.kind].name, "");
        if (it.detail) tip.appendChild(h("div", "ctip-note", (it.n > 1 ? "The last one: " : "") + it.detail));
      } else {
        tip.appendChild(h("div", "ctip-h", `${it.row.name} · ${it.t < now ? "due now" : "planned for " + hhmm(it.t)}`));
        line(opt.nextColor, "ring", opt.nextName || "Next check", "");
        if (it.text) tip.appendChild(h("div", "ctip-note", it.text));
      }
      tip.hidden = false;
      const sb = svg.getBoundingClientRect(), hb = host.getBoundingClientRect(), k = sb.width / W;
      const px = it.cx * k + (sb.left - hb.left);
      tip.style.left = Math.min(Math.max(8, px - tip.offsetWidth / 2), hb.width - tip.offsetWidth - 8) + "px";
      tip.style.top = (sb.top - hb.top + (it.row.y + barH + 10) * k) + "px";
    }
    const point = (e) => {
      const sb = svg.getBoundingClientRect();
      const px = ((e.clientX - sb.left) / sb.width) * W, py = ((e.clientY - sb.top) / sb.height) * H;
      const row = rows[Math.floor((py - T) / rowH)];
      if (!row) return show(-1);
      let best = -1, gap = 9;
      flat.forEach((it, i) => { if (it.row !== row || it.type === "seg") return; const g = Math.abs(px - it.cx); if (g < gap) { gap = g; best = i; } });
      if (best < 0) { gap = 4; flat.forEach((it, i) => { if (it.row !== row || it.type !== "seg") return; const g = px < it.x ? it.x - px : px > it.x + it.w ? px - it.x - it.w : 0; if (g < gap) { gap = g; best = i; } }); }
      show(best);
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point);
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1); });
    svg.addEventListener("blur", () => show(-1));
    svg.addEventListener("focus", () => { if (cur < 0 && flat.length) show(flat.length - 1); });
    svg.addEventListener("keydown", (e) => {
      if (!flat.length) return;
      if (e.key === "ArrowLeft") { e.preventDefault(); show(Math.max(0, (cur < 0 ? flat.length : cur) - 1)); }
      if (e.key === "ArrowRight") { e.preventDefault(); show(Math.min(flat.length - 1, cur + 1)); }
      if (e.key === "Escape") show(-1);
    });

    // the same numbers as a table
    const d = h("details", "tview");
    d.appendChild(h("summary", "", "Show as a table"));
    const wrap = h("div", "tview-scroll"), t = h("table", "tbl"), hr = h("tr");
    hr.appendChild(h("th", "", opt.rowName || "Row"));
    states.forEach((s) => hr.appendChild(h("th", "r", s.name)));
    kinds.forEach((k) => hr.appendChild(h("th", "r", k.name)));
    if (opt.nextName) hr.appendChild(h("th", "r", opt.nextName));
    const thead = h("thead"); thead.appendChild(hr); t.appendChild(thead);
    const tb = h("tbody");
    rows.forEach((row) => {
      const tr = h("tr");
      tr.appendChild(h("td", "", row.name));
      states.forEach((s) => { const ms = flat.reduce((n, it) => n + (it.row === row && it.type === "seg" && it.state === s.key ? it.b - it.a : 0), 0); tr.appendChild(h("td", "r num", ms ? dur(ms) : "—")); });
      kinds.forEach((k) => tr.appendChild(h("td", "r num", String(flat.reduce((n, it) => n + (it.row === row && it.type === "mark" && it.kind === k.key ? it.n : 0), 0)))));
      if (opt.nextName) tr.appendChild(h("td", "r num", row.next && row.next.at ? hhmm(row.next.at) : "—"));
      tb.appendChild(tr);
    });
    t.appendChild(tb); wrap.appendChild(t); d.appendChild(wrap);
    host.appendChild(d);
  }

  window.Charts = { columns, hbars, split, hours, lanes, num };
})();
