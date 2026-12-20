---
status: deprecated
stage: SUPERSEDED
owner: mschulkind
planning-actions: none
depends-on:
  - ./policy-and-external-lifecycle.md
  - ./external-lifecycle.sm
---

# Policy Engine, Human Auth, Provenance, and External Lifecycle — Companion Build Plan

**Status:** 2026-12-20 — Superseded by the shipped reference.

Tasks `pe-1` through `pe-5` shipped in the implementation commits beginning with `d3195cb` and ending with `c7c5813`; the D-PE7 and D-PE8 follow-through shipped later as project-role bindings and configurable external action defaults. Consult [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md), [`policy-bindings.md`](../reference/policy-bindings.md), and [`policy-action-defaults.md`](../reference/policy-action-defaults.md) for the resulting contracts.

This plan is no longer buildable as-is. The policy decisions it established are available, but the hub still does not consume `triage_complete` to route admitted work through Gate 3 or let an agent request human judgment. Attributable trust-change history is also still separate roadmap work: the current trust field and policy decisions are not a delivery record. Neither follow-up should be represented as shipped.
