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
    const W = 920, H = 250, L = 40, R = 10, T = 12, B = 26, pw = W - L - R, ph = H - T - B;
    const svg = el("svg", { class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": opt.label, tabindex: has ? 0 : -1 });
    host.appendChild(svg);
    const tk = ticks(Math.max(0, ...buckets.map(total)));
    const top = tk[tk.length - 1];
    const y = (v) => T + ph - (v / top) * ph;
    tk.forEach((v) => {
      svg.appendChild(el("line", { class: "grid", x1: L, x2: W - R, y1: y(v), y2: y(v) }));
      svg.appendChild(el("text", { class: "axis", x: L - 8, y: y(v) + 4, "text-anchor": "end" }, fmtV(v)));
    });
    if (!has) {
      svg.appendChild(el("text", { class: "axis empty-msg", x: L + pw / 2, y: T + ph / 2, "text-anchor": "middle" }, opt.emptyText || "No data in this window"));
      host.appendChild(tableTwin(opt, series, buckets, fmtV));
      return;
    }
    const n = buckets.length, band = pw / n, bw = Math.max(2, Math.min(24, band - 2));
    const every = Math.max(1, Math.ceil(n / 7));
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
    svg.addEventListener("pointermove", (e) => {
      const box = svg.getBoundingClientRect();
      const x = ((e.clientX - box.left) / box.width) * W;
      const i = Math.floor((x - L) / band);
      show(i >= 0 && i < n ? i : -1);
    });
    svg.addEventListener("pointerleave", () => show(-1));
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
    buckets.forEach((b, i) => {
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

  window.Charts = { columns, hbars, split, num };
})();
