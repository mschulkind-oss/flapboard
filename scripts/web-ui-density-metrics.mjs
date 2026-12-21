#!/usr/bin/env node
// Zero-dependency Chromium CDP information-density & viewport metrics collector
// for Flapboard's Web UI routes (the React SPA served at the browser routes).
// Measures objective density metrics (visible rows above the fold, row height,
// title share, main gutter, sidebar density, dash-cell ratio, overflow) across
// viewports and themes. Exits non-zero on any shortfall, overflow, theme
// mismatch, readiness failure, or (with --fail-on-regression) a regression
// against --baseline.

import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { pathToFileURL } from "node:url";

export const THEME_STORAGE_KEY = "flapboard-theme";
const READY_TIMEOUT_MS = 10000;
const REDACT = new Set(["authorization", "cookie"]);

export const DEFAULT_VIEWPORTS = [
  { name: "1280x800", width: 1280, height: 800 },
  { name: "1440x900", width: 1440, height: 900 },
  { name: "1920x1080", width: 1920, height: 1080 },
  { name: "390x844", width: 390, height: 844 },
];

export function findChromium() {
  for (const cand of ["/bin/chromium", "/usr/bin/chromium", "/bin/chromium-browser", "/usr/bin/chromium-browser", "/bin/google-chrome", "/usr/bin/google-chrome"]) {
    if (fs.existsSync(cand)) return cand;
  }
  return "";
}

export function parseArgs(argv) {
  const opts = {
    baseUrl: "",
    token: process.env.FLAPBOARD_TOKEN || "",
    outJson: "",
    baseline: "",
    failOnRegression: false,
    geometryGates: false,
    fixture: "demo",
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
    else if (a === "--fail-on-regression") opts.failOnRegression = true;
    else if (a === "--geometry-gates") opts.geometryGates = true;
    else if (a === "--fixture") opts.fixture = argv[++i];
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
  --baseline PATH         Compare against a prior JSON report (its ticket path is reused)
  --fail-on-regression    Exit 1 if any gated metric regresses against --baseline (requires --baseline)
  --screenshots-dir DIR   Save viewport screenshots into DIR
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
  if (opts.failOnRegression && !opts.baseline) {
    console.error("error: --fail-on-regression requires --baseline");
    process.exit(2);
  }
  if (!["demo", "stress"].includes(opts.fixture)) {
    console.error(`error: --fixture must be demo or stress, got ${opts.fixture}`);
    process.exit(2);
  }
  if (!opts.chromium) {
    console.error("error: no chromium/google-chrome binary found (looked in /bin and /usr/bin); pass --chromium PATH");
    process.exit(1);
  }
  return opts;
}

export function authHeaders(token) {
  return token ? { Authorization: `Bearer ${token}` } : {};
}

// The seven route keys the density report is keyed by. Only ticket has a dynamic path.
export const ROUTE_KEYS = ["board", "ticket", "sidings", "surveys", "outbox", "roadmap", "feedback"];

// Pure: build the seven-route list for a ticket path.
export function buildRoutes(ticketPath) {
  return [
    { key: "board", path: "/" },
    { key: "ticket", path: ticketPath },
    { key: "sidings", path: "/sidings" },
    { key: "surveys", path: "/surveys" },
    { key: "outbox", path: "/outbox" },
    { key: "roadmap", path: "/roadmap" },
    { key: "feedback", path: "/feedback" },
  ];
}

// Pure: pick the ticket path. A baseline report's /tickets/ route wins so both
// runs measure the same ticket; otherwise the first board ticket is used.
// Throws naming the fix when neither yields a ticket: a route is never dropped silently.
export function pickTicketPath(boardJson, baselineReport) {
  if (baselineReport && Array.isArray(baselineReport.routes)) {
    const fromBaseline = baselineReport.routes.find((p) => typeof p === "string" && p.startsWith("/tickets/"));
    if (fromBaseline) return fromBaseline;
  }
  const first = boardJson && Array.isArray(boardJson.Tickets) ? boardJson.Tickets.find((t) => t && t.DisplayID) : null;
  if (first) return `/tickets/${first.DisplayID}`;
  throw new Error(
    "no ticket route available: the board has no tickets and the baseline names none. Seed the store with `flapboard seed-demo` and retry."
  );
}

export async function discoverRoutes(baseUrl, token, baselineReport = null) {
  let boardJson = null;
  const baselineHasTicket = baselineReport && Array.isArray(baselineReport.routes) && baselineReport.routes.some((p) => String(p).startsWith("/tickets/"));
  if (!baselineHasTicket) {
    const res = await fetch(`${baseUrl}/v1/ui/board`, { headers: authHeaders(token) });
    if (!res.ok) throw new Error(`GET /v1/ui/board returned ${res.status}; cannot discover a ticket route`);
    boardJson = await res.json();
  }
  return buildRoutes(pickTicketPath(boardJson, baselineReport));
}

export function isUIApiURL(url) {
  try {
    return new URL(url).pathname.startsWith("/v1/ui/");
  } catch {
    return false;
  }
}

// Pure: readiness over recorded CDP Network events, scoped to one navigation.
// Events are kept from every document; status() only counts GET /v1/ui/ requests
// carrying the navigation's loaderId, so a superseded document is never charged.
// A loadingFailed with canceled:true ends a request without failing it.
export function createReadinessTracker() {
  const events = [];
  let loaderId = null;
  const reqs = () => {
    const history = [];
    const map = new Map();
    for (const e of events) {
      const p = e.params || {};
      if (e.method === "Network.requestWillBeSent") {
        if (p.loaderId !== loaderId) continue;
        // Chrome reuses requestId across redirect hops and attaches the prior hop's
        // response as redirectResponse. Record that hop before overwriting map[requestId]
        // so a non-200 redirect from /v1/ui/ is never lost when a later hop returns 200.
        if (p.redirectResponse) {
          const prev = map.get(p.requestId);
          if (prev) {
            prev.status = p.redirectResponse.status ?? prev.status;
            prev.finished = true;
            history.push(prev);
            map.delete(p.requestId);
          } else if (isUIApiURL(p.redirectResponse.url || "")) {
            history.push({
              requestId: p.requestId,
              url: p.redirectResponse.url,
              headers: p.redirectResponse.requestHeaders || {},
              sentAt: e.at,
              status: p.redirectResponse.status ?? null,
              finished: true,
              failed: null,
              canceled: false,
            });
          }
        }
        if ((p.request?.method || "GET") !== "GET") continue;
        if (!isUIApiURL(p.request?.url || "")) continue;
        map.set(p.requestId, {
          requestId: p.requestId,
          url: p.request.url,
          headers: p.request.headers || {},
          sentAt: e.at,
          status: null,
          finished: false,
          failed: null,
          canceled: false,
        });
        continue;
      }
      const r = map.get(p.requestId);
      if (!r) continue;
      if (e.method === "Network.responseReceived") r.status = p.response?.status ?? null;
      else if (e.method === "Network.loadingFinished") r.finished = true;
      else if (e.method === "Network.loadingFailed") {
        r.finished = true;
        if (p.canceled) r.canceled = true;
        else r.failed = p.errorText || "loading failed";
      }
    }
    return [...history, ...map.values()];
  };
  return {
    setLoader(id) {
      loaderId = id;
    },
    record(method, params = {}) {
      events.push({ method, params, at: Date.now() });
    },
    status() {
      const all = reqs();
      const pending = all.filter((r) => !r.finished);
      // A response other than 200 fails the check even when the page later cancels the request.
      // A request with no response that was canceled ends without failing (superseded fetch).
      const failures = all
        .filter((r) => r.failed || (r.status != null && r.status !== 200))
        .map((r) => ({ url: r.url, requestId: r.requestId, status: r.status, error: r.failed, headers: r.headers }));
      // Only a request that finished with 200 and was not canceled counts as a success.
      const okCount = all.filter((r) => r.finished && !r.canceled && !r.failed && r.status === 200).length;
      return {
        seen: all.length,
        pending,
        failures,
        ready: okCount > 0 && pending.length === 0 && failures.length === 0,
      };
    },
  };
}

// Gated metrics and direction. `min` must be >= baseline; `max` must be <= baseline.
export const GATED = [
  { key: "visible_rows_above_fold", dir: "min", rows: true },
  { key: "median_row_height_px", dir: "max", rows: true },
  { key: "main_gutter_pct", dir: "max", rows: false },
];

// Pure: compare one measured row to its baseline row.
// Row metrics are gated only where the baseline found rows (total_primary_rows > 0);
// a baseline with zero rows gates main_gutter_pct only. A run finding no rows where
// the baseline had some fails "no primary rows".
export function compareToBaseline(row, baseRow) {
  const reasons = [];
  const baseHasRows = (baseRow.total_primary_rows ?? 0) > 0;
  if (baseHasRows && (row.total_primary_rows ?? 0) === 0) {
    reasons.push("no primary rows (baseline has rows)");
  }
  for (const g of GATED) {
    if (g.rows && !baseHasRows) continue;
    if (g.rows && baseHasRows && (row.total_primary_rows ?? 0) === 0) continue;
    const b = baseRow[g.key];
    if (b == null) continue;
    const v = row[g.key];
    if (v == null || typeof v !== "number") {
      reasons.push(`${g.key} is null (baseline ${b})`);
      continue;
    }
    if (g.dir === "min" && v < b) reasons.push(`${g.key} ${v} < baseline ${b}`);
    if (g.dir === "max" && v > b) reasons.push(`${g.key} ${v} > baseline ${b}`);
  }
  if (baseHasRows) {
    const bf = baseRow.distinct_facts_above_fold;
    if (typeof bf === "number") {
      const floor = Math.floor(bf * 0.85);
      if (typeof row.distinct_facts_above_fold !== "number" || row.distinct_facts_above_fold < floor) {
        reasons.push(`distinct_facts_above_fold ${row.distinct_facts_above_fold} < floor(0.85 x baseline ${bf}) = ${floor}`);
      }
    }
    const route = row.route ?? baseRow.route;
    const desktop = DESKTOP_BUDGET_VIEWPORTS[row.viewport_name ?? baseRow.viewport_name] !== undefined;
    if (desktop && DENSE_ROUTE_KEYS.includes(route)) {
      if (typeof row.table_cols !== "number" || row.table_cols < 5) reasons.push(`table_cols ${row.table_cols} < 5`);
      const bt = baseRow.title_col_width_pct;
      if (typeof bt === "number") {
        if (typeof row.title_col_width_pct !== "number" || row.title_col_width_pct < bt - 2.0) {
          reasons.push(`title_col_width_pct ${row.title_col_width_pct} < baseline ${bt} - 2.0`);
        }
      }
    }
  }
  return reasons;
}

// Pure: pass/fail summary. Every route×viewport×theme combination must appear
// exactly once, with no overflow, a matching theme, and a completed readiness wait.
// `passed` counts combinations that meet all of that, never a subtraction, so an
// empty or short run cannot read as nearly complete. Missing and duplicated
// combinations are named individually.
export function summarize({ results, routes, viewports, themes, baselineRows = null, failOnRegression = false, geometryGates = false, fixture = "demo" }) {
  const idOf = (route, viewport, theme) => `${route} ${viewport} ${theme}`;
  const expected = [];
  for (const r of routes) for (const v of viewports) for (const t of themes) expected.push(idOf(r.key, v.name, t));
  const expectedSet = new Set(expected);
  const total = expected.length;
  const counts = new Map();
  const failures = [];
  const failedIds = new Set();
  const fail = (id, reason) => {
    failedIds.add(id);
    failures.push({ id, reason });
  };
  for (const r of results) {
    const id = idOf(r.route, r.viewport_name, r.requested_theme);
    counts.set(id, (counts.get(id) || 0) + 1);
    if (r.error) {
      fail(id, r.error);
      continue;
    }
    if (r.theme_mismatch) fail(id, `theme mismatch: wanted ${r.requested_theme}, page has ${r.theme}`);
    if (r.overflow_px > 0) fail(id, `overflow ${r.overflow_px}px${r.overflow_culprit ? ` (culprit ${r.overflow_culprit})` : ""}`);
    if (geometryGates) {
      for (const reason of evaluateGeometryGates(r, { fixture })) fail(id, `geometry: ${reason}`);
    }
    if (failOnRegression && baselineRows) {
      const b = baselineRows.get(`${r.route}|${r.viewport_name}|${r.requested_theme}`);
      if (b) {
        for (const reason of compareToBaseline(r, b)) {
          const extra = reason.startsWith("no primary rows") && r.main_text ? ` | main text: "${r.main_text}"` : "";
          fail(id, `regression: ${reason}${extra}`);
        }
      }
    }
  }
  if (baselineRows && failOnRegression) {
    const seen = new Set(results.map((r) => `${r.route}|${r.viewport_name}|${r.requested_theme}`));
    for (const key of baselineRows.keys()) {
      if (!seen.has(key)) fail(key.replace(/\|/g, " "), "baseline key has no new row");
    }
  }
  const missing = expected.filter((id) => !counts.has(id));
  for (const id of missing) fail(id, "missing: no result for this combination");
  for (const [id, n] of counts) {
    if (n > 1) fail(id, `duplicate: ${n} results for this combination`);
    if (!expectedSet.has(id)) fail(id, "unexpected: combination is not in routes x viewports x themes");
  }
  if (results.length !== total) fail("count", `${results.length} results, expected ${total}`);
  const passed = expected.filter((id) => counts.get(id) === 1 && !failedIds.has(id)).length;
  return {
    total,
    passed,
    missing,
    ok: results.length === total && failures.length === 0,
    failures,
  };
}

function formatDelta(cur, prev) {
  if (cur == null || prev == null || typeof cur !== "number" || typeof prev !== "number") return "";
  const d = Math.round((cur - prev) * 10) / 10;
  if (d === 0) return " (0)";
  return ` (${d > 0 ? "+" : ""}${d})`;
}

function launchChromium(bin) {
  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), "flapboard-cdp-"));
  const proc = spawn(
    bin,
    ["--headless=new", "--disable-gpu", "--no-sandbox", "--disable-dev-shm-usage", "--remote-debugging-port=0", `--user-data-dir=${userDataDir}`, "about:blank"],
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
    this.listeners = new Map();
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
      } else if (msg.method) {
        for (const fn of this.listeners.get(msg.method) || []) fn(msg.params);
        if (this.events.has(msg.method)) {
          for (const fn of this.events.get(msg.method)) fn(msg.params);
        }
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
  // Persistent listener for a CDP event method.
  on(method, fn) {
    this.listeners.set(method, [...(this.listeners.get(method) || []), fn]);
  }
  waitForEvent(method, timeoutMs = 15000) {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`Timed out waiting for ${method}`)), timeoutMs);
      const handler = (params) => {
        clearTimeout(timer);
        this.events.set(method, (this.events.get(method) || []).filter((f) => f !== handler));
        resolve(params);
      };
      this.events.set(method, [...(this.events.get(method) || []), handler]);
    });
  }
  close() {
    try {
      this.ws.close();
    } catch {}
  }
}

const READY_DOM_EXPR = `(() => ({
  busy: document.querySelectorAll('[aria-busy="true"]').length,
  hasThemeEl: !!document.querySelector("[data-theme]"),
}))()`;

// Runs inside the page: serialized with Function.prototype.toString and invoked with one
// ROUTE_SURFACE_SELECTORS entry. Measures that route's principal work surface only.
function pageProbe(sel) {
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
  const r0 = (n) => Math.round(n);

  const themeEl = document.querySelector("[data-theme]");
  const theme = themeEl ? themeEl.getAttribute("data-theme") : "unknown";

  // The tables that carry the principal work surface (none for ticket and outbox).
  let tables = [];
  if (sel.tableAriaLabel) {
    tables = [...document.querySelectorAll("table.ds-dispatch")].filter((t) => t.getAttribute("aria-label") === sel.tableAriaLabel);
  } else if (sel.captionExact || sel.captionPrefix) {
    tables = [...document.querySelectorAll("table.dense-table")].filter((t) => {
      const cap = t.querySelector(":scope > caption");
      const txt = cap ? (cap.textContent || "").trim() : "";
      if ((sel.captionExact || []).includes(txt)) return true;
      return (sel.captionPrefix || []).some((p) => txt.startsWith(p));
    });
  }
  // Rows are the matched table's own direct body rows, never nested response tables.
  const rowsAll = tables.length
    ? tables.flatMap((t) => [...t.querySelectorAll(sel.rowSelector)])
    : [...document.querySelectorAll(sel.rowSelector)];
  const rows = rowsAll.filter(isVisible);
  const primaryTable = tables.length ? tables[0] : null;
  const firstRow = rows[0] || null;

  const aboveFoldRows = rows.filter((r) => {
    const rect = r.getBoundingClientRect();
    return rect.top >= 0 && rect.bottom <= vh;
  });
  const rowHeights = rows.map((r) => r.getBoundingClientRect().height);
  const firstRowY = firstRow ? r0(firstRow.getBoundingClientRect().top) : null;

  // Column geometry comes from the matched table; the track cell is the title column in the first row.
  const cols = primaryTable ? [...primaryTable.querySelectorAll("col")].filter((c) => c.closest("table") === primaryTable) : [];
  const tableCols = primaryTable ? cols.length || primaryTable.rows[0]?.cells.length || null : null;
  let trackCell = null;
  if (firstRow) {
    if (sel.trackCellSelector) {
      trackCell = firstRow.querySelector(sel.trackCellSelector);
    } else if (sel.trackCol) {
      const idx = cols.findIndex((c) => c.dataset.col === sel.trackCol);
      trackCell = idx >= 0 ? firstRow.cells[idx] || null : null;
    }
  }
  const tableW = primaryTable ? primaryTable.getBoundingClientRect().width || 1 : 1;
  const titleColWidthPct = trackCell && primaryTable ? round1((trackCell.getBoundingClientRect().width / tableW) * 100) : null;
  const titleCellWidthPx = trackCell ? round1(trackCell.getBoundingClientRect().width) : null;

  const titleCells = rows.map((r) => r.querySelector(sel.titleSelector)).filter(Boolean);
  const titleEl = titleCells[0] || document.querySelector(sel.titleSelector);
  const titleFontSizePx = titleEl ? round1(parseFloat(getComputedStyle(titleEl).fontSize)) : null;
  const titleLens = titleCells.map((c) => (c.textContent || "").trim().length);
  const avgTitleChars = titleLens.length ? round1(titleLens.reduce((s, n) => s + n, 0) / titleLens.length) : null;
  let wrapped = 0;
  for (const c of titleCells) {
    const txt = c.querySelector("a") || c;
    if (txt.scrollWidth > txt.clientWidth + 1 || c.getBoundingClientRect().height > 24 * 2) wrapped++;
  }
  const pctTitlesWrappedOrClipped = titleCells.length ? round1((wrapped / titleCells.length) * 100) : null;

  const sidebar = document.querySelector("nav.ds-sidebar");
  let sidebarVisibleLines = 0;
  let sidebarTotalLines = 0;
  let sidebarAvgRowHeightPx = null;
  if (sidebar) {
    const allNav = [...sidebar.querySelectorAll("a")];
    sidebarTotalLines = allNav.length;
    sidebarVisibleLines = allNav.filter((a) => {
      if (!isVisible(a)) return false;
      const r = a.getBoundingClientRect();
      return r.top >= 0 && r.bottom <= vh;
    }).length;
    if (allNav.length) {
      sidebarAvgRowHeightPx = round1(allNav.reduce((s, a) => s + a.getBoundingClientRect().height, 0) / allNav.length);
    }
  }

  // Main gutter: main's box against its parent minus the sidebar, less main's own padding.
  const main = document.querySelector("main.ds-main, main.ds-page, main");
  let mainGutterPct = 0;
  let mainTopY = null;
  if (main && isVisible(main)) {
    const mr = main.getBoundingClientRect();
    mainTopY = r0(mr.top);
    const parent = main.parentElement;
    const pr = parent ? parent.getBoundingClientRect() : { left: 0, right: vw, width: vw };
    const sbW = sidebar && isVisible(sidebar) && sidebar.getBoundingClientRect().left < mr.left ? sidebar.getBoundingClientRect().width : 0;
    const availW = Math.max(1, pr.width - sbW);
    const cs = getComputedStyle(main);
    const innerW = mr.width - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0);
    mainGutterPct = round1(Math.max(0, ((availW - innerW) / availW) * 100));
  }
  const mainText = main ? (main.textContent || "").replace(/\s+/g, " ").trim().slice(0, 200) : "";

  // Visible topbar, filter, and segment controls (brand link excluded), plus the mobile nav toggle.
  const controls = [
    ...document.querySelectorAll(".ds-topbar button, .ds-topbar a, .ds-filter-bar button, .ds-filter-bar input, .ds-filter-bar select, .ds-filter-chips button, .ds-segment button, .ds-segment a"),
  ].filter((el) => isVisible(el) && !el.closest(".ds-topbar-brand"));
  const minControlHeightPx = controls.length ? round1(Math.min(...controls.map((el) => el.getBoundingClientRect().height))) : null;
  const navToggle = document.querySelector(".ds-nav-toggle");
  const navToggleHeightPx = isVisible(navToggle) ? round1(navToggle.getBoundingClientRect().height) : null;

  // Paired instruments: the two leading visible children sit side by side and top-aligned.
  const pairEl = sel.pairSelector ? document.querySelector(sel.pairSelector) : null;
  let instrumentsPaired = null;
  let instrumentsHeightPx = null;
  if (pairEl) {
    instrumentsHeightPx = round1(pairEl.getBoundingClientRect().height);
    const kids = [...pairEl.children].filter(isVisible);
    if (kids.length >= 2) {
      const a = kids[0].getBoundingClientRect();
      const b = kids[1].getBoundingClientRect();
      instrumentsPaired = b.left > a.left && Math.abs(b.top - a.top) <= 24;
    } else {
      instrumentsPaired = false;
    }
  }

  const depEl = document.querySelector('[data-testid="dependency-graph"]');
  let depGraphRect = null;
  if (isVisible(depEl)) {
    const r = depEl.getBoundingClientRect();
    depGraphRect = { top: r0(r.top), bottom: r0(r.bottom), width: r0(r.width) };
  }
  const primaryRegionVisible = isVisible(document.querySelector(sel.primarySelector));

  let visibleTextCharsAboveFold = 0;
  let totalVisibleCells = 0;
  let dashCells = 0;
  const scope = main || document.body;
  const cells = [...scope.querySelectorAll("td, dd, .ds-num")].filter((el) => {
    if (!isVisible(el)) return false;
    const r = el.getBoundingClientRect();
    return r.top >= 0 && r.top < vh;
  });
  for (const c of cells) {
    if (c.tagName === "TD") {
      totalVisibleCells++;
      const txt = (c.textContent || "").trim();
      if (txt === "" || txt === "—" || txt === "-") dashCells++;
    }
  }
  const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT);
  let node;
  while ((node = walker.nextNode())) {
    const txt = (node.nodeValue || "").replace(/\s+/g, " ").trim();
    if (!txt) continue;
    const parent = node.parentElement;
    if (!parent || !isVisible(parent)) continue;
    if (parent.closest("script, style, noscript, svg")) continue;
    const r = parent.getBoundingClientRect();
    if (r.top >= 0 && r.top < vh && r.left < vw && r.right > 0) visibleTextCharsAboveFold += txt.length;
  }

  // Overflow culprit: the element reaching furthest past clientWidth, skipping
  // elements inside an ancestor that clips or scrolls horizontally.
  const docW = document.documentElement.clientWidth;
  const overflowPx = Math.max(0, Math.round(document.documentElement.scrollWidth - docW));
  let overflowCulprit = null;
  if (overflowPx > 0) {
    let worst = -1;
    for (const el of document.body.querySelectorAll("*")) {
      const r = el.getBoundingClientRect();
      if (r.right <= docW || r.width === 0) continue;
      let clipped = false;
      for (let a = el.parentElement; a; a = a.parentElement) {
        const ox = getComputedStyle(a).overflowX;
        if (ox === "auto" || ox === "scroll" || ox === "hidden" || ox === "clip") { clipped = true; break; }
      }
      if (clipped) continue;
      if (r.right > worst) {
        worst = r.right;
        overflowCulprit = `${el.tagName.toLowerCase()}${el.id ? "#" + el.id : ""}.${[...el.classList].join(".")}`;
      }
    }
  }

  const chromeAreaPct = firstRowY !== null ? round1(Math.min(100, (Math.max(0, firstRowY) / vh) * 100)) : null;

  return {
    theme,
    busy: document.querySelectorAll('[aria-busy="true"]').length,
    viewport: { width: vw, height: vh },
    overflow_px: overflowPx,
    overflow_culprit: overflowCulprit,
    main_gutter_pct: mainGutterPct,
    main_text: rows.length === 0 ? mainText : undefined,
    main_top_y: mainTopY,
    chrome_area_pct: chromeAreaPct,
    first_row_y: firstRowY,
    visible_rows_above_fold: aboveFoldRows.length,
    total_primary_rows: rows.length,
    median_row_height_px: round1(median(rowHeights)),
    table_cols: tableCols,
    title_col_width_pct: titleColWidthPct,
    title_cell_width_px: titleCellWidthPx,
    title_font_size_px: titleFontSizePx,
    min_control_height_px: minControlHeightPx,
    nav_toggle_height_px: navToggleHeightPx,
    instruments_paired: instrumentsPaired,
    instruments_height_px: instrumentsHeightPx,
    dep_graph_rect: depGraphRect,
    primary_region_visible: primaryRegionVisible,
    avg_title_chars: avgTitleChars,
    pct_titles_wrapped_or_clipped: pctTitlesWrappedOrClipped,
    visible_text_chars_above_fold: visibleTextCharsAboveFold,
    distinct_facts_above_fold: cells.length,
    empty_dash_cell_pct: totalVisibleCells ? round1((dashCells / totalVisibleCells) * 100) : 0,
    sidebar_visible_lines: sidebarVisibleLines,
    sidebar_total_lines: sidebarTotalLines,
    sidebar_avg_row_height_px: sidebarAvgRowHeightPx,
  };
}

// The page expression for one route: the probe function applied to that route's explicit selectors.
export function probeExpression(routeKey) {
  if (!Object.prototype.hasOwnProperty.call(ROUTE_SURFACE_SELECTORS, routeKey)) {
    throw new Error(`no principal-work-surface selector for route ${routeKey}`);
  }
  return `(${pageProbe.toString()})(${JSON.stringify(ROUTE_SURFACE_SELECTORS[routeKey])})`;
}

// Explicit principal-work-surface selectors per route (design §11.3, PR-15). Rows are the
// matched table's own direct body rows, never nested response tables.
export const ROUTE_SURFACE_SELECTORS = {
  board: { tableAriaLabel: "Dispatch tickets", rowSelector: ":scope > tbody > tr", trackCellSelector: "td.ds-dp-dispatch", titleSelector: ".ds-dp-title", pairSelector: ".ds-instruments", primarySelector: ".ds-instruments" },
  ticket: { rowSelector: ".comment-thread .comment", titleSelector: "h1#ticket-title", primarySelector: 'article[data-testid="ticket-detail"]' },
  sidings: { tableAriaLabel: "Siding tickets", rowSelector: ":scope > tbody > tr", trackCellSelector: "td.ds-dp-dispatch", titleSelector: ".ds-dp-title", pairSelector: ".sidings-paired", primarySelector: ".sidings-paired" },
  surveys: { captionExact: ["Fleet surveys"], rowSelector: ":scope > tbody > tr", trackCol: "survey", titleSelector: "td:nth-child(4) h3 a", primarySelector: 'nav[aria-label="Survey status"]' },
  outbox: { rowSelector: "li.outbox-row", titleSelector: ".outbox-row-target", primarySelector: ".outbox-pair, .outbox-safety-strip" },
  roadmap: { captionPrefix: ["Roadmap entries for ", "Registered docs for "], rowSelector: ":scope > tbody > tr", trackCol: "title", titleSelector: "td:first-child", primarySelector: "dl.roadmap-strip" },
  feedback: { captionExact: ["Delivery status"], rowSelector: ":scope > tbody > tr", trackCol: "item", titleSelector: "td:first-child", pairSelector: ".feedback-pair", primarySelector: "form.feedback-form" },
};

export const DESKTOP_BUDGET_VIEWPORTS = { "1280x800": { minTitlePct: 35 }, "1440x900": { minTitlePct: 42 }, "1920x1080": { minTitlePct: 50 } };
export const MOBILE_VIEWPORT = "390x844";
const DENSE_ROUTE_KEYS = ["board", "sidings"];

// Pure: numeric §11.3 geometry and readability budgets for one measured row.
// `fixture` selects the stress-only above-the-fold rules. Returns failure reasons (empty = pass).
export function evaluateGeometryGates(row, { fixture = "demo" } = {}) {
  const reasons = [];
  const vp = row.viewport_name;
  const need = (cond, msg) => {
    if (!cond) reasons.push(msg);
  };
  need(row.primary_region_visible === true, "primary region not visible");
  if (row.route === "board" && DESKTOP_BUDGET_VIEWPORTS[vp]) {
    need(typeof row.first_row_y === "number" && row.first_row_y <= 540, `board first_row_y ${row.first_row_y} > 540`);
  }
  if (DESKTOP_BUDGET_VIEWPORTS[vp] && DENSE_ROUTE_KEYS.includes(row.route)) {
    const min = DESKTOP_BUDGET_VIEWPORTS[vp].minTitlePct;
    need(typeof row.title_col_width_pct === "number" && row.title_col_width_pct >= min, `${row.route} title_col_width_pct ${row.title_col_width_pct} < ${min}`);
  }
  const widthOf = (vpName) => Number(String(vpName).split("x")[0]);
  if (widthOf(vp) >= 1280) {
    if (row.route === "board" || row.route === "sidings" || row.route === "feedback") {
      need(row.instruments_paired === true, `${row.route} instruments_paired ${row.instruments_paired} (not paired)`);
    }
    if (row.route === "board") need(row.instruments_height_px == null || row.instruments_height_px <= 320, `board instruments_height_px ${row.instruments_height_px} > 320`);
  }
  if (fixture === "stress" && vp === "1280x800") {
    const minRows = { board: 3, outbox: 3, sidings: 1, surveys: 1, roadmap: 1 };
    if (minRows[row.route] !== undefined) {
      need((row.visible_rows_above_fold ?? 0) >= minRows[row.route], `${row.route} visible_rows_above_fold ${row.visible_rows_above_fold} < ${minRows[row.route]}`);
    }
  }
  if (row.route === "ticket" && vp === "1280x800" && row.dep_graph_rect) {
    const d = row.dep_graph_rect;
    need(d.top >= 0 && d.top < 800 && d.width >= 400, `ticket dep_graph_rect ${JSON.stringify(d)} outside [0,800) top or width < 400`);
  }
  if (vp === MOBILE_VIEWPORT) {
    need((row.overflow_px ?? 0) === 0, `mobile overflow ${row.overflow_px}px`);
    need(row.main_top_y == null || row.main_top_y <= 120, `mobile main_top_y ${row.main_top_y} > 120`);
    if (DENSE_ROUTE_KEYS.includes(row.route)) {
      need(typeof row.title_cell_width_px === "number" && row.title_cell_width_px >= 240, `mobile ${row.route} title_cell_width_px ${row.title_cell_width_px} < 240`);
      need(typeof row.title_font_size_px === "number" && row.title_font_size_px >= 12, `mobile ${row.route} title_font_size_px ${row.title_font_size_px} < 12`);
      need(typeof row.first_row_y === "number" && row.first_row_y <= 1200, `mobile ${row.route} first_row_y ${row.first_row_y} > 1200`);
    }
    need(row.min_control_height_px == null || row.min_control_height_px >= 28, `mobile min_control_height_px ${row.min_control_height_px} < 28`);
    need(row.nav_toggle_height_px == null || row.nav_toggle_height_px >= 32, `mobile nav_toggle_height_px ${row.nav_toggle_height_px} < 32`);
  }
  return reasons;
}

const REDACTED_HEADERS = (h) => Object.fromEntries(Object.entries(h || {}).map(([k, v]) => [k, REDACT.has(k.toLowerCase()) ? "<redacted>" : v]));

// Diagnostics for a failing /v1/ui/ response: headers and the first 300 chars of the body.
// The body exists only once the response has streamed in full, so wait for that first (bounded).
const BODY_WAIT_MS = 5000;
async function failureDiagnostics(pageClient, tracker, f) {
  let body = "";
  const finished = await waitUntil(() => !tracker.status().pending.some((p) => p.requestId === f.requestId), BODY_WAIT_MS);
  if (!finished) {
    body = `(body still streaming after ${BODY_WAIT_MS}ms)`;
  } else {
    try {
      const r = await withDeadline(pageClient.send("Network.getResponseBody", { requestId: f.requestId }), BODY_WAIT_MS, "Network.getResponseBody");
      body = (r.body || "").slice(0, 300);
    } catch (err) {
      body = `(body unavailable: ${err.message})`;
    }
  }
  return `${f.url} status ${f.status ?? "none"}${f.error ? ` (${f.error})` : ""}; request headers ${JSON.stringify(REDACTED_HEADERS(f.headers))}; body "${body}"`;
}

// Timeout diagnostics: pending URLs with elapsed time, and a direct Node fetch of each.
async function pendingDiagnostics(st, headers) {
  const lines = [];
  for (const p of st.pending) {
    const elapsed = Date.now() - p.sentAt;
    const t0 = Date.now();
    let direct;
    try {
      const res = await fetch(p.url, { headers, signal: AbortSignal.timeout(15000) });
      direct = `direct fetch ${res.status} in ${Date.now() - t0}ms, Server-Timing ${res.headers.get("server-timing") || "none"}`;
    } catch (err) {
      direct = `direct fetch failed after ${Date.now() - t0}ms: ${err.message}`;
    }
    lines.push(`${p.url} pending ${elapsed}ms; ${direct}`);
  }
  return lines.join(" | ");
}

// Bounds one browser command. A command that never answers rejects with a named timeout
// instead of hanging the check.
export function withDeadline(promise, ms, what) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error(`${what} did not answer within ${ms}ms`)), ms);
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitUntil(pred, ms) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (pred()) return true;
    await sleep(50);
  }
  return pred();
}

async function domState(pageClient, ms) {
  const res = await withDeadline(pageClient.send("Runtime.evaluate", { expression: READY_DOM_EXPR, returnByValue: true }), ms, "DOM readiness check");
  return res.result.value;
}

// Readiness gate for one navigation. Every await is bounded by the READY_TIMEOUT_MS deadline.
// The network state is read after the last await, so a request that starts or fails during the
// DOM check or the frame wait stops the gate from returning ready.
// Diagnostics for every failed or pending tracked request: URL, status, redacted headers, body, direct fetch.
async function requestDiagnostics(pageClient, tracker, headers) {
  const st = tracker.status();
  const parts = [];
  for (const f of st.failures) parts.push(await failureDiagnostics(pageClient, tracker, f));
  if (st.pending.length) parts.push(`pending: ${await pendingDiagnostics(st, headers)}`);
  return parts.join(" || ");
}

export async function formatProbeError(prefix, err, pageClient, tracker, headers) {
  const diag = await requestDiagnostics(pageClient, tracker, headers).catch(() => "");
  return diag ? `${prefix}: ${err.message}: ${diag}` : `${prefix}: ${err.message}`;
}

export async function waitReady(pageClient, tracker, url, headers) {
  const deadline = Date.now() + READY_TIMEOUT_MS;
  const left = () => Math.max(1, deadline - Date.now());
  let dom = null;
  try {
    while (Date.now() < deadline) {
      const st = tracker.status();
      if (st.failures.length) {
        return { ok: false, reason: `/v1/ui/ request failed: ${await requestDiagnostics(pageClient, tracker, headers)}` };
      }
      if (st.seen > 0 && st.ready) {
        dom = await domState(pageClient, left());
        if (dom.busy === 0 && dom.hasThemeEl) {
          await withDeadline(
            pageClient.send("Runtime.evaluate", {
              expression: "new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))",
              awaitPromise: true,
            }),
            left(),
            "two animation frames"
          );
          dom = await domState(pageClient, left());
          const after = tracker.status();
          if (after.failures.length === 0 && after.ready && dom.busy === 0 && dom.hasThemeEl) return { ok: true, seen: after.seen };
        }
      }
      await sleep(100);
    }
  } catch (err) {
    return { ok: false, reason: `${err.message}; ${await notReadyDetail(pageClient, tracker, url, dom, headers)}` };
  }
  return { ok: false, reason: await notReadyDetail(pageClient, tracker, url, dom, headers, `not ready after ${READY_TIMEOUT_MS}ms`) };
}

async function notReadyDetail(pageClient, tracker, url, dom, headers, prefix = "") {
  const st = tracker.status();
  const diag = st.failures.length || st.pending.length ? `; ${await requestDiagnostics(pageClient, tracker, headers)}` : "";
  return `${prefix ? `${prefix} ` : ""}for ${url}: ${st.seen} /v1/ui/ requests seen, aria-busy=${dom?.busy ?? "not checked"}, theme element=${dom?.hasThemeEl ?? "not checked"}${diag}`;
}

async function main() {
  const opts = parseArgs(process.argv);
  let baselineReport = null;
  let baselineRows = null;
  if (opts.baseline) {
    if (!fs.existsSync(opts.baseline)) {
      console.error(`error: baseline not found: ${opts.baseline}`);
      process.exit(1);
    }
    baselineReport = JSON.parse(fs.readFileSync(opts.baseline, "utf8"));
    baselineRows = new Map();
    for (const row of baselineReport.measurements || []) baselineRows.set(`${row.route}|${row.viewport_name}|${row.theme}`, row);
  }

  let routes;
  try {
    routes = await discoverRoutes(opts.baseUrl, opts.token, baselineReport);
  } catch (err) {
    console.error(`error: ${err.message}`);
    process.exit(1);
  }
  const headers = authHeaders(opts.token);
  // Ticket pre-flight: a ticket route that isn't 200 would only be reported as a readiness failure later.
  const ticketPath = routes.find((r) => r.key === "ticket").path;
  const tRes = await fetch(`${opts.baseUrl}/v1/ui/tickets/${encodeURIComponent(ticketPath.replace(/^\/tickets\//, ""))}`, { headers });
  if (tRes.status !== 200) {
    console.error(`error: ticket pre-flight GET ${ticketPath} returned ${tRes.status}, expected 200`);
    process.exit(1);
  }
  if (opts.screenshotsDir) fs.mkdirSync(opts.screenshotsDir, { recursive: true });

  const { proc, browserWsUrl, userDataDir } = await launchChromium(opts.chromium);
  const browserUrl = new URL(browserWsUrl);
  const debugOrigin = `http://${browserUrl.hostname}:${browserUrl.port}`;
  const results = [];
  let pageClient = null;
  let tracker = null;

  try {
    const targets = await (await fetch(`${debugOrigin}/json/list`)).json();
    const pageTarget = targets.find((t) => t.type === "page") || targets[0];
    pageClient = new CDPClient(pageTarget.webSocketDebuggerUrl);
    await pageClient.send("Page.enable");
    await pageClient.send("Runtime.enable");
    await pageClient.send("Network.enable");
    if (opts.token) await pageClient.send("Network.setExtraHTTPHeaders", { headers });
    for (const m of ["Network.requestWillBeSent", "Network.responseReceived", "Network.loadingFinished", "Network.loadingFailed"]) {
      pageClient.on(m, (params) => tracker && tracker.record(m, params));
    }

    for (const theme of opts.themes) {
      // Theme applies before the page's scripts run: one new-document script per theme, no reload.
      const added = await pageClient.send("Page.addScriptToEvaluateOnNewDocument", {
        source: `try { localStorage.setItem(${JSON.stringify(THEME_STORAGE_KEY)}, ${JSON.stringify(theme)}); } catch (_) {}`,
      });
      for (const vp of opts.viewports) {
        await pageClient.send("Emulation.setDeviceMetricsOverride", { width: vp.width, height: vp.height, deviceScaleFactor: 1, mobile: vp.width <= 640 });
        for (const route of routes) {
          const url = `${opts.baseUrl}${route.path}`;
          const row = { route: route.key, path: route.path, viewport_name: vp.name, requested_theme: theme, total_primary_rows: undefined };
          tracker = createReadinessTracker();
          try {
            const nav = await withDeadline(pageClient.send("Page.navigate", { url }), READY_TIMEOUT_MS, "Page.navigate");
            if (nav.errorText) throw new Error(`navigation failed: ${nav.errorText}`);
            tracker.setLoader(nav.loaderId);

            const ready = await waitReady(pageClient, tracker, url, headers);
            if (!ready.ok) {
              results.push({ ...row, error: `${route.key} ${vp.name} ${theme}: ${ready.reason}` });
              continue;
            }
            const evalRes = await withDeadline(pageClient.send("Runtime.evaluate", { expression: probeExpression(route.key), returnByValue: true }), READY_TIMEOUT_MS, "page probe");
            const m = evalRes.result.value;
            // A /v1/ui/ request that started, failed or finished during the probe means the page changed
            // under the measurement, so the measurement is discarded.
            const after = tracker.status();
            if (after.failures.length || !after.ready || after.seen !== ready.seen) {
              const diag = await requestDiagnostics(pageClient, tracker, headers);
              results.push({
                ...row,
                error: `${route.key} ${vp.name} ${theme}: readiness changed during the probe (${after.seen} /v1/ui/ requests seen, ${ready.seen} at ready; ${after.pending.length} pending, ${after.failures.length} failed): ${diag || "no request diagnostics"}; measurement discarded`,
              });
              continue;
            }
            // aria-busy is read in the same evaluation as the measurement, so a busy page never passes.
            if (m.busy > 0) {
              results.push({ ...row, error: `${route.key} ${vp.name} ${theme}: aria-busy="true" still set during the probe (${m.busy} element(s)); measurement discarded` });
              continue;
            }
            results.push({ ...row, ...m, theme_mismatch: m.theme !== theme });

            if (opts.screenshotsDir) {
              const shot = await withDeadline(pageClient.send("Page.captureScreenshot", { format: "png" }), READY_TIMEOUT_MS, "screenshot");
              fs.writeFileSync(path.join(opts.screenshotsDir, `${route.key}-${vp.name}-${theme}.png`), Buffer.from(shot.data, "base64"));
            }
          } catch (err) {
            const error = await formatProbeError(`${route.key} ${vp.name} ${theme}`, err, pageClient, tracker, headers);
            results.push({ ...row, error });
          }
        }
      }
      await pageClient.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: added.identifier });
    }
  } finally {
    if (pageClient) pageClient.close();
    proc.kill("SIGTERM");
    try {
      fs.rmSync(userDataDir, { recursive: true, force: true });
    } catch {}
  }

  const report = {
    generated_at: new Date().toISOString(),
    base_url: opts.baseUrl,
    fixture: opts.fixture,
    routes: routes.map((r) => r.path),
    measurements: results,
  };
  if (opts.outJson) {
    fs.mkdirSync(path.dirname(path.resolve(opts.outJson)), { recursive: true });
    fs.writeFileSync(opts.outJson, JSON.stringify(report, null, 2) + "\n");
  }

  const summary = summarize({ results, routes, viewports: opts.viewports, themes: opts.themes, baselineRows, failOnRegression: opts.failOnRegression, geometryGates: opts.geometryGates || opts.failOnRegression, fixture: opts.fixture });

  const firstTheme = opts.themes[0];
  const shown = results.filter((r) => r.requested_theme === firstTheme && !r.error);
  console.log(`# Flapboard Web UI Information Density Scorecard (${firstTheme} theme)\n`);
  console.log(`| Route | Viewport | Rows Fold | Row H | 1st Row Y | Cols | Title % | Wrap/Clip % | Gutter % | Dash % | Sidebar Lines (Avg H) | Chars Fold | Overflow |`);
  console.log(`|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|`);
  for (const r of shown) {
    const b = baselineRows ? baselineRows.get(`${r.route}|${r.viewport_name}|${r.requested_theme}`) : null;
    const fmt = (v, k) => (v == null ? "—" : `${v}${b ? formatDelta(v, b[k]) : ""}`);
    console.log(
      `| ${r.route} | ${r.viewport_name} | ${fmt(r.visible_rows_above_fold, "visible_rows_above_fold")} | ${fmt(r.median_row_height_px, "median_row_height_px")}px | ${fmt(r.first_row_y, "first_row_y")} | ${fmt(r.table_cols, "table_cols")} | ${fmt(r.title_col_width_pct, "title_col_width_pct")}% | ${fmt(r.pct_titles_wrapped_or_clipped, "pct_titles_wrapped_or_clipped")}% | ${fmt(r.main_gutter_pct, "main_gutter_pct")}% | ${fmt(r.empty_dash_cell_pct, "empty_dash_cell_pct")}% | ${r.sidebar_visible_lines}/${r.sidebar_total_lines} (${r.sidebar_avg_row_height_px}px) | ${fmt(r.visible_text_chars_above_fold, "visible_text_chars_above_fold")} | ${r.overflow_px}px |`
    );
  }
  console.log(`\n${summary.passed}/${summary.total} checks passed (route×viewport×theme).`);
  for (const f of summary.failures) console.log(`FAIL ${f.id}: ${f.reason}`);
  process.exit(summary.ok ? 0 : 1);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
