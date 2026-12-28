/* Agent-Agent — charts for the Metrics page. Plain SVG and DOM, no library.
   Rules they follow: one y-axis; thin square columns (24px cap); a 2px surface gap between stacked segments; solid hairline grid; text in text tokens,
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

  // 0, step, 2·step … up to a round maximum that covers max. whole: the values are counts, so no half steps.
  function ticks(max, whole) {
    if (!(max > 0)) return [0, 1];
    const raw = max / 4, mag = Math.pow(10, Math.floor(Math.log10(raw)));
    let step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) || raw; // never 2.5: counts would round to 3, 5, 8
    if (whole) step = Math.max(1, step);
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

  // left and top are relative to host. In a pane that scrolls (.fit pages) the tip goes on the
  // window instead, so the pane neither clips it nor grows a scrollbar for it.
  function putTip(tip, host, left, top) {
    if (!host.closest(".page.fit")) { tip.style.left = left + "px"; tip.style.top = top + "px"; return; }
    const b = host.getBoundingClientRect(), w = tip.offsetWidth, hh = tip.offsetHeight;
    tip.style.position = "fixed";
    tip.style.left = Math.min(Math.max(8, b.left + left), innerWidth - w - 8) + "px";
    tip.style.top = Math.min(Math.max(8, b.top + top), innerHeight - hh - 8) + "px";
  }

  /* Stacked columns over time.
     opt: { label, series:[{key,name,color}], buckets:[{t, gap, v:{key:number}}], fmtX(t), fmtTip(t),
            fmtV(n), unit, whole (the values are counts), height, gapText, emptyText } */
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
    const H = opt.height ? Math.max(84, opt.height) : narrow ? 210 : 250, L = narrow ? 30 : 40, R = narrow ? 4 : 10, T = 12, B = 26, pw = W - L - R, ph = H - T - B;
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: has ? 0 : -1 });
    host.appendChild(svg);
    let tk = ticks(Math.max(0, ...buckets.map(total)), opt.whole);
    if (H < 180 && tk.length > 3) { const top = tk[tk.length - 1]; tk = opt.whole && top % 2 ? [0, top] : [0, top / 2, top]; } // a short chart has room for three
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
          const hgt = y0 - y1 - (k > 0 ? 2 : 0); // 2px surface gap between segments
          if (hgt < 0.75) return;
          const yy = y1, x = cx - bw / 2;
          const p = el("path", { d: `M${x},${yy + hgt}V${yy}H${x + bw}V${yy + hgt}Z` });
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
      putTip(tip, host, px + 12 + tip.offsetWidth > hostBox.width - 8 ? Math.max(8, px - 12 - tip.offsetWidth) : left, box.top - hostBox.top + 8);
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
    const rows = opt.keep ? opt.rows.slice() : opt.rows.slice().sort((a, b) => b.value - a.value);
    const max = Math.max(0, ...rows.map((r) => r.value)), sum = rows.reduce((a, r) => a + r.value, 0);
    if (!sum) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing in this window")); return; }
    const box = h("div", "hbars");
    rows.forEach((r) => {
      const row = h(opt.onPick ? "button" : "div", "hb" + (opt.picked && opt.picked !== r.name ? " off" : ""));
      if (opt.onPick) { row.type = "button"; row.setAttribute("aria-pressed", String(opt.picked === r.name)); row.addEventListener("click", () => opt.onPick(opt.picked === r.name ? "" : r.name)); }
      row.title = `${r.name}: ${(opt.fmtV || String)(r.value)} (${Math.round((r.value / sum) * 100)}%)` + (r.note ? `. ${r.note}` : "");
      const track = h("div", "hb-track"), bar = h("i");
      bar.style.width = (max ? (r.value / max) * 100 : 0) + "%";
      bar.style.background = r.color || opt.color;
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
      svg.appendChild(el("rect", { class: "trk", x: L, y, width: pw, height: barH }));
      day.segs.forEach((s) => {
        let x = L + (pw * (s.a - day.d)) / len, w = Math.max(1.5, (pw * (s.b - s.a)) / len);
        if (w > 6) { x += 1; w -= 2; } // the gap between neighbours
        s.x = x; s.w = w;
        svg.appendChild(el("rect", { x, y, width: w, height: barH, fill: byKey[s.state].color }));
      });
      if (+day.d === +today) { const x = L + (pw * (until - day.d)) / len; svg.appendChild(el("line", { class: "now", x1: x, x2: x, y1: y - 4, y2: y + barH + 4 })); }
      svg.appendChild(el("text", { class: day.tot[main] ? "tot" : "axis", x: W - R + (narrow ? 8 : 12), y: y + barH - 3 }, day.tot[main] ? (narrow ? short : dur)(day.tot[main]) : "—"));
    });
    days.slice().reverse().forEach((day) => day.segs.forEach((s) => flat.push(s)));
    const hi = el("rect", { class: "seg-hi", height: barH + 4 });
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
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < (opt.onPick ? 520 : 620);
    const L = narrow ? 6 : 176, R = narrow ? 10 : 92, T = 22, B = 26, barH = 14, rowH = narrow ? 62 : Math.min(54, Math.max(42, opt.rowH || 46));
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
      if (!opt.onPick) return;
      const g = el("rect", { class: "lane-bg" + (row.id === opt.picked ? " on" : ""), x: 0, y: T + i * rowH + (rowH < 42 ? 1 : 0), width: W, height: rowH, rx: 6, tabindex: 0, role: "button", "aria-pressed": String(row.id === opt.picked), "aria-label": `Show the goal of ${row.name}: ${row.sub || ""}` });
      g.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); e.stopPropagation(); opt.onPick(row); } });
      svg.appendChild(g);
    });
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
      if (b > a) svg.appendChild(el("rect", { class: "trk", x: x(a), y: by, width: Math.max(2, x(b) - x(a)), height: barH }));
      (row.runs || []).forEach((r) => {
        const ra = Math.max(+new Date(r.from), t0), rb = Math.min(+new Date(r.to), now);
        if (rb <= ra || !byKey[r.state]) return;
        let sx = x(ra), w = Math.max(1.5, x(rb) - x(ra));
        if (w > 6) { sx += 1; w -= 2; } // the gap between neighbours
        svg.appendChild(el("rect", { x: sx, y: by, width: w, height: barH, fill: byKey[r.state].color }));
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
    const hi = el("rect", { class: "seg-hi" });
    hi.style.display = "none";
    svg.appendChild(hi);

    const tip = tooltip(host);
    let cur = -1;
    function show(i) {
      cur = i;
      if (i < 0) { hi.style.display = "none"; tip.hidden = true; return; }
      const it = flat[i], box = it.type === "seg" ? { x: it.x - 2, y: it.row.y - 2, w: it.w + 4, hh: barH + 4, r: 0 } : { x: it.cx - 8, y: it.cy - 8, w: 16, hh: 16, r: 8 };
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
      putTip(tip, host, Math.min(Math.max(8, px - tip.offsetWidth / 2), hb.width - tip.offsetWidth - 8), sb.top - hb.top + (it.row.y + barH + 10) * k);
    }
    if (opt.onPick) {
      svg.classList.add("pickable");
      svg.addEventListener("click", (e) => { const sb = svg.getBoundingClientRect(), row = rows[Math.floor((((e.clientY - sb.top) / sb.height) * H - T) / rowH)]; if (row) opt.onPick(row); });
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

  /* Who writes to whom: senders on the left, recipients on the right, a band for each pair as
     wide as its message count. Bands take the sender's kind colour (from you / between sessions);
     what is picked stays strong and the rest fades. Only the busiest names get a node of their
     own: the rest share one "others" node on each side.
     opt: { pairs:[{from,to,n,unread}], kinds:[{key,name,color}], kindOf(from) → key, sel:{from,to},
            onPick({from,to}), max, label, emptyText } */
  function sankey(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const OTHER = "\u0000other";
    const sum = (arr, f) => arr.reduce((a, x) => a + f(x), 0);
    const pairs0 = opt.pairs.filter((p) => p.n > 0);
    if (!pairs0.length) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing in this window")); return; }
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560 && !(opt.height && W > 440), max = opt.max || (narrow ? 7 : 12);
    const totals = (key) => { const t = {}; pairs0.forEach((p) => { t[p[key]] = (t[p[key]] || 0) + p.n; }); return Object.entries(t).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])); };
    const keep = (key) => { const t = totals(key); return new Set((t.length > max ? t.slice(0, max - 1) : t).map((x) => x[0])); };
    const kf = keep("from"), kt = keep("to");
    const merged = {};
    pairs0.forEach((p) => {
      const f = kf.has(p.from) ? p.from : OTHER, t = kt.has(p.to) ? p.to : OTHER, k = f + "\u0001" + t;
      const m = merged[k] || (merged[k] = { from: f, to: t, n: 0, unread: 0, kind: opt.kindOf(p.from), parts: 0 });
      m.n += p.n; m.unread += p.unread || 0; m.parts++;
      if (m.kind !== opt.kindOf(p.from)) m.kind = "mixed";
    });
    const pairs = Object.values(merged);
    const side = (key) => {
      const t = {}; pairs.forEach((p) => { t[p[key]] = (t[p[key]] || 0) + p.n; });
      return Object.entries(t).sort((a, b) => (a[0] === OTHER) - (b[0] === OTHER) || b[1] - a[1] || a[0].localeCompare(b[0])).map(([name, n]) => ({ name, n }));
    };
    const L = side("from"), R = side("to"), total = sum(pairs, (p) => p.n);
    const others = (key, set) => new Set(pairs0.map((p) => p[key]).filter((x) => !set.has(x))).size;
    const label = (nd, key, set) => (nd.name === OTHER ? `${others(key, set)} others` : nd.name);

    if (opt.kinds && opt.kinds.length > 1) {
      const lg = h("div", "legend");
      opt.kinds.forEach((k) => { const it = h("span"); const sw = h("i"); sw.style.background = k.color; it.append(sw, document.createTextNode(k.name)); lg.appendChild(it); });
      host.appendChild(lg);
    }
    const tight = !!opt.height, gap = tight ? 5 : 8, nodeW = 10, lab = narrow ? 120 : W < 760 ? Math.min(200, Math.round(W * .31)) : 200, rowH = narrow ? 26 : 30;
    const ph = tight ? Math.max(opt.height - 12, Math.max(L.length, R.length) * 21) : Math.max(narrow ? 180 : 220, Math.max(L.length, R.length) * rowH), T = 6;
    const x0 = lab, x1 = W - lab - nodeW, mid = (x0 + nodeW + x1) / 2;
    // every name gets at least a label's height: the small ones are spaced out and the scale shrinks
    // to make room, so labels never pile up on each other
    const MIN = 16;
    const fit = (nodes) => {
      let k = (ph - gap * (nodes.length - 1)) / total;
      for (let i = 0; i < 6; i++) {
        const small = nodes.filter((nd) => nd.n * k < MIN), big = sum(nodes, (nd) => (nd.n * k < MIN ? 0 : nd.n));
        if (!big) break;
        k = Math.max(tight ? 0.02 : 0.5, (ph - gap * (nodes.length - 1) - MIN * small.length) / big);
      }
      return k;
    };
    const k = Math.min(fit(L), fit(R));
    const place = (nodes) => {
      const used = sum(nodes, (nd) => Math.max(MIN, nd.n * k)) + gap * (nodes.length - 1);
      let y = T + Math.max(0, (ph - used) / 2);
      nodes.forEach((nd) => {
        nd.h = Math.max(2, nd.n * k); nd.sy = y; nd.sh = Math.max(MIN, nd.h);
        nd.y = y + (nd.sh - nd.h) / 2; nd.off = 0; y += nd.sh + gap;
      });
      return y - gap + T;
    };
    const H = Math.max(place(L), place(R), ph + T * 2);
    const li = Object.fromEntries(L.map((nd, i) => [nd.name, i])), ri = Object.fromEntries(R.map((nd, i) => [nd.name, i]));
    // bands leave each sender in the order of their recipients, and arrive in the order of their senders
    pairs.forEach((p) => { p.w = Math.max(1.5, p.n * k); });
    pairs.slice().sort((a, b) => li[a.from] - li[b.from] || ri[a.to] - ri[b.to]).forEach((p) => { const nd = L[li[p.from]]; p.y0 = nd.y + nd.off; nd.off += p.n * k; });
    pairs.slice().sort((a, b) => ri[a.to] - ri[b.to] || li[a.from] - li[b.from]).forEach((p) => { const nd = R[ri[p.to]]; p.y1 = nd.y + nd.off; nd.off += p.n * k; });

    const svg = el("svg", { class: "chart sankey", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label || "Who writes to whom" });
    host.appendChild(svg);
    const color = (p) => (opt.kinds.find((x) => x.key === p.kind) || { color: "var(--text-3)" }).color;
    const sel = opt.sel || {};
    const picked = (p) => (!sel.from || p.from === sel.from) && (!sel.to || p.to === sel.to);
    const any = !!(sel.from || sel.to);
    const gBands = el("g"), gHit = el("g"), gNodes = el("g");
    svg.append(gBands, gHit, gNodes);
    const xa = x0 + nodeW, xb = x1;
    pairs.forEach((p) => {
      const a = p.y0, b = p.y1, w = p.w;
      const d = `M${xa},${a} C${mid},${a} ${mid},${b} ${xb},${b} L${xb},${b + w} C${mid},${b + w} ${mid},${a + w} ${xa},${a + w} Z`;
      p.band = el("path", { class: "sk-band" + (any ? (picked(p) ? " on" : " off") : ""), d, fill: color(p) });
      gBands.appendChild(p.band);
      const c0 = a + w / 2, c1 = b + w / 2;
      p.hit = el("path", { class: "sk-hit", d: `M${xa},${c0} C${mid},${c0} ${mid},${c1} ${xb},${c1}`, "stroke-width": Math.max(w, 10) });
      gHit.appendChild(p.hit);
    });
    const nodes = [];
    const drawNode = (nd, left) => {
      const x = left ? x0 : x1, key = left ? "from" : "to", set = left ? kf : kt;
      const on = any && ((left && sel.from === nd.name) || (!left && sel.to === nd.name));
      const g = el("g", { class: "sk-node" + (nd.name === OTHER ? " other" : "") + (on ? " on" : ""), tabindex: nd.name === OTHER ? -1 : 0, role: nd.name === OTHER ? "presentation" : "button",
        "aria-label": `${left ? "Messages from" : "Messages to"} ${label(nd, key, set)}: ${nd.n}` });
      const kinds = new Set(pairs.filter((p) => p[key] === nd.name).map((p) => p.kind));
      const fill = left && kinds.size === 1 ? color({ kind: [...kinds][0] }) : "var(--text-3)";
      g.appendChild(el("rect", { x, y: nd.y, width: nodeW, height: nd.h, fill }));
      const maxCh = Math.max(4, Math.floor((lab - 22 - String(nd.n).length * 7.5 - 6) / 6.8));
      let name = label(nd, key, set);
      if (name.length > maxCh) name = name.slice(0, maxCh - 1) + "…";
      const ty = nd.y + nd.h / 2 + 4;
      const t = el("text", { class: "sk-label", x: left ? x - 8 : x + nodeW + 8, y: ty, "text-anchor": left ? "end" : "start" });
      const nm = el("tspan", {}, name), ct = el("tspan", { class: "sk-n", dx: 6 }, String(nd.n));
      if (left) t.append(nm, ct); else t.append(nm, ct);
      g.appendChild(t);
      g.appendChild(el("rect", { class: "sk-hitbox", x: left ? 0 : x1, y: nd.sy - gap / 2, width: lab + nodeW, height: nd.sh + gap }));
      gNodes.appendChild(g);
      nodes.push({ g, nd, left, key });
    };
    L.forEach((nd) => drawNode(nd, true));
    R.forEach((nd) => drawNode(nd, false));

    const tip = tooltip(host);
    const say = (title, lines, px, py) => {
      tip.textContent = "";
      tip.appendChild(h("div", "ctip-h", title));
      lines.forEach(([b, s]) => { const row = h("div", "ctip-r"); row.append(h("i"), h("b", "", b), h("span", "", s)); tip.appendChild(row); });
      tip.hidden = false;
      const box = svg.getBoundingClientRect(), hb = host.getBoundingClientRect();
      const x = (px / W) * box.width + (box.left - hb.left), y = (py / H) * box.height + (box.top - hb.top);
      putTip(tip, host, Math.min(Math.max(8, x - tip.offsetWidth / 2), hb.width - tip.offsetWidth - 8), Math.max(0, y - tip.offsetHeight - 12));
    };
    const nameOf = (n, key, set) => (n === OTHER ? label({ name: OTHER }, key, set) : n);
    const hover = (list) => { pairs.forEach((p) => { p.band.classList.toggle("hi", list.includes(p)); }); svg.classList.toggle("hovering", list.length > 0); };
    const leave = () => { tip.hidden = true; hover([]); };
    pairs.forEach((p) => {
      const enter = (e) => {
        hover([p]);
        const box = svg.getBoundingClientRect();
        say(`${nameOf(p.from, "from", kf)} → ${nameOf(p.to, "to", kt)}`, [[String(p.n), p.n === 1 ? "message" : "messages"], [String(p.unread), "not read yet"]],
          ((e.clientX - box.left) / box.width) * W, ((e.clientY - box.top) / box.height) * H);
      };
      p.hit.addEventListener("pointermove", enter);
      p.hit.addEventListener("pointerdown", enter);
      p.hit.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") leave(); });
      p.hit.addEventListener("click", () => { if (p.from !== OTHER && p.to !== OTHER && opt.onPick) opt.onPick(sel.from === p.from && sel.to === p.to ? {} : { from: p.from, to: p.to }); });
    });
    nodes.forEach(({ g, nd, left, key }) => {
      const mine = pairs.filter((p) => p[key] === nd.name);
      const enter = () => {
        hover(mine);
        const set = left ? kf : kt;
        say(left ? `From ${nameOf(nd.name, key, set)}` : `To ${nameOf(nd.name, key, set)}`,
          [[String(nd.n), nd.n === 1 ? "message" : "messages"], [String(new Set(mine.map((p) => (left ? p.to : p.from))).size), left ? "recipients" : "senders"]],
          left ? x0 + nodeW + 40 : x1 - 40, nd.y + nd.h / 2);
      };
      g.addEventListener("pointerenter", enter);
      g.addEventListener("focus", enter);
      g.addEventListener("pointerleave", leave);
      g.addEventListener("blur", leave);
      const pick = () => {
        if (nd.name === OTHER || !opt.onPick) return;
        const cur = left ? sel.from : sel.to;
        opt.onPick(Object.assign({}, sel, { [key]: cur === nd.name ? "" : nd.name }));
      };
      g.addEventListener("click", pick);
      g.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); pick(); } });
    });
    svg.addEventListener("pointerleave", leave);

    // the table twin: every pair, none folded
    const d = h("details", "tview");
    d.appendChild(h("summary", "", "Show as a table"));
    const wrap = h("div", "tview-scroll"), t = h("table", "tbl"), hr = h("tr");
    ["From", "To", "Messages", "Not read yet"].forEach((c, i) => hr.appendChild(h("th", i > 1 ? "r" : "", c)));
    const thead = h("thead"); thead.appendChild(hr); t.appendChild(thead);
    const tb = h("tbody");
    pairs0.slice().sort((a, b) => b.n - a.n).forEach((p) => { const tr = h("tr"); tr.append(h("td", "", p.from), h("td", "", p.to), h("td", "r num", String(p.n)), h("td", "r num", String(p.unread || 0))); tb.appendChild(tr); });
    t.appendChild(tb); wrap.appendChild(t); d.appendChild(wrap);
    host.appendChild(d);
  }

  /* Shares of a whole, a row per thing: every bar is the same length, so rows of very different
     totals can be compared; the figure beside it says how much the whole was.
     opt: { parts:[{key,name,color}], rows:[{id,name,v:{key:n},note}], main, fmtV(n), picked, onPick(row), rowName, emptyText } */
  function shares(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const sum = (r) => opt.parts.reduce((a, p) => a + (r.v[p.key] || 0), 0), pct = (r) => Math.round((100 * (r.v[opt.main] || 0)) / sum(r));
    const rows = opt.rows.filter(sum);
    if (!rows.length) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing recorded yet")); return; }
    const lg = h("div", "legend");
    opt.parts.forEach((p) => { const it = h("span"), sw = h("i"); sw.style.background = p.color; it.append(sw, document.createTextNode(p.name)); lg.appendChild(it); });
    host.appendChild(lg);
    const tip = tooltip(host), box = h("div", "shares");
    rows.forEach((r) => {
      const row = h("button", "shr" + (opt.picked === r.id ? " on" : ""));
      row.type = "button";
      row.setAttribute("aria-label", `${r.name}: ${opt.parts.map((p) => `${p.name} ${opt.fmtV(r.v[p.key] || 0)}`).join(", ")}`);
      const bar = h("span", "shr-bar");
      opt.parts.forEach((p) => { if (!r.v[p.key]) return; const i = h("i"); i.style.flex = r.v[p.key] + " 0 0"; i.style.background = p.color; bar.appendChild(i); });
      const val = h("span", "shr-v"); val.append(h("b", "", pct(r) + "%"), document.createTextNode(" of " + opt.fmtV(sum(r))));
      row.append(h("span", "shr-n", r.name), bar, val);
      const show = () => {
        tip.textContent = "";
        tip.appendChild(h("div", "ctip-h", r.name + (r.note ? " · " + r.note : "")));
        opt.parts.forEach((p) => { const l = h("div", "ctip-r"), k = h("i"); k.style.background = p.color; l.append(k, h("b", "", opt.fmtV(r.v[p.key] || 0)), h("span", "", p.name)); tip.appendChild(l); });
        tip.hidden = false;
        const a = bar.getBoundingClientRect(), b = host.getBoundingClientRect();
        putTip(tip, host, a.left - b.left, a.top - b.top - tip.offsetHeight - 8);
      };
      row.addEventListener("pointerenter", show); row.addEventListener("focus", show);
      row.addEventListener("pointerleave", () => { tip.hidden = true; }); row.addEventListener("blur", () => { tip.hidden = true; });
      if (opt.onPick) row.addEventListener("click", () => opt.onPick(r));
      box.appendChild(row);
    });
    host.appendChild(box);
    host.appendChild(table([opt.rowName || "Row"].concat(opt.parts.map((p) => p.name)), rows.map((r) => [r.name].concat(opt.parts.map((p) => opt.fmtV(r.v[p.key] || 0))))));
  }

  // the table twin of a chart: a header row, and rows whose first `text` columns are words
  function table(head, rows, text = 1) {
    const d = h("details", "tview");
    d.appendChild(h("summary", "", "Show as a table"));
    const wrap = h("div", "tview-scroll"), t = h("table", "tbl"), hr = h("tr");
    head.forEach((c, i) => hr.appendChild(h("th", i >= text ? "r" : "", c)));
    const thead = h("thead"), tb = h("tbody");
    thead.appendChild(hr); t.append(thead, tb);
    rows.forEach((r) => { const tr = h("tr"); r.forEach((c, i) => tr.appendChild(h("td", i >= text ? "r num" : "", String(c)))); tb.appendChild(tr); });
    wrap.appendChild(t); d.appendChild(wrap);
    return d;
  }

  /* Who held what, over time: a band per box with a row per GPU in it, and a single row for
     anything that is not GPUs. A block is one session's claim, with its name written in it; the
     part ahead of now is how long it is still booked. One colour on purpose: names say who, and
     picking a session fades the others.
     opt: { groups:[{name, size, uses:[{ids:[…]|null, holder, resource, from, to, open, shared, note}]}],
            since, until, ahead (ms), height, picked, onPick(holder), label, emptyText } */
  function claims(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const t0 = +new Date(opt.since), now = +new Date(opt.until), t1 = now + opt.ahead, span = t1 - t0;
    const groups = opt.groups.filter((g) => g.uses.length);
    if (!groups.length) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing was claimed in this window")); return; }
    const lg = h("div", "legend");
    [["held", "Held"], ["live", "Held now"], ["ahead", "Booked until"]].forEach(([c, name]) => { const it = h("span"); it.append(h("i", "ck " + c), document.createTextNode(name)); lg.appendChild(it); });
    host.appendChild(lg);
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560, L = narrow ? 96 : 142, R = 8, T = 20, B = 4, gap = 9, pw = W - L - R;
    let y = T;
    groups.forEach((g) => {
      g.uses.sort((a, b) => +new Date(a.from) - +new Date(b.from));
      g.rows = [];
      if (g.size > 1) {
        // GPUs next to each other that were always held together share a row; unused ones have none
        for (let i = 0; i < g.size; i++) {
          const on = g.uses.map((u, k) => (!u.ids || u.ids.includes(i) ? k : -1)).filter((k) => k >= 0).join(), last = g.rows[g.rows.length - 1];
          if (!on) continue;
          if (last && last.on === on && last.b === i - 1) last.b = i; else g.rows.push({ a: i, b: i, on });
        }
        g.uses.forEach((u) => { u.rows = g.rows.map((r, k) => (!u.ids || u.ids.includes(r.a) ? k : -1)).filter((k) => k >= 0); });
      } else { // claims on one thing at the same time (shared ones) get a row each
        const ends = [];
        g.uses.forEach((u) => { let k = ends.findIndex((e) => e <= +new Date(u.from)); if (k < 0) k = ends.length; ends[k] = +new Date(u.to); u.rows = [k]; });
        g.rows = ends.map(() => ({}));
      }
    });
    const n = groups.reduce((a, g) => a + g.rows.length, 0);
    const rh = opt.height ? Math.min(30, Math.max(16, Math.floor((opt.height - T - B - gap * (groups.length - 1)) / n))) : 18;
    groups.forEach((g) => { g.y = y; g.h = rh * g.rows.length; y += g.h + gap; });
    const H = y - gap + B;
    const x = (t) => L + (pw * (Math.min(Math.max(+new Date(t), t0), t1) - t0)) / span, nx = x(now);
    const svg = el("svg", { class: "chart claims", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: 0 });
    svg.style.touchAction = "pan-y";
    host.appendChild(svg);
    groups.forEach((g) => {
      svg.appendChild(el("rect", { class: "trk", x: L, y: g.y, width: pw, height: g.h }));
      const maxCh = Math.floor((L - (g.size > 1 ? 32 : 10)) / 6.6), name = g.name.length > maxCh ? g.name.slice(0, maxCh - 1) + "…" : g.name;
      const tx = el("text", { class: "day", x: 0, y: g.y + rh / 2 + 4 }, name);
      tx.appendChild(el("title", {}, g.name)); svg.appendChild(tx);
      g.rows.forEach((r, i) => {
        if (g.size > 1) svg.appendChild(el("text", { class: "axis gi", x: L - 6, y: g.y + i * rh + rh / 2 + 3.5, "text-anchor": "end" }, r.a === r.b ? String(r.a) : `${r.a}–${r.b}`));
        if (i) svg.appendChild(el("line", { class: "gl", x1: L, x2: L + pw, y1: g.y + i * rh, y2: g.y + i * rh }));
      });
    });
    const tick = (t, text) => { const tx = x(t); svg.appendChild(el("line", { class: "grid", x1: tx, x2: tx, y1: T - 4, y2: H - B })); if (Math.abs(tx - nx) > 30 && tx < W - R - 12) svg.appendChild(el("text", { class: "axis", x: tx, y: 11, "text-anchor": "middle" }, text)); };
    if (span <= 48 * 36e5) {
      const step = narrow ? 12 : 4, d = new Date(t0); d.setMinutes(0, 0, 0);
      for (let t = +d; t <= t1; t += 36e5) { const hr = new Date(t).getHours(); if (t >= t0 && hr % step === 0) tick(t, hr === 0 ? new Date(t).toLocaleDateString("en-GB", { day: "numeric", month: "short" }) : String(hr).padStart(2, "0") + ":00"); }
    } else {
      const d = new Date(t0); d.setHours(24, 0, 0, 0);
      for (let i = 0; +d <= t1; d.setDate(d.getDate() + 1), i++) if (!narrow || i % 2 === 0) tick(+d, d.toLocaleDateString("en-GB", narrow ? { day: "numeric", month: "short" } : { weekday: "short", day: "numeric" }));
    }
    svg.appendChild(el("text", { class: "axis nowt", x: nx, y: 11, "text-anchor": "middle" }, "now"));

    const flat = [];
    groups.forEach((g) => g.uses.forEach((u) => {
      const a = Math.max(+new Date(u.from), t0), b = Math.min(+new Date(u.to), t1);
      if (b <= a) return;
      const ids = u.rows, spans = [];
      ids.forEach((i) => { const l = spans[spans.length - 1]; if (l && l[1] === i - 1) l[1] = i; else spans.push([i, i]); });
      const it = el("g", { class: "ck-g" + (u.open ? " live" : "") + (opt.picked && opt.picked !== u.holder ? " off" : "") });
      const big = spans.reduce((m, s) => (s[1] - s[0] > m[1] - m[0] ? s : m), spans[0]);
      spans.forEach((s) => {
        const sy = g.y + s[0] * rh + 1, sh = (s[1] - s[0] + 1) * rh - 2, x0 = x(a), xb = x(b), xn = Math.min(xb, nx);
        if (xn > x0) it.appendChild(el("rect", { class: "ck " + (u.open ? "live" : "held"), x: x0 + 0.5, y: sy, width: Math.max(1.5, xn - x0 - 1), height: sh }));
        if (u.open && xb > nx) it.appendChild(el("rect", { class: "ck ahead", x: nx + 1, y: sy + 0.5, width: Math.max(1, xb - nx - 1.5), height: sh - 1 }));
        if (s !== big) return;
        // the name goes where there is most room: in the part held so far, or in the part ahead
        const past = xn - x0, next = u.open ? xb - nx : 0, on = next > past, room = Math.floor((Math.max(past, next) - 8) / 6);
        if (room >= 5 && sh >= 9) it.appendChild(el("text", { class: "ck-t" + (on || !u.open ? "" : " inv"), x: (on ? nx : x0) + 5, y: sy + sh / 2 + 3.6 }, u.holder.length > room ? u.holder.slice(0, room - 1) + "…" : u.holder));
      });
      svg.appendChild(it);
      flat.push({ u, g, it, a: +new Date(u.from), b: +new Date(u.to), x0: x(a), x1: x(b), ids, y0: g.y + spans[0][0] * rh, y1: g.y + (spans[spans.length - 1][1] + 1) * rh });
    }));
    svg.appendChild(el("line", { class: "now", x1: nx, x2: nx, y1: T - 4, y2: H - B }));

    const tip = tooltip(host);
    const when = (t) => { const d = new Date(t), n = new Date(now), hm = d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" }); return d.toDateString() === n.toDateString() ? hm : d.toLocaleDateString("en-GB", { day: "numeric", month: "short" }) + " " + hm; };
    const dur = (ms) => { const m = Math.max(1, Math.round(ms / 6e4)); if (m < 60) return m + " min"; const hh = Math.floor(m / 60), r = m % 60; return r && hh < 10 ? `${hh} h ${r} min` : `${hh} h`; };
    let cur = -1;
    const show = (i) => {
      if (cur >= 0) flat[cur].it.classList.remove("hi");
      cur = i;
      if (i < 0) { tip.hidden = true; return; }
      const f = flat[i], u = f.u;
      f.it.classList.add("hi");
      tip.textContent = "";
      tip.append(h("div", "ctip-h", `${u.resource}${u.shared ? " · shared" : ""}`), h("div", "ctip-t", u.holder));
      tip.appendChild(h("div", "ctip-note", u.open ? `Since ${when(f.a)} (${dur(now - f.a)}), booked until ${when(f.b)}` : `${when(f.a)} to ${when(f.b)} (${dur(f.b - f.a)})`));
      if (u.note) tip.appendChild(h("div", "ctip-note", u.note));
      tip.hidden = false;
      const sb = svg.getBoundingClientRect(), hb = host.getBoundingClientRect(), k = sb.width / W;
      const px = ((f.x0 + f.x1) / 2) * k + sb.left - hb.left, below = sb.top + f.y1 * k + 8 + tip.offsetHeight < innerHeight;
      putTip(tip, host, Math.min(Math.max(8, px - tip.offsetWidth / 2), hb.width - tip.offsetWidth - 8), sb.top - hb.top + (below ? f.y1 * k + 6 : f.y0 * k - tip.offsetHeight - 6));
    };
    const at = (e) => {
      const sb = svg.getBoundingClientRect(), px = ((e.clientX - sb.left) / sb.width) * W, py = ((e.clientY - sb.top) / sb.height) * H;
      let best = -1, near = 5;
      flat.forEach((f, i) => { const g = f.g; if (py < g.y || py > g.y + g.h || !f.ids.includes(Math.floor((py - g.y) / rh))) return; const d = px < f.x0 ? f.x0 - px : px > f.x1 ? px - f.x1 : 0; if (d <= near) { near = d; best = i; } });
      return best;
    };
    svg.addEventListener("pointermove", (e) => { const i = at(e); if (i !== cur) show(i); svg.style.cursor = i >= 0 && opt.onPick ? "pointer" : ""; });
    svg.addEventListener("pointerdown", (e) => show(at(e)));
    svg.addEventListener("click", (e) => { const i = at(e); if (opt.onPick && (i >= 0 || opt.picked)) opt.onPick(i < 0 || flat[i].u.holder === opt.picked ? "" : flat[i].u.holder); });
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1); });
    svg.addEventListener("blur", () => show(-1));
    svg.addEventListener("keydown", (e) => {
      if (!flat.length) return;
      if (e.key === "ArrowLeft") { e.preventDefault(); show(Math.max(0, (cur < 0 ? flat.length : cur) - 1)); }
      if (e.key === "ArrowRight") { e.preventDefault(); show(Math.min(flat.length - 1, cur + 1)); }
      if (e.key === "Enter" && cur >= 0 && opt.onPick) { e.preventDefault(); opt.onPick(flat[cur].u.holder === opt.picked ? "" : flat[cur].u.holder); }
      if (e.key === "Escape") show(-1);
    });
    host.appendChild(table(["Resource", "Session", "From", "To"], flat.slice().sort((p, q) => q.a - p.a).map((f) => [f.u.resource, f.u.holder, when(f.a), (f.u.open ? "booked to " : "") + when(f.b)]), 2));
  }

  /* A grid of square cells, stronger for more: a row per day and a column per hour, say. One hue
     in five steps (--chart-1 to 5). A cell that was never recorded stays blank, which is not the same as none.
     opt: { label, cols:[text], colEvery, rows:[{name, total, cells:[{v (null: not recorded), head, lines:[[strong, text]], note}]}],
            color, fmtV, scaleText, noneText, totalName, rowName, emptyText } */
  function heat(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const rows = opt.rows || [], nc = opt.cols.length, fmtV = opt.fmtV || num;
    const seen = rows.some((r) => r.cells.some((c) => c && c.v != null));
    if (!seen) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing recorded yet")); return; }
    const max = Math.max(0, ...rows.flatMap((r) => r.cells.map((c) => (c && c.v) || 0)));
    const STEPS = [0, 18, 36, 56, 78, 100]; // none, then the five steps; the mix is what is drawn where the tokens are missing
    const fill = (k) => (k ? `var(--chart-${k}, color-mix(in srgb, ${opt.color || "var(--s-work)"} ${STEPS[k]}%, var(--surface-3)))` : "var(--surface-3)");
    const stepOf = (v) => (!max || !(v > 0) ? 0 : Math.min(5, Math.max(1, Math.ceil((v / max) * 5))));

    const lg = h("div", "hscale"), sw = h("span", "sw");
    STEPS.forEach((_, k) => { const i = h("i"); i.style.background = fill(k); sw.appendChild(i); });
    lg.append(h("span", "", "0"), sw, h("span", "", opt.scaleText ? opt.scaleText(max) : fmtV(max)));
    const none = h("span", "none"); none.append(h("i"), document.createTextNode(opt.noneText || "Not recorded")); lg.appendChild(none);
    host.appendChild(lg);

    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560, tot = rows.some((r) => r.total);
    const L = narrow ? 58 : 96, R = tot ? (narrow ? 54 : 92) : 6, T = tot ? 18 : 4, B = 22, rowH = narrow ? 20 : 22, pw = W - L - R, cw = pw / nc, H = T + rows.length * rowH + B;
    const svg = el("svg", { class: "chart heat", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: 0 });
    svg.style.touchAction = "pan-y";
    host.appendChild(svg);
    const every = narrow ? (opt.colEvery || 1) * 2 : opt.colEvery || 1;
    opt.cols.forEach((c, i) => { if (i % every === 0) svg.appendChild(el("text", { class: "axis", x: L + i * cw + (opt.colEvery ? 0 : cw / 2), y: H - B + 16, "text-anchor": "middle" }, c)); });
    if (tot && opt.totalName) svg.appendChild(el("text", { class: "axis", x: W - R + (narrow ? 8 : 12), y: 11 }, opt.totalName));
    rows.forEach((r, j) => {
      const y = T + j * rowH;
      svg.appendChild(el("text", { class: "day", x: L - (narrow ? 8 : 12), y: y + rowH / 2 + 4, "text-anchor": "end" }, r.name));
      r.cells.forEach((c, i) => {
        if (!c || c.v == null) return;
        const rc = el("rect", { x: L + i * cw + 1, y: y + 1, width: Math.max(1, cw - 2), height: rowH - 2 });
        rc.style.fill = fill(stepOf(c.v));
        svg.appendChild(rc);
      });
      if (tot) svg.appendChild(el("text", { class: r.total ? "tot" : "axis", x: W - R + (narrow ? 8 : 12), y: y + rowH / 2 + 4 }, r.total || "—"));
    });
    const hi = el("rect", { class: "seg-hi", width: Math.max(1, cw), height: rowH });
    hi.style.display = "none";
    svg.appendChild(hi);

    const tip = tooltip(host);
    let cur = null;
    function show(j, i) {
      const c = j >= 0 && rows[j] && rows[j].cells[i];
      if (!c) { cur = null; hi.style.display = "none"; tip.hidden = true; return; }
      cur = [j, i];
      hi.setAttribute("x", L + i * cw); hi.setAttribute("y", T + j * rowH); hi.style.display = "";
      tip.textContent = "";
      tip.appendChild(h("div", "ctip-h", c.head || `${rows[j].name}, ${opt.cols[i]}`));
      if (c.v == null) tip.appendChild(h("div", "ctip-note", c.note || opt.noneText || "Not recorded"));
      else {
        (c.lines || [[fmtV(c.v), ""]]).forEach(([b, text]) => { const row = h("div", "ctip-r"), key = h("i"); key.style.background = fill(stepOf(c.v)); row.append(key, h("b", "", b), h("span", "", text)); tip.appendChild(row); });
        if (c.note) tip.appendChild(h("div", "ctip-note", c.note));
      }
      tip.hidden = false;
      const sb = svg.getBoundingClientRect(), hb = host.getBoundingClientRect(), k = sb.width / W;
      const px = (L + (i + 0.5) * cw) * k + (sb.left - hb.left);
      putTip(tip, host, Math.min(Math.max(8, px - tip.offsetWidth / 2), hb.width - tip.offsetWidth - 8), sb.top - hb.top + (T + (j + 1) * rowH + 8) * k);
    }
    const point = (e) => {
      const sb = svg.getBoundingClientRect();
      const x = ((e.clientX - sb.left) / sb.width) * W, y = ((e.clientY - sb.top) / sb.height) * H;
      const j = Math.floor((y - T) / rowH), i = Math.floor((x - L) / cw);
      if (j < 0 || j >= rows.length || i < 0 || i >= nc) return show(-1, -1);
      show(j, i);
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point);
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1, -1); });
    svg.addEventListener("blur", () => show(-1, -1));
    svg.addEventListener("focus", () => { if (!cur) show(0, Math.max(0, rows[0].cells.reduce((a, c, i) => (c && c.v != null ? i : a), 0))); });
    svg.addEventListener("keydown", (e) => {
      const d = { ArrowLeft: [0, -1], ArrowRight: [0, 1], ArrowUp: [-1, 0], ArrowDown: [1, 0] }[e.key];
      if (e.key === "Escape") return show(-1, -1);
      if (!d) return;
      e.preventDefault();
      const [j, i] = cur || [0, 0];
      show(Math.min(rows.length - 1, Math.max(0, j + d[0])), Math.min(nc - 1, Math.max(0, i + d[1])));
    });
    host.appendChild(table([opt.rowName || "Row"].concat(opt.cols), rows.map((r) => [r.name].concat(r.cells.map((c) => (c && c.v != null ? fmtV(c.v) : "—"))))));
  }

  /* Lines over time on one y-axis: for a few series that are levels, not amounts to add up. A
     hole in the readings longer than opt.gap is left open, not bridged. Each line is named at its
     end where the ends sit apart; the legend names them always.
     opt: { label, series:[{key,name,color,points:[{t,v,note}]}], since, until, max (the top of the axis, else from the data),
            fmtV, unit, whole (the values are counts), ref:{v,name}, gap (ms), height, fmtTip(t), timeHead, emptyText } */
  function lines(host, opt) {
    host.textContent = "";
    host.classList.add("chart-host");
    const fmtV = opt.fmtV || num, unit = opt.unit || "";
    const series = opt.series.map((s) => ({ ...s, pts: (s.points || []).map((p) => ({ t: +new Date(p.t), v: p.v, note: p.note })).filter((p) => Number.isFinite(p.v)).sort((a, b) => a.t - b.t) }));
    if (!series.some((s) => s.pts.length)) { host.appendChild(h("div", "chart-none", opt.emptyText || "Nothing recorded yet")); return; }
    if (series.length > 1 || opt.ref) { // the reference line is named here, where no line can run through its name
      const lg = h("div", "legend");
      series.forEach((s) => { const it = h("span"), sw = h("i"); sw.style.background = s.color; it.append(sw, document.createTextNode(s.name)); lg.appendChild(it); });
      if (opt.ref) { const it = h("span"); it.append(h("i", "dash"), document.createTextNode(`${opt.ref.name} ${fmtV(opt.ref.v)}${unit}`)); lg.appendChild(it); }
      host.appendChild(lg);
    }
    const t0 = +new Date(opt.since), t1 = +new Date(opt.until), span = Math.max(1, t1 - t0);
    const W = Math.max(300, Math.round(host.clientWidth) || 920), narrow = W < 560;
    const ends = series.filter((s) => s.pts.length).map((s) => ({ s, p: s.pts[s.pts.length - 1] }));
    const endText = (e) => `${e.s.name} ${fmtV(e.p.v)}${unit}`;
    const room = narrow ? 0 : Math.min(150, 20 + Math.max(...ends.map((e) => endText(e).length)) * 6.6);
    const H = opt.height ? Math.max(120, opt.height) : narrow ? 200 : 230, L = narrow ? 34 : 44, R = room || 10, T = 12, B = 26, pw = W - L - R, ph = H - T - B;
    const tk = ticks(opt.max || Math.max(0, ...series.flatMap((s) => s.pts.map((p) => p.v)), opt.ref ? opt.ref.v : 0), opt.whole), top = opt.max || tk[tk.length - 1];
    const x = (t) => L + (pw * (Math.min(Math.max(t, t0), t1) - t0)) / span, y = (v) => T + ph - (Math.min(v, top) / top) * ph;
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: 0 });
    svg.style.touchAction = "pan-y";
    host.appendChild(svg);
    tk.filter((v) => v <= top).forEach((v) => {
      svg.appendChild(el("line", { class: "grid" + (v ? "" : " base"), x1: L, x2: L + pw, y1: y(v), y2: y(v) }));
      svg.appendChild(el("text", { class: "axis", x: L - 8, y: y(v) + 4, "text-anchor": "end" }, fmtV(v) + unit));
    });
    const tick = (t, text) => { const tx = x(t); if (tx > L + 16 && tx < L + pw - 16) svg.appendChild(el("text", { class: "axis", x: tx, y: H - 8, "text-anchor": "middle" }, text)); };
    if (span <= 40 * 36e5) {
      const step = narrow ? 6 : 3, d = new Date(t0); d.setMinutes(0, 0, 0);
      for (let t = +d; t <= t1; t += 36e5) { const hr = new Date(t).getHours(); if (t >= t0 && hr % step === 0) tick(t, hr === 0 ? new Date(t).toLocaleDateString("en-GB", { day: "numeric", month: "short" }) : String(hr).padStart(2, "0") + ":00"); }
    } else {
      const d = new Date(t0); d.setHours(24, 0, 0, 0);
      const days = Math.round(span / 864e5), skip = Math.max(1, Math.ceil(days / (narrow ? 4 : 8)));
      for (let i = 0; +d <= t1; d.setDate(d.getDate() + 1), i++) if (i % skip === 0) tick(+d, d.toLocaleDateString("en-GB", days > 8 ? { day: "numeric", month: "short" } : { weekday: "short", day: "numeric" }));
    }
    if (opt.ref) {
      svg.appendChild(el("line", { class: "ref", x1: L, x2: L + pw, y1: y(opt.ref.v), y2: y(opt.ref.v) }));
    }
    const gap = opt.gap || Infinity;
    series.forEach((s) => {
      let d = "";
      s.pts.forEach((p, i) => { d += (i && p.t - s.pts[i - 1].t <= gap ? "L" : "M") + x(p.t).toFixed(1) + " " + y(p.v).toFixed(1); });
      // a reading with no neighbour would be a move and nothing drawn: give it a dot's width
      s.pts.forEach((p, i) => { const a = i && p.t - s.pts[i - 1].t <= gap, b = i < s.pts.length - 1 && s.pts[i + 1].t - p.t <= gap; if (!a && !b) d += `M${(x(p.t) - 0.5).toFixed(1)} ${y(p.v).toFixed(1)}h1`; });
      const path = el("path", { class: "ln", d });
      path.style.stroke = s.color;
      svg.appendChild(path);
    });
    // names at the ends, unless two would sit on each other: then the legend and the tooltip carry them
    const apart = ends.every((a) => ends.every((b) => a === b || Math.abs(y(a.p.v) - y(b.p.v)) >= 15));
    ends.forEach((e) => {
      const dot = el("circle", { class: "ln-dot", cx: x(e.p.t), cy: y(e.p.v), r: 4 });
      dot.style.fill = e.s.color;
      svg.appendChild(dot);
      if (room && (apart || series.length === 1)) svg.appendChild(el("text", { class: "endl", x: x(e.p.t) + 9, y: y(e.p.v) + 4 }, endText(e)));
    });

    const times = [...new Set(series.flatMap((s) => s.pts.map((p) => p.t)))].sort((a, b) => a - b);
    const near = (s, t) => { let best = null; s.pts.forEach((p) => { if (!best || Math.abs(p.t - t) < Math.abs(best.t - t)) best = p; }); return best && Math.abs(best.t - t) <= Math.min(gap, span / 40) ? best : null; };
    const cross = el("line", { class: "cross", y1: T, y2: T + ph });
    cross.style.display = "none";
    svg.appendChild(cross);
    const dots = series.map((s) => { const c = el("circle", { class: "ln-dot", r: 4.5 }); c.style.fill = s.color; c.style.display = "none"; svg.appendChild(c); return c; });
    const fmtTip = opt.fmtTip || ((t) => new Date(t).toLocaleString("en-GB", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }));
    const tip = tooltip(host);
    let cur = -1;
    function show(i) {
      cur = i;
      if (i < 0) { cross.style.display = "none"; dots.forEach((c) => { c.style.display = "none"; }); tip.hidden = true; return; }
      const t = times[i], tx = x(t);
      cross.setAttribute("x1", tx); cross.setAttribute("x2", tx); cross.style.display = "";
      tip.textContent = "";
      tip.appendChild(h("div", "ctip-h", fmtTip(t)));
      series.forEach((s, k) => {
        const p = near(s, t);
        dots[k].style.display = p ? "" : "none";
        if (p) { dots[k].setAttribute("cx", x(p.t)); dots[k].setAttribute("cy", y(p.v)); }
        const row = h("div", "ctip-r"), key = h("i"); key.style.background = s.color;
        row.append(key, h("b", "", p ? fmtV(p.v) + unit : "—"), h("span", "", s.name + (p && p.note ? " · " + p.note : "")));
        tip.appendChild(row);
      });
      tip.hidden = false;
      const sb = svg.getBoundingClientRect(), hb = host.getBoundingClientRect(), px = (tx / W) * sb.width + (sb.left - hb.left);
      putTip(tip, host, px + 12 + tip.offsetWidth > hb.width - 8 ? Math.max(8, px - 12 - tip.offsetWidth) : px + 12, sb.top - hb.top + 8);
    }
    const point = (e) => {
      const sb = svg.getBoundingClientRect(), px = ((e.clientX - sb.left) / sb.width) * W;
      if (px < L - 6 || px > L + pw + 6) return show(-1);
      const t = t0 + ((px - L) / pw) * span;
      let best = 0;
      times.forEach((v, i) => { if (Math.abs(v - t) < Math.abs(times[best] - t)) best = i; });
      show(best);
    };
    svg.addEventListener("pointermove", point);
    svg.addEventListener("pointerdown", point);
    svg.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") show(-1); });
    svg.addEventListener("blur", () => show(-1));
    svg.addEventListener("focus", () => { if (cur < 0) show(times.length - 1); });
    svg.addEventListener("keydown", (e) => {
      if (e.key === "ArrowLeft") { e.preventDefault(); show(Math.max(0, (cur < 0 ? times.length : cur) - 1)); }
      if (e.key === "ArrowRight") { e.preventDefault(); show(Math.min(times.length - 1, cur + 1)); }
      if (e.key === "Escape") show(-1);
    });
    host.appendChild(table([opt.timeHead || "When"].concat(series.map((s) => s.name)), times.slice().reverse().map((t) => [fmtTip(t)].concat(series.map((s) => { const p = s.pts.find((q) => q.t === t); return p ? fmtV(p.v) + unit : "—"; })))));
  }

  window.Charts = { columns, hbars, split, hours, lanes, sankey, shares, claims, heat, lines, num };
})();
