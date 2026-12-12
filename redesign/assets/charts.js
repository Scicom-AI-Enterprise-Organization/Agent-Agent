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

  window.Charts = { columns, hbars, split, hours, num };
})();
