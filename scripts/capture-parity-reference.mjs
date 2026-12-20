#!/usr/bin/env node
// Captures the d8cb34f reference renders of the Flapboard Web UI (the last live
// Go html/template renderer) as matched dark/light PNGs, alongside an optional
// local HEAD comparison, and writes a machine-readable manifest.json.
//
// Read-only with respect to git: d8cb34f is exported with `git archive` into a
// temporary directory and built there. No refs, branches, or worktrees change.
// Each renderer gets its own copy of each seeded store (demo, stress) and its
// own loopback server, so d8cb34f and HEAD never share a store or SQLite DB.
//
// Usage: node scripts/capture-parity-reference.mjs [--out DIR] [--out-head DIR]
//        [--seed-time RFC3339] [--ref REV] [--chromium PATH]

import { execFile, spawn } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

export const REF_REV = "d8cb34f";
export const DEFAULT_SEED_TIME = "2026-12-20T12:00:00Z";
export const DEFAULT_OUT = "docs/audits/web-ui-parity-reference";
export const THEMES = ["dark", "light"];
// localStorage keys differ by renderer: d8cb34f reads "flapboard.theme", the React SPA reads "flapboard-theme".
export const THEME_KEYS = ["flapboard.theme", "flapboard-theme"];
export const DEMO_VIEWPORTS = [{ name: "1440x900", width: 1440, height: 900 }];
export const STRESS_VIEWPORTS = [
  { name: "1440x900", width: 1440, height: 900 },
  { name: "1280x800", width: 1280, height: 800 },
  { name: "390x844", width: 390, height: 844 },
];
export const FIXTURES = ["demo", "stress"];
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;
const READY_TIMEOUT_MS = 15000;

export function findChromium() {
  for (const cand of ["/bin/chromium", "/usr/bin/chromium", "/bin/chromium-browser", "/usr/bin/chromium-browser", "/bin/google-chrome", "/usr/bin/google-chrome"]) {
    if (fs.existsSync(cand)) return cand;
  }
  return "";
}

// Pure: parse argv (after node and script). Throws on invalid input; returns { help: true } for --help.
export function parseArgs(argv) {
  const opts = { out: DEFAULT_OUT, outHead: "", seedTime: DEFAULT_SEED_TIME, ref: REF_REV, chromium: findChromium(), help: false };
  const value = (i, flag) => {
    if (i + 1 >= argv.length || argv[i + 1].startsWith("--")) throw new Error(`${flag} requires a value`);
    return argv[i + 1];
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--help" || a === "-h") opts.help = true;
    else if (a === "--out") opts.out = value(i++, a);
    else if (a === "--out-head") opts.outHead = value(i++, a);
    else if (a === "--seed-time") opts.seedTime = value(i++, a);
    else if (a === "--ref") opts.ref = value(i++, a);
    else if (a === "--chromium") opts.chromium = value(i++, a);
    else throw new Error(`unknown argument: ${a}`);
  }
  if (!RFC3339.test(opts.seedTime) || Number.isNaN(Date.parse(opts.seedTime))) {
    throw new Error(`--seed-time must be an RFC 3339 timestamp, got ${JSON.stringify(opts.seedTime)}`);
  }
  if (!/^[A-Za-z0-9._\/-]+$/.test(opts.ref) || opts.ref.startsWith("-")) throw new Error(`--ref must be a plain git revision, got ${JSON.stringify(opts.ref)}`);
  return opts;
}

// Pure: the demo route keys and paths. The ticket path is resolved from the seeded board.
export function demoRoutes(ticketPath) {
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

// Pure: the full capture matrix: 7 demo routes and 1 stress route, each in dark and light.
export function buildCaptureMatrix(ticketPath) {
  const specs = [];
  for (const theme of THEMES) {
    for (const route of demoRoutes(ticketPath)) {
      for (const vp of DEMO_VIEWPORTS) specs.push(captureSpec("demo", route, vp, theme));
    }
    for (const vp of STRESS_VIEWPORTS) specs.push(captureSpec("stress", { key: "board", path: "/" }, vp, theme));
  }
  return specs;
}

function captureSpec(fixture, route, vp, theme) {
  return {
    fixture,
    route: route.key,
    path: route.path,
    viewport: vp.name,
    width: vp.width,
    height: vp.height,
    theme,
    file: `${fixture}-${route.key}-${vp.name}-${theme}.png`,
  };
}

// Pure: pick the first board ticket's display ID for the ticket route.
export function pickTicketPath(boardJson) {
  const first = boardJson && Array.isArray(boardJson.Tickets) ? boardJson.Tickets.find((t) => t && t.DisplayID) : null;
  if (!first) throw new Error("seeded board has no tickets; cannot choose a /tickets/ route");
  return `/tickets/${first.DisplayID}`;
}

// Pure: argv for `<bin> seed-demo` against a config path.
export function seedArgs(configPath, fixture, seedTime) {
  return ["seed-demo", "--config", configPath, "--init-if-missing", "--profile", fixture, "--at", seedTime];
}

// Pure: argv for `<bin> reindex` and `<bin> serve` against a run config.
export function reindexArgs(configPath) {
  return ["reindex", "--config", configPath];
}
export function serveArgs(configPath, bind) {
  return ["serve", "--config", configPath, "--bind", bind, "--read-only"];
}

// Pure: a config.yaml that points one renderer at its own isolated store, DB and token.
export function runConfigYaml({ bind, storeDir, dbPath }) {
  return [
    `bind_addr: ${bind}`,
    `store_dir: ${storeDir}`,
    `db_path: ${dbPath}`,
    "tokens:",
    "    - name: default",
    "      file: token",
    "",
  ].join("\n");
}

// Pure: the manifest object. Serialization is stable: no timestamps, sorted as built.
export function buildManifest({ refSha, headSha, seedTime, tickets, compatibility, captures }) {
  return {
    format: 1,
    reference: { rev: REF_REV, ref_sha: refSha },
    ref_sha: refSha,
    head_sha: headSha,
    seed_time: seedTime,
    fixtures: {
      demo: { profile: "demo", at: seedTime, ticket_path: tickets.demo },
      stress: { profile: "stress", at: seedTime, ticket_path: tickets.stress },
    },
    compatibility,
    captures: captures.map((c) => ({
      fixture: c.fixture,
      route: c.route,
      viewport: c.viewport,
      theme: c.theme,
      file: c.file,
      width: c.width,
      height: c.height,
      notes: c.notes || "",
    })),
  };
}

export function serializeManifest(manifest) {
  return JSON.stringify(manifest, null, 2) + "\n";
}

// Pure: compatibility note for a reindex/serve outcome of one renderer on one fixture.
export function compatibilityNote(binary, fixture, reindexError) {
  return { binary, fixture, reindex: reindexError ? `failed: ${reindexError}` : "ok" };
}

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

async function waitFor(pred, ms, what) {
  const deadline = Date.now() + ms;
  for (;;) {
    const v = await pred();
    if (v) return v;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await sleep(100);
  }
}

// Starts a child process whose stdout and stderr go to a log file; tracks the child for cleanup.
function startLogged(children, bin, args, logFile, cwd) {
  const out = fs.openSync(logFile, "w");
  const child = spawn(bin, args, { cwd, stdio: ["ignore", out, out] });
  fs.closeSync(out);
  children.push(child);
  child.exitedEarly = null;
  child.on("exit", (code) => {
    child.exitedEarly = code ?? "signal";
  });
  return child;
}

function readTail(file) {
  try {
    return fs.readFileSync(file, "utf8").slice(-2000);
  } catch {
    return "";
  }
}

// Minimal Chromium CDP client (zero-dependency; Node 24 global WebSocket).
class CDPClient {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.nextId = 1;
    this.pending = new Map();
    this.waiters = new Map();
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
      } else if (msg.method && this.waiters.has(msg.method)) {
        const list = this.waiters.get(msg.method);
        this.waiters.delete(msg.method);
        for (const fn of list) fn(msg.params);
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
  waitForEvent(method, ms = READY_TIMEOUT_MS) {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`timed out waiting for ${method}`)), ms);
      this.waiters.set(method, [...(this.waiters.get(method) || []), (p) => {
        clearTimeout(timer);
        resolve(p);
      }]);
    });
  }
  close() {
    this.ws.close();
  }
}

function launchChromium(children, bin) {
  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), "flapboard-parity-cdp-"));
  const proc = spawn(bin, ["--headless=new", "--disable-gpu", "--no-sandbox", "--disable-dev-shm-usage", "--hide-scrollbars", "--remote-debugging-port=0", `--user-data-dir=${userDataDir}`, "about:blank"], { stdio: ["ignore", "pipe", "pipe"] });
  children.push(proc);
  return new Promise((resolve, reject) => {
    let stderr = "";
    const timer = setTimeout(() => reject(new Error(`timed out waiting for Chromium DevTools URL. stderr:\n${stderr}`)), 15000);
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

async function captureRenderer({ cdp, binary, base, token, specs, outDir, log }) {
  const headers = { Authorization: `Bearer ${token}` };
  await cdp.send("Network.setExtraHTTPHeaders", { headers });
  await cdp.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
  let scriptId = null;
  let scriptTheme = null;
  for (const spec of specs) {
    if (spec.theme !== scriptTheme) {
      if (scriptId) await cdp.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: scriptId });
      const sets = THEME_KEYS.map((k) => `localStorage.setItem(${JSON.stringify(k)}, ${JSON.stringify(spec.theme)});`).join(" ");
      // Theme applies before the page's scripts run, so the first paint uses the requested theme.
      scriptId = (await cdp.send("Page.addScriptToEvaluateOnNewDocument", { source: `try { ${sets} } catch (_) {}` })).identifier;
      scriptTheme = spec.theme;
    }
    await cdp.send("Emulation.setDeviceMetricsOverride", { width: spec.width, height: spec.height, deviceScaleFactor: 1, mobile: spec.width <= 640 });
    const url = `${base}${spec.path}`;
    const loaded = cdp.waitForEvent("Page.loadEventFired");
    const nav = await cdp.send("Page.navigate", { url });
    if (nav.errorText) throw new Error(`${binary} ${spec.file}: navigation failed: ${nav.errorText}`);
    await loaded;
    await waitFor(async () => {
      const r = await cdp.send("Runtime.evaluate", {
        expression: `(() => ({ ready: document.readyState === "complete", busy: document.querySelectorAll('[aria-busy="true"]').length, text: (document.body && document.body.innerText || "").trim().length }))()`,
        returnByValue: true,
      });
      const v = r.result.value;
      return v.ready && v.busy === 0 && v.text > 0;
    }, READY_TIMEOUT_MS, `${binary} ${spec.file} to render`);
    await sleep(500); // let fonts and layout settle after the DOM is ready
    const shot = await cdp.send("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(path.join(outDir, spec.file), Buffer.from(shot.data, "base64"));
    log(`captured ${binary} ${spec.file}`);
  }
  if (scriptId) await cdp.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: scriptId });
}

async function preflight(base, token, paths, binary) {
  for (const p of paths) {
    const res = await fetch(`${base}${p}`, { headers: { Authorization: `Bearer ${token}` } });
    if (res.status !== 200) throw new Error(`${binary} GET ${p} returned ${res.status}, expected 200`);
  }
}

async function main(opts, log = console.log) {
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const repoRoot = path.resolve(scriptDir, "..");
  const git = async (args, cwd = repoRoot) => (await execFileAsync("git", args, { cwd, maxBuffer: 1 << 26 })).stdout.trim();
  const refSha = await git(["rev-parse", "--verify", `${opts.ref}^{commit}`]);
  const headSha = await git(["rev-parse", "HEAD"]);
  const outRef = path.resolve(process.cwd(), opts.out);
  const outHead = opts.outHead ? path.resolve(process.cwd(), opts.outHead) : "";
  if (!opts.chromium) throw new Error("no chromium/google-chrome binary found; pass --chromium PATH");

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "flapboard-parity-"));
  const children = [];
  let cdpClient = null;
  let browser = null;
  try {
    // 1. Export d8cb34f read-only and build it in the temp directory. HEAD builds from this checkout.
    const archive = path.join(tmp, "ref.tar");
    await git(["archive", "--format=tar", "-o", archive, refSha]);
    const src = path.join(tmp, "ref-src");
    fs.mkdirSync(src);
    await execFileAsync("tar", ["-xf", archive, "-C", src]);
    const bins = { ref: path.join(tmp, "bin", `flapboard-${opts.ref}`), head: path.join(tmp, "bin", "flapboard-head") };
    fs.mkdirSync(path.dirname(bins.ref), { recursive: true });
    log(`building ${opts.ref} (${refSha.slice(0, 7)}) in ${src}`);
    await execFileAsync("go", ["build", "-o", bins.ref, "./cmd/flapboard"], { cwd: src, maxBuffer: 1 << 26 });
    log(`building HEAD (${headSha.slice(0, 7)}) from ${repoRoot}`);
    await execFileAsync("go", ["build", "-o", bins.head, "./cmd/flapboard"], { cwd: repoRoot, maxBuffer: 1 << 26 });

    // 2. Seed each fixture once with HEAD at the fixed timestamp.
    const seeds = {};
    const tickets = {};
    for (const fixture of FIXTURES) {
      const dir = path.join(tmp, "seed", fixture);
      fs.mkdirSync(dir, { recursive: true });
      await execFileAsync(bins.head, seedArgs(path.join(dir, "config.yaml"), fixture, opts.seedTime), { cwd: dir, maxBuffer: 1 << 26 });
      seeds[fixture] = dir;
    }

    // 3. Per renderer and fixture: isolated copy, reindex, serve on loopback.
    const compatibility = [];
    const servers = {};
    const runBinaries = [{ key: "ref", label: opts.ref, bin: bins.ref, outDir: outRef }];
    if (outHead) runBinaries.push({ key: "head", label: "HEAD", bin: bins.head, outDir: outHead });
    for (const rb of runBinaries) {
      for (const fixture of FIXTURES) {
        const run = path.join(tmp, "run", rb.key, fixture);
        fs.mkdirSync(run, { recursive: true });
        fs.cpSync(path.join(seeds[fixture], "store"), path.join(run, "store"), { recursive: true });
        fs.copyFileSync(path.join(seeds[fixture], "token"), path.join(run, "token"));
        const port = await freePort();
        const bind = `127.0.0.1:${port}`;
        const cfg = path.join(run, "config.yaml");
        fs.writeFileSync(cfg, runConfigYaml({ bind, storeDir: path.join(run, "store"), dbPath: path.join(run, "flapboard.db") }));
        let reindexError = null;
        try {
          await execFileAsync(rb.bin, reindexArgs(cfg), { cwd: run, maxBuffer: 1 << 26 });
        } catch (err) {
          reindexError = String(err.stderr || err.message).trim().split("\n").slice(-3).join(" | ");
        }
        compatibility.push(compatibilityNote(rb.label, fixture, reindexError));
        const logFile = path.join(run, "serve.log");
        const child = startLogged(children, rb.bin, serveArgs(cfg, bind), logFile, run);
        await waitFor(async () => {
          if (child.exitedEarly !== null) throw new Error(`${rb.label} serve exited early (${child.exitedEarly}): ${readTail(logFile)}`);
          try {
            return (await fetch(`http://${bind}/v1/health`)).status === 200;
          } catch {
            return false;
          }
        }, 20000, `${rb.label} ${fixture} server on ${bind}`);
        servers[`${rb.key}:${fixture}`] = { base: `http://${bind}`, token: fs.readFileSync(path.join(run, "token"), "utf8").trim(), label: rb.label };
        log(`serving ${rb.label} ${fixture} on ${bind}`);
      }
    }

    // 4. Resolve the ticket route from the seeded HEAD board, per fixture.
    const ticketPaths = {};
    for (const fixture of FIXTURES) {
      const s = servers[`ref:${fixture}`];
      const res = await fetch(`${s.base}/v1/ui/board`, { headers: { Authorization: `Bearer ${s.token}` } });
      ticketPaths[fixture] = pickTicketPath(await res.json());
    }
    const matrix = buildCaptureMatrix(ticketPaths.demo);

    // 5. Preflight: every captured route must answer 200 so no page is silently blank.
    for (const rb of runBinaries) for (const fixture of FIXTURES) {
      const s = servers[`${rb.key}:${fixture}`];
      const paths = [...new Set(matrix.filter((c) => c.fixture === fixture).map((c) => c.path))];
      await preflight(s.base, s.token, paths, rb.label);
    }

    // 6. Capture headless Chromium renders (dark and light) per renderer.
    const chromium = await launchChromium(children, opts.chromium);
    browser = chromium;
    const debugOrigin = `http://${new URL(chromium.browserWsUrl).host}`;
    const targets = await (await fetch(`${debugOrigin}/json/list`)).json();
    const pageTarget = targets.find((t) => t.type === "page") || targets[0];
    cdpClient = new CDPClient(pageTarget.webSocketDebuggerUrl);
    await cdpClient.send("Page.enable");
    await cdpClient.send("Runtime.enable");
    await cdpClient.send("Network.enable");
    for (const rb of runBinaries) {
      fs.mkdirSync(rb.outDir, { recursive: true });
      for (const fixture of FIXTURES) {
        const s = servers[`${rb.key}:${fixture}`];
        const specs = matrix.filter((c) => c.fixture === fixture);
        await captureRenderer({ cdp: cdpClient, binary: rb.label, base: s.base, token: s.token, specs, outDir: rb.outDir, log });
      }
      const captures = matrix.map((c) => ({ ...c, notes: notesFor(c, rb.label, compatibility) }));
      fs.writeFileSync(path.join(rb.outDir, "manifest.json"), serializeManifest(buildManifest({ refSha, headSha, seedTime: opts.seedTime, tickets: ticketPaths, compatibility: compatibility.filter((c) => c.binary === rb.label), captures })));
      log(`wrote ${path.join(rb.outDir, "manifest.json")}`);
    }
  } finally {
    if (cdpClient) cdpClient.close();
    for (const child of children) {
      if (child.exitCode === null && child.signalCode === null) child.kill("SIGTERM");
    }
    if (browser) fs.rmSync(browser.userDataDir, { recursive: true, force: true });
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}

// Compatibility delta for one renderer's capture: a failed reindex is recorded, never silently dropped.
function notesFor(capture, label, compatibility) {
  const bad = compatibility.filter((c) => c.binary === label && c.fixture === capture.fixture && c.reindex !== "ok");
  return bad.map((c) => `${c.binary} ${c.reindex}`).join("; ");
}

const USAGE = `Usage: node scripts/capture-parity-reference.mjs [options]
Options:
  --out DIR          Output directory for the d8cb34f reference set (default ${DEFAULT_OUT})
  --out-head DIR     Also capture HEAD renders and manifest into DIR (for local comparison; do not commit)
  --seed-time T      RFC 3339 seed timestamp (default ${DEFAULT_SEED_TIME})
  --ref REV          Reference revision to export with git archive (default ${REF_REV})
  --chromium PATH    Chromium binary (default: first found in /bin or /usr/bin)
  -h, --help         Show this help`;

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  let opts;
  try {
    opts = parseArgs(process.argv.slice(2));
  } catch (err) {
    console.error(`error: ${err.message}`);
    process.exit(2);
  }
  if (opts.help) {
    console.log(USAGE);
    process.exit(0);
  }
  main(opts).catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
