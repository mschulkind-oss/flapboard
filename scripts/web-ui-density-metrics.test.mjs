import { test } from "node:test";
import assert from "node:assert/strict";
import { buildRoutes, pickTicketPath, discoverRoutes, createReadinessTracker, compareToBaseline, summarize, ROUTE_KEYS, withDeadline, waitReady, formatProbeError } from "./web-ui-density-metrics.mjs";

const board = (ids) => ({ Tickets: ids.map((id) => ({ DisplayID: id })) });

test("discovery returns seven routes from a board JSON with a ticket", () => {
  const ticket = pickTicketPath(board(["ACME-1-webhook"]), null);
  assert.equal(ticket, "/tickets/ACME-1-webhook");
  const routes = buildRoutes(ticket);
  assert.equal(routes.length, 7);
  assert.deepEqual(routes.map((r) => r.key), ROUTE_KEYS);
  assert.equal(routes[1].path, "/tickets/ACME-1-webhook");
});

test("discovery refuses a board without a ticket and names the seed fix", () => {
  assert.throws(() => pickTicketPath(board([]), null), /seed-demo/);
  assert.throws(() => pickTicketPath({ Tickets: null }, { routes: ["/"] }), /seed-demo/);
});

test("with a baseline report, discovery uses the baseline's ticket path", () => {
  const baseline = { routes: ["/", "/tickets/OLD-9-x", "/sidings"] };
  assert.equal(pickTicketPath(board(["NEW-1"]), baseline), "/tickets/OLD-9-x");
  assert.equal(pickTicketPath(null, baseline), "/tickets/OLD-9-x");
});

test("discoverRoutes skips the board fetch when the baseline names a ticket", async () => {
  const realFetch = globalThis.fetch;
  globalThis.fetch = async () => {
    throw new Error("board must not be fetched");
  };
  try {
    const routes = await discoverRoutes("http://x", "", { routes: ["/", "/tickets/OLD-9-x"] });
    assert.equal(routes[1].path, "/tickets/OLD-9-x");
  } finally {
    globalThis.fetch = realFetch;
  }
});

const ev = (method, params) => ({ method, params });
const sent = (id, url, loaderId = "L1", method = "GET") => ev("Network.requestWillBeSent", { requestId: id, loaderId, request: { url, method, headers: {} } });
const resp = (id, status) => ev("Network.responseReceived", { requestId: id, response: { status } });
const fin = (id) => ev("Network.loadingFinished", { requestId: id });

function trackerWith(events, loader = "L1") {
  const t = createReadinessTracker();
  t.setLoader(loader);
  for (const e of events) t.record(e.method, e.params);
  return t;
}

test("readiness is not ready with no /v1/ui/ request", () => {
  const t = trackerWith([sent("a", "http://h/static/app.js")]);
  assert.equal(t.status().ready, false);
  assert.equal(t.status().seen, 0);
});

test("readiness is not ready while a /v1/ui/ request is pending", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board"), resp("a", 200)]);
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.pending.length, 1);
  assert.equal(st.pending[0].url, "http://h/v1/ui/board");
});

test("readiness is ready once every /v1/ui/ request finished and one is 200", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board?project=x"), sent("b", "http://h/v1/ui/tickets/T-1"), resp("a", 200), resp("b", 200), fin("a"), fin("b")]);
  assert.equal(t.status().ready, true);
  assert.equal(t.status().seen, 2);
});

test("readiness reports a failure for a non-200 /v1/ui/ response", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/roadmap"), resp("a", 500), fin("a")]);
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.failures.length, 1);
  assert.equal(st.failures[0].url, "http://h/v1/ui/roadmap");
  assert.equal(st.failures[0].status, 500);
});

test("readiness reports a failure for a failed load that was not canceled", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/feedback"), ev("Network.loadingFailed", { requestId: "a", errorText: "net::ERR_CONNECTION_RESET" })]);
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.failures[0].error, "net::ERR_CONNECTION_RESET");
});

test("a canceled load ends the request without failing it", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board"), resp("b", 200), sent("b", "http://h/v1/ui/board?x"), resp("b", 200), fin("b"), ev("Network.loadingFailed", { requestId: "a", canceled: true, errorText: "net::ERR_ABORTED" })]);
  const st = t.status();
  assert.equal(st.failures.length, 0);
  assert.equal(st.pending.length, 0);
  assert.equal(st.ready, true);
});

test("a canceled request that received 200 does not count as a success", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board"), resp("a", 200), ev("Network.loadingFailed", { requestId: "a", canceled: true, errorText: "net::ERR_ABORTED" })]);
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.failures.length, 0);
  assert.equal(st.pending.length, 0);
});

test("a canceled non-200 response still fails the check and names its URL and status", () => {
  const t = trackerWith([
    sent("a", "http://h/v1/ui/board"),
    resp("a", 200),
    fin("a"),
    sent("b", "http://h/v1/ui/tickets/T-1"),
    resp("b", 503),
    ev("Network.loadingFailed", { requestId: "b", canceled: true, errorText: "net::ERR_ABORTED" }),
  ]);
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.failures.length, 1);
  assert.equal(st.failures[0].url, "http://h/v1/ui/tickets/T-1");
  assert.equal(st.failures[0].status, 503);
});

test("readiness can change during the frame wait: a request started after ready is pending", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board"), resp("a", 200), fin("a")]);
  assert.equal(t.status().ready, true);
  t.record("Network.requestWillBeSent", { requestId: "b", loaderId: "L1", request: { url: "http://h/v1/ui/feedback", method: "GET", headers: {} } });
  const st = t.status();
  assert.equal(st.ready, false);
  assert.equal(st.pending.length, 1);
});

test("readiness can change during the frame wait: a tracked request fails after ready", () => {
  const t = trackerWith([sent("a", "http://h/v1/ui/board"), resp("a", 200), fin("a")]);
  assert.equal(t.status().ready, true);
  t.record("Network.loadingFailed", { requestId: "a", errorText: "net::ERR_CONNECTION_RESET" });
  assert.equal(t.status().ready, false);
  assert.equal(t.status().failures.length, 1);
});

test("requests carrying another loaderId are ignored, even when pending", () => {
  const t = trackerWith([sent("old", "http://h/v1/ui/board", "OLD"), sent("new", "http://h/v1/ui/board", "L1"), resp("new", 200), fin("new")], "L1");
  const st = t.status();
  assert.equal(st.seen, 1);
  assert.equal(st.pending.length, 0);
  assert.equal(st.ready, true);
});

test("non-GET and non-/v1/ui/ requests are not tracked", () => {
  const t = trackerWith([sent("p", "http://h/v1/ui/board", "L1", "POST"), sent("q", "http://h/static/x.js")]);
  assert.equal(t.status().seen, 0);
});

const base = { visible_rows_above_fold: 5, median_row_height_px: 73.4, main_gutter_pct: 3.5, total_primary_rows: 9 };

test("comparison passes on equal values", () => {
  assert.deepEqual(compareToBaseline({ ...base }, base), []);
});

test("comparison fails on fewer visible rows", () => {
  const reasons = compareToBaseline({ ...base, visible_rows_above_fold: 4 }, base);
  assert.equal(reasons.length, 1);
  assert.match(reasons[0], /visible_rows_above_fold/);
});

test("comparison fails on taller median rows", () => {
  const reasons = compareToBaseline({ ...base, median_row_height_px: 80 }, base);
  assert.match(reasons[0], /median_row_height_px/);
});

test("comparison fails on a wider main gutter", () => {
  const reasons = compareToBaseline({ ...base, main_gutter_pct: 9 }, base);
  assert.match(reasons[0], /main_gutter_pct/);
});

test("comparison skips a null baseline and fails a null new value", () => {
  assert.deepEqual(compareToBaseline({ ...base }, { ...base, main_gutter_pct: null }), []);
  assert.equal(compareToBaseline({ ...base, visible_rows_above_fold: null }, base).length, 1);
});

test("a zero-row baseline gates main gutter only", () => {
  const zero = { ...base, total_primary_rows: 0, visible_rows_above_fold: 0, median_row_height_px: 0 };
  assert.deepEqual(compareToBaseline({ ...base, total_primary_rows: 4, median_row_height_px: 120 }, zero), []);
  const reasons = compareToBaseline({ ...base, total_primary_rows: 0, main_gutter_pct: 9 }, zero);
  assert.equal(reasons.length, 1);
  assert.match(reasons[0], /main_gutter_pct/);
});

test("a baseline with rows fails a new run that finds no primary rows", () => {
  const reasons = compareToBaseline({ ...base, total_primary_rows: 0, median_row_height_px: 0, visible_rows_above_fold: 0 }, base);
  assert.ok(reasons.some((r) => r.includes("no primary rows")));
});

const routes = ROUTE_KEYS.map((k) => ({ key: k, path: `/${k}` }));
const viewports = [{ name: "1280x800" }, { name: "390x844" }];
const themes = ["dark", "light"];

function rowsFor(over = {}) {
  const out = [];
  for (const r of routes) for (const v of viewports) for (const t of themes) {
    out.push({ route: r.key, path: r.path, viewport_name: v.name, requested_theme: t, theme: t, overflow_px: 0, ...base, ...over });
  }
  return out;
}

test("summary passes a full clean run of routes x viewports x themes", () => {
  const s = summarize({ results: rowsFor(), routes, viewports, themes });
  assert.equal(s.ok, true);
  assert.equal(s.total, 28);
  assert.equal(s.passed, 28);
});

test("summary fails on a short result count", () => {
  const s = summarize({ results: rowsFor().slice(1), routes, viewports, themes });
  assert.equal(s.ok, false);
  assert.ok(s.failures.some((f) => f.id === "count"));
});

test("summary fails on any overflow and names the culprit", () => {
  const results = rowsFor();
  results[3] = { ...results[3], overflow_px: 12, overflow_culprit: "table.dense-table." };
  const s = summarize({ results, routes, viewports, themes });
  assert.equal(s.ok, false);
  assert.equal(s.passed, 27);
  assert.match(s.failures[0].reason, /overflow 12px \(culprit table/);
});

test("summary fails on a theme mismatch", () => {
  const results = rowsFor();
  results[0] = { ...results[0], theme: "light", theme_mismatch: true };
  const s = summarize({ results, routes, viewports, themes });
  assert.equal(s.ok, false);
  assert.match(s.failures[0].reason, /theme mismatch/);
});

test("summary fails on a readiness error row", () => {
  const results = rowsFor();
  results[5] = { route: results[5].route, viewport_name: results[5].viewport_name, requested_theme: results[5].requested_theme, error: "not ready" };
  assert.equal(summarize({ results, routes, viewports, themes }).ok, false);
});

test("summary with --fail-on-regression fails on a regression and a missing baseline key", () => {
  const baselineRows = new Map();
  for (const row of rowsFor()) baselineRows.set(`${row.route}|${row.viewport_name}|${row.requested_theme}`, row);
  const s = summarize({ results: rowsFor({ visible_rows_above_fold: 1 }), routes, viewports, themes, baselineRows, failOnRegression: true });
  assert.equal(s.ok, false);
  assert.ok(s.failures.some((f) => f.reason.startsWith("regression")));
  const s2 = summarize({ results: rowsFor().slice(1), routes, viewports, themes, baselineRows, failOnRegression: true });
  assert.ok(s2.failures.some((f) => f.reason.includes("no new row")));
});

test("summary ignores baseline regressions without --fail-on-regression", () => {
  const baselineRows = new Map();
  for (const row of rowsFor()) baselineRows.set(`${row.route}|${row.viewport_name}|${row.requested_theme}`, row);
  assert.equal(summarize({ results: rowsFor({ visible_rows_above_fold: 1 }), routes, viewports, themes, baselineRows, failOnRegression: false }).ok, true);
});

const SUM_ROUTES = [{ key: "board" }, { key: "sidings" }];
const SUM_VIEWPORTS = [{ name: "1280x800" }];
const SUM_THEMES = ["dark", "light"];
const cleanRow = (route, theme) => ({ route, viewport_name: "1280x800", requested_theme: theme, theme, theme_mismatch: false, overflow_px: 0 });

test("summary of an empty run reports 0 passed and names every missing combination", () => {
  const s = summarize({ results: [], routes: SUM_ROUTES, viewports: SUM_VIEWPORTS, themes: SUM_THEMES });
  assert.equal(s.passed, 0);
  assert.equal(s.total, 4);
  assert.equal(s.ok, false);
  assert.equal(s.missing.length, 4);
  assert.ok(s.failures.some((f) => f.id === "board 1280x800 dark" && /missing/.test(f.reason)));
});

test("summary names a missing combination even when a duplicate keeps the count equal", () => {
  const results = [cleanRow("board", "dark"), cleanRow("board", "dark"), cleanRow("sidings", "dark"), cleanRow("sidings", "light")];
  const s = summarize({ results, routes: SUM_ROUTES, viewports: SUM_VIEWPORTS, themes: SUM_THEMES });
  assert.equal(s.ok, false);
  assert.deepEqual(s.missing, ["board 1280x800 light"]);
  assert.ok(s.failures.some((f) => f.id === "board 1280x800 dark" && /duplicate/.test(f.reason)));
  assert.equal(s.passed, 2);
});

test("summary of a clean run counts every combination as passed", () => {
  const results = [cleanRow("board", "dark"), cleanRow("board", "light"), cleanRow("sidings", "dark"), cleanRow("sidings", "light")];
  const s = summarize({ results, routes: SUM_ROUTES, viewports: SUM_VIEWPORTS, themes: SUM_THEMES });
  assert.equal(s.ok, true);
  assert.equal(s.passed, 4);
});

test("withDeadline rejects with a named timeout when a command never answers", async () => {
  await assert.rejects(withDeadline(new Promise(() => {}), 20, "two animation frames"), /two animation frames did not answer within 20ms/);
});

test("withDeadline passes through an answer that arrives in time", async () => {
  assert.equal(await withDeadline(Promise.resolve(7), 1000, "probe"), 7);
});

test("waitReady names the URL, status and body of a /v1/ui/ failure that arrives during the DOM check", async () => {
  const tracker = createReadinessTracker();
  tracker.setLoader("L1");
  tracker.record("Network.requestWillBeSent", { loaderId: "L1", requestId: "r1", request: { method: "GET", url: "http://x/v1/ui/board", headers: { Authorization: "Bearer s" } } });
  tracker.record("Network.responseReceived", { requestId: "r1", response: { status: 200 } });
  tracker.record("Network.loadingFinished", { requestId: "r1" });
  let injected = false;
  const pageClient = {
    async send(method, params) {
      if (method === "Runtime.evaluate" && params.expression.includes("aria-busy")) {
        if (!injected) {
          injected = true;
          tracker.record("Network.requestWillBeSent", { loaderId: "L1", requestId: "r2", request: { method: "GET", url: "http://x/v1/ui/board?late=1", headers: {} } });
          tracker.record("Network.responseReceived", { requestId: "r2", response: { status: 500 } });
          tracker.record("Network.loadingFinished", { requestId: "r2" });
        }
        return { result: { value: { busy: 0, hasThemeEl: true } } };
      }
      if (method === "Runtime.evaluate") return { result: {} };
      if (method === "Network.getResponseBody") return { body: "boom" };
      throw new Error(`unexpected ${method}`);
    },
  };
  const r = await waitReady(pageClient, tracker, "http://x/board", {});
  assert.equal(r.ok, false);
  assert.match(r.reason, /request failed/);
  assert.match(r.reason, /http:\/\/x\/v1\/ui\/board\?late=1 status 500/);
  assert.match(r.reason, /body "boom"/);
});

test("waitReady is ready when the DOM stays idle and the only request finished with 200", async () => {
  const tracker = createReadinessTracker();
  tracker.setLoader("L1");
  tracker.record("Network.requestWillBeSent", { loaderId: "L1", requestId: "r1", request: { method: "GET", url: "http://x/v1/ui/board", headers: {} } });
  tracker.record("Network.responseReceived", { requestId: "r1", response: { status: 200 } });
  tracker.record("Network.loadingFinished", { requestId: "r1" });
  const pageClient = {
    async send(method, params) {
      if (method === "Runtime.evaluate" && params.expression.includes("aria-busy")) return { result: { value: { busy: 0, hasThemeEl: true } } };
      return { result: {} };
    },
  };
  const r = await waitReady(pageClient, tracker, "http://x/board", {});
  assert.equal(r.ok, true);
});

test("readiness fails when a /v1/ui/ request redirects (302) and reuses requestId for a 200 target", () => {
  const tracker = createReadinessTracker();
  tracker.setLoader("L1");
  tracker.record("Network.requestWillBeSent", {
    loaderId: "L1",
    requestId: "r1",
    request: { method: "GET", url: "http://x/v1/ui/board", headers: {} },
  });
  tracker.record("Network.requestWillBeSent", {
    loaderId: "L1",
    requestId: "r1",
    redirectResponse: { url: "http://x/v1/ui/board", status: 302 },
    request: { method: "GET", url: "http://x/v1/ui/board?canonical=1", headers: {} },
  });
  tracker.record("Network.responseReceived", { requestId: "r1", response: { status: 200 } });
  tracker.record("Network.loadingFinished", { requestId: "r1" });
  const st = tracker.status();
  assert.equal(st.ready, false);
  assert.equal(st.failures.length, 1);
  assert.equal(st.failures[0].url, "http://x/v1/ui/board");
  assert.equal(st.failures[0].status, 302);
});

test("formatProbeError attaches failed /v1/ui/ request diagnostics when the probe times out", async () => {
  const tracker = createReadinessTracker();
  tracker.setLoader("L1");
  tracker.record("Network.requestWillBeSent", {
    loaderId: "L1",
    requestId: "r1",
    request: { method: "GET", url: "http://x/v1/ui/board", headers: { Authorization: "Bearer secret" } },
  });
  tracker.record("Network.responseReceived", { requestId: "r1", response: { status: 503 } });
  tracker.record("Network.loadingFinished", { requestId: "r1" });
  const pageClient = {
    async send(method) {
      if (method === "Network.getResponseBody") return { body: "backend unavailable" };
      throw new Error(`unexpected ${method}`);
    },
  };
  const msg = await formatProbeError("board desktop-1440 dark", new Error("page probe did not answer within 10000ms"), pageClient, tracker, {});
  assert.match(msg, /page probe did not answer within 10000ms/);
  assert.match(msg, /http:\/\/x\/v1\/ui\/board status 503/);
  assert.match(msg, /body "backend unavailable"/);
  assert.doesNotMatch(msg, /secret/);
});

test("formatProbeError attaches pending /v1/ui/ request diagnostics when the probe times out", async () => {
  const tracker = createReadinessTracker();
  tracker.setLoader("L1");
  tracker.record("Network.requestWillBeSent", {
    loaderId: "L1",
    requestId: "r1",
    request: { method: "GET", url: "http://127.0.0.1:1/v1/ui/board", headers: {} },
  });
  const pageClient = { async send() { throw new Error("not called"); } };
  const msg = await formatProbeError("board desktop-1440 dark", new Error("page probe did not answer within 10000ms"), pageClient, tracker, {});
  assert.match(msg, /page probe did not answer within 10000ms/);
  assert.match(msg, /pending:/);
  assert.match(msg, /http:\/\/127\.0\.0\.1:1\/v1\/ui\/board/);
});
