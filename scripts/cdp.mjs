// Drive headless Chrome over the DevTools protocol: open a page, run steps, print console errors.
// usage: node cdp.mjs <url> <js-step>...   Each step is evaluated in the page, then 1.5 s pass before the next.
// Prints what each step returned, every POST the page made, and any exception thrown in the page.
import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
const [url, ...steps] = process.argv.slice(2);
const W = +(process.env.W || 1100), H = +(process.env.H || 640);
const chrome = spawn("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", ["--headless=new", "--disable-gpu", "--hide-scrollbars", "--remote-debugging-port=9333",
  "--user-data-dir=" + mkdtempSync(join(tmpdir(), "agent-agent-chrome-")), `--window-size=${W},${H}`, "about:blank"], { stdio: "ignore" });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
try {
  let tab;
  for (let i = 0; i < 40 && !tab; i++) { await sleep(250); try { tab = (await (await fetch("http://127.0.0.1:9333/json")).json()).find((t) => t.type === "page"); } catch {} }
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
  await send("Page.navigate", { url }); await sleep(2500);
  for (let i = 0; i < steps.length; i++) {
    const r = await send("Runtime.evaluate", { expression: steps[i], returnByValue: true, awaitPromise: true });
    console.log(`step ${i + 1}:`, JSON.stringify(r.result?.value ?? r.exceptionDetails?.exception?.description ?? r));
    await sleep(1500);
  }
} finally { chrome.kill(); }
