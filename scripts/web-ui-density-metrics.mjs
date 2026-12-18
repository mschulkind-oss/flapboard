#!/usr/bin/env node
// Zero-dependency Chromium CDP information-density & viewport metrics collector
// for Flapboard's 7 Web UI routes. Tracks objective screen-density metrics
// (visible rows above the fold, row height, title column share, gutter waste,
// sidebar density, sparse/dash cell ratio, and overflow) across viewports and
// themes, with optional --baseline JSON diffing and screenshot capture.

import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const DEFAULT_VIEWPORTS = [
  { name: "1280x800", width: 1280, height: 800 },
  { name: "1440x900", width: 1440, height: 900 },
  { name: "1920x1080", width: 1920, height: 1080 },
  { name: "390x844", width: 390, height: 844 },
];

function parseArgs(argv) {
  const opts = {
    baseUrl: "",
    token: process.env.FLAPBOARD_TOKEN || "",
    outJson: "",
    baseline: "",
    screenshotsDir: "",
    themes: ["dark", "light"],
    viewports: DEFAULT_VIEWPORTS,
    chromium: findChromium(),
  };
  for (let i = 2; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--base-url") opts.baseUrl = argv[++i];
    else if (a === "--token") opts.token = argv[++i];
    else if (a === "--out-json") opts.outJson = argv[++i];
    else if (a === "--baseline") opts.baseline = argv[++i];
    else if (a === "--screenshots-dir") opts.screenshotsDir = argv[++i];
    else if (a === "--themes") opts.themes = argv[++i].split(",").filter(Boolean);
    else if (a === "--viewports") {
      opts.viewports = argv[++i].split(",").map((spec) => {
        const [w, h] = spec.split("x").map(Number);
        return { name: spec, width: w, height: h };
      });
    } else if (a === "--chromium") opts.chromium = argv[++i];
    else if (a === "--help" || a === "-h") {
      console.log(`Usage: node scripts/web-ui-density-metrics.mjs --base-url URL [options]
Options:
  --base-url URL          Running flapboard Web UI base URL (required)
  --token TOKEN           Caller token sent as Authorization: Bearer (default: $FLAPBOARD_TOKEN)
  --out-json PATH         Write structured JSON metrics report to PATH
  --baseline PATH         Compare against a prior JSON report and print deltas
  --screenshots-dir DIR   Save dark/light viewport screenshots into DIR
  --themes dark,light     Comma-separated themes (default: dark,light)
  --viewports WxH,...     Comma-separated viewports (default: 1280x800,1440x900,1920x1080,390x844)
  --chromium PATH         Chromium binary path`);
      process.exit(0);
    }
  }
  if (!opts.baseUrl) {
    console.error("error: --base-url is required");
    process.exit(2);
  }
  opts.baseUrl = opts.baseUrl.replace(/\/+$/, "");
  if (!opts.chromium) {
    console.error("error: no chromium/google-chrome binary found on PATH");
    process.exit(1);
  }
  return opts;
}

function findChromium() {
  for (const cand of ["/bin/chromium", "/usr/bin/chromium", "/bin/chromium-browser", "/usr/bin/chromium-browser", "/bin/google-chrome", "/usr/bin/google-chrome"]) {
    if (fs.existsSync(cand)) return cand;
  }
  return "";
}

function authHeaders(token) {
  return token ? { Authorization: `Bearer ${token}` } : {};
}

async function discoverRoutes(baseUrl, token) {
  let ticketPath = "";
  try {
    const html = await (await fetch(`${baseUrl}/`, { headers: authHeaders(token) })).text();
    const m = html.match(/href="(\/tickets\/[^"#?]+)"/);
    if (m) ticketPath = m[1];
  } catch {
    // fallback below
  }
  const routes = [
    { key: "board", path: "/" },
    ...(ticketPath ? [{ key: "ticket", path: ticketPath }] : []),
    { key: "sidings", path: "/sidings" },
    { key: "surveys", path: "/surveys" },
    { key: "outbox", path: "/outbox" },
    { key: "roadmap", path: "/roadmap" },
    { key: "feedback", path: "/feedback" },
  ];
  return routes;
}

function launchChromium(bin) {
  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), "flapboard-cdp-"));
  const proc = spawn(
    bin,
    [
      "--headless=new",
      "--disable-gpu",
      "--no-sandbox",
      "--disable-dev-shm-usage",
      "--remote-debugging-port=0",
      `--user-data-dir=${userDataDir}`,
      "about:blank",
    ],
    { stdio: ["ignore", "pipe", "pipe"] }
  );

  return new Promise((resolve, reject) => {
    let stderr = "";
    const timer = setTimeout(() => {
      proc.kill("SIGKILL");
      reject(new Error(`Timed out waiting for Chromium DevTools URL. stderr:\n${stderr}`));
    }, 15000);

    proc.stderr.on("data", (chunk) => {
      stderr += chunk.toString();
      const m = stderr.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (m) {
        clearTimeout(timer);
        resolve({ proc, browserWsUrl: m[1], userDataDir });
      }
    });
    proc.on("exit", (code) => {
      clearTimeout(timer);
      reject(new Error(`Chromium exited early (${code}). stderr:\n${stderr}`));
    });
  });
}

class CDPClient {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.nextId = 1;
    this.pending = new Map();
    this.events = new Map();
    this.ready = new Promise((resolve, reject) => {
      this.ws.addEventListener("open", resolve);
      this.ws.addEventListener("error", reject);
    });
    this.ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(ev.data.toString());
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(msg.error.message || JSON.stringify(msg.error)));
        else resolve(msg.result);
      } else if (msg.method && this.events.has(msg.method)) {
        for (const fn of this.events.get(msg.method)) fn(msg.params);
      }
    });
  }
  async send(method, params = {}) {
    await this.ready;
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }
  waitForEvent(method, timeoutMs = 15000) {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`Timed out waiting for ${method}`)), timeoutMs);
      const list = this.events.get(method) || [];
      const handler = (params) => {
        clearTimeout(timer);
        this.events.set(method, (this.events.get(method) || []).filter((f) => f !== handler));
        resolve(params);
      };
      list.push(handler);
      this.events.set(method, list);
    });
  }
  close() {
    try { this.ws.close(); } catch {}
  }
}

const PROBE_EXPR = `(() => {
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const isVisible = (el) => {
    if (!el) return false;
    const cs = getComputedStyle(el);
    if (cs.display === "none" || cs.visibility === "hidden" || parseFloat(cs.opacity) === 0) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };
  const median = (arr) => {
    if (!arr.length) return 0;
    const s = [...arr].sort((a, b) => a - b);
    const mid = Math.floor(s.length / 2);
    return s.length % 2 ? s[mid] : (s[mid - 1] + s[mid]) / 2;
  };
  const round1 = (n) => Math.round(n * 10) / 10;

  // Primary row selectors ordered by page specificity
  const rowSelectors = [
    ".dispatch-table tbody tr",
    ".sidings-table tbody tr",
    ".surveys-table tbody tr",
    ".outbox-table tbody tr",
    ".roadmap-table tbody tr",
    ".comment-item, .comment-card, article.comment",
    ".dense-table tbody tr",
  ];
  let primaryRows = [];
  let primaryTable = null;
  for (const sel of rowSelectors) {
    const found = [...document.querySelectorAll(sel)].filter(isVisible);
    if (found.length > 0) {
      primaryRows = found;
      primaryTable = found[0].closest("table");
      break;
    }
  }

  const aboveFoldRows = primaryRows.filter((r) => {
    const rect = r.getBoundingClientRect();
    return rect.top >= 0 && rect.top < vh && rect.bottom <= vh + 8;
  });
  const rowHeights = primaryRows.map((r) => r.getBoundingClientRect().height);
  const firstRowY = primaryRows.length ? Math.round(primaryRows[0].getBoundingClientRect().top) : null;

  // Title / primary description column share & wrapping
  let titleColWidthPct = null;
  let avgTitleChars = null;
  let pctTitlesWrappedOrClipped = null;
  let tableCols = null;
  if (primaryTable) {
    const trRect = primaryTable.getBoundingClientRect();
    const ths = [...primaryTable.querySelectorAll("thead th")].filter(isVisible);
    tableCols = ths.length;
    const titleCells = primaryRows
      .map((r) => r.querySelector(".dispatch-cell, .friction-cell, .title-col, td:has(.title-text), td:has(.title-line)"))
      .filter(isVisible);
    if (titleCells.length && trRect.width > 0) {
      const avgW = titleCells.reduce((s, c) => s + c.getBoundingClientRect().width, 0) / titleCells.length;
      titleColWidthPct = round1((avgW / trRect.width) * 100);
      const lengths = titleCells.map((c) => {
        const t = c.querySelector(".title-text, a.row-link, a") || c;
        return (t.textContent || "").trim().length;
      });
      avgTitleChars = round1(lengths.reduce((a, b) => a + b, 0) / lengths.length);
      let wrappedOrClipped = 0;
      for (const c of titleCells) {
        const t = c.querySelector(".title-text, a.row-link, a") || c;
        const cs = getComputedStyle(t);
        const lh = parseFloat(cs.lineHeight) || parseFloat(cs.fontSize) * 1.35 || 18;
        const rect = t.getBoundingClientRect();
        if (rect.height > lh * 1.65 || c.scrollWidth > c.clientWidth + 2) wrappedOrClipped++;
      }
      pctTitlesWrappedOrClipped = round1((wrappedOrClipped / titleCells.length) * 100);
    }
  }

  // Main canvas gutter waste
  const main = document.querySelector(".main-canvas, .main-content, main");
  let mainGutterPct = 0;
  if (main && isVisible(main)) {
    const mr = main.getBoundingClientRect();
    const parent = main.parentElement;
    const pr = parent ? parent.getBoundingClientRect() : { left: 0, right: vw, width: vw };
    const sidebar = document.querySelector(".sidebar");
    const sbW = sidebar && isVisible(sidebar) && sidebar.getBoundingClientRect().left < mr.left
      ? sidebar.getBoundingClientRect().width
      : 0;
    const availW = Math.max(1, pr.width - sbW);
    const cs = getComputedStyle(main);
    const innerW = mr.width - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0);
    mainGutterPct = round1(Math.max(0, ((availW - innerW) / availW) * 100));
  }

  // Sidebar density
  const sidebar = document.querySelector(".sidebar");
  let sidebarVisibleLines = 0;
  let sidebarTotalLines = 0;
  let sidebarAvgRowHeightPx = 0;
  if (sidebar && isVisible(sidebar)) {
    const allNav = [...sidebar.querySelectorAll("a.nav-item")].filter(isVisible);
    const lineLinks = allNav.filter((a) => (a.getAttribute("href") || "").startsWith("/?project=") && !a.classList.contains("nav-inbox"));
    sidebarTotalLines = lineLinks.length;
    sidebarVisibleLines = lineLinks.filter((a) => {
      const r = a.getBoundingClientRect();
      return r.top >= 0 && r.bottom <= vh;
    }).length;
    if (allNav.length) {
      sidebarAvgRowHeightPx = round1(allNav.reduce((s, a) => s + a.getBoundingClientRect().height, 0) / allNav.length);
    }
  }

  // Visible text chars, distinct facts, and sparse dash cells above the fold
  let visibleTextCharsAboveFold = 0;
  let distinctFactsAboveFold = 0;
  let totalVisibleCells = 0;
  let dashCells = 0;
  const scope = main || document.body;
  const cells = [...scope.querySelectorAll("td, dd, .metric-num, .metric-val, .stat-val")].filter((el) => {
    if (!isVisible(el)) return false;
    const r = el.getBoundingClientRect();
    return r.top >= 0 && r.top < vh;
  });
  distinctFactsAboveFold = cells.length;
  for (const c of cells) {
    const txt = (c.textContent || "").trim();
    if (c.tagName === "TD") {
      totalVisibleCells++;
      if (txt === "" || txt === "—" || txt === "-") dashCells++;
    }
  }
  const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT);
  let node;
  while ((node = walker.nextNode())) {
    const txt = (node.nodeValue || "").replace(/\\s+/g, " ").trim();
    if (!txt) continue;
    const parent = node.parentElement;
    if (!parent || !isVisible(parent)) continue;
    if (parent.closest("script, style, noscript, svg")) continue;
    const r = parent.getBoundingClientRect();
    if (r.top >= 0 && r.top < vh && r.left < vw && r.right > 0) {
      visibleTextCharsAboveFold += txt.length;
    }
  }

  const chromeAreaPct = firstRowY !== null ? round1(Math.min(100, (Math.max(0, firstRowY) / vh) * 100)) : null;
  const overflowPx = Math.max(0, Math.round(document.documentElement.scrollWidth - vw));

  return {
    theme: document.documentElement.getAttribute("data-theme") || "unknown",
    viewport: { width: vw, height: vh },
    overflow_px: overflowPx,
    main_gutter_pct: mainGutterPct,
    chrome_area_pct: chromeAreaPct,
    first_row_y: firstRowY,
    visible_rows_above_fold: aboveFoldRows.length,
    total_primary_rows: primaryRows.length,
    median_row_height_px: round1(median(rowHeights)),
    table_cols: tableCols,
    title_col_width_pct: titleColWidthPct,
    avg_title_chars: avgTitleChars,
    pct_titles_wrapped_or_clipped: pctTitlesWrappedOrClipped,
    visible_text_chars_above_fold: visibleTextCharsAboveFold,
    distinct_facts_above_fold: distinctFactsAboveFold,
    empty_dash_cell_pct: totalVisibleCells ? round1((dashCells / totalVisibleCells) * 100) : 0,
    sidebar_visible_lines: sidebarVisibleLines,
    sidebar_total_lines: sidebarTotalLines,
    sidebar_avg_row_height_px: sidebarAvgRowHeightPx,
  };
})()`;

function formatDelta(cur, prev, invertGood = false) {
  if (cur == null || prev == null || typeof cur !== "number" || typeof prev !== "number") return "";
  const d = Math.round((cur - prev) * 10) / 10;
  if (d === 0) return " (0)";
  const sign = d > 0 ? "+" : "";
  return ` (${sign}${d})`;
}

async function main() {
  const opts = parseArgs(process.argv);
  const routes = await discoverRoutes(opts.baseUrl, opts.token);
  if (opts.screenshotsDir) fs.mkdirSync(opts.screenshotsDir, { recursive: true });

  const { proc, browserWsUrl, userDataDir } = await launchChromium(opts.chromium);
  const browserUrl = new URL(browserWsUrl);
  const debugOrigin = `http://${browserUrl.hostname}:${browserUrl.port}`;

  const results = [];
  let pageClient = null;

  try {
    // Open a clean target page
    const targets = await (await fetch(`${debugOrigin}/json/list`)).json();
    const pageTarget = targets.find((t) => t.type === "page") || targets[0];
    pageClient = new CDPClient(pageTarget.webSocketDebuggerUrl);
    await pageClient.send("Page.enable");
    await pageClient.send("Runtime.enable");
    if (opts.token) {
      await pageClient.send("Network.enable");
      await pageClient.send("Network.setExtraHTTPHeaders", { headers: authHeaders(opts.token) });
    }

    for (const theme of opts.themes) {
      for (const vp of opts.viewports) {
        await pageClient.send("Emulation.setDeviceMetricsOverride", {
          width: vp.width,
          height: vp.height,
          deviceScaleFactor: 1,
          mobile: vp.width <= 640,
        });

        for (const route of routes) {
          const url = `${opts.baseUrl}${route.path}`;
          const loadP = pageClient.waitForEvent("Page.loadEventFired");
          await pageClient.send("Page.navigate", { url });
          await loadP;

          // Apply theme explicitly and wait one paint frame
          await pageClient.send("Runtime.evaluate", {
            expression: `(() => {
              try { localStorage.setItem("flapboard.theme", ${JSON.stringify(theme)}); } catch (_) {}
              document.documentElement.setAttribute("data-theme", ${JSON.stringify(theme)});
              document.documentElement.setAttribute("data-theme-pref", ${JSON.stringify(theme)});
              return new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
            })()`,
            awaitPromise: true,
          });

          const evalRes = await pageClient.send("Runtime.evaluate", {
            expression: PROBE_EXPR,
            returnByValue: true,
          });
          const m = evalRes.result.value;
          results.push({ route: route.key, path: route.path, viewport_name: vp.name, ...m });

          if (opts.screenshotsDir) {
            const shot = await pageClient.send("Page.captureScreenshot", { format: "png" });
            const fname = `${route.key}-${vp.name}-${theme}.png`;
            fs.writeFileSync(path.join(opts.screenshotsDir, fname), Buffer.from(shot.data, "base64"));
          }
        }
      }
    }
  } finally {
    if (pageClient) pageClient.close();
    proc.kill("SIGTERM");
    try { fs.rmSync(userDataDir, { recursive: true, force: true }); } catch {}
  }

  const report = {
    generated_at: new Date().toISOString(),
    base_url: opts.baseUrl,
    routes: routes.map((r) => r.path),
    measurements: results,
  };

  if (opts.outJson) {
    fs.mkdirSync(path.dirname(path.resolve(opts.outJson)), { recursive: true });
    fs.writeFileSync(opts.outJson, JSON.stringify(report, null, 2) + "\n");
  }

  let baselineMap = null;
  if (opts.baseline && fs.existsSync(opts.baseline)) {
    const prev = JSON.parse(fs.readFileSync(opts.baseline, "utf8"));
    baselineMap = new Map();
    for (const row of prev.measurements || []) {
      baselineMap.set(`${row.route}|${row.viewport_name}|${row.theme}`, row);
    }
  }

  // Print concise Markdown scorecard (dark theme rows at key viewports + overflow check across all)
  const darkRows = results.filter((r) => r.theme === opts.themes[0]);
  console.log(`# Flapboard Web UI Information Density Scorecard (${opts.themes[0]} theme)\n`);
  console.log(`| Route | Viewport | Rows Fold | Row H | 1st Row Y | Cols | Title % | Wrap/Clip % | Gutter % | Dash % | Sidebar Lines (Avg H) | Chars Fold | Overflow |`);
  console.log(`|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|`);
  for (const r of darkRows) {
    const b = baselineMap ? baselineMap.get(`${r.route}|${r.viewport_name}|${r.theme}`) : null;
    const fmt = (v, k) => (v == null ? "—" : `${v}${b ? formatDelta(v, b[k]) : ""}`);
    console.log(
      `| ${r.route} | ${r.viewport_name} | ${fmt(r.visible_rows_above_fold, "visible_rows_above_fold")} | ${fmt(r.median_row_height_px, "median_row_height_px")}px | ${fmt(r.first_row_y, "first_row_y")} | ${fmt(r.table_cols, "table_cols")} | ${fmt(r.title_col_width_pct, "title_col_width_pct")}% | ${fmt(r.pct_titles_wrapped_or_clipped, "pct_titles_wrapped_or_clipped")}% | ${fmt(r.main_gutter_pct, "main_gutter_pct")}% | ${fmt(r.empty_dash_cell_pct, "empty_dash_cell_pct")}% | ${r.sidebar_visible_lines}/${r.sidebar_total_lines} (${r.sidebar_avg_row_height_px}px) | ${fmt(r.visible_text_chars_above_fold, "visible_text_chars_above_fold")} | ${r.overflow_px}px |`
    );
  }
  const overflows = results.filter((r) => r.overflow_px > 0);
  console.log(`\nOverflow check across all ${results.length} route×viewport×theme combinations: ${overflows.length} overflowing.`);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
