// Drive headless Chrome over the DevTools protocol: open a page, run steps, print console errors.
// usage: node cdp.mjs <url> <js-step>...   Each step is evaluated in the page, then 1.5 s pass before the next.
// Prints what each step returned, every POST the page made, and any exception thrown in the page.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";
const [url, ...steps] = process.argv.slice(2);
const W = +(process.env.W || 1100), H = +(process.env.H || 640);
// Chrome picks a free port and writes it in its own profile, so this never talks to a Chrome another run left behind
const profile = mkdtempSync(join(tmpdir(), "agent-agent-chrome-"));
// A separate headless browser when there is one. While a headless copy of Google Chrome runs, macOS takes it for
// the user's Chrome, and a click on the Dock icon opens no window.
function browser() {
  if (process.env.CHROME) return process.env.CHROME;
  const ls = (d) => { try { return readdirSync(d).sort((a, b) => b.localeCompare(a, "en", { numeric: true })).map((n) => join(d, n)); } catch (e) { return []; } };
  const dirs = [...ls(join(homedir(), ".cache/puppeteer/chrome-headless-shell")),
    ...[join(homedir(), "Library/Caches/ms-playwright"), join(homedir(), ".cache/ms-playwright")].flatMap(ls).filter((d) => d.includes("chromium_headless_shell-"))];
  for (const d of dirs) for (const sub of ls(d)) for (const n of ["chrome-headless-shell", "headless_shell"]) if (existsSync(join(sub, n))) return join(sub, n);
  return "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
}
const chrome = spawn(browser(), ["--headless=new", "--disable-gpu", "--hide-scrollbars", "--remote-debugging-port=0",
  "--user-data-dir=" + profile, `--window-size=${W},${H}`, "about:blank"], { stdio: "ignore" });
const gone = new Promise((r) => { chrome.once("exit", r); chrome.once("error", r); });
// Close Chrome and delete its profile (about 14 MB each): it still writes there until it has ended
const close = async () => {
  chrome.kill();
  const hard = setTimeout(() => chrome.kill("SIGKILL"), 5000);
  await gone; clearTimeout(hard);
  try { rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); } catch (e) { console.error("profile not deleted:", e.message); }
};
const stop = async (why) => { console.log(why); await close(); process.exit(1); };
for (const sig of ["SIGINT", "SIGTERM"]) process.on(sig, () => stop("STOPPED by " + sig));
setTimeout(() => stop("TIMEOUT after 90 s"), 90000).unref();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
try {
  let tab;
  for (let i = 0; i < 40 && !tab; i++) { await sleep(250); try { const port = readFileSync(join(profile, "DevToolsActivePort"), "utf8").split("\n")[0]; tab = (await (await fetch(`http://127.0.0.1:${port}/json`)).json()).find((t) => t.type === "page"); } catch {} }
  const ws = new WebSocket(tab.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  let id = 0; const wait = new Map();
  ws.onmessage = (m) => {
    const d = JSON.parse(m.data);
    if (d.id && wait.has(d.id)) { wait.get(d.id)(d.result || d.error); wait.delete(d.id); }
    if (d.method === "Runtime.exceptionThrown") console.log("EXCEPTION", d.params.exceptionDetails.exception?.description || d.params.exceptionDetails.text);
    if (d.method === "Runtime.consoleAPICalled" && ["error", "warning"].includes(d.params.type)) console.log("CONSOLE", d.params.args.map((a) => a.value || a.description).join(" "));
    if (d.method === "Network.requestWillBeSent" && d.params.request.method === "POST") console.log("POST", d.params.request.url, d.params.request.postData || "");
    if (d.method === "Network.responseReceived" && d.params.type === "Fetch" && /\/op$/.test(d.params.response.url)) console.log("  ->", d.params.response.status);
  };
  const send = (method, params = {}) => new Promise((r) => { wait.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable"); await send("Network.enable"); await send("Page.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: W, height: H, deviceScaleFactor: 1, mobile: W < 600 });
  await send("Page.navigate", { url }); await sleep(1000);
  // a busy computer needs longer than a fixed wait: go on once the page has its data (login and the like have none)
  for (let i = 0; i < 60; i++) {
    const r = await send("Runtime.evaluate", { expression: "document.readyState === 'complete' && (!window.UI || !!UI.state())", returnByValue: true });
    if (r.result?.value === true) break;
    await sleep(250);
  }
  await sleep(1500);
  for (let i = 0; i < steps.length; i++) {
    const r = await send("Runtime.evaluate", { expression: steps[i], returnByValue: true, awaitPromise: true });
    console.log(`step ${i + 1}:`, JSON.stringify(r.result?.value ?? r.exceptionDetails?.exception?.description ?? r));
    await sleep(1500);
  }
} finally { await close(); }
