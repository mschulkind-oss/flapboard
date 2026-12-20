---
title: "Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle"
status: deprecated
stage: GRADUATED
owner: mschulkind
---

# Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle

**Status:** 2026-12-20 — Core shipped and graduated.

This design is retired. Consult the live system reference at [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) for the host-only human-auth boundary, provenance and sensitivity model, verified external lifecycle, policy-engine contracts, and retained D-PE1 through D-PE8 decisions. The state machine remains at [`external-lifecycle.sm`](./external-lifecycle.sm), and operator behavior is expanded in [`policy-action-defaults.md`](../reference/policy-action-defaults.md) and [`policy-bindings.md`](../reference/policy-bindings.md).

The original implementation plan is retired at [`policy-and-external-lifecycle-plan.md`](./policy-and-external-lifecycle-plan.md). The shipped policy decisions do not imply that the complete workflow is wired: the hub still does not consume `triage_complete`, route admitted work into Gate 3, or provide an agent-initiated request for human judgment. Separately, attributable per-ticket and per-comment trust-change history was not delivered. Track both follow-ups on the roadmap; current trust is not evidence of a prior human decision.
