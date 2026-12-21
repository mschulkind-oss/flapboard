// Unit tests for scripts/visual-review-triptych.mjs. Run: node --test scripts/visual-review-triptych.test.mjs
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import {
  buildGallery,
  decodePng,
  encodePng,
  lockBaselines,
  partitionTargets,
  pngSize,
  sha256,
  SNAPSHOT_DIR_REL,
} from "./visual-review-triptych.mjs";

const REPO = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const lock = JSON.parse(
  fs.readFileSync(
    path.join(REPO, "frontend/e2e/visual-baselines.lock.json"),
    "utf8",
  ),
);
const manifest = JSON.parse(
  fs.readFileSync(
    path.join(REPO, "docs/audits/web-ui-parity-reference/manifest.json"),
    "utf8",
  ),
);
const refDir = path.join(REPO, "docs/audits/web-ui-parity-reference");
const HEAD = "deadbeef";

function tmpRepo() {
  return fs.mkdtempSync(path.join(os.tmpdir(), "vrt-"));
}

// Writes candidates + snapshot-path records for every target into a fake repo. Page targets that
// have an exact reference reuse the reference bytes (so the diff is exact); others get a 2x2 PNG.
function seedCandidates(root, { skip = null } = {}) {
  const candDir = path.join(root, "raw/candidates");
  const spDir = path.join(root, "raw/snapshot-paths");
  fs.mkdirSync(candDir, { recursive: true });
  fs.mkdirSync(spDir, { recursive: true });
  const { triptychs } = partitionTargets(lock, manifest);
  const refByName = new Map(triptychs.map((t) => [t.target.name, t.reference]));
  for (const t of lock.targets) {
    if (t.name === skip) continue;
    const ref = refByName.get(t.name);
    const bytes = ref
      ? fs.readFileSync(path.join(refDir, ref.file))
      : encodePng(
          2,
          2,
          Buffer.from([
            1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255,
          ]),
        );
    fs.writeFileSync(path.join(candDir, `${t.name}.png`), bytes);
    const snap = `${SNAPSHOT_DIR_REL}/${t.snapshot}`;
    fs.writeFileSync(
      path.join(spDir, `${t.name}.json`),
      JSON.stringify({ target: t.name, snapshot_path: snap }),
    );
  }
  return { candDir, spDir };
}

test("partition is exactly 14 demo 1440x900 page triptychs and 30 standalone cards", () => {
  const { triptychs, standalone } = partitionTargets(lock, manifest);
  assert.equal(lock.targets.length, 44);
  assert.equal(triptychs.length, 14);
  assert.equal(standalone.length, 30);
  for (const { target, reference } of triptychs) {
    assert.equal(target.kind, "page");
    assert.equal(target.viewport, "1440x900");
    assert.equal(reference.fixture, "demo");
  }
  // Region targets at 1440x900 must stay standalone even though a demo reference exists.
  const regionsInStandalone = standalone.filter(
    (s) => s.target.kind === "region",
  );
  assert.equal(regionsInStandalone.length, 14);
  for (const { context } of standalone) assert.ok(Array.isArray(context));
});

test("png codec round-trips and reads dimensions", () => {
  const rgba = Buffer.from([
    1, 2, 3, 255, 4, 5, 6, 0, 7, 8, 9, 128, 10, 11, 12, 255,
  ]);
  const png = encodePng(2, 2, rgba);
  assert.deepEqual(pngSize(png), { width: 2, height: 2 });
  assert.deepEqual(decodePng(png).data, rgba);
  const ref = fs.readFileSync(
    path.join(refDir, "demo-board-1440x900-dark.png"),
  );
  assert.deepEqual(pngSize(ref), { width: 1440, height: 900 });
  assert.equal(decodePng(ref).data.length, 1440 * 900 * 4);
});

test("gallery builds all sections and a review manifest for a complete review", () => {
  const root = tmpRepo();
  const { candDir, spDir } = seedCandidates(root);
  const out = path.join(root, "tmp/visual-review");
  const review = buildGallery({
    lock,
    manifest,
    candidatesDir: candDir,
    snapshotPathsDir: spDir,
    outDir: out,
    refDir,
    gitHead: HEAD,
    repoRoot: root,
  });
  assert.ok(fs.existsSync(path.join(out, "index.html")));
  const written = JSON.parse(
    fs.readFileSync(path.join(out, "review-manifest.json"), "utf8"),
  );
  assert.equal(written.git_head, HEAD);
  assert.equal(Object.keys(written.targets).length, 44);
  const first = lock.targets[0].name;
  assert.equal(
    written.targets[first].sha256,
    sha256(fs.readFileSync(path.join(out, "reviewed", `${first}.png`))),
  );
  assert.equal(Object.keys(review.targets).length, 44);
});

test("gallery fails on a missing target and writes no manifest", () => {
  const root = tmpRepo();
  const missing = lock.targets[5].name;
  const { candDir, spDir } = seedCandidates(root, { skip: missing });
  const out = path.join(root, "tmp/visual-review");
  assert.throws(
    () =>
      buildGallery({
        lock,
        manifest,
        candidatesDir: candDir,
        snapshotPathsDir: spDir,
        outDir: out,
        refDir,
        gitHead: HEAD,
        repoRoot: root,
      }),
    new RegExp(missing),
  );
  assert.equal(fs.existsSync(path.join(out, "review-manifest.json")), false);
  assert.equal(fs.existsSync(path.join(out, "index.html")), false);
});

function reviewedRoot() {
  const root = tmpRepo();
  const { candDir, spDir } = seedCandidates(root);
  const out = path.join(root, "tmp/visual-review");
  const review = buildGallery({
    lock,
    manifest,
    candidatesDir: candDir,
    snapshotPathsDir: spDir,
    outDir: out,
    refDir,
    gitHead: HEAD,
    repoRoot: root,
  });
  return { root, review, snapDir: path.join(root, SNAPSHOT_DIR_REL) };
}

function snapFiles(snapDir) {
  return fs.existsSync(snapDir) ? fs.readdirSync(snapDir) : [];
}

test("lock-baselines installs byte-identical reviewed PNGs when every check passes", () => {
  const { root, review, snapDir } = reviewedRoot();
  const installed = lockBaselines({
    lock,
    reviewManifest: review,
    currentHead: HEAD,
    repoRoot: root,
  });
  assert.equal(installed.length, 44);
  assert.equal(snapFiles(snapDir).length, 44);
  for (const t of lock.targets) {
    const want = fs.readFileSync(
      path.join(root, review.targets[t.name].reviewed_path),
    );
    assert.ok(fs.readFileSync(path.join(snapDir, t.snapshot)).equals(want));
  }
});

test("lock-baselines fails closed on git_head drift without writing", () => {
  const { root, review, snapDir } = reviewedRoot();
  assert.throws(
    () =>
      lockBaselines({
        lock,
        reviewManifest: review,
        currentHead: "other",
        repoRoot: root,
      }),
    /git_head drift/,
  );
  assert.equal(snapFiles(snapDir).length, 0);
});

test("lock-baselines fails closed on a missing target without writing", () => {
  const { root, review, snapDir } = reviewedRoot();
  delete review.targets[lock.targets[10].name];
  assert.throws(
    () =>
      lockBaselines({
        lock,
        reviewManifest: review,
        currentHead: HEAD,
        repoRoot: root,
      }),
    /missing from review manifest/,
  );
  assert.equal(snapFiles(snapDir).length, 0);
});

test("lock-baselines rejects path traversal without writing", () => {
  const { root, review, snapDir } = reviewedRoot();
  review.targets[lock.targets[0].name].snapshot_path =
    `${SNAPSHOT_DIR_REL}/../../../escape.png`;
  assert.throws(
    () =>
      lockBaselines({
        lock,
        reviewManifest: review,
        currentHead: HEAD,
        repoRoot: root,
      }),
    /escapes snapshot directory/,
  );
  assert.equal(snapFiles(snapDir).length, 0);
  assert.equal(fs.existsSync(path.join(root, "frontend/escape.png")), false);
});

test("lock-baselines fails on a single-byte sha256 mismatch without writing", () => {
  const { root, review, snapDir } = reviewedRoot();
  const t = lock.targets[20];
  const file = path.join(root, review.targets[t.name].reviewed_path);
  const bytes = fs.readFileSync(file);
  bytes[bytes.length - 1] ^= 1;
  fs.writeFileSync(file, bytes);
  assert.throws(
    () =>
      lockBaselines({
        lock,
        reviewManifest: review,
        currentHead: HEAD,
        repoRoot: root,
      }),
    /sha256 mismatch/,
  );
  assert.equal(snapFiles(snapDir).length, 0);
});
