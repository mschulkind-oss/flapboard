import { test } from "node:test";
import assert from "node:assert/strict";
import {
  parseArgs,
  demoRoutes,
  buildCaptureMatrix,
  pickTicketPath,
  seedArgs,
  reindexArgs,
  serveArgs,
  runConfigYaml,
  buildManifest,
  serializeManifest,
  compatibilityNote,
  DEFAULT_SEED_TIME,
  DEFAULT_OUT,
  REF_REV,
  STRESS_VIEWPORTS,
  DEMO_VIEWPORTS,
} from "./capture-parity-reference.mjs";

const baseOpts = ["--chromium", "/bin/true"];

test("parseArgs applies defaults", () => {
  const o = parseArgs(baseOpts);
  assert.equal(o.out, DEFAULT_OUT);
  assert.equal(o.outHead, "");
  assert.equal(o.seedTime, DEFAULT_SEED_TIME);
  assert.equal(o.ref, REF_REV);
  assert.equal(o.help, false);
});

test("parseArgs reads every flag", () => {
  const o = parseArgs(["--out", "/tmp/a", "--out-head", "/tmp/b", "--seed-time", "2026-01-02T03:04:05Z", "--ref", "abc123", "--chromium", "/x/chromium"]);
  assert.equal(o.out, "/tmp/a");
  assert.equal(o.outHead, "/tmp/b");
  assert.equal(o.seedTime, "2026-01-02T03:04:05Z");
  assert.equal(o.ref, "abc123");
  assert.equal(o.chromium, "/x/chromium");
});

test("parseArgs accepts --help", () => {
  assert.equal(parseArgs(["--help"]).help, true);
  assert.equal(parseArgs(["-h"]).help, true);
});

test("parseArgs rejects a flag with no value", () => {
  assert.throws(() => parseArgs(["--out"]), /--out requires a value/);
  assert.throws(() => parseArgs(["--out", "--out-head", "x"]), /--out requires a value/);
});

test("parseArgs rejects unknown arguments", () => {
  assert.throws(() => parseArgs(["--bogus"]), /unknown argument: --bogus/);
});

test("parseArgs rejects a non-RFC3339 seed time", () => {
  assert.throws(() => parseArgs(["--seed-time", "yesterday"]), /RFC 3339/);
  assert.throws(() => parseArgs(["--seed-time", "2026-13-40T00:00:00Z"]), /RFC 3339/);
  assert.doesNotThrow(() => parseArgs(["--seed-time", "2026-12-20T12:00:00+01:00"]));
});

test("parseArgs rejects refs that look like flags or shell metacharacters", () => {
  assert.throws(() => parseArgs(["--ref", "-evil"]), /plain git revision/);
  assert.throws(() => parseArgs(["--ref", "a;rm"]), /plain git revision/);
});

test("demoRoutes lists the seven demo routes in order", () => {
  const routes = demoRoutes("/tickets/ACME-1-x");
  assert.deepEqual(routes.map((r) => r.key), ["board", "ticket", "sidings", "surveys", "outbox", "roadmap", "feedback"]);
  assert.equal(routes[1].path, "/tickets/ACME-1-x");
  assert.equal(routes[0].path, "/");
});

test("buildCaptureMatrix produces 20 captures: demo 7 and stress 3 viewports, each dark and light", () => {
  const matrix = buildCaptureMatrix("/tickets/ACME-1-x");
  assert.equal(matrix.length, 20);
  assert.equal(matrix.filter((c) => c.fixture === "demo").length, 14);
  assert.equal(matrix.filter((c) => c.fixture === "stress").length, 6);
  assert.equal(new Set(matrix.map((c) => c.file)).size, 20, "file names are unique");
  for (const c of matrix.filter((x) => x.fixture === "demo")) assert.equal(c.viewport, DEMO_VIEWPORTS[0].name);
  const stressVps = new Set(matrix.filter((c) => c.fixture === "stress").map((c) => c.viewport));
  assert.deepEqual([...stressVps].sort(), STRESS_VIEWPORTS.map((v) => v.name).sort());
});

test("buildCaptureMatrix names files fixture-route-viewport-theme.png", () => {
  const matrix = buildCaptureMatrix("/tickets/ACME-1-x");
  const feedback = matrix.find((c) => c.route === "feedback" && c.theme === "dark");
  assert.equal(feedback.file, "demo-feedback-1440x900-dark.png");
  const mobile = matrix.find((c) => c.fixture === "stress" && c.viewport === "390x844" && c.theme === "light");
  assert.equal(mobile.file, "stress-board-390x844-light.png");
  assert.equal(mobile.width, 390);
  assert.equal(mobile.height, 844);
});

test("pickTicketPath uses the first board ticket", () => {
  assert.equal(pickTicketPath({ Tickets: [{ DisplayID: "ACME-1-a" }, { DisplayID: "ACME-2-b" }] }), "/tickets/ACME-1-a");
});

test("pickTicketPath fails without a ticket", () => {
  assert.throws(() => pickTicketPath({ Tickets: [] }), /no tickets/);
  assert.throws(() => pickTicketPath({}), /no tickets/);
});

test("seed, reindex and serve argv are built as the CLI expects", () => {
  assert.deepEqual(seedArgs("/c/config.yaml", "stress", "2026-12-20T12:00:00Z"), [
    "seed-demo", "--config", "/c/config.yaml", "--init-if-missing", "--profile", "stress", "--at", "2026-12-20T12:00:00Z",
  ]);
  assert.deepEqual(reindexArgs("/c/config.yaml"), ["reindex", "--config", "/c/config.yaml"]);
  assert.deepEqual(serveArgs("/c/config.yaml", "127.0.0.1:9"), ["serve", "--config", "/c/config.yaml", "--bind", "127.0.0.1:9", "--read-only"]);
});

test("runConfigYaml isolates store, db and token per run", () => {
  const y = runConfigYaml({ bind: "127.0.0.1:9", storeDir: "/r/store", dbPath: "/r/flapboard.db" });
  assert.match(y, /^bind_addr: 127\.0\.0\.1:9$/m);
  assert.match(y, /^store_dir: \/r\/store$/m);
  assert.match(y, /^db_path: \/r\/flapboard\.db$/m);
  assert.match(y, /file: token/);
});

test("compatibilityNote records ok and failures", () => {
  assert.deepEqual(compatibilityNote("d8cb34f", "demo", null), { binary: "d8cb34f", fixture: "demo", reindex: "ok" });
  assert.equal(compatibilityNote("HEAD", "stress", "boom").reindex, "failed: boom");
});

test("buildManifest and serializeManifest are stable and ordered", () => {
  const captures = buildCaptureMatrix("/tickets/ACME-1-x").slice(0, 2);
  const manifest = buildManifest({
    refSha: "a".repeat(40),
    headSha: "b".repeat(40),
    seedTime: DEFAULT_SEED_TIME,
    tickets: { demo: "/tickets/ACME-1-x", stress: "/tickets/CIND-6-y" },
    compatibility: [compatibilityNote("d8cb34f", "demo", null)],
    captures,
  });
  assert.equal(manifest.ref_sha, "a".repeat(40));
  assert.equal(manifest.head_sha, "b".repeat(40));
  assert.equal(manifest.seed_time, DEFAULT_SEED_TIME);
  assert.equal(manifest.captures.length, 2);
  assert.deepEqual(Object.keys(manifest.captures[0]), ["fixture", "route", "viewport", "theme", "file", "width", "height", "notes"]);
  const text = serializeManifest(manifest);
  assert.ok(text.endsWith("\n"));
  assert.equal(text, serializeManifest(JSON.parse(text)), "round-trips byte-identically");
  assert.doesNotMatch(text, /generated|timestamp|T\d{2}:\d{2}:\d{2}\.\d+Z/, "no run-time-dependent fields");
});
