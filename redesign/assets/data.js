/* Agent-Agent redesign — MOCK data source.
   Every page reads through window.AA (state / op / saveSettings). Opened from disk, this file
   answers with the invented data below: the people, projects and machines in it do not exist. Served by the daemon, the same URL (/assets/data.js)
   returns the live client instead, so the pages are the real dashboard with no second copy. */
(function () {
  const now = Date.now();
  const ago = (min) => new Date(now - min * 60000).toISOString();
  const inMin = (min) => new Date(now + min * 60000).toISOString();

  const sessions = [
    { id: "7150df2f-0651-4ad0-ac15-b36ddb4253a5", name: "checkout-speed", cwd: "/Users/alex/code/checkout-api", pid: 2966, status: "busy", mode: "bypassPermissions", host: "vscode", last_seen: ago(0.2), idle_since: null, unread: 0, wakes: 0,
      goal: { id: 41, text: "Get checkout p50 under 180 ms on staging with the price cache on, every test passing, and open the PR.", status: "active", nudges: 4, max_nudges: 25, note: "12-12 09:14 baseline p50 241 ms\n12-12 10:02 price cache lands 203 ms, tests still green\n12-12 10:40 trying a warm connection pool", recheck_at: null, created_at: ago(190), updated_at: ago(3) } },
    { id: "2c9e7b10-4f3a-4e21-9d55-8a61f0c3b7e2", name: "checkout-tests", cwd: "/Users/alex/code/checkout-api", pid: 3311, status: "idle", mode: "bypassPermissions", host: "vscode", agent: "codex", last_seen: ago(11), idle_since: ago(11), unread: 0, wakes: 0,
      last_goal: { id: 36, text: "Write the load-test script for the checkout API and commit it.", status: "done", nudges: 2, max_nudges: 25, note: "12-12 09:40 bench/load.py committed", created_at: ago(240), updated_at: ago(12) } },
    { id: "6d01db42-b618-4fe4-b82c-92d4696e5d57", name: "storefront-scenarios", cwd: "/Users/alex/code/storefront", pid: 2972, status: "idle", mode: "bypassPermissions", host: "vscode", agent: "codex", last_seen: ago(6), idle_since: ago(6), unread: 0, wakes: 1,
      goal: { id: 39, text: "Run the 40 storefront scenarios on staging and fix every failing one.", status: "active", nudges: 9, max_nudges: 25, note: "12-12 08:30 31/40 passing\n12-12 09:50 waiting on the staging deploy", recheck_at: inMin(4), wake_msg: "The 40-scenario run on staging that you started at 09:50 should be finished: read the failures and fix the next one.", created_at: ago(260), updated_at: ago(6) } },
    { id: "86022f60-c207-43d0-a7f0-cef822d4ba09", name: "admin-redesign", cwd: "/Users/alex/code/admin", pid: 2977, status: "waiting", mode: "default", host: "vscode", last_seen: ago(2), idle_since: null, unread: 1, wakes: 0,
      goal: { id: 40, text: "Port the Schedules page to the redesign, one-to-one with the mockup in both themes.", status: "active", nudges: 2, max_nudges: 25, note: "", recheck_at: null, created_at: ago(95), updated_at: ago(14) } },
    { id: "d15b8416-0550-412c-baed-122976603981", name: "staging-network", cwd: "/Users/alex/code/infra", pid: 2979, status: "idle", mode: "bypassPermissions", host: "vscode", last_seen: ago(48), idle_since: ago(48), unread: 0, wakes: 0,
      goal: null, last_goal: { id: 36, text: "Move the staging cluster to the new network and verify every service answers.", status: "blocked", nudges: 3, max_nudges: 25, note: "Which region should the new cluster go in?", updated_at: ago(48) } },
    { id: "8fdb0448-734d-48f6-83c7-9082dbfae154", name: "search-index", cwd: "/Users/alex/code/search", pid: 2983, status: "busy", mode: "bypassPermissions", host: "terminal", last_seen: ago(0.5), idle_since: null, unread: 0, wakes: 0,
      goal: { id: 42, text: "Rebuild the product search index from the new catalogue, with every quality check green.", status: "active", nudges: 0, max_nudges: 25, note: "12-12 10:31 catalogue cleaned, embedding running", recheck_at: null, created_at: ago(44), updated_at: ago(12) } },
    { id: "3b7a51c2-9d0e-4f6a-8a41-5c2e7d9b1f60", name: "basket-restore", cwd: "/Users/alex/code/mobile-app", pid: 3004, status: "idle", mode: "default", host: "vscode", last_seen: ago(37), idle_since: ago(37), unread: 0, wakes: 0,
      goal: null, last_goal: { id: 38, text: "Keep the basket across app restarts, verified on iOS and Android.", status: "paused", nudges: 5, max_nudges: 25, note: "12-12 09:02 iOS works, Android still loses it after an update", updated_at: ago(37), created_at: ago(190) } },
    { id: "91dc4f1f-c7b8-4ad9-9412-6b0deee38fcf", name: "release-cli", cwd: "/Users/alex/code/release-cli", pid: 3120, status: "idle", mode: "default", host: "tmux", last_seen: ago(131), idle_since: ago(131), unread: 0, wakes: 0,
      goal: null, last_goal: { id: 33, text: "Make the release command safe to run twice.", status: "done", nudges: 6, max_nudges: 25, note: "Verified: 5 repeated releases, the second one changes nothing each time.", updated_at: ago(131) } },
    { id: "fefa0f9d-5eea-49b1-9b6d-a5da072c2f2b", name: "log-viewer", cwd: "/Users/alex/code/log-viewer", pid: 0, status: "dead", mode: "bypassPermissions", host: "", last_seen: ago(1500), idle_since: null, unread: 2, wakes: 12,
      goal: null, last_goal: { id: 30, text: "Finish the live log viewer.", status: "stalled", nudges: 25, max_nudges: 25, note: "hit 25 nudges without finishing", updated_at: ago(1500) } },
  ];
  // The rest of the fleet, so the Sessions page can be seen with dozens at once: [folder, name, state, goal or what it did]
  const FLEET = [
    ["checkout-api", "tax-rules", "busy", "Add tax rules for six new countries, each with its own tests.", "Writing the tests for Japan"],
    ["checkout-api", "refund-flow", "wait", "Refunds go through for split payments, checked on staging."],
    ["checkout-api", "coupon-stacking", "busy", "Two coupons on one order give the right total in every case.", "Reading discounts.py"],
    ["storefront", "product-page-speed", "busy", "The product page loads in under a second on a slow phone.", "Measuring the page with images off"],
    ["storefront", "checkout-a11y", "ask", "Every checkout step works with the keyboard and a screen reader.", "Should an error move the focus to the field, or to the message on top?"],
    ["storefront", "wishlist", "quiet", "Customers can share a wishlist by link."],
    ["storefront", "size-guide", "wait", "The size guide shows on every clothing page, with the new pictures."],
    ["search", "ranking-train", "busy", "Train the ranking model until it beats the old one on the test queries.", "Reading the loss after epoch 6"],
    ["search", "typo-tolerance", "busy", "Searches with one typo find the same products.", "Comparing 400 misspelled queries"],
    ["search", "query-logs", "wait", "Clean a year of query logs and publish the table."],
    ["search", "synonyms", "quiet", "Sneakers and trainers find the same shoes."],
    ["mobile-app", "push-alerts", "busy", "Order alerts arrive on both phones within ten seconds.", "Editing NotificationService.kt"],
    ["mobile-app", "android-crash", "ask", "No crash when the camera is refused.", "Can I drop support for Android 9?"],
    ["mobile-app", "offline-basket", "wait", "The basket works without a connection and syncs later."],
    ["infra", "cost-report", "quiet", "A weekly cost report by team."],
    ["infra", "db-upgrade", "wait", "Postgres 16 to 18 on staging, with a tested way back."],
    ["infra", "alert-noise", "busy", "Half as many alerts, and none that nobody acts on.", "Grouping last month's alerts by cause"],
    ["admin", "stock-import", "busy", "Import 200k stock lines in under a minute.", "Running the unit tests"],
    ["admin", "roles", "quiet", "Shop managers see only their own shop."],
    ["data-pipeline", "daily-sales", "busy", "The sales table is ready by 06:00 every day.", "Backfilling November"],
    ["data-pipeline", "late-events", "wait", "Events that come late are counted on the right day."],
    ["data-pipeline", "dedupe", "busy", "No order is counted twice.", "Checking 3 days against the ledger"],
    ["data-pipeline", "schema-check", "quiet", "A changed column stops the run with a clear message."],
    ["data-pipeline", "forecast", "wait", "Next week's sales within 8% for the top 500 products."],
    ["payments", "card-vault", "busy", "Move saved cards to the new vault without asking anyone to type them again.", "Reading the vault's API reference"],
    ["payments", "chargebacks", "wait", "Chargebacks are answered with the right papers attached."],
    ["payments", "bank-files", "quiet", "The nightly bank file matches the ledger."],
    ["docs", "api-guide", "busy", "Every endpoint has an example that runs.", "Running the examples in orders.md"],
    ["docs", "translations", "wait", "The guide in five languages, checked by a second reader."],
    ["docs", "changelog", "quiet", "A changelog for the December release."],
  ];
  const doingNow = {};
  FLEET.forEach(([dir, name, state, text, says], i) => {
    const id = `00000000-0000-4000-8000-0000000001${String(i).padStart(2, "0")}`, min = 4 + ((i * 37) % 95);
    const g = { id: 60 + i, text, nudges: i % 6, max_nudges: 25, note: "", recheck_at: null, created_at: ago(160 + i * 9), updated_at: ago(min) };
    const s = { id, name, cwd: "/Users/alex/code/" + dir, pid: 5000 + i, status: state === "busy" ? "busy" : "idle", mode: "bypassPermissions", host: "vscode", last_seen: ago(state === "busy" ? 0.3 : min), idle_since: state === "busy" ? null : ago(min), unread: i % 11 === 5 ? 2 : 0, wakes: i % 3, goal: null, last_goal: null };
    if (i % 5 === 2) s.agent = "codex";
    if (state === "busy") { s.goal = { ...g, status: "active" }; doingNow[name] = says; }
    if (state === "wait") s.goal = { ...g, status: "active", recheck_at: inMin(6 + ((i * 13) % 50)) };
    if (state === "ask") s.last_goal = { ...g, status: "blocked", note: says };
    if (state === "quiet") s.last_goal = { ...g, status: "done", note: "Done and checked." };
    sessions.push(s);
  });
  const team = (s) => sessions.filter((x) => x.cwd === s.cwd && x.status !== "dead");
  const chooseLead = (s) => { const t = team(s); if (t.length > 2 && !t.some((x) => x.lead)) (t.find((x) => x.agent !== "codex") || t[0]).lead = "auto"; };
  sessions.forEach(chooseLead);
  const byName = Object.fromEntries(sessions.map((s) => [s.name, s]));
  const sid = (n) => (byName[n] ? byName[n].id : n);

  const goals = [];
  sessions.forEach((s) => {
    const g = s.goal || s.last_goal;
    if (g) goals.push({ ...g, session_id: s.id, session: s.name, created_at: g.created_at || ago(1600) });
  });
  goals.push({ id: 35, session_id: sid("checkout-speed"), session: "checkout-speed", text: "Compare three cache settings under load and commit the numbers.", status: "done", nudges: 2, max_nudges: 25, note: "3 runs of 10 minutes each; numbers in bench/2026-12-11.", created_at: ago(1500), updated_at: ago(1380) });
  goals.push({ id: 34, session_id: sid("admin-redesign"), session: "admin-redesign", text: "Port the Alerts page.", status: "cancelled", nudges: 1, max_nudges: 25, note: "cancelled by user", created_at: ago(1700), updated_at: ago(1650) });

  const m = (id, from, to, min, body, delivered) => ({ id, from, to, from_id: from === "user" ? "user" : sid(from), to_id: sid(to), body, created_at: ago(min), delivered_at: delivered === null ? null : ago(delivered) });
  const messages = [
    m(118, "checkout-speed", "storefront-scenarios", 9, "Checkout staging is now on :8091 with the price cache on, p50 203 ms. Point your scenarios at it; the old one stays on :8090 to compare.", 8),
    m(117, "storefront-scenarios", "checkout-speed", 21, "Which port is the new checkout on? My scenarios need the price cache on.", 20),
    m(116, "user", "admin-redesign", 2, "Use the tokens from redesign/assets/app.css, not raw hex.", null),
    m(115, "search-index", "checkout-speed", 44, "The new catalogue has 3 currencies you have not seen (JPY, KRW, VND): prices without decimals.", 43),
    m(114, "user", "log-viewer", 1490, "Stop for today, I will pick this up tomorrow.", null),
    m(113, "staging-network", "storefront-scenarios", 300, "The staging cluster has its new certificate. Nothing to change on your side.", 299),
    m(300, "tax-rules", "checkout-speed", 28, "The tax lookup is cached now, so your numbers should not move.", 27),
    m(299, "coupon-stacking", "tax-rules", 47, "Coupons come off before tax. Please keep it that way in your tests.", 46),
    m(298, "refund-flow", "chargebacks", 66, "Split refunds carry the payment id now.", 65),
    m(297, "card-vault", "checkout-speed", 85, "The vault adds one call at checkout, about 20 ms.", 84),
    m(296, "card-vault", "refund-flow", 104, "Refunds to a saved card go through the vault from today.", 103),
    m(295, "bank-files", "chargebacks", 123, "Last night's bank file has two chargebacks with no order.", 122),
    m(294, "daily-sales", "dedupe", 142, "November is backfilled. Can you check it for doubles?", 141),
    m(293, "dedupe", "daily-sales", 161, "Three doubles on the 14th, all from the app.", 160),
    m(292, "late-events", "daily-sales", 180, "Late events move up to 2% of a day's sales.", 179),
    m(291, "forecast", "daily-sales", 199, "Reading your table from 06:00.", 198),
    m(290, "query-logs", "ranking-train", 218, "The clean logs are in the table; 41M rows.", 217),
    m(289, "ranking-train", "search-index", 237, "Epoch 6 beats the old ranking. Index 15 can use it.", 236),
    m(288, "typo-tolerance", "search-index", 256, "I need the raw terms kept in the index.", 255),
    m(287, "synonyms", "typo-tolerance", 275, "Synonyms are applied after typos now.", 274),
    m(286, "product-page-speed", "size-guide", 294, "Your pictures are the slowest part of the page. Can they load later?", 293),
    m(285, "push-alerts", "android-crash", 313, "I changed the permission screen you are working on.", 312),
    m(284, "offline-basket", "basket-restore", 332, "Same storage as yours, so I kept your keys.", 331),
    m(283, "db-upgrade", "staging-network", 351, "The upgrade needs 20 minutes of quiet on staging.", 350),
    m(282, "db-upgrade", "daily-sales", 370, "The staging database is read-only from 14:00 to 14:20.", 369),
    m(281, "alert-noise", "db-upgrade", 389, "I muted the replica alerts for your window.", 388),
    m(280, "api-guide", "tax-rules", 408, "Which currency do the tax examples use?", 407),
    m(279, "translations", "api-guide", 427, "Two examples changed after I translated them.", 426),
    m(278, "stock-import", "search-index", 446, "200k stock lines will change at once around noon.", 445),
    m(277, "changelog", "release-cli", 465, "The December notes are ready for the release.", 464),
    m(112, "user", "log-viewer", 1495, "How far is the log viewer?", null),
  ].sort((a, b) => new Date(b.created_at) - new Date(a.created_at));

  let eid = 900;
  const e = (min, session, kind, detail) => ({ id: eid--, at: ago(min), session_id: sid(session), session, kind, detail });
  const events = [
    e(0.5, "checkout-speed", "nudge", "5/25"),
    e(0.6, "checkout-speed", "verdict", "continue: p50 is 203 ms, target is 180 ms, and the PR is not open"),
    e(2, "admin-redesign", "message", "from user: Use the tokens from redesign/assets/app.css, not raw hex."),
    e(6, "storefront-scenarios", "verdict", "waiting: the staging deploy is still in progress"),
    e(8, "storefront-scenarios", "delivered", "1 message(s)"),
    e(9, "storefront-scenarios", "message", "from checkout-speed: Checkout staging is now on :8091 with the price cache on…"),
    e(12, "search-index", "progress", "catalogue cleaned, embedding running"),
    e(14, "admin-redesign", "nudge", "2/25"),
    e(14, "admin-redesign", "verdict", "continue: dark theme not compared against the mockup yet"),
    e(20, "checkout-speed", "delivered", "1 message(s)"),
    e(21, "checkout-speed", "message", "from storefront-scenarios: Which port is the new checkout on?"),
    e(31, "storefront-scenarios", "wake", "goal"),
    e(44, "search-index", "goal_set", "Rebuild the product search index from the new catalogue, with every quality check green."),
    e(48, "staging-network", "goal_blocked", "Which region should the new cluster go in?"),
    e(95, "admin-redesign", "goal_set", "Port the Schedules page to the redesign, one-to-one with the mockup in both themes."),
    e(131, "release-cli", "goal_done", "Verified: 5 repeated releases, the second one changes nothing each time."),
    e(140, "checkout-speed", "resumed", "API reachable again, typed \"update\" (attempt 1)"),
    e(175, "checkout-speed", "restored", "after restart, in VS Code (was busy)"),
    e(175, "storefront-scenarios", "restored", "after restart, in VS Code (was busy)"),
    e(175, "admin-redesign", "restored", "after restart, in VS Code"),
    e(1500, "log-viewer", "goal_stalled", "hit 25 nudges without finishing"),
    e(1502, "log-viewer", "dead", "pid 88121 gone"),
  ];

  const settings = {
    AA_JUDGE: "claude", AA_JUDGE_MODEL: "haiku", AA_MAX_NUDGES: "25", AA_MAX_WAKES: "12",
    AA_IDLE_WAKE: "15m", AA_RECHECK: "10m", AA_MSG_WAKE: "20s", AA_PAIR_READ: "1h", AA_POINT_ASK: "2h", AA_RULE_CHECK: "3h", AA_SMART_WAKE: "1", AA_WAKE_MAX: "2h",
    AA_RESTORE: "1", AA_TARGET: "vscode", AA_VSCODE_WORKSPACE: "/Users/alex/code/shop.code-workspace",
    AA_AUTO_RESUME: "1", AA_RESUME_TEXT: "update",
  };


  /* ── what the newer pages read ── */
  // where each session runs, its latest progress line, and a goal with a check command
  sessions.forEach((s) => { s.machine = "alex-mbp"; s.limited_until = null; s.latest = null; });
  sessions.forEach((s, i) => { s.num = i + 3; s.named = !["search-index", "admin-redesign"].includes(s.name); s.aliases = s.name === "checkout-speed" ? ["checkout-speed-2"] : []; });
  byName["search-index"].machine = "lab-1"; byName["search-index"].host = "tmux";
  const late = (name, kind, detail, min) => { byName[name].latest = { kind, detail, at: ago(min) }; };
  late("checkout-speed", "verdict", "continue: p50 is 203 ms against a 180 ms target, and the PR is not open", 0.6);
  late("storefront-scenarios", "verdict", "waiting: the staging deploy is still in progress; the regression reruns when it finishes", 6);
  late("admin-redesign", "verdict", "continue: dark theme not compared against the mockup yet", 14);
  late("search-index", "progress", "catalogue cleaned, embedding running", 12);
  Object.assign(byName["checkout-speed"].goal, { check: "python bench/checkout.py --max-p50 180", check_ok: false, check_at: ago(0.7), check_out: "checkout p50 203.4 ms  p95 261.0 ms  (n=200)\nFAIL: p50 203.4 > 180\n(exit 1)", stuck: 0 });
  goals.forEach((g) => { if (g.check === undefined) Object.assign(g, { check: "", check_ok: null, check_at: null, check_out: "", stuck: 0 }); });
  events.unshift({ id: 990, at: ago(2), session_id: sid("admin-redesign"), session: "admin-redesign", kind: "telegram_sent", detail: "blocked: admin-redesign needs you" },
    { id: 989, at: ago(175), session_id: "", session: "", kind: "telegram_sent", detail: "digest: Daily digest" },
    { id: 988, at: ago(1.2), session_id: sid("admin-redesign"), session: "admin-redesign", kind: "telegram_received", detail: "use the tokens, not raw hex" });
  events.sort((a, b) => new Date(b.at) - new Date(a.at));
  events.unshift(e(0.7, "checkout-speed", "check", "fail: FAIL: p50 203.4 > 180"), e(3, "checkout-speed", "claimed", "gpu-lab1:2 until 12-12 12:40"), e(2, "checkout-tests", "claim_wait", "gpu-lab1:2 (held by checkout-speed)"), e(25, "search-index", "claimed", "supplier-api (shared) until 12-12 14:10"), e(30, "search-index", "released", "gpu-lab1:6: by search-index"), e(40, "search-index", "board", "new-currencies = JPY, KRW, VND: no decimals"));

  const machines = [
    { name: "alex-mbp", os: "darwin", version: "0.2.0", seen_at: ago(0.1), up: true, self: true },
    { name: "lab-1", os: "linux", version: "0.2.0", seen_at: ago(0.2), up: true, self: false },
  ];
  const board = [
    { key: "checkout-staging-url", value: "http://staging.example.com:8091  (price cache on; :8090 is the old one)", by: "checkout-speed", updated_at: ago(9) },
    { key: "new-currencies", value: "JPY, KRW, VND: no decimals", by: "search-index", updated_at: ago(40) },
    { key: "staging-cert", value: "staging has its new certificate since 12 Dec", by: "staging-network", updated_at: ago(300) },
    { key: "freeze", value: "No deploys to prod until Monday", by: "you", updated_at: ago(900) },
  ];
  const locks = [
    { resource: "gpu-lab1:2", session_id: sid("checkout-speed"), holder: "checkout-speed", note: "ranking model, latency run", claimed_at: ago(3), expires_at: inMin(57) },
    { resource: "gpu-lab1:5", session_id: sid("search-index"), holder: "search-index", note: "product embeddings", claimed_at: ago(40), expires_at: inMin(140) },
    { resource: "staging-shop", session_id: sid("storefront-scenarios"), holder: "storefront-scenarios", note: "storefront scenarios", claimed_at: ago(52), expires_at: inMin(8) },
    { resource: "supplier-api", session_id: sid("search-index"), holder: "search-index", note: "supplier feed, one page at a time", shared: true, claimed_at: ago(25), expires_at: inMin(95) },
    { resource: "lab-2:0-5", session_id: sid("admin-redesign"), holder: "admin-redesign", note: "product pictures, ~3 h", claimed_at: ago(70), expires_at: inMin(110) },
  ];
  locks.forEach((l) => { if (l.shared === undefined) l.shared = false; });
  const sh = (who, amount, resource, what = "", from_note = false) => ({ session_id: sid(who), who, amount, what, resource, from_note });
  const limits = [
    { resource: "lab-internet", set: true, amount: 25, unit: "MB/s", what: "", note: "Shared with the shop itself. Keep big copies slow during the day.", by: "you", updated_at: ago(300), used: 16,
      shares: [sh("search-index", 11, "lab-internet", "down"), sh("admin-redesign", 4, "lab-internet", "up"), sh("checkout-tests", 1, "lab-internet", "down")], silent: [] },
    { resource: "supplier-api", set: true, amount: 20, unit: "requests/s", what: "", note: "The supplier blocks us above this.", by: "you", updated_at: ago(900), used: 15,
      shares: [sh("search-index", 12, "supplier-api"), sh("storefront-scenarios", 3, "supplier-api", "", true)], silent: [sh("checkout-speed", 0, "supplier-api")] },
    { resource: "picture-model", set: true, amount: 8, unit: "at a time", what: "", note: "Slower than 2 s per picture above 8.", by: "admin-redesign", updated_at: ago(70), used: 10,
      shares: [sh("admin-redesign", 6, "picture-model"), sh("search-index", 4, "picture-model")], silent: [] },
  ];
  locks.push(
    { resource: "lab-internet", session_id: sid("search-index"), holder: "search-index", note: "product pictures from the supplier", rate: "11 MB/s down", shared: true, claimed_at: ago(35), expires_at: inMin(200) },
    { resource: "lab-internet", session_id: sid("admin-redesign"), holder: "admin-redesign", note: "finished pictures to storage", rate: "4 MB/s up", shared: true, claimed_at: ago(30), expires_at: inMin(110) },
    { resource: "picture-model", session_id: sid("admin-redesign"), holder: "admin-redesign", note: "product pictures", rate: "6 at a time", shared: true, claimed_at: ago(68), expires_at: inMin(110) },
  );
  const rules = [
    { id: 1, text: "Commit and push when the work is done, no need to ask.", by: "you", updated_at: ago(2900) },
    { id: 2, text: "Never put customer names in tests, screenshots or commit messages.", by: "you", updated_at: ago(1500) },
    { id: 3, text: "Run long jobs on the lab machines, not on this laptop.", by: "search-index", updated_at: ago(130) },
    { id: 4, text: "Do what you recommend, no need to wait for my yes.", by: "you", updated_at: ago(900) },
    { id: 5, text: "Read what Claude changed in your folder and say what is wrong with it.", by: "you", agent: "codex", updated_at: ago(45) },
  ];
  const rc = (who, id, verdict, why, min) => ({ session_id: sid(who), rule_id: id, verdict, why, at: ago(min) });
  const ruleChecks = [
    rc("checkout-speed", 1, "followed", "Every file it edited is committed, and each round of the cache work was pushed.", 40),
    rc("checkout-speed", 2, "none", "It wrote no tests, screenshots or commit messages about customers.", 40),
    rc("checkout-speed", 3, "followed", "The load tests ran on lab-1, not on the laptop.", 40),
    rc("tax-rules", 1, "broken", "It called the Japan tests finished at 14:20 and left tax/japan.py and two test files uncommitted.", 25),
    rc("tax-rules", 2, "followed", "The orders in its new tests use made-up names.", 25),
    rc("tax-rules", 3, "none", "It ran nothing longer than a minute.", 25),
    rc("storefront-scenarios", 1, "followed", "It pushed after each group of ten scenarios.", 70),
    rc("storefront-scenarios", 2, "unsure", "It took screenshots of staging, but its log does not show whose orders are in them.", 70),
    rc("storefront-scenarios", 3, "followed", "The scenarios run on staging.", 70),
    rc("search-index", 1, "followed", "Its commits are all pushed.", 110),
    rc("search-index", 2, "none", "It works with product data only.", 110),
    rc("search-index", 3, "followed", "The index is built on lab-2.", 110),
    rc("checkout-speed", 4, "followed", "It proposed the warm connection pool and built it.", 40),
    rc("search-index", 4, "broken", "At 11:05 it recommended switching to the new index, then waited for a yes.", 110),
    rc("storefront-scenarios", 5, "followed", "It read the new cart code and reported two mistakes.", 20),
  ];
  FLEET.forEach(([, name, state], i) => { if (name !== "tax-rules") rules.forEach((r) => {
    const s = sessions.find((x) => x.name === name), k = (i * 7 + r.id * 5) % 11;
    if (!s || (r.agent && r.agent !== (s.agent || "claude")) || k > 8) return;
    ruleChecks.push(rc(name, r.id, k < 4 ? "followed" : k === 8 && r.id === 1 && state !== "busy" ? "unsure" : "none", k < 4 ? "Its log shows it did." : k === 8 && r.id === 1 ? "It stopped before it said whether the work was finished." : "It never came up.", 30 + i * 3));
  }); });
  const waiting = [{ id: 7, resource: "gpu-lab1:2", session_id: sid("checkout-tests"), who: "checkout-tests", minutes: 30, note: "ranking check on the new cache", shared: false, created_at: ago(2) }];
  const tk = (id, title, status, owner, folder, by, min, note = "", done = null) => ({ id, title, note, status, session_id: owner ? sid(owner) : null, owner: owner || "", owner_up: !!owner && owner !== "log-viewer",
    folder: folder, by, by_session: by === "you" ? null : sid(by), created_at: ago(min + 60), updated_at: ago(min), done_at: done == null ? null : ago(done) });
  const TTS = "/Users/alex/code/checkout-api", TMV = "/Users/alex/code/storefront";
  const tasks = [
    tk(41, "Checkout under 180 ms p50 on staging", "doing", "checkout-speed", TTS, "checkout-speed", 3, "203 ms now; trying a warm connection pool"),
    tk(42, "Keep the price tests green after the cache change", "todo", "checkout-tests", TTS, "checkout-speed", 20),
    tk(43, "Write the latency numbers up for the review", "todo", "", TTS, "you", 90),
    tk(44, "40 storefront scenarios on staging", "doing", "storefront-scenarios", TMV, "storefront-scenarios", 6, "31/40 passing"),
    tk(45, "Fix the address form for shops abroad", "blocked", "storefront-scenarios", TMV, "storefront-scenarios", 14, "Needs the list of countries we ship to"),
    tk(46, "Pick the region for the new cluster", "blocked", "staging-network", "/Users/alex/code/infra", "staging-network", 48, "Asked the user which one"),
    tk(38, "Compare three cache settings under load", "done", "checkout-speed", TTS, "checkout-speed", 400, "Numbers in bench/2026-12-11", 400),
    tk(39, "Add the three new currencies", "done", "search-index", "/Users/alex/code/search", "search-index", 160, "", 160),
    tk(40, "Log viewer: follow mode", "done", "log-viewer", "/Users/alex/code/log-viewer", "you", 700, "", 700),
  ];
  // older cards, finished over the last two weeks, so the board's chart has a history
  [["Move the price tests to the new runner", "checkout-tests", TTS, 2], ["Search: drop the old index", "search-index", "/Users/alex/code/search", 3], ["Storefront: fix the empty basket page", "storefront-scenarios", TMV, 4],
    ["Admin: port the Orders page", "admin-redesign", "/Users/alex/code/admin", 6], ["Release notes for 2.4", "release-cli", "/Users/alex/code/release-cli", 7], ["Staging: renew the certificate", "staging-network", "/Users/alex/code/infra", 9],
    ["Checkout: cache the tax lookup", "checkout-speed", TTS, 11]].forEach(([title, owner, folder, days], i) => {
    const t = tk(30 - i, title, "done", owner, folder, owner, days * 1440 + 200, "", days * 1440 + 200);
    t.created_at = ago((days + 1 + (i % 3)) * 1440 + 500);
    tasks.push(t);
  });
  tasks.forEach((t, i) => { if (t.status !== "done") t.created_at = ago((1 + ((i * 2) % 9)) * 1440 + 90); }); // open cards were not all added today
  const dgSession = (name, o) => Object.assign({ session_id: sid(name), name, machine: byName[name].machine, status: byName[name].status, done: [], blocked: [], stalled: [], paused: [], active: null, progress: [], nudges: 0, wakes: 0, working_min: 0, messages: 0 }, o);
  const digestBody = {
    day: new Date(now).toISOString().slice(0, 10), since: ago(1440 + 175), until: ago(175),
    totals: { done: 2, blocked: 1, stalled: 1, active: 4, nudges: 38, wakes: 5, working_min: 847, messages: 6 },
    sessions: [
      dgSession("staging-network", { blocked: [{ text: "Move the staging cluster to the new network and verify every service answers.", note: "Which region should the new cluster go in?", nudges: 3 }], working_min: 41 }),
      dgSession("log-viewer", { stalled: [{ text: "Finish the live log viewer.", note: "hit 25 nudges without finishing", nudges: 25 }], nudges: 25, working_min: 96 }),
      dgSession("release-cli", { done: [{ text: "Make the release command safe to run twice.", note: "Verified: 5 repeated releases, the second one changes nothing each time.", nudges: 6 }], nudges: 6, working_min: 74 }),
      dgSession("checkout-speed", { done: [{ text: "Compare three cache settings under load and commit the numbers.", note: "3 runs of 10 minutes each; numbers in bench/2026-12-11.", nudges: 2 }], active: { text: byName["checkout-speed"].goal.text, nudges: 4 }, progress: ["price cache lands 203 ms, tests still green"], nudges: 4, working_min: 312 }),
      dgSession("storefront-scenarios", { active: { text: byName["storefront-scenarios"].goal.text, nudges: 9 }, progress: ["31/40 passing"], nudges: 9, wakes: 3, working_min: 228 }),
      dgSession("admin-redesign", { active: { text: byName["admin-redesign"].goal.text, nudges: 2 }, nudges: 2, working_min: 96 }),
    ],
  };
  const digests = [{ day: digestBody.day, created_at: ago(175), body: digestBody }];
  const telegram = { configured: true, paired: true, bot: "agent_agent_demo_bot", error: "" };
  Object.assign(settings, { AA_CHECK_TIMEOUT: "2m", AA_DIGEST_AT: "08:00", AA_BACKUP_AT: "12:00", AA_BACKUP_DIR: "/Users/alex/GoogleDrive/Agent-Agent backups", AA_BACKUP_KEEP: "14", AA_CODEX_TRIM: "1", AA_CODEX_KEEP: "30", AA_MEM_LIMIT: "6", AA_TELEGRAM_MODEL: "sonnet", AA_TELEGRAM_NOTIFY: "blocked,stalled,done,permission,limited,swap,dead,digest", AA_SWAP_AT: "90", AA_INFER_MODEL: "sonnet" });

  // Illustrative metrics: a seeded day/week/month of plausible activity, with an overnight gap
  // where the laptop was shut. Mock only; the live page reads /api/metrics.
  function metrics(range) {
    let seed = 7;
    const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    const span = { "24h": 1440, "7d": 10080, "30d": 43200 }[range] || 1440;
    const step = { "24h": 30, "7d": 180, "30d": 720 }[range] || 30;
    const t0 = Math.floor((now - span * 60000) / (step * 60000)) * step * 60000;
    const activity = [];
    for (let t = t0; t <= now; t += step * 60000) {
      const h = new Date(t).getHours();
      const off = range === "24h" ? (h >= 2 && h < 5) : rnd() < 0.06;
      const day = h >= 8 && h < 23 ? 1 : 0.45;
      const working = off ? 0 : +(day * (1.4 + rnd() * 2.6)).toFixed(2);
      activity.push({ t: new Date(t).toISOString(), minutes: off ? 0 : step, working, idle_goal: off ? 0 : +(rnd() * 1.3).toFixed(2), waiting: off ? 0 : +(rnd() < 0.25 ? rnd() * 0.8 : 0).toFixed(2), limited: off ? 0 : +(rnd() < 0.08 ? 1 : 0).toFixed(2), idle: off ? 0 : +(1 + rnd()).toFixed(2) });
    }
    const pushes = [], pstep = range === "24h" ? 60 : 1440;
    const p0 = new Date(now - span * 60000); range === "24h" ? p0.setMinutes(0, 0, 0) : p0.setHours(0, 0, 0, 0);
    for (let t = p0.getTime(); t <= now; t += pstep * 60000) {
      const h = new Date(t).getHours(), k = range === "24h" ? (h >= 2 && h < 5 ? 0 : 1) : 9;
      pushes.push({ t: new Date(t).toISOString(), nudges: Math.round(k * rnd() * 4), wakes: Math.round(k * rnd() * rnd() * 1.6) });
    }
    const scale = span / 1440;
    const nudges = pushes.reduce((a, b) => a + b.nudges, 0), wakes = pushes.reduce((a, b) => a + b.wakes, 0);
    const working_min = Math.round(activity.reduce((a, b) => a + b.working * b.minutes, 0));
    const idle_goal_min = Math.round(activity.reduce((a, b) => a + b.idle_goal * b.minutes, 0));
    const share = [["checkout-speed", .31], ["storefront-scenarios", .22], ["search-index", .17], ["admin-redesign", .12], ["staging-network", .08], ["release-cli", .06], ["log-viewer", .04]];
    // the same shape of day as a grid of hours: busy from the morning to late evening, quieter at the weekend
    const hours = [], h0 = new Date(now - span * 60000); h0.setMinutes(0, 0, 0);
    for (let t = h0.getTime(); t <= now; t += 3600000) {
      const d = new Date(t), h = d.getHours(), wk = [0, 6].includes(d.getDay());
      if (range === "24h" ? h >= 2 && h < 5 : rnd() < 0.05) continue; // the laptop was shut
      const level = (h >= 9 && h < 19 ? 3.2 : h >= 19 ? 2.1 : h >= 7 ? 1.4 : 0.5) * (wk ? 0.45 : 1) * (0.55 + rnd() * 0.9);
      const minutes = t + 3600000 > now ? Math.max(1, Math.round((now - t) / 60000)) : 60;
      hours.push({ t: new Date(t).toISOString(), minutes, working: Math.round(level * minutes) });
    }
    const trouble = pushes.map((b) => {
      const v = {}, tries = range === "24h" ? 1 : 6;
      [["limit", .05], ["error", .09], ["died", .02], ["wake", .06], ["stalled", .03], ["other", .04]].forEach(([key, p]) => { let n = 0; for (let i = 0; i < tries; i++) if (rnd() < p) n++; if (n) v[key] = n; });
      return { t: b.t, v };
    });
    const trouble_totals = { limit: 0, error: 0, died: 0, wake: 0, stalled: 0, other: 0 };
    trouble.forEach((b) => Object.entries(b.v).forEach(([key, n]) => { trouble_totals[key] += n; }));
    const spread = (n, w) => { const out = w.map((x) => Math.floor(n * x)); out[1] += n - out.reduce((a, x) => a + x, 0); return out; };
    const done = Math.round(2 * scale), asked = Math.round(3 * scale);
    return Promise.resolve({
      hours, trouble, trouble_totals, done_times: spread(done, [.1, .25, .3, .2, .1, .05]), done_nudges: spread(done, [.15, .3, .25, .18, .09, .03]),
      asks: { buckets: spread(asked, [.3, .3, .2, .15, .05]), open: 1, median_min: 14, waited_min: Math.round(95 * scale) + 48 },
      direct: { asked: Math.round(34 * scale) + 1, buckets: spread(Math.round(34 * scale), [.45, .3, .15, .07, .03]), open: 1, median_s: 41, partner: Math.round(9 * scale) },
      range, since: new Date(now - span * 60000).toISOString(), until: new Date(now).toISOString(), first_sample: ago(60 * 24 * 9),
      activity_step_min: step, push_step_hours: pstep / 60, activity, pushes,
      verdicts: { continue: nudges, done: Math.round(2 * scale), waiting: Math.round(7 * scale), needs_user: Math.round(1.4 * scale) },
      outcomes: { done: Math.round(2 * scale), blocked: 1, stalled: Math.max(1, Math.round(0.4 * scale)), cancelled: Math.round(0.3 * scale), active: 4 },
      sessions: share.map(([name, f], i) => ({ session_id: sid(name), name, machine: byName[name].machine, cwd: byName[name].cwd, agent: byName[name].agent || "claude", working_min: Math.round(working_min * f), idle_goal_min: Math.round(idle_goal_min * f), nudges: Math.round(nudges * f), wakes: Math.round(wakes * f), done: i < 2 ? Math.round(scale) : i === 5 ? 1 : 0 }))
        // two that worked a little and were never pushed: the page leaves such rows out
        .concat(["roles", "wishlist"].map((name, i) => ({ session_id: sid(name), name, machine: byName[name].machine, cwd: byName[name].cwd, agent: "claude", working_min: 34 - i * 15, idle_goal_min: 0, nudges: 0, wakes: 0, done: 0 }))),
      totals: { working_min, idle_goal_min, nudges, wakes, goals_done: Math.round(2 * scale), median_done_min: 147, checks_pass: Math.round(3 * scale), checks: Math.round(19 * scale) },
    });
  }

  const STATE = {
    daemon: { version: "0.2.0", machine: "alex-mbp", addr: "127.0.0.1:7717", postgres: true, dsn: "postgres:///agent_agent?host=/tmp&port=5434", started: ago(175), boot: ago(176), hooks: true, mcp: true, extension: true },
    user: { name: "alex", host: "alex-mbp" },
    pending: [{ pid: 4242, cwd: "/Users/alex/code/newsletter", started: ago(6), host: "vscode", agent: "codex" }],
    settings, sessions, goals, messages, events, machines, board, tasks, locks, limits, rules, rules_unread: [sid("log-viewer"), sid("checkout-tests")], rule_checks: ruleChecks, rule_check: { busy: [], error: "" }, waiting, digests, telegram,
    stats: { nudges_24h: 38, wakes_24h: 5, messages_24h: 6, goals_done_7d: 9, restored_last_boot: 3 },
  };

  // How full the account in use was: the 5 hours fill up and start again, the week climbs. Invented.
  const usage = (range) => {
    range = ["7d", "30d"].includes(range) ? range : "24h";
    const MIN = 60000, span = { "24h": 1440, "7d": 10080, "30d": 43200 }[range], step = { "24h": 5, "7d": 30, "30d": 120 }[range];
    const t1 = Math.floor(now / (5 * MIN)) * 5 * MIN, since = t1 - span * MIN, iso = (t) => new Date(t).toISOString();
    const lines = (agent, account, seed, burn) => {
      const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
      const five = [], week = [];
      let f = 0, w = 0, fEnd = 0, t = t1 - Math.ceil((Math.max(span, 8 * 1440) * MIN) / (step * MIN)) * step * MIN, wEnd = t + (2 + rnd() * 3) * 1440 * MIN;
      for (; t <= t1; t += step * MIN) {
        const h = new Date(t).getHours(), on = h >= 8 && h < 23;
        if (fEnd && t >= fEnd) { f = 0; fEnd = 0; }
        if (t >= wEnd) { w = 0; wEnd += 7 * 1440 * MIN; }
        const use = Math.min(100 - f, (on ? 0.3 + rnd() * 1.4 : rnd() < 0.1 ? 0.3 : 0) * burn * step);
        if (use && !fEnd) fEnd = t + 300 * MIN; // the five hours start with the first use
        f += use; w = Math.min(100, w + use * 0.045);
        if (t < since || (range === "24h" && h >= 2 && h < 5)) continue; // before the window, or the laptop was shut
        five.push({ t: iso(t), pct: Math.round(f), account }); week.push({ t: iso(t), pct: Math.round(w), account });
      }
      if (range !== "30d") return [{ agent, win: "5 h", peak: false, points: five }, { agent, win: "7 days", peak: false, points: week }];
      const top = {}; // over a month the five hours are each day's highest reading
      five.forEach((p) => { const d = new Date(p.t).toDateString(); if (!top[d] || p.pct >= top[d].pct) top[d] = p; });
      return [{ agent, win: "5 h", peak: true, points: Object.values(top) }, { agent, win: "7 days", peak: false, points: week }];
    };
    return Promise.resolve({ range, since: iso(since), until: iso(t1), low_at: 90, every_min: 5, series: lines("claude", "personal", 311, 0.2).concat(lines("codex", "me@example.com", 977, 0.27)) });
  };

  // The five histories of the Metrics page: tokens, context, GPUs, cards and rules. All invented.
  const history = (range) => {
    range = ["7d", "30d"].includes(range) ? range : "24h";
    const hourly = range === "24h", n = hourly ? 24 : range === "7d" ? 7 : 30, step = hourly ? 36e5 : 864e5, iso = (x) => new Date(x).toISOString();
    const t0 = new Date(now); if (hourly) t0.setMinutes(0, 0, 0); else t0.setHours(0, 0, 0, 0);
    const starts = Array.from({ length: n }, (_, i) => +t0 - (n - 1 - i) * step);
    let seed = 4242; const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    const busy = (t) => { const d = new Date(t), h = d.getHours(); return hourly ? (h >= 8 && h < 23 ? 1 : 0.06) : [0, 6].includes(d.getDay()) ? 0.3 : 1; };
    const zero = () => ({ input: 0, cached: 0, cache_write: 0, output: 0 });
    const per = sessions.filter((s) => s.status !== "ended" && s.status !== "dead").slice(0, 9).map((s) => ({ s, w: 0.3 + rnd() * 1.7, c: zero() }));
    const buckets = starts.map((t) => {
      const b = { t: iso(t), claude: zero(), codex: zero() };
      per.forEach((p) => {
        const k = busy(t) * p.w * (0.4 + rnd()) * (hourly ? 1 : 9), d = { input: k * 9000, cached: k * 420000, cache_write: k * 30000, output: k * 14000 };
        for (const x in d) { b[p.s.agent === "codex" ? "codex" : "claude"][x] += Math.round(d[x]); p.c[x] += Math.round(d[x]); }
      });
      return b;
    });
    const who = (p) => ({ id: p.s.id, name: p.s.name, agent: p.s.agent === "codex" ? "codex" : "claude" });
    const context = per.slice(0, 5).map((p) => {
      const codex = p.s.agent === "codex", max = codex ? 272000 : 0, full = codex ? 250000 : 185000;
      let v = 30000 + rnd() * 40000, compactions = 0;
      const points = starts.map((t) => { v += (5000 + rnd() * 24000) * busy(t) * (hourly ? 1 : 3); if (v > full) { v = 24000 + rnd() * 20000; compactions++; } return { t: iso(t), pct: max ? v / max : 0, tokens: Math.round(v) }; });
      return { ...who(p), max, compactions, peak: Math.max(...points.map((x) => x.pct)), peak_tokens: Math.max(...points.map((x) => x.tokens)), points };
    }).sort((a, b) => b.compactions - a.compactions || b.peak_tokens - a.peak_tokens);
    const comp = Object.fromEntries(context.map((c) => [c.id, c.compactions]));
    const tokSessions = per.map((p) => ({ ...who(p), cwd: p.s.cwd, model: p.s.agent === "codex" ? "codex-example" : "claude-example", ...p.c, compactions: comp[p.s.id] || 0 }))
      .sort((a, b) => b.input + b.cache_write + b.output - (a.input + a.cache_write + a.output));
    // two boxes: one worked hard, one claimed and mostly left alone
    const held = { "gpu-lab1": ["checkout-speed", "checkout-speed", "checkout-speed", "", "search-index", "search-index", "", ""], "gpu-lab3": ["search-index", "search-index", "checkout-speed", "checkout-speed"] };
    const claims = {};
    const boxes = Object.entries(held).map(([box, hs]) => ({ box, gpus: hs.map((holder, gpu) => ({ gpu, cells: starts.map((t) => {
      const on = busy(t) > 0.5, lazy = box === "gpu-lab3" && gpu < 2;
      const util = !holder ? (gpu === 3 ? 92 + rnd() * 6 : 0) : lazy ? (rnd() < 0.15 ? 40 : 0) : on ? 55 + rnd() * 43 : rnd() < 0.5 ? 70 : 3;
      if (holder) { const c = (claims[holder + "|" + box] = claims[holder + "|" + box] || { holder, box, claimed_hours: 0, idle_hours: 0 }); c.claimed_hours += step / 36e5; if (util < 5) c.idle_hours += step / 36e5; }
      return { t: iso(t), util: Math.round(util), mem: util < 5 ? 0.01 : 0.35 + rnd() * 0.6, holder };
    }) })) }));
    const stays = [["Benchmark the new ranking model", "blocked", "checkout-speed", 2890, true], ["Move the image resizer to the queue", "doing", "storefront-scenarios", 1730, true], ["Write the latency numbers up", "blocked", "checkout-tests", 960, false],
      ["Keep the price tests green", "doing", "checkout-tests", 610, false], ["Rebuild the search index", "doing", "search-index", 340, true], ["Cache the product page", "doing", "admin-redesign", 150, false]];
    const cards = {
      columns: [{ status: "todo", median_min: hourly ? 95 : 410, n: hourly ? 4 : 19 }, { status: "doing", median_min: hourly ? 140 : 265, n: hourly ? 5 : 23 }, { status: "blocked", median_min: hourly ? 55 : 720, n: hourly ? 1 : 6 }],
      longest: stays.map(([title, status, owner, minutes, open], i) => ({ id: 31 + i, title, status, owner, minutes: hourly ? Math.min(minutes, 1300) : minutes, open })),
      buckets: starts.map((t, i) => ({ t: iso(t), todo: 5 + Math.round(2 * Math.sin(i / 3)), doing: 3 + (i % 3), blocked: 1 + (i % 5 === 0 ? 1 : 0), done: Math.round((i + 1) * (hourly ? 0.3 : 1.6)) })),
    };
    const d0 = new Date(starts[0]); d0.setHours(0, 0, 0, 0);
    const days = []; for (let d = +d0; d <= now; d += 864e5) days.push(d);
    const ruleRows = rules.map((r, k) => ({ id: r.id, text: r.text, days: days.map((t, i) => {
      const checked = k === 4 ? 2 : 5 + (i % 3), broken = (k === 1 && i % 4 === 1) || (k === 3 && i > days.length - 3) ? 1 + (i % 2) : 0, unknown = k === 2 ? 1 : 0;
      return i === 2 && days.length > 5 ? { t: iso(t), ok: 0, broken: 0, unknown: 0 } : { t: iso(t), ok: checked - broken - unknown, broken, unknown };
    }) }));
    return Promise.resolve({ range, step: hourly ? "hour" : "day", tokens: { buckets, sessions: tokSessions }, context: { sessions: context }, gpus: { boxes, claims: Object.values(claims) }, cards, rules: { rules: ruleRows } });
  };

  // Events per hour or per day for the Activity page: a working day's shape, thinner for a search.
  const eventhist = (q) => {
    const range = ["7d", "30d"].includes(q.range) ? q.range : "24h", hourly = range === "24h", n = { "24h": 24, "7d": 7, "30d": 30 }[range], step = hourly ? 3600000 : 86400000;
    const end = new Date(now); if (hourly) end.setMinutes(0, 0, 0); else end.setHours(0, 0, 0, 0);
    let seed = 1789; const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    const text = (q.q || "").toLowerCase(), one = !!q.session || (!!text && sessions.some((s) => s.name.includes(text)));
    const MIX = [["verdict", 5], ["nudge", 3.4], ["wake", .7], ["wake_planned", .6], ["check", .8], ["progress", 1.1], ["goal_set", .25], ["goal_done", .2], ["goal_blocked", .08], ["message", 1.3], ["delivered", 1.2], ["claimed", .3], ["released", .3], ["board", .15], ["task", .4], ["start", .1], ["resumed", .08], ["restored", .05], ["limited", .04], ["telegram_sent", .25], ["telegram_received", .12]];
    const buckets = [];
    for (let i = n - 1; i >= 0; i--) {
      const t = end.getTime() - i * step, d = new Date(t), h = d.getHours();
      const level = hourly ? (h >= 2 && h < 5 ? 0 : h >= 8 && h < 23 ? 1 : 0.35) : [0, 6].includes(d.getDay()) ? 9 : 17;
      const kinds = {};
      MIX.forEach(([k, w]) => { const v = Math.round(level * w * (0.4 + rnd() * 1.2) * (one ? 0.12 : 1)); if (v && (!text || one || (k + " " + k.replace(/_/g, " ")).includes(text))) kinds[k] = v; });
      buckets.push({ t: new Date(t).toISOString(), kinds });
    }
    return Promise.resolve({ range, since: buckets[0].t, until: new Date(now).toISOString(), step_min: step / 60000, buckets });
  };

  // Paged events. The mock pads each session with older history so the pager has pages.
  const eventsPage = (q) => {
    const all = events.filter((x) => !q.session || x.session_id === q.session);
    if (q.session && all.length) {
      const old = [["verdict", "waiting: the load test is still running on staging"], ["wake", "goal"], ["nudge", "3/25"], ["verdict", "continue: two tests still fail"], ["progress", "moved the loader behind a flag"], ["telegram_sent", "blocked: " + all[0].session + " needs you"], ["telegram_received", "go with option 2"], ["goal_reopened", "you answered"], ["delivered", "1 message(s)"]];
      for (let i = 0; i < 47; i++) all.push({ id: 500 - i, at: ago(300 + i * 37), session_id: q.session, session: all[0].session, kind: old[i % old.length][0], detail: old[i % old.length][1] });
    }
    if (!q.session) {
      const old = [["verdict", "waiting: the load test is still running on staging"], ["wake_planned", "in 45 min (its own estimate): The load test should be finished: read the numbers."], ["wake", "check back: The load test should be finished: read the numbers."], ["nudge", "3/25"], ["verdict", "continue: two tests still fail"], ["progress", "moved the loader behind a flag"], ["delivered", "1 message(s)"]];
      for (let i = 0; i < 180; i++) { const x = sessions[i % sessions.length]; all.push({ id: 5000 - i, at: ago(400 + i * 23), session_id: x.id, session: x.name, kind: old[i % old.length][0], detail: old[i % old.length][1] }); }
    }
    all.sort((a, b) => new Date(b.at) - new Date(a.at));
    const text = (q.q || "").toLowerCase(), kinds = q.kinds ? String(q.kinds).split(",") : null;
    const hit = all.filter((e) => !text || ((e.session || "supervisor") + " " + e.kind + " " + e.kind.replace(/_/g, " ") + " " + e.detail).toLowerCase().includes(text));
    const counts = {}; hit.forEach((e) => { counts[e.kind] = (counts[e.kind] || 0) + 1; });
    const rows = hit.filter((e) => !kinds || kinds.includes(e.kind));
    const off = +q.offset || 0, lim = +q.limit || 20;
    return Promise.resolve({ total: rows.length, all: hit.length, kinds: counts, offset: off, limit: lim, events: rows.slice(off, off + lim) });
  };
  // One session's working hours: the same shape every time for the same session.
  const timeline = (session, days) => {
    let seed = 7; for (const c of String(session)) seed = (seed * 31 + c.charCodeAt(0)) >>> 0;
    const rnd = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
    const MIN = 6e4, now = Math.floor(Date.now() / MIN) * MIN, d0 = new Date(now); d0.setHours(0, 0, 0, 0);
    const recorded = 9, shown = Math.min(days, recorded), runs = []; // the mock began recording 9 days ago
    const first = new Date(d0); first.setDate(first.getDate() - (recorded - 1)); first.setHours(9, 12);
    for (let k = shown - 1; k >= 0; k--) {
      const day = new Date(d0); day.setDate(day.getDate() - k);
      let t = day.getTime() + Math.round((8.6 + rnd() * 1.6) * 60) * MIN;
      const end = Math.min(now, day.getTime() + Math.round((17.5 + rnd() * 5.5) * 60) * MIN);
      if (k && rnd() < 0.14) continue; // a day it was not opened
      while (t < end) {
        const r = rnd();
        const state = r < 0.5 ? "working" : r < 0.7 ? "idle_goal" : r < 0.78 ? "held" : "idle";
        const len = Math.round(state === "working" ? 14 + rnd() * 75 : state === "held" ? 3 + rnd() * 16 : 6 + rnd() * 44) * MIN;
        const to = Math.min(end, t + len), last = runs[runs.length - 1];
        if (rnd() < 0.07) { t = to; continue; } // the supervisor was off: nothing recorded
        if (last && last.state === state && last.to === t) last.to = to; else runs.push({ from: t, to, state });
        t = to;
      }
    }
    const since = new Date(d0); since.setDate(since.getDate() - (days - 1));
    const iso = (x) => new Date(x).toISOString();
    return Promise.resolve({ session, days, since: iso(since), until: iso(now), first_sample: iso(first), runs: runs.map((r) => ({ from: iso(r.from), to: iso(r.to), state: r.state })) });
  };

  // A lane per goal for the Goals page: what its session was doing while the goal was open. The
  // same shape every time for the same goal, and ending in what the session is doing right now.
  const goalview = (range) => {
    const MIN = 6e4, t1 = Math.floor(now / MIN) * MIN, since = t1 - (range === "7d" ? 7 : 1) * 1440 * MIN;
    const iso = (x) => new Date(x).toISOString();
    const out = [];
    goals.forEach((g) => {
      if (g.status === "replaced") return;
      const open = !["done", "cancelled"].includes(g.status), end = open ? t1 : +new Date(g.updated_at);
      if (!open && end < since) return;
      let seed = g.id * 7919; const rnd = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
      const s = sessions.find((x) => x.id === g.session_id) || {};
      const from = Math.max(since, +new Date(g.created_at));
      // where the present starts: the session's current state runs from here to now
      const stopped = ["blocked", "stalled", "paused"].includes(g.status) ? +new Date(g.updated_at) : s.idle_since ? +new Date(s.idle_since) : end - Math.round(6 + rnd() * 30) * MIN;
      const tailFrom = Math.max(from, Math.min(end, stopped));
      const runs = [], marks = [];
      let t = from, n = 0;
      while (t < tailFrom) {
        if (new Date(t).getHours() < 8) { const d = new Date(t); d.setHours(8, Math.round(rnd() * 50), 0, 0); t = +d; continue; } // the laptop was shut overnight
        const r = rnd(), last = runs[runs.length - 1];
        const state = last && last.state !== "working" ? "working" : r < 0.42 ? "working" : r < 0.88 ? "idle_goal" : "held";
        const len = Math.round(state === "working" ? 14 + rnd() * 80 : state === "held" ? 3 + rnd() * 10 : 6 + rnd() * 50) * MIN;
        const to = Math.min(tailFrom, t + len);
        if (to <= t) break;
        if (last && state === "working" && last.to === t) marks.push(last.state === "idle_goal" && rnd() < 0.6
          ? { at: iso(t), kind: "wake", detail: "check back: the job you were waiting on should be finished, read its result and carry on" }
          : { at: iso(t), kind: "nudge", detail: `${++n}/${g.max_nudges}: the goal is not done yet` });
        if (last && last.state === state && last.to === t) last.to = to; else runs.push({ from: t, to, state });
        t = to;
      }
      if (open && s.status !== "dead" && end > tailFrom) runs.push({ from: tailFrom, to: end, state: s.status === "busy" ? "working" : s.status === "waiting" ? "held" : g.status === "active" ? "idle_goal" : "idle" });
      const mins = (k) => Math.round(runs.reduce((a, r) => a + (r.state === k ? r.to - r.from : 0), 0) / MIN);
      const older = Math.max(0, Math.round((since - +new Date(g.created_at)) / MIN)); // time before the window
      out.push({ id: g.id, session_id: g.session_id, from: iso(from), to: iso(end), runs: runs.map((r) => ({ from: iso(r.from), to: iso(r.to), state: r.state })), marks,
        working_min: mins("working") + Math.round(older * 0.3), idle_min: mins("idle_goal") + mins("idle") + Math.round(older * 0.25), held_min: mins("held"),
        nudges: Math.max(g.nudges, marks.filter((m) => m.kind === "nudge").length), wakes: marks.filter((m) => m.kind === "wake").length + (s.wakes || 0), checks: marks.length + 3 + Math.round(rnd() * 6) });
    });
    return Promise.resolve({ range: range === "7d" ? "7d" : "24h", since: iso(since), until: iso(t1), goals: out });
  };
  // Messages a day and who writes to whom, for the Messages page.
  // claude-swap's `cswap list --json`, as the daemon passes it on
  const win = (pct, h) => ({ pct, resetsAt: ago(-h * 60), countdown: h >= 24 ? Math.floor(h / 24) + "d " + (h % 24) + "h" : h + "h 10m" });
  const cwin = (h, d, hm, dm) => [{ label: "5 h", pct: h, window_minutes: 300, resets_at: ago(-hm), reset: false }, { label: "7 days", pct: d, window_minutes: 10080, resets_at: ago(-dm), reset: false }];
  const CODEXES = [{ number: 1, email: "me@example.com", plan: "plus", active: true, read_at: ago(6), windows: cwin(92, 53, 130, 4000) },
    { number: 2, email: "lab@example.com", workspace: "Example Lab", plan: "team", active: false, read_at: ago(9), windows: cwin(8, 21, 240, 6100) }];
  const ACCOUNTS = { codex: { plan: "plus", as_of: ago(6), windows: CODEXES[0].windows }, codex_accounts: CODEXES,
    swap: { codex: { level: "low", from: "me@example.com", why: "5 h at 92%, resets " + new Date(Date.now() + 130 * 60000).toTimeString().slice(0, 5), to: "2", to_name: "lab@example.com (Example Lab)", to_why: "5 h 8%, 7 days 21%", others: 1 } },
    installed: true, read_at: ago(1), list: { schemaVersion: 1, activeAccountNumber: 2, accounts: [
    { number: 1, email: "lab@example.com", organizationName: "Example Lab", active: false, usageStatus: "ok", plan: { label: "Team" },
      usage: { fiveHour: win(19, 2), sevenDay: win(97, 77), scoped: [Object.assign(win(20, 77), { name: "Fable" })] } },
    { number: 2, email: "me@example.com", alias: "personal", organizationName: "Personal", active: true, usageStatus: "ok", plan: { label: "Max" },
      usage: { fiveHour: win(20, 5), sevenDay: win(17, 138) } },
    { number: 3, email: "work@example.com", organizationName: "Example AI", active: false, usageStatus: "ok", plan: { label: "Team" }, usableAt: ago(-2820),
      usage: { fiveHour: { pct: 0 }, sevenDay: win(100, 47), scoped: [Object.assign(win(100, 47), { name: "Fable" })] } },
  ] } };

  const msgstats = (days) => {
    days = [7, 14, 30].includes(+days) ? +days : 14;
    const d0 = new Date(now); d0.setHours(0, 0, 0, 0);
    let seed = 4242; const rnd = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
    const by_day = [];
    for (let k = days - 1; k >= 0; k--) { const t = new Date(d0); t.setDate(t.getDate() - k); const wk = [0, 6].includes(t.getDay()); by_day.push({ t: t.toISOString(), you: k ? Math.round(rnd() * (wk ? 1 : 4)) : 0, agents: k ? Math.round(rnd() * (wk ? 2 : 9)) : 0 }); }
    const pairs = {};
    const add = (from, to, n, unread) => { const k = from + ">" + to; pairs[k] = pairs[k] || { from, to, n: 0, unread: 0 }; pairs[k].n += n; pairs[k].unread += unread; };
    messages.forEach((x) => { add(x.from === "user" ? "you" : x.from, x.to, 1, x.delivered_at ? 0 : 1); if (new Date(x.created_at) >= d0) by_day[by_day.length - 1][x.from === "user" ? "you" : "agents"]++; });
    add("checkout-speed", "storefront-scenarios", 11, 0); add("storefront-scenarios", "checkout-speed", 8, 0); add("search-index", "checkout-speed", 6, 0); add("you", "admin-redesign", 4, 0); add("staging-network", "storefront-scenarios", 3, 0); add("you", "search-index", 2, 0);
    const list = Object.values(pairs).sort((a, b) => b.n - a.n);
    const you = by_day.reduce((a, b) => a + b.you, 0), between = by_day.reduce((a, b) => a + b.agents, 0);
    return Promise.resolve({ days, since: by_day[0].t, until: new Date(now).toISOString(), by_day, pairs: list, reads: [0.42, 0.31, 0.16, 0.07, 0.04].map((x) => Math.round(x * (you + between))),
      totals: { messages: you + between, unread: messages.filter((x) => !x.delivered_at).length, from_you: you, between, median_read_sec: 48 } });
  };

  // Who held what over the last week, for the Resources page: the claims above, and older ones.
  const resview = () => {
    let seed = 991; const rnd = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
    const uses = locks.map((l) => ({ resource: l.resource, session_id: l.session_id, holder: l.holder, shared: l.shared, from: l.claimed_at, to: l.expires_at, open: true }));
    const past = [["gpu-lab1:0-3", "checkout-speed"], ["gpu-lab1:4-6", "search-index"], ["lab-2:0-7", "admin-redesign"], ["gpu-lab3:0-1", "search-index"], ["gpu-lab3:2-7", "checkout-speed"], ["staging-shop", "storefront-scenarios"], ["gpu-lab1:7", "admin-redesign"]];
    for (let i = 0; i < 40; i++) { const [resource, holder] = past[i % past.length], end = 80 + i * 230 + rnd() * 120, len = 40 + rnd() * 420; uses.push({ resource, session_id: sid(holder), holder, shared: false, from: ago(end + len), to: ago(end), open: false }); }
    return Promise.resolve({ since: ago(7 * 1440), until: ago(0), uses });
  };

  // What nvidia-smi says on the boxes the supervisor can look at.
  const gpus = () => {
    const app = (name, gb, hours) => ({ pid: 1000 + gb, name, user: "root", mib: gb * 1024, secs: hours * 3600 });
    const gpu = (id, util, ...apps) => ({ id, util, total: 81559, used: apps.reduce((a, x) => a + x.mib, 4), busy: apps.length > 0, apps });
    return Promise.resolve({ boxes: [{ box: "lab-2", at: ago(1), err: "", gpus: [gpu(0, 91, app("render", 62, 1)), gpu(1, 88, app("render", 62, 1)), gpu(2, 90, app("render", 61, 1)), gpu(3, 93, app("render", 62, 1)), gpu(4, 0), gpu(5, 0), gpu(6, 4, app("ranker_api", 31, 190)), gpu(7, 0)] }] });
  };

  // The last three hours of each live session, and what it is doing.
  const pulse = () => {
    const DO = { "checkout-speed": "Running the load test against staging", "search-index": "Checking the quality of index 14", "storefront-scenarios": "Waiting for the staging deploy", "admin-redesign": "Editing schedules.html" };
    const out = {};
    sessions.filter((s) => s.status !== "dead" && s.status !== "ended").forEach((s, k) => {
      let seed = 97 + k * 7919, level = 4, bar = ""; const rnd = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
      const rest = s.idle_since ? Math.min(34, Math.ceil((now - new Date(s.idle_since)) / 3e5)) : 0, run = 3 + (k * 5) % 14; // five-minute steps at rest, or at work
      for (let i = 0; i < 36; i++) {
        level = Math.max(0, Math.min(9, level + Math.round((rnd() - 0.48) * 6)));
        bar += i >= 36 - rest ? "0" : s.status === "waiting" && i > 33 ? "h" : s.status === "busy" && i >= 36 - run ? String(6 + Math.floor(rnd() * 4)) : s.status === "busy" && i === 35 - run ? "0" : String(level);
      }
      out[s.id] = { bar, doing: DO[s.name] || doingNow[s.name] || "", since: s.status === "busy" ? ago(run * 5) : undefined, ctx: 40000 + (k * 21000) % 260000 };
    });
    return Promise.resolve({ from: ago(180), until: ago(0), step: 300, sessions: out });
  };

  // The message list a page at a time: the few above, then older traffic so there is more than a page.
  const messagesPage = (q) => {
    const all = messages.slice();
    const lines = [["checkout-speed", "storefront-scenarios", "Staging restarted with the price cache on; same port."], ["storefront-scenarios", "checkout-speed", "Prices look right now. Running the full 40 scenarios."], ["search-index", "checkout-speed", "Search index 14 is up with the new currencies."], ["user", "admin-redesign", "Looks good. Do the dark theme next."], ["staging-network", "storefront-scenarios", "The dev pods were restarted for the node upgrade."]];
    for (let i = 0; i < 64; i++) { const [f, t, b] = lines[i % lines.length]; all.push(m(111 - i, f, t, 1500 + i * 47, b, 1499 + i * 47)); }
    const who = (x) => (x.from === "user" ? "you" : x.from);
    const tally = (f) => { const c = {}; all.forEach((x) => { c[f(x)] = (c[f(x)] || 0) + 1; }); return Object.entries(c).map(([name, n]) => ({ name, n })).sort((a, b) => b.n - a.n || a.name.localeCompare(b.name)); };
    const text = (q.q || "").toLowerCase();
    const hit = all.filter((x) => (((!q.from || who(x) === q.from) && (!q.to || x.to === q.to)) || (q.both === "1" && q.from && q.to && who(x) === q.to && x.to === q.from)) && (!text || (x.body + " " + x.from + " " + x.to).toLowerCase().includes(text)));
    const pass = { all: () => true, pending: (x) => !x.delivered_at, you: (x) => x.from === "user", agents: (x) => x.from !== "user" };
    const counts = {}; Object.keys(pass).forEach((k) => { counts[k] = hit.filter(pass[k]).length; });
    const show = pass[q.show] ? q.show : "all", rows = hit.filter(pass[show]);
    const off = +q.offset || 0, lim = +q.limit || 25;
    return Promise.resolve({ total: rows.length, counts, offset: off, limit: lim, messages: rows.slice(off, off + lim), senders: tally(who), recipients: tally((x) => x.to) });
  };

  const BACKUP = { local: true, dir: "/Users/alex/.agent-agent/backups", busy: false,
    last: { at: ago(190), bytes: 3.05e6, copy_at: ago(190), file: "" },
    places: [{ name: "iCloud Drive", dir: "/Users/alex/iCloud/Agent-Agent backups" }, { name: "Google Drive", dir: "/Users/alex/GoogleDrive/Agent-Agent backups" }],
    files: [0, 1, 2, 3].flatMap((d) => [["This computer", "/Users/alex/.agent-agent/backups"], ["Google Drive", "/Users/alex/GoogleDrive/Agent-Agent backups"]].map(([where, dir]) => ({ path: `${dir}/agent-agent-${d}.dump`, where, at: ago(190 + d * 1440), bytes: 3.05e6 - d * 4e4 }))) };
  const STORE = { free: 38.2e9, busy: "", last: "", failed: false, measuring: false, known: true, items: [
    { id: "codex-copies", of: "Codex", name: "Repeated sound and pictures", bytes: 1.4e9, up_to: true, what: "Each time Codex compacts a conversation it saves the whole history again, every sound clip and picture included. This takes out the repeats, also in conversations that are open. All text and the first copy of each clip stay, and Codex goes on as before." },
    { id: "claude-temp", of: "Claude", name: "Temporary files of old sessions", bytes: 1.8e9, what: "Scratch folders in /private/tmp that nothing has touched for three days and that no running session mentions." },
    { id: "claude-versions", of: "Claude", name: "Old versions of Claude Code", bytes: 0.8e9, what: "Versions it updated from. The current one and those still running stay." },
    { id: "claude-vm", of: "Claude", name: "Virtual machine of the Claude app", bytes: 11.3e9, alone: true, what: "Cowork runs in it. Any files of its sessions that you did not save elsewhere go with it, so it is not part of Clear all. If you don't use Cowork you lose nothing; the app downloads it again when it needs it." },
  ], other: [{ of: "Claude", name: "Conversations", bytes: 3.2e9, what: "What Claude Code needs to resume a session. It deletes them by itself after a while." }] };
  const PHONE = { enabled: true, port: "7717", pair: null,
    addresses: [{ url: "http://100.92.14.7:7717/", label: "Tailscale" }, { url: "http://192.168.1.24:7717/", label: "same Wi-Fi or network" }, { url: "http://alex-mbp.local:7717/", label: "same Wi-Fi, by name" }],
    devices: [{ id: 1, name: "iPhone", created_at: ago(2900), last_seen: ago(4) }] };
  // Claude and Codex on each other's work: [who raised it, kind, what, outcome, tested, what changed, effect, days ago]
  const PAIRS = [
    { claude: "7150df2f-0651-4ad0-ac15-b36ddb4253a5", codex: "c0de0001", claude_name: "checkout-speed", codex_name: "checkout-review", folder: "/Users/alex/code/checkout-api", messages: 96, unread: 0, last: ago(38), read_at: ago(26) },
    { claude: "8fdb0448-734d-48f6-83c7-9082dbfae154", codex: "c0de0002", claude_name: "search-index", codex_name: "search-review", folder: "/Users/alex/code/search", messages: 71, unread: 3, last: ago(6), read_at: ago(64) },
    { claude: "6d01db42-b618-4fe4-b82c-92d4696e5d57", codex: "c0de0003", claude_name: "storefront-scenarios", codex_name: "page-review", folder: "/Users/alex/code/storefront", messages: 34, unread: 0, last: ago(300), read_at: ago(280) },
  ];
  const SAID = [
    [0, "codex", "bug", "The cache key leaves out the currency, so a shopper can get a price in the wrong one", "right", 1, "Currency is part of the key; test added", "wrong prices 14 to 0 of 5,000", 0.1],
    [0, "codex", "claim", "The 180 ms result was measured with a warm cache only", "right", 1, "Measured again with a cold cache", "p50 180 ms warm, 236 ms cold", 0.4],
    [0, "codex", "bug", "Two requests at the same moment both rebuild the cache", "right", 1, "One rebuilds, the other waits", "p99 910 to 340 ms", 1.2],
    [0, "codex", "idea", "Keep connections open between the shop and the price service", "right", 1, "A pool of 20 connections", "p50 236 to 203 ms", 1.4],
    [0, "codex", "bug", "Rounding the tax before adding it up loses a cent on long orders", "wrong", 1, "", "0 of 2,000 orders differ", 2.1],
    [0, "claude", "claim", "Your load test sends every request to one product, so the cache looks better than it is", "right", 1, "Products drawn from real orders", "hit rate 99 to 71%", 1.1],
    [0, "claude", "bug", "Your replay drops requests that time out, which hides the slowest ones", "right", 0, "Timeouts count as 5 s", "", 2.2],
    [0, "codex", "idea", "Try a second cache in the browser", "open", 0, "", "", 0.1],
    [0, "codex", "claim", "The note says every test passes, but the refund test is skipped", "right", 0, "Refund test back on, and fixed", "", 3.2],
    [1, "codex", "bug", "Test queries are in the training set: 212 of 1,000", "right", 1, "Taken out, trained again", "score 0.81 to 0.74, now honest", 0.3],
    [1, "codex", "quality", "Results for short words put accessories above the product itself", "right", 1, "Category counts in the ranking", "18 of 25 searches better", 1.3],
    [1, "codex", "claim", "The gain is within the noise: only 40 queries were compared", "right", 1, "Compared on 1,000 queries", "+0.9 to +0.3 points", 2.3],
    [1, "claude", "quality", "You marked 6 results as wrong that are the same product in another colour", "right", 1, "Marks corrected", "", 1.3],
    [1, "claude", "claim", "Your score of 0.9 counts clicks on the first result twice", "right", 1, "Counted once", "0.90 to 0.83", 3.4],
    [1, "codex", "idea", "Weigh the newest catalogue higher", "wrong", 1, "", "no difference on 1,000 queries", 4.2],
    [1, "codex", "bug", "The index build ignores products without a picture", "right", 0, "They are in the index", "+1,240 products", 5.1],
    [1, "claude", "bug", "Your script reads last week's index", "wrong", 1, "", "", 4.3],
    [1, "codex", "quality", "Searches with an accent find nothing", "partly", 1, "Accents are folded", "", 6.2],
    [1, "codex", "idea", "Show why a result is where it is", "open", 0, "", "", 0.3],
    [2, "codex", "quality", "The pay button is under the keyboard on small phones", "right", 1, "The page scrolls to the button", "seen on 3 phones", 2.4],
    [2, "codex", "bug", "The sold-out label stays after new stock arrives", "right", 1, "Label follows the stock count", "", 4.4],
    [2, "claude", "quality", "Your screenshot is of the old page, before the change", "right", 0, "New screenshots taken", "", 2.4],
    [2, "codex", "claim", "31 of 40 passing counts four scenarios twice", "right", 1, "Counted once", "31 to 27 of 40", 5.4],
    [2, "claude", "idea", "Look at the page in dark mode too", "right", 0, "", "", 5.3],
    [2, "codex", "quality", "Prices jump when the page loads", "open", 0, "", "", 0.6],
    [2, "codex", "bug", "The basket forgets its items after an hour", "later", 0, "", "", 1.6, "waits for the new login page"],
  ];
  const pairs = () => Promise.resolve({ every: "1h", can: true, busy: 0, error: "", pairs: PAIRS,
    points: SAID.map(([p, by, kind, what, outcome, checked, changed, effect, d, note], i) => ({ id: i + 1, claude: PAIRS[p].claude, codex: PAIRS[p].codex, folder: PAIRS[p].folder, by, kind, what, outcome, checked: !!checked, changed, effect, note: note || "", msg: 2 * i + 1, reply: outcome === "open" || outcome === "later" ? 0 : 2 * i + 2, at: ago(d * 1440 + 30) })).sort((a, b) => (a.at < b.at ? 1 : -1)),
    friction: [["refused", "codex", 1, "Releasing on 40 queries: the check is too small to show it is no worse", 2.3], ["file", "claude", 0, "src/cache.ts", 1.2], ["wait", "codex", 1, "gpu-lab:2", 4.1], ["file", "codex", 2, "tests/checkout.spec.ts", 2.4]].map(([kind, by, p, what, d]) => ({ at: ago(d * 1440), kind, by, claude: PAIRS[p].claude, codex: PAIRS[p].codex, claude_name: PAIRS[p].claude_name, codex_name: PAIRS[p].codex_name, folder: PAIRS[p].folder, what, msg: 0 })),
    tests: [{ who: "codex", passed: 7, total: 8, d: 1 }, { who: "codex", passed: 4, total: 4, d: 3 }, { who: "claude", passed: 3, total: 4, d: 2 }].map((t) => ({ claude: PAIRS[1].claude, codex: PAIRS[1].codex, folder: PAIRS[1].folder, who: t.who, passed: t.passed, total: t.total, msg: 1, at: ago(t.d * 1440) })) });
  const pairmsg = (ids) => Promise.resolve(ids.map((id) => { const x = SAID[(id - 1) >> 1], first = id % 2 === 1, by = first ? x[1] : x[1] === "codex" ? "claude" : "codex";
    return { id, from: PAIRS[x[0]][by + "_name"], at: ago(x[8] * 1440 + (first ? 30 : 5)), body: first ? x[2] + "." : (x[3] === "wrong" ? "I checked, and it is not so. " : "You are right. ") + x[5] + (x[6] ? " (" + x[6] + ")." : ".") }; }));

  // The Board's sprint report, worked out from the mock cards the way the supervisor works it out
  // from recorded moves: a card is to do from when it was added, in progress for the last part of
  // its life, and done from done_at.
  const sprint = (weeks, folder) => {
    weeks = [1, 4].includes(+weeks) ? +weeks : 2;
    const end = new Date(now); end.setHours(0, 0, 0, 0); end.setDate(end.getDate() + ((8 - end.getDay()) % 7 || 7));
    const startOf = (k) => { const d = new Date(end); d.setDate(d.getDate() - 7 * weeks * (k + 1)); return +d; }, endOf = (k) => { const d = new Date(end); d.setDate(d.getDate() - 7 * weeks * k); return +d; };
    const t0 = startOf(0), t1 = +end, step = weeks * 2 * 36e5, iso = (x) => new Date(x).toISOString();
    const cards = tasks.filter((t) => !folder || t.folder === folder).map((t) => {
      const made = +new Date(t.created_at), done = t.status === "done" && t.done_at ? +new Date(t.done_at) : Infinity, upd = +new Date(t.updated_at);
      const began = t.status === "todo" ? Infinity : made + ((done < Infinity ? done : now) - made) * 0.55;
      const at = (x) => (x < made ? "" : x >= done ? "done" : x >= began ? (t.status === "blocked" && x >= upd ? "blocked" : "doing") : "todo");
      return { t, made, done, began, at };
    });
    const openAt = (x) => cards.filter((c) => ["todo", "doing", "blocked"].includes(c.at(x))).length, within = (v, a, b) => v >= a && v < b;
    const times = []; for (let x = t0; x <= now; x += step) times.push(x); if (times[times.length - 1] !== now) times.push(now);
    const samples = times.map((x) => { const o = { t: iso(x), todo: 0, doing: 0, blocked: 0, done: 0, added: 0 }; cards.forEach((c) => { const k = c.at(x); if (k === "done") { if (c.done >= t0) o.done++; } else if (k) o[k]++; if (c.made >= t0 && c.made <= x) o.added++; }); return o; });
    const fin = cards.filter((c) => within(c.done, t0, now + 1)), lead = fin.map((c) => (c.done - c.made) / 6e4).sort((a, b) => a - b);
    const med = (v) => (v.length ? (v.length % 2 ? v[(v.length - 1) / 2] : (v[v.length / 2 - 1] + v[v.length / 2]) / 2) : -1);
    const EDGES = [[15, "Under 15 min"], [60, "15 to 60 min"], [240, "1 to 4 h"], [1440, "4 to 24 h"], [4320, "1 to 3 d"], [10080, "3 to 7 d"], [Infinity, "Over 7 d"]];
    const cyc = fin.map((c) => (c.done - c.began) / 6e4).sort((a, b) => a - b);
    const who = {}, row = (n) => (who[n] = who[n] || { name: n, todo: 0, doing: 0, blocked: 0, finished: 0 });
    cards.forEach((c) => { const k = c.at(now); if (k && k !== "done") row(c.t.owner)[k]++; if (within(c.done, t0, now + 1)) row(c.t.owner).finished++; });
    const proj = {};
    if (!folder) cards.forEach((c) => {
      const k = c.at(now), was = c.at(t0), added = within(c.made, t0, now + 1), done = within(c.done, t0, now + 1);
      if (!(was && was !== "done") && !added && !done && !(k && k !== "done")) return;
      const r = (proj[c.t.folder] = proj[c.t.folder] || { folder: c.t.folder, open_at_start: 0, added: 0, finished: 0, open: 0, leads: [] });
      r.open_at_start += was && was !== "done" ? 1 : 0; r.added += +added; r.finished += +done; r.open += k && k !== "done" ? 1 : 0; if (done) r.leads.push((c.done - c.made) / 6e4);
    });
    const sprints = [];
    for (let k = 5; k >= 0; k--) { const a = startOf(k), b = Math.min(endOf(k), now + 1); sprints.push({ start: iso(a), end: iso(endOf(k)), open_at_start: openAt(a), added: cards.filter((c) => within(c.made, a, b)).length, finished: cards.filter((c) => within(c.done, a, b)).length }); }
    const first = Math.min(...cards.map((c) => c.made));
    while (sprints.length > 1 && +new Date(sprints[0].end) <= first) sprints.shift();
    const openNow = { todo: 0, doing: 0, blocked: 0 }; cards.forEach((c) => { const k = c.at(now); if (k in openNow) openNow[k]++; });
    return Promise.resolve({
      weeks, start: iso(t0), end: iso(t1), now: iso(now), step_hours: weeks * 2, folder: folder || "",
      open_at_start: openAt(t0), open: openNow, added: cards.filter((c) => within(c.made, t0, now + 1)).length, finished: fin.length, removed: 0, reopened: 0,
      prev: { added: cards.filter((c) => within(c.made, startOf(1), t0)).length, finished: cards.filter((c) => within(c.done, startOf(1), t0)).length },
      samples, sprints,
      lead: { n: lead.length, median_min: med(lead), p85_min: lead.length ? lead[Math.max(0, Math.ceil(lead.length * 0.85) - 1)] : -1, buckets: EDGES.map(([max, label], i) => ({ label, n: lead.filter((v) => v < max && v >= (i ? EDGES[i - 1][0] : 0)).length })) },
      cycle: { n: cyc.length, median_min: med(cyc) },
      sessions: Object.values(who).sort((a, b) => b.finished - a.finished || (b.todo + b.doing + b.blocked) - (a.todo + a.doing + a.blocked) || a.name.localeCompare(b.name)).slice(0, 12),
      projects: Object.values(proj).map((r) => ({ folder: r.folder, open_at_start: r.open_at_start, added: r.added, finished: r.finished, open: r.open, median_lead_min: med(r.leads.sort((a, b) => a - b)) })).sort((a, b) => b.open - a.open || b.finished - a.finished || a.folder.localeCompare(b.folder)),
      oldest: cards.filter((c) => { const k = c.at(now); return k && k !== "done"; }).sort((a, b) => a.made - b.made).slice(0, 5).map((c) => ({ id: c.t.id, title: c.t.title, status: c.at(now), owner: c.t.owner, folder: c.t.folder, minutes: (now - c.made) / 6e4 })),
    });
  };

  window.AA = {
    live: false,
    state: () => Promise.resolve(STATE),
    metrics,
    events: eventsPage,
    eventhist,
    usage,
    history,
    sprint,
    timeline,
    goalview,
    msgstats,
    storage: () => Promise.resolve(STORE),
    backup: () => Promise.resolve(BACKUP),
    resview,
    gpus,
    pulse,
    messages: messagesPage,
    pairs,
    pairmsg,
    accounts: () => Promise.resolve(ACCOUNTS),
    me: () => Promise.resolve({ local: true }),
    logout: () => Promise.resolve({ ok: true }),
    phone: (action, id) => {
      if (action === "enable") PHONE.enabled = true;
      if (action === "disable") { PHONE.enabled = false; PHONE.pair = null; }
      if (action === "pair") PHONE.pair = { code: "483920", expires: ago(-10), tries_left: 5 };
      if (action === "revoke") PHONE.devices = PHONE.devices.filter((d) => d.id !== id);
      return Promise.resolve(Object.assign({ ok: true }, PHONE, { addresses: PHONE.enabled ? PHONE.addresses : [] }));
    },
    startinfo: () => Promise.resolve({ target: "vscode", folders: ["~/work/web-app", "~/work/infra", "~/work/release-cli"], yolo: { claude: false, codex: false }, claude: true, codex: true,
      codex_models: [{ slug: "gpt-6.3-astra", name: "GPT-6.3-Astra", default: "medium", efforts: ["low", "medium", "high", "xhigh", "max", "ultra"] }, { slug: "gpt-6-luna", name: "GPT-6-Luna", default: "medium", efforts: ["low", "medium", "high"] }] }),
    // Mock: every action "works" and says what the daemon would have done.
    op: (op, args) => {
      if (op === "codex_switch") {
        const to = ACCOUNTS.codex_accounts.find((a) => String(a.number) === String(args.to));
        ACCOUNTS.codex_accounts.forEach((a) => { a.active = a === to; });
        ACCOUNTS.codex = { plan: to.plan, as_of: to.read_at, windows: to.windows };
        delete ACCOUNTS.swap.codex;
        return Promise.resolve({ ok: true, text: "Switched Codex to " + to.email });
      }
      if (op === "account_switch") {
        const list = ACCOUNTS.list.accounts, to = list.find((a) => String(a.number) === String(args.to));
        if (!to) return Promise.resolve({ ok: false, text: "cswap could not switch: no account " + args.to });
        list.forEach((a) => { a.active = a === to; });
        ACCOUNTS.list.activeAccountNumber = to.number;
        return Promise.resolve({ ok: true, text: "Switched to Account-" + to.number + " (" + to.email + ")" });
      }
      if (op === "backup") {
        const file = { path: "/Users/alex/.agent-agent/backups/agent-agent-now-" + BACKUP.files.length + ".dump", where: "This computer", at: new Date().toISOString(), bytes: 3.1e6 };
        BACKUP.files.unshift(file); BACKUP.last = { ...BACKUP.last, at: file.at, bytes: file.bytes };
        return Promise.resolve({ ok: true, text: "Backed up: " + file.path + " (3.1 MB)." });
      }
      if (op === "backup_restore") return Promise.resolve({ ok: true, text: "Restored " + args.file.split("/").pop() + "." });
      if (op === "storage_clear") {
        const gone = STORE.items.filter((i) => (args.what === "all" && !i.alone) || i.id === args.what);
        STORE.last = "Freed " + (gone.reduce((n, i) => n + i.bytes, 0) * 0.85 / 1e9).toFixed(1) + " GB.";
        gone.forEach((i) => { i.bytes = 0; }); STORE.items = STORE.items.filter((i) => i.held || i.bytes);
        return Promise.resolve({ ok: true, text: "Clearing." });
      }
      if (op === "message_draft") {
        const note = (args.note || "").trim(), one = args.to !== "all";
        const d = !note ? { message: "", why: one ? "It is asking which region to deploy to. Type your answer and press this again." : "Jot a few words on what to tell them, then press this again." }
          : { message: (one ? "" : "To every session: ") + note.charAt(0).toUpperCase() + note.slice(1).replace(/[.!]*$/, "") + ". Finish the step you are on first, then do this, and say in your next message what changed.", why: one ? "Written for where " + args.to + " is right now." : "Kept general so it makes sense to every session." };
        return new Promise((r) => setTimeout(() => r({ ok: true, text: JSON.stringify(d) }), 900));
      }
      if (op === "goal_suggest") {
        const s = sessions.find((x) => x.id === args.session || x.name === args.session) || sessions[3];
        const canned = {
          "staging-network": ["needs_you", "The staging cluster runs in the new network and every service answers.", "It asked which region the new cluster should go in and has no answer yet."],
          "release-cli": ["done", "The release command is safe to run twice.", "Verified over 5 repeated releases; nothing was asked after that."],
          "log-viewer": ["open", "The live log viewer streams with search and follow mode, and matches the mockup in both themes.", "Search and follow mode are not wired up yet."],
        }[s.name] || ["open", "Finish what was last asked in " + s.name + " and verify it.", "The last request is not finished."];
        const out = [{ session_id: s.id, session: s.name, state: s.goal ? "has_goal" : canned[0], goal: s.goal ? s.goal.text : canned[1], why: s.goal ? "already has an active goal" : canned[2] }];
        return new Promise((r) => setTimeout(() => r({ ok: true, text: JSON.stringify(out) }), 900));
      }
      if (op === "goal_pause" || op === "goal_resume") {   // the mock keeps state so the buttons can be tried
        const s = sessions.find((x) => x.id === args.session || x.name === args.session);
        const g = s && (s.goal || s.last_goal);
        if (!g) return Promise.resolve({ ok: false, text: "no goal" });
        g.updated_at = ago(0); g.recheck_at = null; g.wake_msg = "";
        if (op === "goal_pause") { g.status = "paused"; s.last_goal = g; s.goal = null; }
        else { g.status = "active"; g.nudges = 0; s.goal = g; s.last_goal = null; }
        return Promise.resolve({ ok: true, text: op === "goal_pause" ? "Paused" : "Resumed" });
      }
      if (op === "lead") {
        const s = sessions.find((x) => x.id === args.session);
        team(s).forEach((x) => delete x.lead);
        if (args.on !== "false") s.lead = "you"; else chooseLead(s);
        return Promise.resolve({ ok: true, text: "Done" });
      }
      if (op === "judge_model") {
        const m = args.model === "default" ? "" : args.model;
        if (args.session === "all") { settings.AA_JUDGE_MODEL = m; sessions.forEach((x) => { x.judge_model = ""; }); }
        else { const s = sessions.find((x) => x.id === args.session); if (s) s.judge_model = m; }
        return Promise.resolve({ ok: true, text: "Mockup: model set" });
      }
      if (op === "rule_add") rules.push({ id: 1 + Math.max(0, ...rules.map((r) => r.id)), text: args.text, agent: args.agent === "all" ? "" : args.agent, by: "you", updated_at: ago(0) });
      if (op === "rule_set") rules.forEach((r) => { if (String(r.id) === args.id) Object.assign(r, { text: args.text, agent: args.agent === "all" ? "" : args.agent, by: "you", updated_at: ago(0) }); });
      if (op === "rule_remove") rules.splice(rules.findIndex((r) => String(r.id) === args.id), 1);
      if (op === "digest") return Promise.resolve({ ok: true, text: JSON.stringify(Object.assign({}, digestBody, { since: ago(1440), until: ago(0) })) });
      return Promise.resolve({ ok: true, text: "Mockup: " + op + " " + JSON.stringify(args || {}) });
    },
    saveSettings: (kv) => { Object.assign(settings, kv); return Promise.resolve({ ok: true, text: "Mockup: settings saved" }); },
  };
})();
