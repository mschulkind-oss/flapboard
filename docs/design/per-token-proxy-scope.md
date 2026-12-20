---
status: deprecated
stage: GRADUATED
---

# Per-token proxy identity for a single host proxy token

**Status:** 2026-12-20. Shipped in `3c53d9b`, `2a0b6fa`, `76f6234`, and `8a19a05`, and verified against `e9384a7` (live host-launcher verification remains `UNMEASURED`).

This design document is retired and has graduated to the system reference at [`docs/reference/per-token-proxy-scope.md`](../reference/per-token-proxy-scope.md). Consult the reference document for the shipped `kind: proxy` token contract, `X-Caller-Project` workspace caller name grammar (`PX-D13`), `X-Actor` canonicalization (`PX-D3`), policy-engine narrowing (`PX-D7`), `requireWebAuth` wrapper boundaries, direct host CLI caller-project resolution, and retained rulings ([Why It's This Way](../reference/per-token-proxy-scope.md#why-its-this-way)). For rollout and rollback steps, see [`docs/reference/per-project-auth-migration.md`](../reference/per-project-auth-migration.md#per-workspace-identity-through-a-proxy-token).
