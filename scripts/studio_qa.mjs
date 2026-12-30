#!/usr/bin/env node
// Automated headless Chrome/Chromium CDP E2E & visual overflow QA for Web Studio (--demo).
// Zero external dependencies (requires Node.js >= 22 with built-in WebSocket + fetch).

import { spawn } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";

const BASE_URL = process.env.STUDIO_URL || "http://127.0.0.1:8765/studio";
const OUT_DIR = process.env.STUDIO_QA_OUT_DIR || "";
const CHROME_CANDIDATES = [
  process.env.CHROME_BIN,
  "/usr/bin/google-chrome",
  "/usr/bin/google-chrome-stable",
  "/usr/bin/chromium",
  "/usr/bin/chromium-browser",
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  "/Applications/Chromium.app/Contents/MacOS/Chromium",
].filter(Boolean);

const CHROME = CHROME_CANDIDATES.find((p) => existsSync(p));
if (!CHROME) {
  console.error("No Chrome/Chromium binary found. Checked:", CHROME_CANDIDATES);
  process.exit(1);
}

if (OUT_DIR) {
  mkdirSync(OUT_DIR, { recursive: true });
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

class CDPClient {
  constructor(wsUrl) {
    this.wsUrl = wsUrl;
    this.seq = 0;
    this.pending = new Map();
    this.listeners = new Map();
  }
  async connect() {
    this.ws = new WebSocket(this.wsUrl);
    await new Promise((res, rej) => {
      this.ws.addEventListener("open", res, { once: true });
      this.ws.addEventListener("error", rej, { once: true });
    });
    this.ws.addEventListener("message", (evt) => {
      const msg = JSON.parse(evt.data);
      if (msg.id) {
        const p = this.pending.get(msg.id);
        if (p) {
          this.pending.delete(msg.id);
          if (msg.error) p.rej(new Error(`${p.method}: ${msg.error.message}`));
          else p.res(msg.result);
        }
      } else if (msg.method) {
        for (const fn of this.listeners.get(msg.method) || []) fn(msg.params);
      }
    });
  }
  on(method, fn) {
    if (!this.listeners.has(method)) this.listeners.set(method, []);
    this.listeners.get(method).push(fn);
  }
  send(method, params = {}) {
    const id = ++this.seq;
    return new Promise((res, rej) => {
      this.pending.set(id, { res, rej, method });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }
  async eval(expr) {
    const r = await this.send("Runtime.evaluate", {
      expression: expr,
      awaitPromise: true,
      returnByValue: true,
    });
    if (r.exceptionDetails) {
      throw new Error("JS exception: " + JSON.stringify(r.exceptionDetails));
    }
    return r.result?.value;
  }
  async close() {
    try {
      this.ws.close();
    } catch {
      // ignore
    }
  }
}

async function startChrome() {
  const userDataDir = `/tmp/timcp-studio-qa-${Date.now()}`;
  const args = [
    "--headless=new",
    "--disable-gpu",
    "--no-sandbox",
    "--disable-dev-shm-usage",
    "--no-first-run",
    "--no-default-browser-check",
    `--user-data-dir=${userDataDir}`,
    "--remote-debugging-port=0",
    "about:blank",
  ];
  const proc = spawn(CHROME, args, { stdio: ["ignore", "pipe", "pipe"] });
  const wsUrl = await new Promise((resolve, reject) => {
    let buf = "";
    const timer = setTimeout(
      () => reject(new Error("Chrome startup timeout: " + buf)),
      20000
    );
    proc.stderr.on("data", (chunk) => {
      buf += chunk.toString();
      const m = buf.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (m) {
        clearTimeout(timer);
        resolve(m[1]);
      }
    });
    proc.on("exit", (code) => {
      clearTimeout(timer);
      reject(new Error(`Chrome exited ${code}: ${buf}`));
    });
  });
  const port = new URL(wsUrl).port;
  const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
  const pageTarget = targets.find((t) => t.type === "page") || targets[0];
  return { proc, pageWsUrl: pageTarget.webSocketDebuggerUrl };
}

async function run() {
  const { proc, pageWsUrl } = await startChrome();
  const cdp = new CDPClient(pageWsUrl);
  const report = {
    consoleErrors: [],
    jsExceptions: [],
    httpErrors: [],
    overflowFailures: [],
    checks: {},
    failures: [],
  };
  const expect = (cond, msg) => {
    if (!cond) report.failures.push(msg);
  };

  try {
    await cdp.connect();
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Network.enable");
    await cdp.send("Emulation.setDeviceMetricsOverride", {
      width: 1440,
      height: 900,
      deviceScaleFactor: 1,
      mobile: false,
    });

    cdp.on("Runtime.consoleAPICalled", (p) => {
      if (p.type === "error") {
        report.consoleErrors.push(
          (p.args || []).map((a) => a.value ?? a.description ?? "").join(" ")
        );
      }
    });
    cdp.on("Runtime.exceptionThrown", (p) => {
      report.jsExceptions.push(
        p.exceptionDetails?.text || JSON.stringify(p.exceptionDetails)
      );
    });
    cdp.on("Network.responseReceived", (p) => {
      const st = p.response?.status || 0;
      const url = p.response?.url || "";
      if (st >= 400 && !(st === 401 && url.endsWith("/api/v1/session"))) {
        report.httpErrors.push({ status: st, url });
      }
    });

    async function shot(name) {
      if (!OUT_DIR) return;
      const { data } = await cdp.send("Page.captureScreenshot", {
        format: "png",
        fromSurface: true,
      });
      writeFileSync(path.join(OUT_DIR, `${name}.png`), Buffer.from(data, "base64"));
    }
    async function clickTab(label) {
      await cdp.eval(`(() => {
        const b = [...document.querySelectorAll('[role="tab"]')].find(
          (x) => x.textContent.trim().toLowerCase() === ${JSON.stringify(label.toLowerCase())}
        );
        if (b) b.click();
      })()`);
      await sleep(600);
    }
    async function clickBtn(scope, textMatch) {
      return cdp.eval(`(() => {
        const btns = [...document.querySelectorAll(${JSON.stringify(scope + " button")})];
        const b = btns.find((x) =>
          x.textContent.trim().toLowerCase().includes(${JSON.stringify(textMatch.toLowerCase())})
        );
        if (!b) return null;
        b.click();
        return b.textContent.trim();
      })()`);
    }
    async function checkOverflow(label) {
      const res = await cdp.eval(`(() => {
        const vw = window.innerWidth;
        const docOverflow = document.documentElement.scrollWidth - vw;
        const clipped = [];
        for (const el of document.querySelectorAll('.calendar-card, .calendar-day, .card, .studio-header, .badge, .btn')) {
          const r = el.getBoundingClientRect();
          if (r.width === 0 || r.height === 0) continue;
          if (r.right > vw + 2) {
            clipped.push({ type: 'vp', cls: el.className, text: (el.innerText || '').slice(0, 30), right: Math.round(r.right), vw });
          }
          const p = el.parentElement;
          if (p && el.classList.contains('badge')) {
            const pr = p.getBoundingClientRect();
            if (pr.width > 0 && r.right > pr.right + 3) {
              clipped.push({ type: 'parent', cls: el.className, text: (el.innerText || '').slice(0, 30), over: Math.round(r.right - pr.right) });
            }
          }
        }
        return { vw, docOverflow, clipped: clipped.slice(0, 8) };
      })()`);
      if (res.docOverflow > 0 || res.clipped.length > 0) {
        report.overflowFailures.push({ label, ...res });
      }
    }

    await cdp.send("Page.navigate", { url: BASE_URL });
    await sleep(1600);

    // 1. Auto-demo sign-in + Dark mode toggle
    const tabCount = await cdp.eval(`document.querySelectorAll('[role="tab"]').length`);
    expect(tabCount === 6, `expected 6 tabs after auto-demo login, got ${tabCount}`);
    const curTheme = await cdp.eval(`document.documentElement.getAttribute('data-theme')`);
    if (curTheme !== "dark") {
      await clickBtn("header", "Dark");
      await sleep(250);
    }

    // 2. Approvals: Edit Copy guard + dark yellow btn-primary + no &amp;
    await clickTab("Approvals");
    await checkOverflow("dark-1440-approvals");
    const appr = await cdp.eval(`(async () => {
      const out = {};
      const cards = [...document.querySelectorAll('main .card')];
      const replyCard = cards.find((c) => c.textContent.includes('ig_comment_reply'));
      const igPubCard = cards.find((c) => c.textContent.includes('ig_publish'));
      if (replyCard) {
        replyCard.querySelector('button')?.click();
        await new Promise((r) => setTimeout(r, 450));
        const btns = [...document.querySelectorAll('main button')].map((b) => b.textContent.trim());
        out.replyHasEditBtn = btns.some((t) => t.includes('Edit Copy'));
        out.replyHasAmpEntity = btns.some((t) => t.includes('&amp;'));
      }
      if (igPubCard) {
        igPubCard.querySelector('button')?.click();
        await new Promise((r) => setTimeout(r, 450));
        const btns = [...document.querySelectorAll('main button')].map((b) => b.textContent.trim());
        out.igPubHasEditBtn = btns.some((t) => t.includes('Edit Copy & Re-Prepare'));
        out.hasApproveQueue = btns.some((t) => t === 'Approve & Queue');
        const prim = document.querySelector('main .btn-primary');
        out.darkPrimaryBg = prim ? getComputedStyle(prim).backgroundColor : null;
      }
      return out;
    })()`);
    report.checks.approvals = appr;
    expect(appr.replyHasEditBtn === false, "ig_comment_reply must not show Edit Copy");
    expect(appr.replyHasAmpEntity === false, "buttons must not contain literal &amp;");
    expect(appr.igPubHasEditBtn === true, "ig_publish must show Edit Copy & Re-Prepare");
    expect(appr.hasApproveQueue === true, "Approvals must show Approve & Queue");
    expect(appr.darkPrimaryBg === "rgb(255, 221, 45)", `dark primary button bg = ${appr.darkPrimaryBg}`);
    await shot("dark-1440-approvals");

    // 3. Drafts: Edit IG Carousel -> Lint -> Promote (must succeed & switch to Approvals)
    await clickTab("Drafts");
    await checkOverflow("dark-1440-drafts");
    await clickBtn("main", "Edit");
    await sleep(450);
    await clickBtn("main", "Run Linter");
    await sleep(500);
    await shot("dark-1440-drafts");
    await clickBtn("main", "Promote to Approval Queue");
    await sleep(800);
    const promoTab = await cdp.eval(
      `document.querySelector('[role="tab"][aria-selected="true"]')?.textContent?.trim()`
    );
    report.checks.draftPromoteTab = promoTab;
    expect(promoTab === "Approvals", `expected Promote to open Approvals, got ${promoTab}`);

    // 4. Analytics: account selector, SVG labels/gridlines, non-zero cadence, PDF download
    await clickTab("Analytics");
    await checkOverflow("dark-1440-analytics");
    await shot("dark-1440-analytics");
    const analytics = await cdp.eval(`(async () => {
      const svgTexts = [...document.querySelectorAll('.chart-svg text')].map((t) => t.textContent.trim());
      const svgLines = document.querySelectorAll('.chart-svg line').length;
      const selects = [...document.querySelectorAll('main select')];
      const acctSelect = selects.find((s) => [...s.options].some((o) => o.value.includes('acc_demo_threads')));
      let switchedToThreads = false;
      if (acctSelect) {
        const thOpt = [...acctSelect.options].find((o) => o.value.includes('acc_demo_threads'));
        acctSelect.value = thOpt.value;
        acctSelect.dispatchEvent(new Event('change', { bubbles: true }));
        await new Promise((r) => setTimeout(r, 500));
        switchedToThreads = (document.querySelector('main')?.innerText || '').includes('threads');
      }
      const pdfRes = await fetch('/api/v1/analytics/media-kit?format=pdf', { credentials: 'same-origin' });
      const pdfBuf = new Uint8Array(await pdfRes.arrayBuffer());
      return {
        svgTextCount: svgTexts.length,
        svgLines,
        hasAccountSelector: Boolean(acctSelect),
        switchedToThreads,
        pdfStatus: pdfRes.status,
        pdfHeader: String.fromCharCode(...pdfBuf.slice(0, 5)),
      };
    })()`);
    report.checks.analytics = analytics;
    expect(analytics.svgTextCount >= 5, "Analytics chart must render axis labels");
    expect(analytics.svgLines >= 3, "Analytics chart must render gridlines");
    expect(analytics.hasAccountSelector && analytics.switchedToThreads, "Analytics account selector must switch to Threads");
    expect(analytics.pdfStatus === 200 && analytics.pdfHeader === "%PDF-", "PDF Media Kit must return valid %PDF-");

    // 5. Flows: Open Lead Magnet -> click quick_reply_wait -> Simulator -> Escape
    await clickTab("Flows");
    await checkOverflow("dark-1440-flows");
    await clickBtn("main", "Open");
    await sleep(500);
    const flowNodes = await cdp.eval(`(async () => {
      const cards = [...document.querySelectorAll('.crm-node-card')];
      const qrCard = cards.find((c) => c.textContent.includes('n_follow_check'));
      qrCard?.click();
      await new Promise((r) => setTimeout(r, 300));
      const vals = [...document.querySelectorAll('.crm-canvas-grid input, .crm-canvas-grid textarea')].map((el) => el.value);
      return {
        nodeCount: cards.length,
        hasQRPrompt: vals.some((v) => v.includes('Follow our page')),
        hasTimQrPayload: vals.some((v) => v.includes('tim_qr:')),
      };
    })()`);
    await shot("dark-1440-flows");
    await clickBtn("main", "Simulate");
    await sleep(350);
    await clickBtn("main", "Run Dry-Run Simulation");
    await sleep(600);
    await shot("dark-1440-flows-sim");
    const sim = await cdp.eval(`(() => {
      const d = document.querySelector('.crm-drawer');
      const txt = d?.innerText || '';
      return {
        drawerTop: d ? Math.round(d.getBoundingClientRect().top) : -1,
        completed: txt.includes('Final: completed') && txt.includes('n_follow_check'),
      };
    })()`);
    await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape" });
    await sleep(250);
    const simClosed = await cdp.eval(`!document.querySelector('.crm-drawer')`);
    report.checks.flows = { ...flowNodes, ...sim, simClosed };
    expect(flowNodes.hasQRPrompt && flowNodes.hasTimQrPayload, "quick_reply_wait editor must render prompt and tim_qr:* payloads");
    expect(sim.drawerTop >= 96 && sim.completed && simClosed, "Flows simulator must complete cleanly below header and close on Escape");

    // 6. Leads: table-wrap, button Export CSV, GDPR modal + Escape
    await clickTab("Leads");
    await checkOverflow("dark-1440-leads");
    await shot("dark-1440-leads");
    const leads = await cdp.eval(`(async () => {
      const exportBtn = [...document.querySelectorAll('main button')].find((b) => b.textContent.trim() === 'Export CSV');
      const hasTableWrap = Boolean(document.querySelector('.table-wrap .data-table'));
      const gdprBtn = [...document.querySelectorAll('main button')].find((b) => b.textContent.includes('GDPR Erase'));
      gdprBtn?.click();
      await new Promise((r) => setTimeout(r, 250));
      const gdprDialog = Boolean(document.querySelector('[role="dialog"][aria-modal="true"]'));
      return { exportIsButton: Boolean(exportBtn), hasTableWrap, gdprDialog };
    })()`);
    await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape" });
    await sleep(250);
    leads.gdprClosed = await cdp.eval(`!document.querySelector('[role="dialog"]')`);
    report.checks.leads = leads;
    expect(leads.exportIsButton && leads.hasTableWrap && leads.gdprDialog && leads.gdprClosed, "Leads controls/modal check failed");

    // 7. Responsive overflow sweep across 1440, 1280, 1024 x all 6 tabs
    for (const [w, h] of [[1440, 900], [1280, 800], [1024, 768]]) {
      await cdp.send("Emulation.setDeviceMetricsOverride", {
        width: w,
        height: h,
        deviceScaleFactor: 1,
        mobile: false,
      });
      for (const tab of ["Calendar", "Approvals", "Drafts", "Analytics", "Flows", "Leads"]) {
        await clickTab(tab);
        await checkOverflow(`dark-${w}-${tab.toLowerCase()}`);
      }
      if (w === 1440) await shot("dark-1440-calendar");
    }

    // 8. Sign Out clears DEMO MODE banner & Enter Demo Studio re-enters cleanly
    await clickBtn("header", "Sign Out");
    await sleep(500);
    const bannerGone = await cdp.eval(`!document.querySelector('.studio-demo-banner')`);
    const reEnter = await clickBtn("main", "Enter Demo Studio");
    await sleep(600);
    const tabsBack = await cdp.eval(`document.querySelectorAll('[role="tab"]').length`);
    report.checks.signOut = { bannerGone, reEnter: Boolean(reEnter), tabsBack };
    expect(bannerGone && Boolean(reEnter) && tabsBack === 6, "Sign Out -> Enter Demo Studio flow failed");

    expect(report.consoleErrors.length === 0, `console errors: ${JSON.stringify(report.consoleErrors)}`);
    expect(report.jsExceptions.length === 0, `JS exceptions: ${JSON.stringify(report.jsExceptions)}`);
    expect(report.httpErrors.length === 0, `HTTP errors: ${JSON.stringify(report.httpErrors)}`);
    expect(report.overflowFailures.length === 0, `overflow failures: ${JSON.stringify(report.overflowFailures)}`);

    console.log(JSON.stringify(report, null, 2));
    if (report.failures.length > 0) {
      process.exitCode = 1;
    }
  } finally {
    await cdp.close();
    proc.kill("SIGTERM");
  }
}

run().catch((err) => {
  console.error("STUDIO QA FATAL:", err);
  process.exit(1);
});
