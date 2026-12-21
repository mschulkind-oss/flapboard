#!/usr/bin/env node
// Visual-review gallery and atomic reviewed-baseline installer for the Playwright visual baselines.
//
// Gallery mode (default; `just visual-review`):
//   node scripts/visual-review-triptych.mjs --candidates <dir> --snapshot-paths <dir> \
//     --lock <lock.json> --manifest <reference manifest.json> --out <dir>
// Lock mode (`just e2e-lock-baselines`):
//   node scripts/visual-review-triptych.mjs --lock-baselines --review-manifest <file> --lock <lock.json>
//
// Never writes committed baselines in gallery mode. Lock mode installs only after every reviewed
// PNG passes SHA-256 verification in memory.

import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { deflateSync, inflateSync } from "node:zlib";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
export const REPO_ROOT = path.resolve(SCRIPT_DIR, "..");
export const SNAPSHOT_DIR_REL =
  "frontend/e2e/visual-baselines.spec.ts-snapshots";

// ---------------------------------------------------------------- minimal PNG codec

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const td = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(td));
  return Buffer.concat([len, td, crc]);
}

/** Parses width/height from a PNG IHDR without decoding pixels. */
export function pngSize(buf) {
  const sig = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  if (buf.length < 24 || !buf.subarray(0, 8).equals(sig))
    throw new Error("not a PNG");
  return { width: buf.readUInt32BE(16), height: buf.readUInt32BE(20) };
}

/** Decodes an 8-bit non-interlaced RGB or RGBA PNG to { width, height, data: RGBA Buffer }. */
export function decodePng(buf) {
  const { width, height } = pngSize(buf);
  let off = 8;
  let colorType = -1;
  let interlace = -1;
  const idat = [];
  while (off < buf.length) {
    const len = buf.readUInt32BE(off);
    const type = buf.subarray(off + 4, off + 8).toString("ascii");
    const data = buf.subarray(off + 8, off + 8 + len);
    if (type === "IHDR") {
      if (data[8] !== 8)
        throw new Error(`unsupported PNG bit depth ${data[8]}`);
      colorType = data[9];
      interlace = data[12];
    } else if (type === "IDAT") idat.push(data);
    off += 12 + len;
  }
  if (interlace !== 0) throw new Error("interlaced PNG unsupported");
  const channels = colorType === 6 ? 4 : colorType === 2 ? 3 : 0;
  if (!channels) throw new Error(`unsupported PNG color type ${colorType}`);
  const raw = inflateSync(Buffer.concat(idat));
  const stride = width * channels;
  const out = Buffer.alloc(width * height * 4);
  let prev = Buffer.alloc(stride);
  for (let y = 0; y < height; y++) {
    const filter = raw[y * (stride + 1)];
    const line = Buffer.from(
      raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1)),
    );
    for (let i = 0; i < stride; i++) {
      const a = i >= channels ? line[i - channels] : 0;
      const b = prev[i];
      const c = i >= channels ? prev[i - channels] : 0;
      let pred = 0;
      if (filter === 1) pred = a;
      else if (filter === 2) pred = b;
      else if (filter === 3) pred = (a + b) >> 1;
      else if (filter === 4) {
        const p = a + b - c;
        const pa = Math.abs(p - a);
        const pb = Math.abs(p - b);
        const pc = Math.abs(p - c);
        pred = pa <= pb && pa <= pc ? a : pb <= pc ? b : c;
      } else if (filter !== 0) throw new Error(`bad PNG filter ${filter}`);
      line[i] = (line[i] + pred) & 0xff;
    }
    for (let x = 0; x < width; x++) {
      const o = (y * width + x) * 4;
      out[o] = line[x * channels];
      out[o + 1] = line[x * channels + 1];
      out[o + 2] = line[x * channels + 2];
      out[o + 3] = channels === 4 ? line[x * channels + 3] : 255;
    }
    prev = line;
  }
  return { width, height, data: out };
}

/** Encodes RGBA pixels as an 8-bit RGBA PNG. */
export function encodePng(width, height, rgba) {
  const stride = width * 4;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    raw[y * (stride + 1)] = 0;
    rgba.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

/** Pixel diff of two equally sized decoded images: differing pixels red, the rest faded grayscale. */
export function diffImages(a, b) {
  if (a.width !== b.width || a.height !== b.height) {
    throw new Error(
      `dimension mismatch ${a.width}x${a.height} vs ${b.width}x${b.height}`,
    );
  }
  const out = Buffer.alloc(a.data.length);
  let changed = 0;
  for (let i = 0; i < a.data.length; i += 4) {
    const same =
      a.data[i] === b.data[i] &&
      a.data[i + 1] === b.data[i + 1] &&
      a.data[i + 2] === b.data[i + 2] &&
      a.data[i + 3] === b.data[i + 3];
    if (same) {
      const g = Math.round(
        (a.data[i] + a.data[i + 1] + a.data[i + 2]) / 3 / 2 + 127,
      );
      out[i] = g;
      out[i + 1] = g;
      out[i + 2] = g;
      out[i + 3] = 255;
    } else {
      changed++;
      out[i] = 255;
      out[i + 1] = 0;
      out[i + 2] = 0;
      out[i + 3] = 255;
    }
  }
  return {
    png: encodePng(a.width, a.height, out),
    changedPixels: changed,
    totalPixels: a.width * a.height,
  };
}

export const sha256 = (buf) => createHash("sha256").update(buf).digest("hex");

// ---------------------------------------------------------------- pure planning

/** Exact demo reference for a page target, or null. */
export function findExactReference(target, manifest) {
  if (target.kind !== "page") return null;
  return (
    manifest.captures.find(
      (c) =>
        c.fixture === "demo" &&
        c.route === target.route &&
        c.viewport === target.viewport &&
        c.theme === target.theme,
    ) ?? null
  );
}

/** Partitions lock targets into 14-style triptych targets and 30-style standalone candidate cards. */
export function partitionTargets(lock, manifest) {
  const triptychs = [];
  const standalone = [];
  for (const target of lock.targets) {
    const ref = findExactReference(target, manifest);
    if (ref) triptychs.push({ target, reference: ref });
    else
      standalone.push({ target, context: contextReferences(target, manifest) });
  }
  return { triptychs, standalone };
}

/** Related d8cb34f captures for the same route and theme at another viewport or fixture (never diffed). */
export function contextReferences(target, manifest) {
  return manifest.captures.filter(
    (c) =>
      c.route === target.route &&
      c.theme === target.theme &&
      !(c.fixture === "demo" && c.viewport === target.viewport),
  );
}

// ---------------------------------------------------------------- gallery mode

function readJson(file, what) {
  let text;
  try {
    text = fs.readFileSync(file, "utf8");
  } catch (err) {
    throw new Error(`${what} missing: ${file} (${err.code ?? err.message})`);
  }
  try {
    return JSON.parse(text);
  } catch (err) {
    throw new Error(`${what} malformed: ${file}: ${err.message}`);
  }
}

function assertLock(lock) {
  if (!lock || !Array.isArray(lock.targets) || lock.targets.length !== 44) {
    throw new Error("lock must enumerate exactly 44 targets");
  }
}

const esc = (s) =>
  String(s).replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

/**
 * Builds the gallery under `out`. Throws before writing anything when a target's candidate PNG or
 * snapshot path is missing.
 */
export function buildGallery({
  lock,
  manifest,
  candidatesDir,
  snapshotPathsDir,
  outDir,
  refDir,
  gitHead,
  repoRoot = REPO_ROOT,
}) {
  assertLock(lock);
  const missing = [];
  const entries = [];
  for (const target of lock.targets) {
    const cand = path.join(candidatesDir, `${target.name}.png`);
    const spj = path.join(snapshotPathsDir, `${target.name}.json`);
    if (!fs.existsSync(cand)) missing.push(`candidate ${target.name}`);
    if (!fs.existsSync(spj)) {
      missing.push(`snapshot path ${target.name}`);
      continue;
    }
    const snapshotPath = readJson(
      spj,
      `snapshot path for ${target.name}`,
    ).snapshot_path;
    if (typeof snapshotPath !== "string" || !snapshotPath)
      missing.push(`snapshot path ${target.name}`);
    entries.push({ target, cand, snapshotPath });
  }
  if (missing.length)
    throw new Error(`review incomplete, missing: ${missing.join(", ")}`);

  const { triptychs, standalone } = partitionTargets(lock, manifest);
  const reviewedDir = path.join(outDir, "reviewed");
  const diffDir = path.join(outDir, "diff");
  const refOutDir = path.join(outDir, "reference");
  for (const d of [reviewedDir, diffDir, refOutDir])
    fs.mkdirSync(d, { recursive: true });

  const review = { format: 1, git_head: gitHead, targets: {} };
  const byName = new Map(entries.map((e) => [e.target.name, e]));
  for (const { target, cand, snapshotPath } of entries) {
    const bytes = fs.readFileSync(cand);
    const { width, height } = pngSize(bytes);
    const reviewedFile = path.join(reviewedDir, `${target.name}.png`);
    fs.writeFileSync(reviewedFile, bytes);
    review.targets[target.name] = {
      reviewed_path: path.relative(repoRoot, reviewedFile),
      snapshot_path: snapshotPath,
      sha256: sha256(bytes),
      bytes: bytes.length,
      width,
      height,
    };
  }

  const esc2 = esc;
  const sections = [];
  const cards1 = [];
  for (const { target, reference } of triptychs) {
    const e = byName.get(target.name);
    const refSrc = path.join(refDir, reference.file);
    if (!fs.existsSync(refSrc)) throw new Error(`reference missing: ${refSrc}`);
    fs.copyFileSync(refSrc, path.join(refOutDir, reference.file));
    const oldImg = decodePng(fs.readFileSync(refSrc));
    const newImg = decodePng(fs.readFileSync(e.cand));
    const diff = diffImages(oldImg, newImg);
    fs.writeFileSync(path.join(diffDir, `${target.name}.png`), diff.png);
    const pct = ((diff.changedPixels / diff.totalPixels) * 100).toFixed(3);
    cards1.push(`<article class="card"><h3>${esc2(target.name)}</h3>
<p>${esc2(target.route)} · ${esc2(target.viewport)} · ${esc2(target.theme)} · kind ${esc2(target.kind)} · changed pixels ${diff.changedPixels} (${pct}%)</p>
<div class="triptych">
<figure><figcaption>old (d8cb34f)</figcaption><img src="reference/${esc2(reference.file)}" alt="old"></figure>
<figure><figcaption>new (candidate)</figcaption><img src="reviewed/${esc2(target.name)}.png" alt="new"></figure>
<figure><figcaption>pixel diff</figcaption><img src="diff/${esc2(target.name)}.png" alt="diff"></figure>
</div></article>`);
  }
  sections.push(
    `<section id="triptychs"><h2>Section 1 — old / new / diff triptychs (${triptychs.length})</h2>\n${cards1.join("\n")}</section>`,
  );

  const cards2 = [];
  for (const { target, context } of standalone) {
    const ctx = context
      .map((c) => {
        const src = path.join(refDir, c.file);
        if (!fs.existsSync(src)) throw new Error(`reference missing: ${src}`);
        fs.copyFileSync(src, path.join(refOutDir, c.file));
        return `<figure><figcaption>context (d8cb34f ${esc2(c.fixture)} ${esc2(c.viewport)}, not diffed)</figcaption><img src="reference/${esc2(c.file)}" alt="context"></figure>`;
      })
      .join("\n");
    cards2.push(`<article class="card"><h3>${esc2(target.name)}</h3>
<p>${esc2(target.route)} · ${esc2(target.viewport)} · ${esc2(target.theme)} · kind ${esc2(target.kind)} · ${review.targets[target.name].width}×${review.targets[target.name].height}</p>
<span class="badge">No exact d8cb34f reference — inspect candidate directly</span>
<div class="triptych">
<figure><figcaption>candidate</figcaption><img src="reviewed/${esc2(target.name)}.png" alt="candidate"></figure>
${ctx}
</div></article>`);
  }
  sections.push(
    `<section id="candidates"><h2>Section 2 — standalone candidate review cards (${standalone.length})</h2>\n${cards2.join("\n")}</section>`,
  );

  const html = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Visual review</title>
<style>body{font-family:sans-serif;background:#111;color:#eee}.triptych{display:flex;gap:12px;flex-wrap:wrap}figure{margin:0}img{max-width:100%;border:1px solid #444}.card{margin:16px 0;padding:8px;border:1px solid #333}.badge{background:#a60;color:#fff;padding:2px 6px}</style>
</head><body><h1>Visual baseline review (${lock.targets.length} targets)</h1>
${sections.join("\n")}
</body></html>
`;
  fs.writeFileSync(path.join(outDir, "index.html"), html);
  fs.writeFileSync(
    path.join(outDir, "review-manifest.json"),
    JSON.stringify(review, null, 2) + "\n",
  );
  return review;
}

// ---------------------------------------------------------------- lock-baselines mode

/**
 * Verifies every reviewed PNG against review-manifest.json, then atomically installs the 44
 * snapshots. Throws before writing any file when any check fails.
 */
export function lockBaselines({
  lock,
  reviewManifest,
  currentHead,
  repoRoot = REPO_ROOT,
}) {
  assertLock(lock);
  if (
    !reviewManifest ||
    typeof reviewManifest !== "object" ||
    !reviewManifest.targets ||
    typeof reviewManifest.targets !== "object"
  ) {
    throw new Error("review manifest malformed");
  }
  if (reviewManifest.git_head !== currentHead) {
    throw new Error(
      `git_head drift: review manifest ${reviewManifest.git_head} vs HEAD ${currentHead}`,
    );
  }
  const snapDirAbs = path.resolve(repoRoot, SNAPSHOT_DIR_REL);
  const staged = [];
  for (const target of lock.targets) {
    const entry = reviewManifest.targets[target.name];
    if (!entry)
      throw new Error(`target missing from review manifest: ${target.name}`);
    const dest = path.resolve(repoRoot, entry.snapshot_path ?? "");
    if (!entry.snapshot_path || !dest.startsWith(snapDirAbs + path.sep)) {
      throw new Error(
        `snapshot_path escapes snapshot directory: ${entry.snapshot_path}`,
      );
    }
    const src = path.resolve(repoRoot, entry.reviewed_path ?? "");
    let bytes;
    try {
      bytes = fs.readFileSync(src);
    } catch {
      throw new Error(`reviewed PNG missing: ${entry.reviewed_path}`);
    }
    if (sha256(bytes) !== entry.sha256)
      throw new Error(`sha256 mismatch: ${target.name}`);
    staged.push({ dest, bytes, name: target.name });
  }
  fs.mkdirSync(snapDirAbs, { recursive: true });
  const installed = [];
  for (const { dest, bytes } of staged) {
    fs.mkdirSync(path.dirname(dest), { recursive: true });
    const tmp = `${dest}.tmp-${process.pid}`;
    fs.writeFileSync(tmp, bytes);
    fs.renameSync(tmp, dest);
    installed.push(dest);
  }
  return installed;
}

// ---------------------------------------------------------------- CLI

function parseArgs(argv) {
  const opts = {};
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--lock-baselines") opts.lockBaselines = true;
    else if (a.startsWith("--")) {
      opts[a.slice(2).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] =
        argv[++i];
    } else throw new Error(`unexpected argument ${a}`);
  }
  return opts;
}

function gitHead() {
  return execFileSync("git", ["rev-parse", "HEAD"], {
    cwd: REPO_ROOT,
    encoding: "utf8",
  }).trim();
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const lockFile = path.resolve(
    opts.lock ?? "frontend/e2e/visual-baselines.lock.json",
  );
  const lock = readJson(lockFile, "lock file");
  if (opts.lockBaselines) {
    const rm = readJson(
      path.resolve(
        opts.reviewManifest ?? "tmp/visual-review/review-manifest.json",
      ),
      "review manifest",
    );
    const installed = lockBaselines({
      lock,
      reviewManifest: rm,
      currentHead: gitHead(),
    });
    console.log(
      `installed ${installed.length} reviewed baselines into ${SNAPSHOT_DIR_REL}`,
    );
    console.log(
      "record these sign-off fields in frontend/e2e/visual-baselines.lock.json after owner review:",
    );
    console.log(
      JSON.stringify(
        {
          status: "locked",
          signed_off_by: lock.visual_owner,
          signed_off_at: new Date().toISOString(),
          base_sha: rm.git_head,
        },
        null,
        2,
      ),
    );
    return;
  }
  const manifest = readJson(
    path.resolve(
      opts.manifest ?? "docs/audits/web-ui-parity-reference/manifest.json",
    ),
    "reference manifest",
  );
  const review = buildGallery({
    lock,
    manifest,
    candidatesDir: path.resolve(
      opts.candidates ?? "tmp/visual-review/raw/candidates",
    ),
    snapshotPathsDir: path.resolve(
      opts.snapshotPaths ?? "tmp/visual-review/raw/snapshot-paths",
    ),
    outDir: path.resolve(opts.out ?? "tmp/visual-review"),
    refDir: path.resolve(
      path.dirname(
        path.resolve(
          opts.manifest ?? "docs/audits/web-ui-parity-reference/manifest.json",
        ),
      ),
    ),
    gitHead: gitHead(),
  });
  console.log(`gallery written: ${Object.keys(review.targets).length} targets`);
}

if (
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
) {
  main().catch((err) => {
    console.error(`visual-review-triptych: ${err.message}`);
    process.exit(1);
  });
}
